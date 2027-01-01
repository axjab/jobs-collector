package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"jobscollector/internal/config"
	"jobscollector/internal/deliver"
	"jobscollector/internal/source"
	"jobscollector/internal/state"
)

// normalizePendingPaths constrains every pending delivery to the configured
// spool directory. Older states may contain paths under a former inbox
// directory; ensureEventFile reconstructs the payload at the normalized path.
func normalizePendingPaths(st *state.State, spoolAbs string) bool {
	changed := false
	for eventID, p := range st.PendingDelivery {
		want := filepath.Join(spoolAbs, eventID+".json")
		if p.Path != want {
			p.Path = want
			st.PendingDelivery[eventID] = p
			changed = true
		}
	}
	return changed
}

func backoffForAttempts(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	d := 30 * time.Second
	for i := 1; i < attempts; i++ {
		if d >= 30*time.Minute {
			return 30 * time.Minute
		}
		d *= 2
	}
	if d > 30*time.Minute {
		d = 30 * time.Minute
	}
	return d
}

func (r *runner) pendingDeliveries(ctx context.Context) error {
	now := r.now()
	st := r.st.State()
	ids := make([]string, 0, len(st.PendingDelivery))
	for id, p := range st.PendingDelivery {
		next, nextOK := parseStoredTime(p.NextTryAt)
		exp, expOK := r.pendingExpiry(p)
		due := !nextOK || !next.After(now)
		expired := expOK && !exp.After(now)
		if p.Sink != r.currentSink() || due || expired {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		if ctx.Err() != nil {
			return nil
		}
		if _, exists := r.st.State().PendingDelivery[id]; !exists {
			continue
		}
		if err := r.attemptDelivery(ctx, id); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
	}
	return nil
}

func (r *runner) pendingExpiry(p state.PendingDelivery) (time.Time, bool) {
	if t, ok := parseStoredTime(p.ExpiresAt); ok {
		return t, true
	}
	seen, ok := r.st.State().Seen[p.PostingID]
	if ok {
		if detected, ok := parseStoredTime(seen.DetectedAt); ok {
			return detected.Add(r.deliveryMaxAge()), true
		}
	}
	if next, ok := parseStoredTime(p.NextTryAt); ok {
		return next.Add(r.deliveryMaxAge()), true
	}
	return time.Time{}, false
}

func (r *runner) ensureEventFile(p state.PendingDelivery) (state.PendingDelivery, error) {
	if p.Path == "" {
		return p, errors.New("pending delivery has empty path")
	}
	if data, err := os.ReadFile(p.Path); err == nil {
		if sha256Hex(data) == p.SHA256 {
			return p, nil
		}
	}
	if p.Event == "" {
		return p, errors.New("pending delivery has no event payload")
	}
	absPath, sum, err := deliver.WriteAtomic(filepath.Dir(p.Path), filepath.Base(p.Path), []byte(p.Event))
	if err != nil {
		return p, err
	}
	p.Path = absPath
	p.SHA256 = sum
	return p, nil
}

func (r *runner) attemptDelivery(ctx context.Context, eventID string) error {
	st := r.st.State()
	p, ok := st.PendingDelivery[eventID]
	if !ok {
		return nil
	}
	if p.Sink != r.currentSink() {
		return r.failSinkMismatch(eventID, p)
	}
	if p.Path == "" {
		p.Path = filepath.Join(r.spoolAbs, eventID+".json")
	}
	p, err := r.ensureEventFile(p)
	if err != nil {
		r.log("error", "event_file_missing", "pending event payload unavailable", map[string]any{
			"event_id":   eventID,
			"posting_id": p.PostingID,
			"sink":       p.Sink,
			"error":      safeError(err),
		})
		delete(st.PendingDelivery, eventID)
		r.setSeenStatus(p.PostingID, state.StatusFailed)
		r.refreshHealth()
		fields := map[string]any{
			"event_id":   eventID,
			"posting_id": p.PostingID,
			"sink":       p.Sink,
			"error":      safeError(err),
		}
		r.notifySignificant("event_file_missing", "jobs-collector event payload unavailable", "error", fields)
		return r.st.Save()
	}

	now := r.now()
	if exp, ok := r.pendingExpiry(p); ok && !now.Before(exp) {
		return r.expireDelivery(eventID, p, nil)
	}

	err = r.deliver(ctx, eventID, p)
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		p.Attempts++
		if exp, ok := r.pendingExpiry(p); ok && !now.Before(exp) {
			return r.expireDelivery(eventID, p, err)
		}
		p.NextTryAt = formatTime(now.Add(backoffForAttempts(p.Attempts)))
		st.PendingDelivery[eventID] = p
		r.refreshHealth()
		if saveErr := r.st.Save(); saveErr != nil {
			return saveErr
		}
		r.logDeliveryFailure(eventID, p, err)
		return nil
	}

	delete(st.PendingDelivery, eventID)
	r.setSeenStatus(p.PostingID, state.StatusDelivered)
	r.refreshHealth()
	if err := r.st.Save(); err != nil {
		return err
	}
	fields := map[string]any{
		"event_id":   eventID,
		"posting_id": p.PostingID,
		"sink":       p.Sink,
		"attempts":   p.Attempts + 1,
	}
	if src, _, ok := source.SplitID(p.PostingID); ok {
		fields["source"] = src
	}
	switch {
	case p.Sink == state.SinkNATS:
		r.log("info", "nats_published", "event published to NATS", fields)
	case len(r.cfg.Delivery.Hook.Cmd) == 0:
		r.log("info", "event_spooled", "event written to spool; no hook configured", fields)
	default:
		r.log("info", "hook_ok", "hook delivery acknowledged event", fields)
	}
	return nil
}

func (r *runner) failSinkMismatch(eventID string, p state.PendingDelivery) error {
	st := r.st.State()
	delete(st.PendingDelivery, eventID)
	r.setSeenStatus(p.PostingID, state.StatusFailed)
	r.refreshHealth()
	if err := r.st.Save(); err != nil {
		return err
	}
	fields := map[string]any{
		"event_id":        eventID,
		"posting_id":      p.PostingID,
		"sink":            p.Sink,
		"configured_sink": r.currentSink(),
		"attempts":        p.Attempts,
		"error":           "pending delivery sink does not match configured delivery mode",
	}
	if src, _, ok := source.SplitID(p.PostingID); ok {
		fields["source"] = src
	}
	r.log("error", "delivery_sink_mismatch", "pending delivery sink does not match configured delivery mode; dropping", fields)
	r.notifySignificant("delivery_sink_mismatch", "jobs-collector delivery sink mismatch", "error", fields)
	return nil
}

func (r *runner) deliver(ctx context.Context, eventID string, p state.PendingDelivery) error {
	switch p.Sink {
	case state.SinkSpool:
		if len(r.cfg.Delivery.Hook.Cmd) == 0 {
			return nil
		}
		timeout := time.Duration(r.cfg.Delivery.Hook.TimeoutSeconds) * time.Second
		if timeout <= 0 {
			timeout = time.Duration(config.DefaultHookTimeoutSeconds) * time.Second
		}
		return deliver.Hook(ctx, r.cfg.Delivery.Hook.Cmd, timeout, r.cfg.Paths.StateDir, eventID, p.Path, p.SHA256)
	case state.SinkNATS:
		if r.publisher == nil {
			r.natsBroken = true
			return errors.New("daemon: nats publisher unavailable")
		}
		src, _, ok := source.SplitID(p.PostingID)
		if !ok {
			return fmt.Errorf("daemon: invalid posting id %q", p.PostingID)
		}
		payload := []byte(p.Event)
		if len(payload) == 0 {
			data, err := os.ReadFile(p.Path)
			if err != nil {
				r.natsBroken = true
				return fmt.Errorf("daemon: read pending event: %w", err)
			}
			payload = data
		}
		prefix := r.cfg.Delivery.NATS.SubjectPrefix
		if prefix == "" {
			prefix = config.DefaultNatsSubjectPrefix
		}
		wasBroken := r.natsBroken
		err := r.publisher.Publish(ctx, prefix+"."+src, eventID, payload)
		if err != nil {
			r.natsBroken = true
			if !wasBroken {
				r.log("error", "nats_unavailable", "NATS publish unavailable; events will be queued", map[string]any{"error": safeError(err)})
				r.notifySignificant("nats_unavailable", "jobs-collector NATS unavailable", "error", map[string]any{"error": safeError(err), "source": src})
			}
			return err
		}
		r.natsBroken = false
		if wasBroken {
			r.log("info", "nats_connected", "NATS connection restored", nil)
			r.notifySignificant("nats_connected", "jobs-collector NATS connected", "info", map[string]any{"source": src})
		}
		return nil
	default:
		return fmt.Errorf("daemon: unknown delivery sink %q", p.Sink)
	}
}

func (r *runner) expireDelivery(eventID string, p state.PendingDelivery, lastErr error) error {
	st := r.st.State()
	delete(st.PendingDelivery, eventID)
	r.setSeenStatus(p.PostingID, state.StatusExpired)
	r.refreshHealth()
	if err := r.st.Save(); err != nil {
		return err
	}
	expires := p.ExpiresAt
	if exp, ok := r.pendingExpiry(p); ok {
		expires = formatTime(exp)
	}
	fields := map[string]any{
		"event_id":   eventID,
		"posting_id": p.PostingID,
		"sink":       p.Sink,
		"attempts":   p.Attempts,
		"expires_at": expires,
		"error":      "delivery deadline exceeded",
	}
	if lastErr != nil {
		fields["error"] = safeError(lastErr)
	}
	if src, _, ok := source.SplitID(p.PostingID); ok {
		fields["source"] = src
	}
	r.log("error", "delivery_expired", "event delivery deadline exceeded", fields)
	r.notifySignificant("delivery_expired", "jobs-collector delivery expired", "error", fields)
	return nil
}

func (r *runner) logDeliveryFailure(eventID string, p state.PendingDelivery, err error) {
	fields := map[string]any{
		"event_id":    eventID,
		"posting_id":  p.PostingID,
		"sink":        p.Sink,
		"attempts":    p.Attempts,
		"next_try_at": p.NextTryAt,
		"error":       safeError(err),
	}
	if src, _, ok := source.SplitID(p.PostingID); ok {
		fields["source"] = src
	}
	if p.Sink == state.SinkNATS {
		r.log("error", "nats_publish_failed", "NATS publish failed", fields)
	} else {
		r.log("error", "hook_failed", "hook delivery failed", fields)
	}
}

func (r *runner) setSeenStatus(postingID, status string) {
	st := r.st.State()
	if entry, ok := st.Seen[postingID]; ok {
		entry.DeliveryStatus = status
		st.Seen[postingID] = entry
	}
}

func safeError(err error) string {
	if err == nil {
		return ""
	}
	s := strings.TrimSpace(err.Error())
	if len(s) > 1024 {
		s = s[:1024]
	}
	return s
}

func (r *runner) pendingStats() (int, int64, *string) {
	st := r.st.State()
	count := len(st.PendingDelivery)
	var total int64
	var oldest time.Time
	for _, p := range st.PendingDelivery {
		total += int64(len(p.Event))
		if seen, ok := st.Seen[p.PostingID]; ok {
			if t, ok := parseStoredTime(seen.DetectedAt); ok && (oldest.IsZero() || t.Before(oldest)) {
				oldest = t
			}
		}
	}
	if oldest.IsZero() {
		return count, total, nil
	}
	return count, total, new(formatTime(oldest))
}

func (r *runner) outboxLimits() (int, int64) {
	maxEvents := r.cfg.Delivery.Outbox.MaxEvents
	if maxEvents <= 0 {
		maxEvents = config.DefaultOutboxMaxEvents
	}
	maxBytes := r.cfg.Delivery.Outbox.MaxBytes
	if maxBytes <= 0 {
		maxBytes = config.DefaultOutboxMaxBytes
	}
	return maxEvents, maxBytes
}

func (r *runner) outboxFull() bool {
	count, bytes, _ := r.pendingStats()
	maxEvents, maxBytes := r.outboxLimits()
	return count >= maxEvents || bytes >= maxBytes
}

func (r *runner) noteOutboxBlocked() {
	count, bytes, _ := r.pendingStats()
	if !r.outboxFullSeen {
		r.outboxFullSeen = true
		fields := map[string]any{
			"pending_events": count,
			"pending_bytes":  bytes,
		}
		r.log("warn", "outbox_full", "delivery outbox full; pausing new discovery", fields)
		r.notifySignificant("outbox_full", "jobs-collector delivery outbox full", "warn", fields)
	}
	r.refreshHealth()
}

func (r *runner) refreshHealth() {
	count, bytes, oldest := r.pendingStats()
	maxEvents, maxBytes := r.outboxLimits()
	full := count >= maxEvents || bytes >= maxBytes
	if !full && r.outboxFullSeen {
		r.outboxFullSeen = false
		r.log("info", "outbox_resumed", "delivery outbox has capacity; resuming discovery", map[string]any{
			"pending_events": count,
			"pending_bytes":  bytes,
		})
	}
	reason := ""
	if full {
		reason = "outbox_full"
	} else if r.cfg.Delivery.Mode == "nats" && (r.natsBroken || r.publisher == nil || !r.publisher.Connected()) {
		reason = "nats_unavailable"
	}
	snapshot := healthDelivery{
		Sink:            r.currentSink(),
		PendingEvents:   count,
		PendingBytes:    bytes,
		OldestPendingAt: oldest,
	}
	if r.publisher != nil {
		connected := r.publisher.Connected()
		snapshot.NatsConnected = new(connected)
	}
	r.health.setSnapshot(snapshot, reason)
}

func (r *runner) cleanupAuditFiles() {
	if r.deliveryMode() != "nats" {
		return
	}
	retention := time.Duration(r.cfg.Delivery.EventRetentionSeconds) * time.Second
	if retention <= 0 {
		retention = time.Duration(config.DefaultEventRetentionSeconds) * time.Second
	}
	entries, err := os.ReadDir(r.spoolAbs)
	if err != nil {
		r.log("warn", "audit_cleanup_failed", "audit cleanup failed", map[string]any{"error": safeError(err)})
		return
	}
	st := r.st.State()
	byEvent := make(map[string]state.SeenEntry, len(st.Seen))
	for _, entry := range st.Seen {
		if entry.EventID != "" {
			byEvent[entry.EventID] = entry
		}
	}
	now := r.now()
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		eventID := strings.TrimSuffix(entry.Name(), ".json")
		if _, pending := st.PendingDelivery[eventID]; pending {
			continue
		}
		seen, ok := byEvent[eventID]
		if !ok {
			continue
		}
		switch seen.DeliveryStatus {
		case state.StatusDelivered, state.StatusExpired, state.StatusFailed:
		default:
			continue
		}
		info, err := entry.Info()
		if err != nil || info.ModTime().IsZero() {
			continue
		}
		if now.Sub(info.ModTime()) < retention {
			continue
		}
		if err := os.Remove(filepath.Join(r.spoolAbs, entry.Name())); err != nil {
			r.log("warn", "audit_cleanup_failed", "audit cleanup failed", map[string]any{
				"event_id": eventID,
				"error":    safeError(err),
			})
		}
	}
}
