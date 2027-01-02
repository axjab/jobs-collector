package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"jobscollector/internal/config"
	"jobscollector/internal/event"
	"jobscollector/internal/filter"
	"jobscollector/internal/registry"
	"jobscollector/internal/source"
)

// targetedPosting is the single explicit posting selected for a targeted run.
// sourceID names the configured provider that owns the item; fresh uses
// isolated temporary state and spool directories instead of persistent state.
type targetedPosting struct {
	sourceID string
	item     source.Item
	fresh    bool
}

// RunTarget runs one direct posting URL through the ordinary daemon pipeline
// without source discovery or feed/backfill passes. When fresh is true, the
// target uses isolated temporary state and spool directories.
func RunTarget(ctx context.Context, cfg config.Config, sourceID, rawURL string, fresh bool, stderr io.Writer) error {
	providers, err := registry.Build(cfg)
	if err != nil {
		return err
	}
	return runTargetWithProviders(ctx, cfg, providers, sourceID, rawURL, fresh, stderr, time.Now, defaultPublisherFactory)
}

func resolveTargetedPosting(providers map[string]source.Provider, sourceID, rawURL string) (targetedPosting, error) {
	if strings.TrimSpace(sourceID) != "" {
		p, ok := providers[sourceID]
		if !ok {
			return targetedPosting{}, fmt.Errorf("daemon: source %q is not configured", sourceID)
		}
		urlProvider, ok := p.(source.URLItemProvider)
		if !ok {
			return targetedPosting{}, fmt.Errorf("daemon: source %q does not support posting URLs", sourceID)
		}
		item, err := urlProvider.ItemFromURL(rawURL)
		if err != nil {
			return targetedPosting{}, fmt.Errorf("daemon: source %q: %w", sourceID, err)
		}
		return targetedPosting{sourceID: sourceID, item: item}, nil
	}

	ids := make([]string, 0, len(providers))
	for id := range providers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var matches []targetedPosting
	for _, id := range ids {
		urlProvider, ok := providers[id].(source.URLItemProvider)
		if !ok {
			continue
		}
		item, err := urlProvider.ItemFromURL(rawURL)
		if err != nil {
			continue
		}
		matches = append(matches, targetedPosting{sourceID: id, item: item})
	}
	switch len(matches) {
	case 0:
		return targetedPosting{}, errors.New("daemon: no configured source accepts the posting URL; provide a full posting URL or specify --source")
	case 1:
		return matches[0], nil
	default:
		matchingIDs := make([]string, len(matches))
		for i, match := range matches {
			matchingIDs[i] = match.sourceID
		}
		return targetedPosting{}, fmt.Errorf("daemon: posting URL matches multiple configured sources %q; specify --source", matchingIDs)
	}
}

func isolateFreshTargetedPaths(cfg *config.Config) (func(), error) {
	if err := os.MkdirAll(cfg.Paths.StateDir, 0750); err != nil {
		return nil, fmt.Errorf("daemon: create paths.state_dir: %w", err)
	}
	if err := os.MkdirAll(cfg.Paths.SpoolDir, 0750); err != nil {
		return nil, fmt.Errorf("daemon: create paths.spool_dir: %w", err)
	}
	stateDir, err := os.MkdirTemp(cfg.Paths.StateDir, ".targeted-")
	if err != nil {
		return nil, fmt.Errorf("daemon: create fresh state_dir: %w", err)
	}
	spoolDir, err := os.MkdirTemp(cfg.Paths.SpoolDir, ".targeted-")
	if err != nil {
		_ = os.RemoveAll(stateDir)
		return nil, fmt.Errorf("daemon: create fresh spool_dir: %w", err)
	}
	cfg.Paths.StateDir = stateDir
	cfg.Paths.SpoolDir = spoolDir
	return func() {
		_ = os.RemoveAll(stateDir)
		_ = os.RemoveAll(spoolDir)
	}, nil
}

func runTargetWithProviders(
	ctx context.Context,
	cfg config.Config,
	providers map[string]source.Provider,
	sourceID, rawURL string,
	fresh bool,
	stderr io.Writer,
	now func() time.Time,
	sinkFactory publisherFactory,
) error {
	target, err := resolveTargetedPosting(providers, sourceID, rawURL)
	if err != nil {
		return err
	}
	target.fresh = fresh
	if fresh {
		cleanup, err := isolateFreshTargetedPaths(&cfg)
		if err != nil {
			return err
		}
		defer cleanup()
	}
	return runWithProvidersSinkTarget(ctx, cfg, providers, RunOptions{Once: true}, stderr, now, sinkFactory, &target)
}

func (r *runner) runTargeted(ctx context.Context, target targetedPosting) error {
	runErr := r.targetedPass(ctx, target)
	if runErr != nil && ctx.Err() != nil && errors.Is(runErr, context.Canceled) {
		runErr = nil
	}
	if runErr != nil {
		return runErr
	}
	return r.finishOnce(ctx)
}

func (r *runner) targetedPass(ctx context.Context, target targetedPosting) error {
	sourceID := target.sourceID
	item := target.item
	item.ID = source.PostingID(sourceID, item.ExternalID)
	fields := map[string]any{
		"source":     sourceID,
		"posting_id": item.ID,
		"discovery":  "targeted",
		"new":        0,
	}
	if target.fresh {
		fields["fresh"] = true
	}
	logPass := func() {
		r.log("info", "targeted_pass", "targeted posting completed", fields)
	}

	r.reloadFilter()
	if r.outboxFull() {
		r.noteOutboxBlocked()
		fields["outbox_full"] = true
		logPass()
		return nil
	}
	if !target.fresh {
		if _, seen := r.st.State().Seen[item.ID]; seen {
			fields["already_seen"] = true
			logPass()
			return nil
		}
	}

	p := r.providers[sourceID]
	outcome, err := r.emitNew(ctx, sourceID, p, item, "targeted", r.now())
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return nil
	}
	switch outcome {
	case emitEmitted:
		fields["new"] = 1
	case emitFiltered:
		fields["filtered"] = true
	case emitBlocked:
		fields["outbox_full"] = true
		r.noteOutboxBlocked()
	case emitSkipped:
		fields["skipped"] = true
	}
	logPass()
	return nil
}

func (r *runner) logFilterEvaluation(sourceID, postingID string, posting event.Job, remote *string, distanceKM *float64, detailOK bool, explanation filter.Explanation) {
	r.log("info", "filter_evaluation", "targeted posting filter evaluated", map[string]any{
		"source":          sourceID,
		"posting_id":      postingID,
		"url":             posting.URL,
		"title":           posting.Title,
		"company":         posting.Company.Name,
		"locations":       posting.Locations,
		"work_mode":       posting.WorkMode,
		"remote":          remote,
		"distance_km":     distanceKM,
		"detail_complete": detailOK,
		"filter":          explanation,
	})
}
