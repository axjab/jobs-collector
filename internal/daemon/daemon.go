package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"jobsingress/internal/config"
	"jobsingress/internal/deliver"
	"jobsingress/internal/event"
	"jobsingress/internal/registry"
	"jobsingress/internal/source"
	"jobsingress/internal/state"
)

const (
	timeFormat   = "2006-01-02T15:04:05.000Z"
	alertTimeout = 30 * time.Second
)

// Run executes one cycle or the continuous loop.
func Run(ctx context.Context, cfg config.Config, once, full bool, stderr io.Writer) error {
	return run(ctx, cfg, once, full, stderr, time.Now)
}

func run(ctx context.Context, cfg config.Config, once, full bool, stderr io.Writer, now func() time.Time) error {
	providers, err := registry.Build(cfg)
	if err != nil {
		return err
	}
	return runWithProviders(ctx, cfg, providers, once, full, stderr, now)
}

func runWithProviders(ctx context.Context, cfg config.Config, providers map[string]source.Provider, once, full bool, stderr io.Writer, now func() time.Time) error {
	if now == nil {
		now = time.Now
	}
	if stderr == nil {
		stderr = io.Discard
	}
	store, err := state.Open(cfg.StateDir)
	if err != nil {
		return err
	}
	defer store.Close()
	if err := os.MkdirAll(cfg.InboxDir, 0750); err != nil {
		return fmt.Errorf("daemon: create inbox_dir: %w", err)
	}
	inboxAbs, err := filepath.Abs(cfg.InboxDir)
	if err != nil {
		return fmt.Errorf("daemon: abs inbox_dir: %w", err)
	}
	seed := uint64(now().UnixNano())
	sourceIDs := make([]string, 0, len(providers))
	for id := range providers {
		sourceIDs = append(sourceIDs, id)
	}
	sort.Strings(sourceIDs)
	r := &runner{
		cfg:       cfg,
		st:        store,
		providers: providers,
		sourceIDs: sourceIDs,
		now:       now,
		stderr:    stderr,
		inboxAbs:  inboxAbs,
		rng:       rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)),
		health:    newHealthTracker(now, 2*time.Duration(cfg.FastIntervalSeconds)*time.Second),
	}
	r.log("info", "run_start", "daemon started", map[string]any{"once": once, "full": full})

	if cfg.HealthAddr != "" {
		mux := http.NewServeMux()
		mux.Handle("/health", r.health)
		mux.HandleFunc("/{$}", serveHealthIndex)
		srv, err := startHealthServer(cfg.HealthAddr, mux, func(err error) {
			r.log("error", "health_server_failed", "health server failed", map[string]any{"error": err.Error()})
		})
		if err != nil {
			return err
		}
		defer func() {
			if err := srv.Close(); err != nil {
				r.log("warn", "health_shutdown_failed", "health server shutdown failed", map[string]any{"error": err.Error()})
			}
		}()
		r.log("info", "health_listening", "health endpoint listening", map[string]any{"addr": srv.Addr()})
	}

	var runErr error
	if once {
		runErr = r.runOnce(ctx, full)
	} else {
		runErr = r.runLoop(ctx)
	}
	if runErr != nil && ctx.Err() != nil && errors.Is(runErr, context.Canceled) {
		runErr = nil
	}
	if runErr == nil {
		r.log("info", "run_done", "daemon stopped", nil)
	}
	return runErr
}

type runner struct {
	cfg       config.Config
	st        *state.Store
	providers map[string]source.Provider
	sourceIDs []string
	now       func() time.Time
	stderr    io.Writer
	inboxAbs  string
	rng       *rand.Rand
	health    *healthTracker
	logMu     sync.Mutex
}

func formatTime(t time.Time) string {
	return t.UTC().Format(timeFormat)
}

func parseStoredTime(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(timeFormat, s); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, true
	}
	return time.Time{}, false
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (r *runner) log(level, eventName, message string, fields map[string]any) {
	r.logMu.Lock()
	defer r.logMu.Unlock()
	line := map[string]any{
		"ts":      formatTime(r.now()),
		"level":   level,
		"event":   eventName,
		"message": message,
	}
	for k, v := range fields {
		if _, exists := line[k]; !exists {
			line[k] = v
		}
	}
	b, err := json.Marshal(line)
	if err != nil {
		return
	}
	b = append(b, '\n')
	_, _ = r.stderr.Write(b)
}

func (r *runner) anomaly(ctx context.Context, sourceID, kind, message string, fields map[string]any) {
	f := map[string]any{}
	for k, v := range fields {
		f[k] = v
	}
	f["kind"] = kind
	f["source"] = sourceID
	msg := "[" + sourceID + "] " + message
	r.log("warn", "anomaly", msg, f)
	if len(r.cfg.AlertCmd) == 0 {
		return
	}
	if err := deliver.Alert(ctx, r.cfg.AlertCmd, alertTimeout, kind, msg); err != nil {
		r.log("warn", "alert_failed", "alert hook failed", map[string]any{"kind": kind, "source": sourceID})
	}
}

func (r *runner) providerMeta(id string) state.ProviderMeta {
	st := r.st.State()
	if st.Meta.Providers == nil {
		return state.ProviderMeta{}
	}
	return st.Meta.Providers[id]
}

func (r *runner) setProviderMeta(id string, pm state.ProviderMeta) {
	st := r.st.State()
	if st.Meta.Providers == nil {
		st.Meta.Providers = map[string]state.ProviderMeta{}
	}
	st.Meta.Providers[id] = pm
}

func (r *runner) runOnce(ctx context.Context, full bool) error {
	for _, id := range r.sourceIDs {
		if ctx.Err() != nil {
			return nil
		}
		if full || !r.providerMeta(id).BackfillDone {
			if err := r.fullPass(ctx, id); err != nil {
				return err
			}
			if ctx.Err() != nil {
				return nil
			}
		}
	}
	for _, id := range r.sourceIDs {
		if ctx.Err() != nil {
			return nil
		}
		if err := r.fastPass(ctx, id); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	if err := r.pendingSummons(ctx); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return nil
	}
	if err := r.enrichDetails(ctx); err != nil {
		return err
	}
	if ctx.Err() == nil {
		r.health.markSuccess()
	}
	return nil
}

func (r *runner) runLoop(ctx context.Context) error {
	for _, id := range r.sourceIDs {
		if ctx.Err() != nil {
			return nil
		}
		if !r.providerMeta(id).BackfillDone {
			if err := r.fullPass(ctx, id); err != nil {
				return err
			}
			if ctx.Err() != nil {
				return nil
			}
		}
	}
	for {
		if ctx.Err() != nil {
			return nil
		}
		for _, id := range r.sourceIDs {
			if ctx.Err() != nil {
				return nil
			}
			if err := r.fastPass(ctx, id); err != nil {
				return err
			}
			if ctx.Err() != nil {
				return nil
			}
		}
		if err := r.pendingSummons(ctx); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		if err := r.enrichDetails(ctx); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		r.health.markSuccess()
		if err := r.sleepFast(ctx); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		for _, id := range r.sourceIDs {
			if ctx.Err() != nil {
				return nil
			}
			if r.fullDue(id) {
				if err := r.fullPass(ctx, id); err != nil {
					return err
				}
				if ctx.Err() != nil {
					return nil
				}
			}
		}
	}
}

func (r *runner) sleepFast(ctx context.Context) error {
	interval := time.Duration(r.cfg.FastIntervalSeconds) * time.Second
	jitter := interval / 10
	d := interval
	if jitter > 0 {
		d += time.Duration(r.rng.Int64N(int64(2*jitter)+1)) - jitter
	}
	if d < time.Millisecond {
		d = time.Millisecond
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (r *runner) fullDue(sourceID string) bool {
	pm := r.providerMeta(sourceID)
	last, ok := parseStoredTime(pm.LastFullAt)
	if !ok {
		return true
	}
	return !r.now().Before(last.Add(time.Duration(r.cfg.FullIntervalSeconds) * time.Second))
}

func (r *runner) normalizeItems(sourceID string, res source.Result) []source.Item {
	seen := make(map[string]struct{}, len(res.Items))
	items := make([]source.Item, 0, len(res.Items))
	for _, item := range res.Items {
		if item.ExternalID == "" {
			r.log("warn", "invalid_item", "item missing external_id", map[string]any{
				"source":    sourceID,
				"discovery": res.Discovery,
			})
			continue
		}
		item.ID = source.PostingID(sourceID, item.ExternalID)
		if _, dup := seen[item.ID]; dup {
			continue
		}
		seen[item.ID] = struct{}{}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	return items
}

func (r *runner) fullPass(ctx context.Context, sourceID string) error {
	p := r.providers[sourceID]
	res := p.Full(ctx)
	if ctx.Err() != nil {
		return nil
	}
	now := r.now()
	nowStr := formatTime(now)
	for _, an := range res.Anomalies {
		if ctx.Err() != nil {
			return nil
		}
		r.anomaly(ctx, sourceID, an.Kind, an.Message, an.Fields)
	}
	if ctx.Err() != nil {
		return nil
	}
	items := r.normalizeItems(sourceID, res)
	st := r.st.State()
	pm := r.providerMeta(sourceID)

	if !pm.BackfillDone && !r.cfg.BackfillEmit {
		seeded := 0
		for _, item := range items {
			if ctx.Err() != nil {
				return nil
			}
			if _, seen := st.Seen[item.ID]; seen {
				continue
			}
			st.Seen[item.ID] = state.SeenEntry{
				FirstSeenAt: nowStr,
				Discovery:   res.Discovery,
				DetailDone:  true,
				Delivered:   true,
				LastSeenAt:  nowStr,
			}
			seeded++
		}
		if seeded > 0 {
			if err := r.st.Save(); err != nil {
				return err
			}
		}
	} else {
		for _, item := range items {
			if ctx.Err() != nil {
				return nil
			}
			if entry, seen := st.Seen[item.ID]; seen {
				if res.Complete {
					entry.LastSeenAt = nowStr
					st.Seen[item.ID] = entry
				}
				continue
			}
			if err := r.emitNew(ctx, sourceID, p, item, res.Discovery, now); err != nil {
				return err
			}
			if ctx.Err() != nil {
				return nil
			}
		}
	}

	if res.Complete {
		pm := r.providerMeta(sourceID)
		pm.BackfillDone = true
		pm.LastFullAt = nowStr
		r.setProviderMeta(sourceID, pm)
		if err := r.st.Save(); err != nil {
			return err
		}
	}

	logFields := map[string]any{}
	for k, v := range res.Stats {
		logFields[k] = v
	}
	logFields["source"] = sourceID
	logFields["discovery"] = res.Discovery
	logFields["complete"] = res.Complete
	logFields["backfill_done"] = r.providerMeta(sourceID).BackfillDone
	r.log("info", "full_pass", "full pass completed", logFields)
	return nil
}

func (r *runner) fastPass(ctx context.Context, sourceID string) error {
	p := r.providers[sourceID]
	res := p.Fast(ctx)
	if ctx.Err() != nil {
		return nil
	}
	now := r.now()
	nowStr := formatTime(now)
	for _, an := range res.Anomalies {
		if ctx.Err() != nil {
			return nil
		}
		r.anomaly(ctx, sourceID, an.Kind, an.Message, an.Fields)
	}
	if ctx.Err() != nil {
		return nil
	}
	items := r.normalizeItems(sourceID, res)
	newCount := 0
	for _, item := range items {
		if ctx.Err() != nil {
			return nil
		}
		if _, seen := r.st.State().Seen[item.ID]; seen {
			continue
		}
		if err := r.emitNew(ctx, sourceID, p, item, res.Discovery, now); err != nil {
			return err
		}
		newCount++
		if ctx.Err() != nil {
			return nil
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	pm := r.providerMeta(sourceID)
	pm.LastFastAt = nowStr
	r.setProviderMeta(sourceID, pm)
	if err := r.st.Save(); err != nil {
		return err
	}
	logFields := map[string]any{}
	for k, v := range res.Stats {
		logFields[k] = v
	}
	logFields["source"] = sourceID
	logFields["discovery"] = res.Discovery
	logFields["new"] = newCount
	r.log("info", "fast_pass", "fast pass completed", logFields)
	return nil
}

func (r *runner) emitNew(ctx context.Context, sourceID string, p source.Provider, item source.Item, discovery string, now time.Time) error {
	detailOK := true
	posting, err := p.Enrich(ctx, item)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		detailOK = false
		r.log("warn", "detail_failed", "detail fetch failed", map[string]any{
			"posting_id": item.ID,
			"source":     sourceID,
		})
		posting = p.Posting(item)
	}
	posting.ID = item.ID

	eventID, err := event.NewUUIDv4()
	if err != nil {
		return err
	}
	detectedAt := formatTime(now)
	e := event.Event{
		EventID:    eventID,
		DetectedAt: detectedAt,
		Source:     sourceID,
		Posting:    posting,
	}
	data, err := event.Marshal(e)
	if err != nil {
		return err
	}
	sum := sha256Hex(data)
	eventPath := filepath.Join(r.inboxAbs, eventID+".json")

	st := r.st.State()
	st.Seen[item.ID] = state.SeenEntry{
		FirstSeenAt: detectedAt,
		DetectedAt:  detectedAt,
		Discovery:   discovery,
		EventID:     eventID,
		DetailDone:  detailOK,
		Delivered:   false,
		LastSeenAt:  detectedAt,
	}
	st.PendingSummon[eventID] = state.PendingSummon{
		PostingID: item.ID,
		Path:      eventPath,
		SHA256:    sum,
		Attempts:  0,
		NextTryAt: detectedAt,
		Event:     string(data),
	}
	if err := r.st.Save(); err != nil {
		return err
	}
	if _, _, err := deliver.WriteAtomic(r.inboxAbs, eventID+".json", data); err != nil {
		return fmt.Errorf("daemon: write event file: %w", err)
	}
	r.log("info", "event_emitted", "new posting event emitted", map[string]any{
		"event_id":    eventID,
		"posting_id":  item.ID,
		"source":      sourceID,
		"discovery":   discovery,
		"detail_done": detailOK,
	})
	return r.attemptSummon(ctx, eventID)
}

func (r *runner) pendingSummons(ctx context.Context) error {
	now := r.now()
	st := r.st.State()
	ids := make([]string, 0, len(st.PendingSummon))
	for id, p := range st.PendingSummon {
		next, ok := parseStoredTime(p.NextTryAt)
		if !ok || !next.After(now) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		if ctx.Err() != nil {
			return nil
		}
		if _, exists := r.st.State().PendingSummon[id]; !exists {
			continue
		}
		if err := r.attemptSummon(ctx, id); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
	}
	return nil
}

func (r *runner) ensureEventFile(p state.PendingSummon) (state.PendingSummon, error) {
	if p.Path == "" {
		return p, errors.New("pending summon has empty path")
	}
	if data, err := os.ReadFile(p.Path); err == nil {
		if sha256Hex(data) == p.SHA256 {
			return p, nil
		}
	}
	if p.Event == "" {
		return p, errors.New("pending summon has no event payload")
	}
	absPath, sum, err := deliver.WriteAtomic(filepath.Dir(p.Path), filepath.Base(p.Path), []byte(p.Event))
	if err != nil {
		return p, err
	}
	p.Path = absPath
	p.SHA256 = sum
	return p, nil
}

func (r *runner) attemptSummon(ctx context.Context, eventID string) error {
	st := r.st.State()
	p, ok := st.PendingSummon[eventID]
	if !ok {
		return nil
	}
	if p.Path == "" {
		p.Path = filepath.Join(r.inboxAbs, eventID+".json")
	}
	p, err := r.ensureEventFile(p)
	if err != nil {
		r.log("error", "event_file_missing", "pending event payload unavailable", map[string]any{
			"event_id":   eventID,
			"posting_id": p.PostingID,
		})
		delete(st.PendingSummon, eventID)
		if entry, exists := st.Seen[p.PostingID]; exists {
			entry.Delivered = false
			st.Seen[p.PostingID] = entry
		}
		return r.st.Save()
	}

	summonTimeout := time.Duration(r.cfg.SummonTimeoutSeconds) * time.Second
	if err := deliver.Summon(ctx, r.cfg.SummonCmd, summonTimeout, r.cfg.StateDir, eventID, p.Path, p.SHA256); err != nil {
		p.Attempts++
		next := r.now().Add(backoffForAttempts(p.Attempts))
		p.NextTryAt = formatTime(next)
		st.PendingSummon[eventID] = p
		r.log("warn", "summon_failed", "summon command failed", map[string]any{
			"event_id":   eventID,
			"posting_id": p.PostingID,
			"attempts":   p.Attempts,
		})
		return r.st.Save()
	}

	delete(st.PendingSummon, eventID)
	entry := st.Seen[p.PostingID]
	entry.Delivered = true
	st.Seen[p.PostingID] = entry
	if err := r.st.Save(); err != nil {
		return err
	}
	r.log("info", "summon_ok", "summon hook delivered event", map[string]any{
		"event_id":   eventID,
		"posting_id": p.PostingID,
	})
	return nil
}

func backoffForAttempts(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	d := 30 * time.Second
	for i := 1; i < attempts; i++ {
		if d >= 600*time.Second {
			return 600 * time.Second
		}
		d *= 2
	}
	if d > 600*time.Second {
		d = 600 * time.Second
	}
	return d
}

func (r *runner) enrichDetails(ctx context.Context) error {
	if r.cfg.DetailRetryBatch <= 0 {
		return nil
	}
	st := r.st.State()
	ids := make([]string, 0)
	for id, entry := range st.Seen {
		if entry.EventID != "" && !entry.DetailDone {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	if len(ids) > r.cfg.DetailRetryBatch {
		ids = ids[:r.cfg.DetailRetryBatch]
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return nil
		}
		st = r.st.State()
		entry, ok := st.Seen[id]
		if !ok || entry.EventID == "" || entry.DetailDone {
			continue
		}
		srcID, externalID, ok := source.SplitID(id)
		if !ok {
			continue
		}
		p, ok := r.providers[srcID]
		if !ok {
			continue
		}
		oldPath := filepath.Join(r.inboxAbs, entry.EventID+".json")
		var old event.Event
		oldOK := false
		if data, err := os.ReadFile(oldPath); err == nil {
			if err := json.Unmarshal(data, &old); err == nil {
				oldOK = true
			}
		}
		item := source.Item{ID: id, ExternalID: externalID}
		if oldOK {
			item.URL = old.Posting.URL
			item.Title = old.Posting.Title
			item.Location = old.Posting.Location
			if old.Posting.PostedAt != nil {
				item.PostedAt = *old.Posting.PostedAt
			}
		}
		posting, err := p.Enrich(ctx, item)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			r.log("warn", "detail_failed", "detail fetch failed", map[string]any{
				"posting_id": id,
				"source":     srcID,
			})
			continue
		}
		posting.ID = id
		e := event.Event{
			EventID:    entry.EventID,
			DetectedAt: entry.DetectedAt,
			Source:     srcID,
			Posting:    posting,
		}
		data, err := event.Marshal(e)
		if err != nil {
			return err
		}
		sum := sha256Hex(data)
		eventPath := filepath.Join(r.inboxAbs, entry.EventID+".json")
		if _, _, err := deliver.WriteAtomic(r.inboxAbs, entry.EventID+".json", data); err != nil {
			return fmt.Errorf("daemon: write enriched event file: %w", err)
		}
		st = r.st.State()
		st.PendingSummon[entry.EventID] = state.PendingSummon{
			PostingID: id,
			Path:      eventPath,
			SHA256:    sum,
			Attempts:  0,
			NextTryAt: formatTime(r.now()),
			Event:     string(data),
		}
		entry.DetailDone = true
		st.Seen[id] = entry
		if err := r.st.Save(); err != nil {
			return err
		}
		r.log("info", "enrichment_ok", "detail enrichment updated event", map[string]any{
			"event_id":   entry.EventID,
			"posting_id": id,
			"source":     srcID,
		})
		if err := r.attemptSummon(ctx, entry.EventID); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
	}
	return nil
}
