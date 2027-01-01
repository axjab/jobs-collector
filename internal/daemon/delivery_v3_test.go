package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jobscollector/internal/config"
	"jobscollector/internal/event"
	"jobscollector/internal/source"
	"jobscollector/internal/state"
)

type fakePublish struct {
	Subject string
	MsgID   string
	Payload []byte
}

type fakePublisher struct {
	mu           sync.Mutex
	calls        []fakePublish
	err          error
	ensureErr    error
	connectCalls int
	ensureCalls  int
	connected    bool
	closed       bool
}

func (f *fakePublisher) Connect(_ context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connectCalls++
	if f.err != nil {
		f.connected = false
		return f.err
	}
	f.connected = true
	return nil
}

func (f *fakePublisher) EnsureStream(_ context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureCalls++
	return f.ensureErr
}

func (f *fakePublisher) Publish(_ context.Context, subject, msgID string, payload []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fakePublish{Subject: subject, MsgID: msgID, Payload: append([]byte(nil), payload...)})
	if f.err != nil {
		return f.err
	}
	f.connected = true
	return nil
}

func (f *fakePublisher) Connected() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connected
}

func (f *fakePublisher) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	f.connected = false
	return nil
}

func runProvidersCycleWithSink(t *testing.T, cfg config.Config, providers map[string]source.Provider, pub publisher, clock *fakeClock) string {
	t.Helper()
	var buf bytes.Buffer
	factory := func(config.Config) (publisher, error) { return pub, nil }
	if err := runWithProvidersSink(context.Background(), cfg, providers, true, false, &buf, clock.Now, factory); err != nil {
		t.Fatalf("runWithProvidersSink: %v", err)
	}
	return buf.String()
}

func natsTestConfig(t *testing.T) config.Config {
	cfg := testConfig(t, "https://example.invalid")
	cfg.Delivery.Mode = "nats"
	cfg.Delivery.NATS.URL = "nats://127.0.0.1:4222"
	cfg.Delivery.Hook.Cmd = nil
	cfg.Sources = fakeSources("alpha")
	return cfg
}

func TestNATSPublishAckClearsPending(t *testing.T) {
	clock := newFakeClock()
	cfg := natsTestConfig(t)
	cfg.Polling.BackfillEmit = true
	pub := &fakePublisher{}
	providers := map[string]source.Provider{"alpha": &fakeProvider{items: []source.Item{
		{ExternalID: "7", URL: "https://example.test/job/7", Title: "Good"},
	}}}
	seedState(t, cfg, nil)

	logs := runProvidersCycleWithSink(t, cfg, providers, pub, clock)
	files := spoolFiles(t, cfg)
	if len(files) != 1 {
		t.Fatalf("spool files = %v", files)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	var e event.Event
	if err := json.Unmarshal(data, &e); err != nil {
		t.Fatal(err)
	}
	pub.mu.Lock()
	calls := append([]fakePublish(nil), pub.calls...)
	pub.mu.Unlock()
	if len(calls) != 1 {
		t.Fatalf("publish calls = %d, want 1", len(calls))
	}
	if calls[0].Subject != "jobs.posting.alpha" || calls[0].MsgID != e.EventID || !bytes.Equal(calls[0].Payload, data) {
		t.Fatalf("publish = %+v, event=%s", calls[0], e.EventID)
	}
	st := readStateFile(t, cfg)
	if len(st.PendingDelivery) != 0 || st.Seen["alpha:7"].DeliveryStatus != state.StatusDelivered {
		t.Fatalf("state = %+v pending=%+v", st.Seen["alpha:7"], st.PendingDelivery)
	}
	if !strings.Contains(logs, `"event":"nats_published"`) {
		t.Fatalf("missing nats_published log: %s", logs)
	}
	if !pub.closed {
		t.Fatal("publisher should be closed on run exit")
	}
}

func TestNATSPublishFailureRetainsPendingAndRecovers(t *testing.T) {
	clock := newFakeClock()
	cfg := natsTestConfig(t)
	cfg.Polling.BackfillEmit = true
	pub := &fakePublisher{err: errors.New("broker unavailable")}
	providers := map[string]source.Provider{"alpha": &fakeProvider{items: []source.Item{
		{ExternalID: "7", URL: "https://example.test/job/7", Title: "Good"},
	}}}
	seedState(t, cfg, nil)

	logs := runProvidersCycleWithSink(t, cfg, providers, pub, clock)
	if !strings.Contains(logs, `"event":"nats_publish_failed"`) || !strings.Contains(logs, "broker unavailable") {
		t.Fatalf("missing nats_publish_failed error log: %s", logs)
	}
	if got := logLevel(t, logs, "nats_publish_failed"); got != "error" {
		t.Fatalf("nats_publish_failed level = %q, want error", got)
	}
	st := readStateFile(t, cfg)
	if len(st.PendingDelivery) != 1 || st.Seen["alpha:7"].DeliveryStatus != state.StatusPending {
		t.Fatalf("state after failure = seen:%+v pending:%+v", st.Seen["alpha:7"], st.PendingDelivery)
	}
	var pending state.PendingDelivery
	for _, p := range st.PendingDelivery {
		pending = p
	}
	if pending.Attempts != 1 || pending.Sink != state.SinkNATS || pending.NextTryAt != formatTime(clock.Now().Add(30*time.Second)) {
		t.Fatalf("pending = %+v", pending)
	}

	pub.mu.Lock()
	pub.err = nil
	pub.mu.Unlock()
	clock.Advance(31 * time.Second)
	runProvidersCycleWithSink(t, cfg, providers, pub, clock)
	st = readStateFile(t, cfg)
	if len(st.PendingDelivery) != 0 || st.Seen["alpha:7"].DeliveryStatus != state.StatusDelivered {
		t.Fatalf("state after recovery = seen:%+v pending:%+v", st.Seen["alpha:7"], st.PendingDelivery)
	}
	pub.mu.Lock()
	calls := len(pub.calls)
	pub.mu.Unlock()
	if calls != 2 {
		t.Fatalf("publish calls after recovery = %d, want 2", calls)
	}
}

func TestDeliveryExpiresAtMaxAge(t *testing.T) {
	clock := newFakeClock()
	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("alpha")
	cfg.Polling.BackfillEmit = true
	hookScript := writeScript(t, t.TempDir(), "fail.sh", "echo hook-failure >&2\nexit 1\n")
	cfg.Delivery.Hook.Cmd = []string{hookScript}
	providers := map[string]source.Provider{"alpha": &fakeProvider{items: []source.Item{
		{ExternalID: "7", URL: "https://example.test/job/7", Title: "Good"},
	}}}
	seedState(t, cfg, nil)

	logs := runProvidersCycle(t, cfg, providers, true, false, clock)
	if !strings.Contains(logs, `"event":"hook_failed"`) || !strings.Contains(logs, "hook-failure") {
		t.Fatalf("missing hook_failed error log: %s", logs)
	}
	if got := logLevel(t, logs, "hook_failed"); got != "error" {
		t.Fatalf("hook_failed level = %q, want error", got)
	}
	st := readStateFile(t, cfg)
	if len(st.PendingDelivery) != 1 {
		t.Fatalf("pending after failure = %+v", st.PendingDelivery)
	}
	clock.Advance(24 * time.Hour)
	logs = runProvidersCycle(t, cfg, providers, true, false, clock)
	st = readStateFile(t, cfg)
	if len(st.PendingDelivery) != 0 || st.Seen["alpha:7"].DeliveryStatus != state.StatusExpired {
		t.Fatalf("state after expiry = seen:%+v pending:%+v", st.Seen["alpha:7"], st.PendingDelivery)
	}
	if !strings.Contains(logs, `"event":"delivery_expired"`) {
		t.Fatalf("missing delivery_expired log: %s", logs)
	}
	var expired map[string]any
	for _, l := range parseLogs(t, logs) {
		if l["event"] == "delivery_expired" {
			expired = l
		}
	}
	if expired["level"] != "error" || expired["error"] == nil || expired["attempts"] == nil {
		t.Fatalf("delivery_expired log = %v", expired)
	}
	files := spoolFiles(t, cfg)
	if len(files) != 1 {
		t.Fatalf("expired event file should be retained: %v", files)
	}
}

func TestOutboxCapPausesAndResumesDiscovery(t *testing.T) {
	clock := newFakeClock()
	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("alpha")
	cfg.Polling.BackfillEmit = true
	cfg.Delivery.Outbox.MaxEvents = 1
	hookScript := writeScript(t, t.TempDir(), "hook.sh",
		"if [ \"${HOOK_OK:-}\" != \"1\" ]; then echo failing >&2; exit 1; fi\n"+
			"printf '%s\\t%s\\t%s\\n' \"$1\" \"$2\" \"$3\" >> \"$HOOK_LOG\"\n")
	cfg.Delivery.Hook.Cmd = []string{hookScript}
	t.Setenv("HOOK_LOG", filepath.Join(t.TempDir(), "hook.log"))
	t.Setenv("HOOK_OK", "0")
	providers := map[string]source.Provider{"alpha": &fakeProvider{items: []source.Item{
		{ExternalID: "1", URL: "https://example.test/job/1", Title: "One"},
		{ExternalID: "2", URL: "https://example.test/job/2", Title: "Two"},
	}}}
	seedState(t, cfg, nil)

	logs := runProvidersCycle(t, cfg, providers, true, false, clock)
	if got := len(spoolFiles(t, cfg)); got != 1 {
		t.Fatalf("first cycle spool files = %d, want 1", got)
	}
	st := readStateFile(t, cfg)
	if len(st.PendingDelivery) != 1 || st.Seen["alpha:1"].DeliveryStatus != state.StatusPending {
		t.Fatalf("state after cap pause = seen:%+v pending:%+v", st.Seen, st.PendingDelivery)
	}
	if _, ok := st.Seen["alpha:2"]; ok {
		t.Fatal("second item should not be emitted while outbox is full")
	}
	if !strings.Contains(logs, `"event":"outbox_full"`) {
		t.Fatalf("missing outbox_full log: %s", logs)
	}

	// Deliver the pending event; the next cycle can resume discovery.
	t.Setenv("HOOK_OK", "1")
	clock.Advance(31 * time.Second)
	resumedLogs := runProvidersCycle(t, cfg, providers, true, false, clock)
	logs2 := runProvidersCycle(t, cfg, providers, true, false, clock)
	logs = resumedLogs + logs2
	st = readStateFile(t, cfg)
	if st.Seen["alpha:1"].DeliveryStatus != state.StatusDelivered || st.Seen["alpha:2"].DeliveryStatus != state.StatusDelivered {
		t.Fatalf("seen after resume = %+v", st.Seen)
	}
	if len(st.PendingDelivery) != 0 {
		t.Fatalf("pending after resume = %+v", st.PendingDelivery)
	}
	if !strings.Contains(logs, `"event":"outbox_resumed"`) {
		t.Fatalf("missing outbox_resumed log: %s", logs)
	}
}

func TestNATSAuditRetentionCleanup(t *testing.T) {
	clock := newFakeClock()
	cfg := natsTestConfig(t)
	cfg.Delivery.EventRetentionSeconds = 3600
	eventID := "5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43"
	nowStr := formatTime(clock.Now())
	seedState(t, cfg, func(st *state.State) {
		st.Seen["alpha:7"] = state.SeenEntry{
			FirstSeenAt:    nowStr,
			DetectedAt:     nowStr,
			Discovery:      "widgets",
			EventID:        eventID,
			DetailComplete: true,
			DeliveryStatus: state.StatusDelivered,
			LastSeenAt:     nowStr,
		}
	})
	if err := os.MkdirAll(cfg.Paths.SpoolDir, 0750); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cfg.Paths.SpoolDir, eventID+".json")
	if err := os.WriteFile(path, []byte("{}"), 0640); err != nil {
		t.Fatal(err)
	}
	oldTime := clock.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(path, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	pub := &fakePublisher{}
	runProvidersCycleWithSink(t, cfg, map[string]source.Provider{}, pub, clock)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("audit file should be removed after retention, err=%v", err)
	}
}

func logLevel(t *testing.T, logs, eventName string) string {
	t.Helper()
	for _, l := range parseLogs(t, logs) {
		if l["event"] == eventName {
			level, _ := l["level"].(string)
			return level
		}
	}
	t.Fatalf("missing %s log: %s", eventName, logs)
	return ""
}

func TestNATSStartupEnsuresStream(t *testing.T) {
	clock := newFakeClock()
	cfg := natsTestConfig(t)
	cfg.Polling.BackfillEmit = false
	pub := &fakePublisher{}
	providers := map[string]source.Provider{"alpha": &fakeProvider{}}
	seedState(t, cfg, nil)

	logs := runProvidersCycleWithSink(t, cfg, providers, pub, clock)
	pub.mu.Lock()
	calls := pub.ensureCalls
	pub.mu.Unlock()
	if calls != 1 {
		t.Fatalf("EnsureStream calls = %d, want 1", calls)
	}
	if got := logLevel(t, logs, "nats_stream_ready"); got != "info" {
		t.Fatalf("nats_stream_ready level = %q, want info", got)
	}
	found := false
	for _, l := range parseLogs(t, logs) {
		if l["event"] == "nats_stream_ready" {
			found = true
			if l["stream"] != config.DefaultNatsStream {
				t.Fatalf("nats_stream_ready stream = %v, want %q", l["stream"], config.DefaultNatsStream)
			}
		}
	}
	if !found {
		t.Fatalf("missing nats_stream_ready log: %s", logs)
	}
}

func TestNATSStreamEnsureFailureIsNonFatal(t *testing.T) {
	clock := newFakeClock()
	cfg := natsTestConfig(t)
	cfg.Polling.BackfillEmit = true
	pub := &fakePublisher{ensureErr: errors.New("jetstream not enabled")}
	providers := map[string]source.Provider{"alpha": &fakeProvider{items: []source.Item{
		{ExternalID: "7", URL: "https://example.test/job/7", Title: "Good"},
	}}}
	seedState(t, cfg, nil)

	logs := runProvidersCycleWithSink(t, cfg, providers, pub, clock)
	if !strings.Contains(logs, `"event":"nats_stream_failed"`) || !strings.Contains(logs, "jetstream not enabled") {
		t.Fatalf("missing nats_stream_failed error log: %s", logs)
	}
	if got := logLevel(t, logs, "nats_stream_failed"); got != "error" {
		t.Fatalf("nats_stream_failed level = %q, want error", got)
	}
	if strings.Contains(logs, `"event":"nats_stream_ready"`) {
		t.Fatalf("nats_stream_ready logged despite setup failure: %s", logs)
	}
	if !strings.Contains(logs, `"event":"nats_published"`) {
		t.Fatalf("startup stream failure blocked delivery: %s", logs)
	}
	pub.mu.Lock()
	calls := append([]fakePublish(nil), pub.calls...)
	pub.mu.Unlock()
	if len(calls) != 1 {
		t.Fatalf("publish calls = %d, want 1", len(calls))
	}
}

func TestNATSStartupConnectFailureLogsAndDoesNotAbort(t *testing.T) {
	clock := newFakeClock()
	cfg := natsTestConfig(t)
	cfg.Polling.BackfillEmit = false
	pub := &fakePublisher{err: errors.New("nats down")}
	providers := map[string]source.Provider{"alpha": &fakeProvider{}}
	seedState(t, cfg, nil)

	logs := runProvidersCycleWithSink(t, cfg, providers, pub, clock)
	if !strings.Contains(logs, `"event":"nats_unavailable"`) || !strings.Contains(logs, "nats down") {
		t.Fatalf("missing nats_unavailable startup log: %s", logs)
	}
	if got := logLevel(t, logs, "nats_unavailable"); got != "error" {
		t.Fatalf("nats_unavailable level = %q, want error", got)
	}
	pub.mu.Lock()
	calls := pub.connectCalls
	pub.mu.Unlock()
	if calls != 1 {
		t.Fatalf("Connect calls = %d, want 1", calls)
	}
	pub.mu.Lock()
	ensures := pub.ensureCalls
	pub.mu.Unlock()
	if ensures != 0 {
		t.Fatalf("EnsureStream calls after failed Connect = %d, want 0", ensures)
	}
}

func TestSpoolPendingNotDeliveredInNATSMode(t *testing.T) {
	clock := newFakeClock()
	cfg := natsTestConfig(t)
	hookLog := filepath.Join(t.TempDir(), "hook.log")
	hookScript := writeScript(t, t.TempDir(), "hook.sh",
		"printf '%s\\n' \"$1\" >> "+hookLog+"\n")
	cfg.Delivery.Hook.Cmd = []string{hookScript}
	eventID := "5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43"
	nowStr := formatTime(clock.Now())
	seedState(t, cfg, func(st *state.State) {
		st.Seen["alpha:7"] = state.SeenEntry{
			FirstSeenAt:    nowStr,
			DetectedAt:     nowStr,
			Discovery:      "widgets",
			EventID:        eventID,
			DetailComplete: true,
			DeliveryStatus: state.StatusPending,
			LastSeenAt:     nowStr,
		}
		st.PendingDelivery[eventID] = state.PendingDelivery{
			PostingID: "alpha:7",
			Path:      filepath.Join(cfg.Paths.SpoolDir, eventID+".json"),
			SHA256:    "deadbeef",
			Sink:      state.SinkSpool,
			Attempts:  19,
			NextTryAt: formatTime(clock.Now().Add(time.Hour)),
			ExpiresAt: formatTime(clock.Now().Add(24 * time.Hour)),
			Event:     `{"event_id":"legacy"}`,
		}
	})
	if err := os.MkdirAll(cfg.Paths.SpoolDir, 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.Paths.SpoolDir, eventID+".json"), []byte(`{"event_id":"legacy"}`), 0640); err != nil {
		t.Fatal(err)
	}

	pub := &fakePublisher{}
	logs := runProvidersCycleWithSink(t, cfg, map[string]source.Provider{}, pub, clock)
	if _, err := os.Stat(hookLog); !os.IsNotExist(err) {
		t.Fatalf("hook was invoked for mismatched pending delivery: err=%v", err)
	}
	if !strings.Contains(logs, `"event":"delivery_sink_mismatch"`) {
		t.Fatalf("missing delivery_sink_mismatch log: %s", logs)
	}
	if got := logLevel(t, logs, "delivery_sink_mismatch"); got != "error" {
		t.Fatalf("delivery_sink_mismatch level = %q, want error", got)
	}
	st := readStateFile(t, cfg)
	if len(st.PendingDelivery) != 0 || st.Seen["alpha:7"].DeliveryStatus != state.StatusFailed {
		t.Fatalf("state after mismatch = seen:%+v pending:%+v", st.Seen["alpha:7"], st.PendingDelivery)
	}
}

func TestPendingPathNormalizedToSpool(t *testing.T) {
	clock := newFakeClock()
	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("alpha")
	cfg.Polling.BackfillEmit = true
	cfg.Delivery.Hook.Cmd = nil
	eventID := "5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43"
	payload := `{"event_id":"` + eventID + `"}` + "\n"
	sum := sha256Hex([]byte(payload))
	nowStr := formatTime(clock.Now())
	legacyPath := filepath.Join(t.TempDir(), "legacy-inbox", eventID+".json")
	seedState(t, cfg, func(st *state.State) {
		st.Seen["alpha:7"] = state.SeenEntry{
			FirstSeenAt:    nowStr,
			DetectedAt:     nowStr,
			Discovery:      "widgets",
			EventID:        eventID,
			DetailComplete: true,
			DeliveryStatus: state.StatusPending,
			LastSeenAt:     nowStr,
		}
		st.PendingDelivery[eventID] = state.PendingDelivery{
			PostingID: "alpha:7",
			Path:      legacyPath,
			SHA256:    sum,
			Sink:      state.SinkSpool,
			Attempts:  0,
			NextTryAt: nowStr,
			ExpiresAt: formatTime(clock.Now().Add(24 * time.Hour)),
			Event:     payload,
		}
	})

	runProvidersCycle(t, cfg, map[string]source.Provider{"alpha": &fakeProvider{}}, true, false, clock)
	files := spoolFiles(t, cfg)
	if len(files) != 1 || filepath.Base(files[0]) != eventID+".json" {
		t.Fatalf("spool files = %v, want %s", files, eventID+".json")
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != payload {
		t.Fatalf("recreated payload = %q, want %q", data, payload)
	}
	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Fatalf("legacy pending path was written: %v", err)
	}
	st := readStateFile(t, cfg)
	if len(st.PendingDelivery) != 0 || st.Seen["alpha:7"].DeliveryStatus != state.StatusDelivered {
		t.Fatalf("state after normalization = seen:%+v pending:%+v", st.Seen["alpha:7"], st.PendingDelivery)
	}
}

func TestHookOptionalSpoolDelivers(t *testing.T) {
	clock := newFakeClock()
	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("alpha")
	cfg.Polling.BackfillEmit = true
	cfg.Delivery.Hook.Cmd = nil
	providers := map[string]source.Provider{"alpha": &fakeProvider{items: []source.Item{
		{ExternalID: "7", URL: "https://example.test/job/7", Title: "Good"},
	}}}
	seedState(t, cfg, nil)
	logs := runProvidersCycle(t, cfg, providers, true, false, clock)
	st := readStateFile(t, cfg)
	if st.Seen["alpha:7"].DeliveryStatus != state.StatusDelivered || len(st.PendingDelivery) != 0 {
		t.Fatalf("optional hook state = seen:%+v pending:%+v", st.Seen["alpha:7"], st.PendingDelivery)
	}
	if !strings.Contains(logs, `"event":"event_spooled"`) || strings.Contains(logs, `"event":"hook_ok"`) {
		t.Fatalf("optional hook log = %s", logs)
	}
}

func TestHealthDegradedStatus(t *testing.T) {
	clock := newFakeClock()
	h := newHealthTracker(clock.Now, time.Minute)
	h.markSuccess()
	connected := false
	h.setSnapshot(healthDelivery{
		Sink:          "nats",
		PendingEvents: 1000,
		PendingBytes:  config.DefaultOutboxMaxBytes,
		NatsConnected: &connected,
	}, "outbox_full")
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status code = %d, want 503; body=%s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["status"] != "degraded" || resp["reason"] != "outbox_full" {
		t.Fatalf("health body = %v", resp)
	}
	delivery, _ := resp["delivery"].(map[string]any)
	if delivery == nil || delivery["pending_events"] != float64(1000) || delivery["sink"] != "nats" {
		t.Fatalf("health delivery = %v", resp["delivery"])
	}
}
