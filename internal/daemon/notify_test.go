package daemon

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"jobsingress/internal/config"
	"jobsingress/internal/source"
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
	cfg.BackfillEmit = true
	cfg.Notifications = []config.NotificationConfig{{
		Type:           "ntfy",
		URL:            srv.URL + "/jobs-ingress-test",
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
	if n.path != "/jobs-ingress-test" || !strings.Contains(n.title, "New job: Director, Transaction Services") {
		t.Fatalf("notification = %+v", n)
	}
	if n.headers.Get("Priority") != "3" || n.headers.Get("Tags") != "briefcase" {
		t.Fatalf("notification headers = %v", n.headers)
	}
	if !strings.Contains(n.body, "Posting ID: alpha:7") || !strings.Contains(n.body, "Event ID: ") ||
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

func TestDaemonSendsAnomalyAndFailureNotifications(t *testing.T) {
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
	cfg.BackfillEmit = false
	cfg.Notifications = []config.NotificationConfig{{
		Type:           "ntfy",
		URL:            srv.URL + "/jobs-ingress-test",
		TimeoutSeconds: 2,
	}}
	providers := map[string]source.Provider{"alpha": &fakeProvider{
		anomalies: []source.Anomaly{{Kind: "count_mismatch", Message: "unique sitemap reqIds (1) != widgets totalHits (2)", Fields: map[string]any{"sitemap_unique": 1, "widgets_total": 2}}},
	}}
	logs := runProvidersCycle(t, cfg, providers, true, true, clock)

	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("notification requests = %d, want 2 (full+fast); logs=%s", len(got), logs)
	}
	for _, n := range got {
		if !strings.Contains(n.title, "jobs-ingress anomaly [alpha]: count_mismatch") {
			t.Fatalf("anomaly title = %q", n.title)
		}
		if !strings.Contains(n.body, "widgets_total=2") || !strings.Contains(n.body, "sitemap_unique=1") {
			t.Fatalf("anomaly body = %q", n.body)
		}
		if n.headers.Get("Priority") != "4" || n.headers.Get("Tags") != "warning" {
			t.Fatalf("anomaly headers = %v", n.headers)
		}
	}
	if !strings.Contains(logs, `"event":"anomaly"`) {
		t.Fatalf("missing anomaly log: %s", logs)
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
	cfg.BackfillEmit = true
	cfg.Notifications = []config.NotificationConfig{{
		Type:           "ntfy",
		URL:            srv.URL + "/jobs-ingress-test",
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
