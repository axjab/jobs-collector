package daemon

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"jobscollector/internal/config"
	"jobscollector/internal/source"
)

type capturedNotification struct {
	path    string
	title   string
	body    string
	headers http.Header
}

func TestDaemonSendsPostingNotification(t *testing.T) {
	clock := newFakeClock()
	var mu sync.Mutex
	var got []capturedNotification
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, capturedNotification{
			path:    r.URL.Path,
			title:   r.Header.Get("Title"),
			body:    string(body),
			headers: r.Header.Clone(),
		})
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("alpha")
	cfg.Polling.BackfillEmit = true
	cfg.Notifications.Channels = []config.NotificationConfig{{
		Type:           "ntfy",
		URL:            srv.URL + "/jobs-collector-test",
		TimeoutSeconds: 2,
	}}
	providers := map[string]source.Provider{"alpha": &fakeProvider{items: []source.Item{{
		ExternalID: "7",
		URL:        "https://example.test/job/7",
		Title:      "Director, Transaction Services",
		Location:   "TORONTO, Ontario, Canada",
	}}}}
	seedState(t, cfg, nil)
	logs := runProvidersCycle(t, cfg, providers, true, false, clock)

	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("notification requests = %d, want 1; logs=%s", len(got), logs)
	}
	n := got[0]
	if n.path != "/jobs-collector-test" || !strings.Contains(n.title, "New job: Director, Transaction Services") {
		t.Fatalf("notification = %+v", n)
	}
	if n.headers.Get("Priority") != "3" || n.headers.Get("Tags") != "briefcase" {
		t.Fatalf("notification headers = %v", n.headers)
	}
	if !strings.Contains(n.body, "Posting ID: fake:board:7") || !strings.Contains(n.body, "Event ID: ") ||
		!strings.Contains(n.body, "Location: TORONTO, Ontario, Canada") {
		t.Fatalf("notification body =\n%s", n.body)
	}
	if strings.Contains(n.body, "Description:") {
		t.Fatalf("description unexpectedly included:\n%s", n.body)
	}
	if !strings.Contains(logs, `"event":"event_emitted"`) {
		t.Fatalf("missing event log: %s", logs)
	}
}

func TestDaemonDigestsAndCooldownsAnomalies(t *testing.T) {
	clock := newFakeClock()
	var mu sync.Mutex
	var got []capturedNotification
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, capturedNotification{
			path:    r.URL.Path,
			title:   r.Header.Get("Title"),
			body:    string(body),
			headers: r.Header.Clone(),
		})
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("alpha")
	cfg.Polling.BackfillEmit = false
	cfg.Notifications.AnomalyCooldownSeconds = 3600
	cfg.Notifications.Channels = []config.NotificationConfig{{
		Type:           "ntfy",
		URL:            srv.URL + "/jobs-collector-test",
		TimeoutSeconds: 2,
	}}
	providers := map[string]source.Provider{"alpha": &fakeProvider{
		anomalies: []source.Anomaly{
			{Kind: "widgets_failed", Message: "widgets request failed for slice a", Fields: map[string]any{"slice": "a"}},
			{Kind: "widgets_failed", Message: "widgets request failed for slice b", Fields: map[string]any{"slice": "b"}},
		},
	}}
	logs := runProvidersCycle(t, cfg, providers, true, true, clock)

	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("notification requests = %d, want 1 digest for full+fast cooldown; logs=%s", len(got), logs)
	}
	n := got[0]
	if n.title != "jobs-collector anomaly [alpha]: widgets_failed (2)" {
		t.Fatalf("digest title = %q", n.title)
	}
	for _, want := range []string{"slice a", "slice b", "slice=a", "slice=b"} {
		if !strings.Contains(n.body, want) {
			t.Fatalf("digest body missing %q:\\n%s", want, n.body)
		}
	}
	if n.headers.Get("Priority") != "4" || n.headers.Get("Tags") != "warning" {
		t.Fatalf("digest headers = %v", n.headers)
	}
	if strings.Count(logs, `"event":"anomaly"`) != 4 {
		t.Fatalf("expected all 4 anomaly logs (2 full + 2 fast), got logs=%s", logs)
	}
}

func TestDaemonCountMismatchNotificationPolicy(t *testing.T) {
	clock := newFakeClock()
	var mu sync.Mutex
	var got []capturedNotification
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, capturedNotification{
			path:    r.URL.Path,
			title:   r.Header.Get("Title"),
			body:    string(body),
			headers: r.Header.Clone(),
		})
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("alpha")
	cfg.Polling.BackfillEmit = false
	cfg.Notifications.Channels = []config.NotificationConfig{{
		Type:           "ntfy",
		URL:            srv.URL + "/jobs-collector-test",
		TimeoutSeconds: 2,
	}}
	providers := map[string]source.Provider{"alpha": &fakeProvider{
		anomalies: []source.Anomaly{{
			Kind:    "count_mismatch",
			Message: "unique sitemap reqIds (1) != widgets totalHits (2)",
			Fields:  map[string]any{"sitemap_unique": 1, "widgets_total": 2},
		}},
	}}
	logs := runProvidersCycle(t, cfg, providers, true, true, clock)
	if !strings.Contains(logs, `"event":"anomaly"`) {
		t.Fatalf("missing anomaly log: %s", logs)
	}
	mu.Lock()
	if len(got) != 0 {
		t.Fatalf("default count_mismatch notifications = %d, want 0", len(got))
	}
	mu.Unlock()

	cfg.Notifications.CountMismatch = true
	logs = runProvidersCycle(t, cfg, providers, true, true, clock)
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("opt-in count_mismatch notifications = %d, want 1; logs=%s", len(got), logs)
	}
	n := got[0]
	if n.title != "jobs-collector anomaly [alpha]: count_mismatch" {
		t.Fatalf("count_mismatch title = %q", n.title)
	}
	if !strings.Contains(n.body, "widgets_total=2") || !strings.Contains(n.body, "sitemap_unique=1") {
		t.Fatalf("count_mismatch body = %q", n.body)
	}
	if n.headers.Get("Priority") != "4" || n.headers.Get("Tags") != "warning" {
		t.Fatalf("count_mismatch headers = %v", n.headers)
	}
}

func TestAnomalyNotificationCooldownExpires(t *testing.T) {
	clock := newFakeClock()
	r := &runner{
		cfg: config.Config{Notifications: config.NotificationsConfig{
			AnomalyCooldownSeconds: 3600,
		}},
		now:             clock.Now,
		anomalyNotified: make(map[string]time.Time),
	}
	a := source.Anomaly{Kind: "widgets_failed", Fields: map[string]any{"slice": "a"}}
	if !r.shouldNotifyAnomaly("alpha", a) {
		t.Fatal("first anomaly should notify")
	}
	clock.Advance(59 * time.Minute)
	if r.shouldNotifyAnomaly("alpha", a) {
		t.Fatal("repeat anomaly inside cooldown should be suppressed")
	}
	clock.Advance(2 * time.Minute)
	if !r.shouldNotifyAnomaly("alpha", a) {
		t.Fatal("anomaly after cooldown should notify again")
	}
	if !r.shouldNotifyAnomaly("alpha", source.Anomaly{Kind: "widgets_failed", Fields: map[string]any{"slice": "b"}}) {
		t.Fatal("different slice should notify independently")
	}
	cm := source.Anomaly{Kind: "count_mismatch"}
	if r.shouldNotifyAnomaly("alpha", cm) {
		t.Fatal("count_mismatch should be excluded by default")
	}
}

func TestDaemonNotificationFailureDoesNotBlockEvent(t *testing.T) {
	clock := newFakeClock()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "ntfy down", http.StatusInternalServerError)
	}))
	defer srv.Close()

	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("alpha")
	cfg.Polling.BackfillEmit = true
	cfg.Notifications.Channels = []config.NotificationConfig{{
		Type:           "ntfy",
		URL:            srv.URL + "/jobs-collector-test",
		TimeoutSeconds: 2,
	}}
	providers := map[string]source.Provider{"alpha": &fakeProvider{items: []source.Item{{
		ExternalID: "7",
		URL:        "https://example.test/job/7",
		Title:      "Role",
	}}}}
	seedState(t, cfg, nil)
	logs := runProvidersCycle(t, cfg, providers, true, false, clock)

	st := readStateFile(t, cfg)
	if len(st.Seen) != 1 || st.Seen["alpha:7"].DeliveryStatus != "delivered" {
		t.Fatalf("event delivery was blocked by notification failure: %+v", st.Seen)
	}
	if !strings.Contains(logs, `"event":"notify_failed"`) || !strings.Contains(logs, "ntfy down") {
		t.Fatalf("missing notify_failed log: %s", logs)
	}
}
