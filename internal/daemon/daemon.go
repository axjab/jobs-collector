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

	"jobscollector/internal/config"
	"jobscollector/internal/deliver"
	"jobscollector/internal/event"
	"jobscollector/internal/filter"
	"jobscollector/internal/natsdeliver"
	"jobscollector/internal/notify"
	"jobscollector/internal/proximity"
	"jobscollector/internal/registry"
	"jobscollector/internal/source"
	"jobscollector/internal/state"
)

const (
	timeFormat   = "2006-01-02T15:04:05.000Z"
	alertTimeout = 30 * time.Second
	detailTries  = 3
)

// publisher is the optional NATS publisher used by the NATS sink.
type publisher interface {
	Connect(ctx context.Context) error
	EnsureStream(ctx context.Context) error
	Publish(ctx context.Context, subject, msgID string, payload []byte) error
	Connected() bool
	Close() error
}

type publisherFactory func(cfg config.Config) (publisher, error)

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

func defaultPublisherFactory(cfg config.Config) (publisher, error) {
	timeout := time.Duration(cfg.Delivery.NATS.PublishTimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = time.Duration(config.DefaultNatsPublishTimeoutSecs) * time.Second
	}
	return natsdeliver.New(natsdeliver.Options{
		URL:            cfg.Delivery.NATS.URL,
		Stream:         cfg.Delivery.NATS.Stream,
		SubjectPrefix:  cfg.Delivery.NATS.SubjectPrefix,
		CredsFile:      cfg.Delivery.NATS.CredsFile,
		PublishTimeout: timeout,
	}), nil
}

func runWithProviders(ctx context.Context, cfg config.Config, providers map[string]source.Provider, once, full bool, stderr io.Writer, now func() time.Time) error {
	return runWithProvidersSink(ctx, cfg, providers, once, full, stderr, now, defaultPublisherFactory)
}

func runWithProvidersSink(ctx context.Context, cfg config.Config, providers map[string]source.Provider, once, full bool, stderr io.Writer, now func() time.Time, sinkFactory publisherFactory) error {
	return runWithProvidersSinkTarget(ctx, cfg, providers, once, full, stderr, now, sinkFactory, nil)
}

func runWithProvidersSinkTarget(ctx context.Context, cfg config.Config, providers map[string]source.Provider, once, full bool, stderr io.Writer, now func() time.Time, sinkFactory publisherFactory, target *targetedPosting) error {
	if now == nil {
		now = time.Now
	}
	if stderr == nil {
		stderr = io.Discard
	}
	filterState, initialFilter, err := newRunnerFilter(cfg)
	if err != nil {
		return err
	}
	home, err := proximity.NewHome(cfg.Home)
	if err != nil {
		return fmt.Errorf("daemon: %w", err)
	}
	store, err := state.Open(cfg.Paths.StateDir)
	if err != nil {
		return err
	}
	defer store.Close()
	if err := os.MkdirAll(cfg.Paths.SpoolDir, 0750); err != nil {
		return fmt.Errorf("daemon: create paths.spool_dir: %w", err)
	}
	spoolAbs, err := filepath.Abs(cfg.Paths.SpoolDir)
	if err != nil {
		return fmt.Errorf("daemon: abs paths.spool_dir: %w", err)
	}
	if normalizePendingPaths(store.State(), spoolAbs) {
		if err := store.Save(); err != nil {
			return err
		}
	}
	var pub publisher
	if cfg.Delivery.Mode == "nats" {
		if sinkFactory == nil {
			sinkFactory = defaultPublisherFactory
		}
		pub, err = sinkFactory(cfg)
		if err != nil {
			return err
		}
		if pub != nil {
			defer func() { _ = pub.Close() }()
		}
	}
	seed := uint64(now().UnixNano())
	sourceIDs := make([]string, 0, len(providers))
	for id := range providers {
		sourceIDs = append(sourceIDs, id)
	}
	sort.Strings(sourceIDs)
	r := &runner{
		cfg:             cfg,
		st:              store,
		filter:          filterState,
		home:            home,
		providers:       providers,
		sourceIDs:       sourceIDs,
		now:             now,
		stderr:          stderr,
		spoolAbs:        spoolAbs,
		rng:             rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)),
		health:          newHealthTracker(now, 2*time.Duration(cfg.Polling.FastIntervalSeconds)*time.Second),
		publisher:       pub,
		anomalyNotified: make(map[string]time.Time),
		explainFilter:   target != nil,
	}
	r.startNotifications()
	defer r.stopNotifications()
	r.log("info", "run_start", "daemon started", map[string]any{"once": once, "full": full, "delivery_mode": r.deliveryMode()})
	if cfg.FilterFileDiscovered() {
		r.log("info", "filter_file_discovered", "new posting filter detected at default location", map[string]any{"path": cfg.FilterFile})
	}
	if initialFilter.ExplicitlyEmpty() {
		r.log("warn", "filter_empty", "filter configured without conditions; matching every posting", nil)
	}
	if r.publisher != nil {
		if err := r.publisher.Connect(ctx); err != nil {
			r.natsBroken = true
			fields := map[string]any{"error": safeError(err)}
			r.log("error", "nats_unavailable", "NATS connection unavailable; events will be queued", fields)
			r.notifySignificant("nats_unavailable", "jobs-collector NATS unavailable", "error", fields)
		} else if err := r.publisher.EnsureStream(ctx); err != nil {
			fields := map[string]any{
				"stream": r.cfg.Delivery.NATS.Stream,
				"error":  safeError(err),
			}
			r.log("error", "nats_stream_failed", "NATS stream setup failed; events will be queued", fields)
			r.notifySignificant("nats_stream_failed", "jobs-collector NATS stream setup failed", "error", fields)
		} else {
			r.log("info", "nats_stream_ready", "NATS stream ready", map[string]any{
				"stream": r.cfg.Delivery.NATS.Stream,
			})
		}
	}
	r.refreshHealth()

	if target == nil && cfg.Health.Addr != "" {
		mux := http.NewServeMux()
		mux.Handle("/health", r.health)
		mux.HandleFunc("/{$}", serveHealthIndex)
		srv, err := startHealthServer(cfg.Health.Addr, mux, func(err error) {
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
	switch {
	case target != nil:
		runErr = r.runTargeted(ctx, *target)
	case once:
		runErr = r.runOnce(ctx, full)
	default:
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
	cfg             config.Config
	st              *state.Store
	filter          *filterReloader
	home            *proximity.Home
	providers       map[string]source.Provider
	sourceIDs       []string
	now             func() time.Time
	stderr          io.Writer
	spoolAbs        string
	rng             *rand.Rand
	health          *healthTracker
	publisher       publisher
	notifier        *notify.Dispatcher
	logMu           sync.Mutex
	outboxFullSeen  bool
	natsBroken      bool
	anomalyNotified map[string]time.Time
	explainFilter   bool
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

func (r *runner) startNotifications() {
	if len(r.cfg.Notifications.Channels) == 0 {
		return
	}
	channels := make([]notify.Channel, 0, len(r.cfg.Notifications.Channels))
	for _, nc := range r.cfg.Notifications.Channels {
		if nc.Type != "ntfy" {
			continue
		}
		timeout := time.Duration(nc.TimeoutSeconds) * time.Second
		if timeout <= 0 {
			timeout = time.Duration(config.DefaultNotificationTimeoutSecs) * time.Second
		}
		channels = append(channels, notify.NewNtfy(nc.URL, timeout))
	}
	if len(channels) == 0 {
		return
	}
	r.notifier = notify.NewDispatcher(channels, 0, 256,
		func(channel string, msg notify.Message, err error) {
			r.log("error", "notify_failed", "notification failed", map[string]any{
				"channel": channel,
				"kind":    msg.Kind,
				"error":   safeError(err),
			})
		},
		func(msg notify.Message) {
			r.log("warn", "notify_dropped", "notification queue full; dropping", map[string]any{
				"kind": msg.Kind,
			})
		},
	)
}

func (r *runner) stopNotifications() {
	if r.notifier != nil {
		r.notifier.Close()
	}
}

func (r *runner) notifyMessage(msg notify.Message) {
	if r.notifier != nil {
		r.notifier.Notify(msg)
	}
}

func (r *runner) notifySignificant(kind, title, level string, fields map[string]any) {
	r.notifyMessage(notify.SignificantMessageForLevel(kind, title, level, fields))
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

type anomalyAlert struct {
	kind    string
	message string
}

func (r *runner) handleAnomalies(ctx context.Context, sourceID string, anomalies []source.Anomaly) {
	if len(anomalies) == 0 {
		return
	}
	notifyItems := make([]notify.AnomalyItem, 0, len(anomalies))
	alerts := make([]anomalyAlert, 0, len(anomalies))
	for _, an := range anomalies {
		if ctx.Err() != nil {
			return
		}
		f := map[string]any{}
		for k, v := range an.Fields {
			f[k] = v
		}
		f["kind"] = an.Kind
		f["source"] = sourceID
		msg := "[" + sourceID + "] " + an.Message
		r.log("warn", "anomaly", msg, f)
		if r.shouldNotifyAnomaly(sourceID, an) {
			notifyItems = append(notifyItems, notify.AnomalyItem{
				Kind:    an.Kind,
				Message: msg,
				Fields:  f,
			})
		}
		if len(r.cfg.Notifications.AlertCmd) > 0 {
			alerts = append(alerts, anomalyAlert{kind: an.Kind, message: msg})
		}
	}
	if len(notifyItems) > 0 && ctx.Err() == nil {
		r.notifyMessage(notify.AnomalyDigestMessage(sourceID, notifyItems))
	}
	for _, al := range alerts {
		if ctx.Err() != nil {
			return
		}
		if err := deliver.Alert(ctx, r.cfg.Notifications.AlertCmd, alertTimeout, al.kind, al.message); err != nil {
			r.log("warn", "alert_failed", "alert hook failed", map[string]any{"kind": al.kind, "source": sourceID, "error": err.Error()})
		}
	}
}

func (r *runner) shouldNotifyAnomaly(sourceID string, an source.Anomaly) bool {
	if an.Kind == "count_mismatch" && !r.cfg.Notifications.CountMismatch {
		return false
	}
	cooldownSeconds := r.cfg.Notifications.AnomalyCooldownSeconds
	if cooldownSeconds <= 0 {
		cooldownSeconds = config.DefaultNotifyAnomalyCooldown
	}
	if r.anomalyNotified == nil {
		r.anomalyNotified = make(map[string]time.Time)
	}
	key := anomalyNotificationKey(sourceID, an)
	now := r.now()
	if last, ok := r.anomalyNotified[key]; ok &&
		now.Sub(last) < time.Duration(cooldownSeconds)*time.Second {
		return false
	}
	r.anomalyNotified[key] = now
	return true
}

func anomalyNotificationKey(sourceID string, an source.Anomaly) string {
	key := sourceID + "\x00" + an.Kind
	for _, field := range []string{"slice", "sitemap"} {
		v, ok := an.Fields[field]
		if !ok || v == nil {
			continue
		}
		if s := fmt.Sprint(v); s != "" {
			key += "\x00" + field + "=" + s
		}
	}
	return key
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
	return r.finishOnce(ctx)
}

func (r *runner) finishOnce(ctx context.Context) error {
	if ctx.Err() != nil {
		return nil
	}
	if err := r.pendingDeliveries(ctx); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return nil
	}
	r.cleanupAuditFiles()
	r.refreshHealth()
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
		if err := r.pendingDeliveries(ctx); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		r.cleanupAuditFiles()
		r.refreshHealth()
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
	interval := time.Duration(r.cfg.Polling.FastIntervalSeconds) * time.Second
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
	return !r.now().Before(last.Add(time.Duration(r.cfg.Polling.FullIntervalSeconds) * time.Second))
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
	r.reloadFilter()
	if r.outboxFull() {
		r.noteOutboxBlocked()
		return nil
	}
	p := r.providers[sourceID]
	res := p.Full(ctx)
	if ctx.Err() != nil {
		return nil
	}
	now := r.now()
	nowStr := formatTime(now)
	r.handleAnomalies(ctx, sourceID, res.Anomalies)
	if ctx.Err() != nil {
		return nil
	}
	items := r.normalizeItems(sourceID, res)
	st := r.st.State()
	pm := r.providerMeta(sourceID)
	interrupted := false
	complete := res.Complete

	if !pm.BackfillDone && !r.cfg.Polling.BackfillEmit {
		seeded := 0
		for _, item := range items {
			if ctx.Err() != nil {
				return nil
			}
			if _, seen := st.Seen[item.ID]; seen {
				continue
			}
			if r.outboxFull() {
				interrupted = true
				complete = false
				r.noteOutboxBlocked()
				break
			}
			st.Seen[item.ID] = state.SeenEntry{
				FirstSeenAt:    nowStr,
				Discovery:      res.Discovery,
				DetailComplete: true,
				DeliveryStatus: state.StatusDelivered,
				LastSeenAt:     nowStr,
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
			outcome, err := r.emitNew(ctx, sourceID, p, item, res.Discovery, now)
			if err != nil {
				return err
			}
			if ctx.Err() != nil {
				return nil
			}
			if outcome == emitBlocked {
				interrupted = true
				complete = false
				r.noteOutboxBlocked()
				break
			}
		}
	}

	if complete {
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
	logFields["complete"] = complete
	logFields["backfill_done"] = r.providerMeta(sourceID).BackfillDone
	if interrupted {
		logFields["outbox_full"] = true
	}
	r.log("info", "full_pass", "full pass completed", logFields)
	return nil
}

func (r *runner) fastPass(ctx context.Context, sourceID string) error {
	// Until the baseline is recorded, everything on the first page looks new.
	if !r.cfg.Polling.BackfillEmit && !r.providerMeta(sourceID).BackfillDone {
		return nil
	}
	r.reloadFilter()
	if r.outboxFull() {
		r.noteOutboxBlocked()
		return nil
	}
	p := r.providers[sourceID]
	res := p.Fast(ctx)
	if ctx.Err() != nil {
		return nil
	}
	now := r.now()
	nowStr := formatTime(now)
	r.handleAnomalies(ctx, sourceID, res.Anomalies)
	if ctx.Err() != nil {
		return nil
	}
	items := r.normalizeItems(sourceID, res)
	newCount := 0
	interrupted := false
	for _, item := range items {
		if ctx.Err() != nil {
			return nil
		}
		if _, seen := r.st.State().Seen[item.ID]; seen {
			continue
		}
		outcome, err := r.emitNew(ctx, sourceID, p, item, res.Discovery, now)
		if err != nil {
			return err
		}
		if outcome == emitEmitted {
			newCount++
		}
		if ctx.Err() != nil {
			return nil
		}
		if outcome == emitBlocked {
			interrupted = true
			r.noteOutboxBlocked()
			break
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	if !interrupted {
		pm := r.providerMeta(sourceID)
		pm.LastFastAt = nowStr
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
	logFields["new"] = newCount
	if interrupted {
		logFields["outbox_full"] = true
	}
	r.log("info", "fast_pass", "fast pass completed", logFields)
	return nil
}

type emitOutcome uint8

const (
	emitAborted emitOutcome = iota
	emitEmitted
	emitFiltered
	emitBlocked
	emitSkipped
)

func (r *runner) emitNew(ctx context.Context, sourceID string, p source.Provider, item source.Item, discovery string, now time.Time) (emitOutcome, error) {
	detailOK := false
	var lastErr error
	var posting event.Job
	for attempt := 1; attempt <= detailTries; attempt++ {
		if ctx.Err() != nil {
			return emitAborted, nil
		}
		posting, lastErr = p.Enrich(ctx, item)
		if lastErr == nil {
			detailOK = true
			break
		}
		if ctx.Err() != nil {
			return emitAborted, nil
		}
	}
	if !detailOK {
		r.log("warn", "detail_failed", "detail fetch failed", map[string]any{
			"posting_id": item.ID,
			"source":     sourceID,
			"attempts":   detailTries,
			"error":      lastErr.Error(),
		})
		posting = p.Posting(item)
	}
	if posting.Title == "" {
		// The record requires a title; leave the item unseen for a later pass.
		r.log("warn", "invalid_item", "posting has no title", map[string]any{
			"posting_id": item.ID,
			"source":     sourceID,
		})
		return emitSkipped, nil
	}
	posting.Source.PostingID = item.ExternalID
	posting.DescriptionComplete = detailOK && posting.Description != nil
	posting.Status = event.StatusUnknown
	if detailOK {
		posting.Status = event.StatusOpen
	}

	nowStr := formatTime(now)
	remote, distanceKM, local := r.home.Assess(posting)
	distance := filter.Distance{KM: distanceKM, Local: local, Outside: r.home.Outside()}
	allowed := false
	if r.explainFilter {
		explanation := r.filter.Explain(posting, distance)
		allowed = explanation.Allowed
		r.logFilterEvaluation(sourceID, item.ID, posting, remote, distanceKM, detailOK, explanation)
	} else {
		allowed = r.filter.Matches(posting, distance)
	}
	if !allowed {
		r.st.State().Seen[item.ID] = state.SeenEntry{
			FirstSeenAt:    nowStr,
			DetectedAt:     "",
			Discovery:      discovery,
			EventID:        "",
			DetailComplete: detailOK,
			DeliveryStatus: state.StatusFiltered,
			LastSeenAt:     nowStr,
		}
		if err := r.st.Save(); err != nil {
			return emitFiltered, err
		}
		r.log("info", "event_filtered", "posting did not match filter", map[string]any{
			"posting_id": item.ID,
			"source":     sourceID,
			"discovery":  discovery,
		})
		return emitFiltered, nil
	}
	if r.outboxFull() {
		return emitBlocked, nil
	}

	eventID, err := event.NewUUIDv4()
	if err != nil {
		return emitEmitted, err
	}
	detectedAt := nowStr
	posting.ObservedAt = detectedAt
	if err := event.Seal(&posting); err != nil {
		return emitEmitted, err
	}
	e := event.Event{EventID: eventID, Job: posting, Remote: remote, DistanceKM: distanceKM}
	data, err := event.Marshal(e)
	if err != nil {
		return emitEmitted, err
	}
	sum := sha256Hex(data)
	eventPath := filepath.Join(r.spoolAbs, eventID+".json")

	st := r.st.State()
	st.Seen[item.ID] = state.SeenEntry{
		FirstSeenAt:    detectedAt,
		DetectedAt:     detectedAt,
		Discovery:      discovery,
		EventID:        eventID,
		DetailComplete: detailOK,
		DeliveryStatus: state.StatusPending,
		LastSeenAt:     detectedAt,
	}
	st.PendingDelivery[eventID] = state.PendingDelivery{
		PostingID: item.ID,
		Path:      eventPath,
		SHA256:    sum,
		Sink:      r.currentSink(),
		Attempts:  0,
		NextTryAt: detectedAt,
		ExpiresAt: formatTime(now.Add(r.deliveryMaxAge())),
		Event:     string(data),
	}
	if err := r.st.Save(); err != nil {
		return emitEmitted, err
	}
	if _, _, err := deliver.WriteAtomic(r.spoolAbs, eventID+".json", data); err != nil {
		return emitEmitted, fmt.Errorf("daemon: write event file: %w", err)
	}
	r.log("info", "event_emitted", "new posting event emitted", map[string]any{
		"event_id":        eventID,
		"posting_id":      item.ID,
		"source":          sourceID,
		"discovery":       discovery,
		"detail_complete": detailOK,
	})
	r.notifyMessage(notify.PostingMessage(e))
	r.refreshHealth()
	return emitEmitted, r.attemptDelivery(ctx, eventID)
}

func (r *runner) deliveryMode() string {
	if r.cfg.Delivery.Mode == "nats" {
		return "nats"
	}
	return "spool"
}

// currentSink maps the configured delivery mode to the v4 state sink enum:
// local-spool mode uses "spool" (hook optional); NATS mode uses "nats".
func (r *runner) currentSink() string {
	if r.deliveryMode() == "nats" {
		return state.SinkNATS
	}
	return state.SinkSpool
}

func (r *runner) deliveryMaxAge() time.Duration {
	secs := r.cfg.Delivery.MaxAgeSeconds
	if secs <= 0 {
		secs = config.DefaultDeliveryMaxAgeSeconds
	}
	return time.Duration(secs) * time.Second
}
