package daemon

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jobscollector/internal/config"
	"jobscollector/internal/event"
	"jobscollector/internal/source"
	"jobscollector/internal/state"
)

func titleFilter(allow, exclude []string) config.FilterConfig {
	var fc config.FilterConfig
	if len(allow) > 0 {
		fc.Include = []config.FilterCondition{{Field: config.FilterFieldTitle, Containing: allow}}
	}
	if len(exclude) > 0 {
		fc.Exclude = []config.FilterCondition{{Field: config.FilterFieldTitle, Containing: exclude}}
	}
	return fc
}

func TestExplicitEmptyFilterWarnsAndAllowsAll(t *testing.T) {
	clock := newFakeClock()
	root := t.TempDir()
	raw, err := json.Marshal(map[string]any{
		"paths": map[string]any{"state_dir": root + "/state", "inbox_dir": root + "/inbox"},
		"polling": map[string]any{
			"fast_interval_seconds": 45,
			"full_interval_seconds": 3600,
			"backfill_emit":         true,
		},
		"http": map[string]any{
			"user_agent":              "Test/1.0",
			"request_timeout_seconds": 5,
			"max_retries":             0,
			"detail_min_interval_ms":  0,
		},
		"notifications": map[string]any{"channels": []any{}},
		"filter":        map[string]any{},
		"sources":       []map[string]any{{"id": "alpha", "type": "fake", "options": map[string]any{}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	configPath := root + "/config.json"
	if err := os.WriteFile(configPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("Load empty filter config: %v", err)
	}
	if !cfg.Filter.ExplicitlyEmpty() {
		t.Fatalf("filter should be explicitly empty: %+v", cfg.Filter)
	}
	provider := &fakeProvider{items: []source.Item{
		{ExternalID: "1", URL: "https://example.test/job/1", Title: "Anything"},
	}}
	providers := map[string]source.Provider{"alpha": provider}
	seedState(t, cfg, nil)

	logs := runProvidersCycle(t, cfg, providers, true, false, clock)
	if got := len(readInboxEvents(t, cfg)); got != 1 {
		t.Fatalf("inbox events = %d, want 1", got)
	}
	foundWarning := false
	for _, l := range parseLogs(t, logs) {
		if l["event"] == "filter_empty" {
			foundWarning = true
			if l["level"] != "warn" {
				t.Fatalf("filter_empty level = %v, want warn", l["level"])
			}
		}
	}
	if !foundWarning {
		t.Fatalf("missing filter_empty warning: %s", logs)
	}
}

func TestExcludeOnlyFilterAllowsNonMatches(t *testing.T) {
	clock := newFakeClock()
	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("alpha")
	cfg.Polling.BackfillEmit = true
	cfg.Filter = titleFilter(nil, []string{"manager"})
	hookScript, _, hookLog, _ := makeHookScripts(t)
	cfg.Delivery.Hook.Cmd = []string{hookScript}
	provider := &fakeProvider{items: []source.Item{
		{ExternalID: "1", URL: "https://example.test/job/1", Title: "Senior Analyst"},
		{ExternalID: "2", URL: "https://example.test/job/2", Title: "Manager Analyst"},
	}}
	providers := map[string]source.Provider{"alpha": provider}
	seedState(t, cfg, nil)

	logs := runProvidersCycle(t, cfg, providers, true, false, clock)
	events := readInboxEvents(t, cfg)
	if len(events) != 1 || events[0].Posting.ID != "alpha:1" {
		t.Fatalf("inbox events = %+v", events)
	}
	if got := len(readHookCalls(t, hookLog)); got != 1 {
		t.Fatalf("hook calls = %d, want 1", got)
	}
	st := readStateFile(t, cfg)
	if se := st.Seen["alpha:1"]; se.DeliveryStatus != state.StatusDelivered {
		t.Fatalf("alpha:1 seen = %+v", se)
	}
	se2, ok := st.Seen["alpha:2"]
	if !ok || se2.DeliveryStatus != state.StatusFiltered || se2.EventID != "" || se2.DetectedAt != "" {
		t.Fatalf("alpha:2 seen = %+v (found=%v)", se2, ok)
	}
	if !strings.Contains(logs, `"posting_id":"alpha:2"`) {
		t.Fatalf("missing event_filtered metadata: %s", logs)
	}
}

func TestFilterFastAndFullRecordFilteredWithoutSideEffects(t *testing.T) {
	cases := []struct {
		name          string
		full          bool
		wantDiscovery string
	}{
		{name: "fast", full: false, wantDiscovery: "widgets"},
		{name: "full", full: true, wantDiscovery: "sitemap"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clock := newFakeClock()
			hookScript, _, hookLog, _ := makeHookScripts(t)
			var mu sync.Mutex
			var notifications []capturedNotification
			ntfySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				mu.Lock()
				notifications = append(notifications, capturedNotification{
					path:    r.URL.Path,
					title:   r.Header.Get("Title"),
					body:    string(body),
					headers: r.Header.Clone(),
				})
				mu.Unlock()
				w.WriteHeader(http.StatusOK)
			}))
			defer ntfySrv.Close()

			cfg := testConfig(t, "https://example.invalid")
			cfg.Sources = fakeSources("alpha")
			cfg.Polling.BackfillEmit = true
			cfg.Filter = titleFilter([]string{"analyst"}, []string{"manager"})
			cfg.Delivery.Hook.Cmd = []string{hookScript}
			cfg.Notifications.Channels = []config.NotificationConfig{{
				Type:           "ntfy",
				URL:            ntfySrv.URL + "/jobs-collector-test",
				TimeoutSeconds: 2,
			}}
			provider := &fakeProvider{items: []source.Item{
				{ExternalID: "1", URL: "https://example.test/job/1", Title: "Senior Analyst"},
				{ExternalID: "2", URL: "https://example.test/job/2", Title: "Infrastructure Engineer"},
				{ExternalID: "3", URL: "https://example.test/job/3", Title: "Senior Manager Analyst"},
			}}
			providers := map[string]source.Provider{"alpha": provider}
			seedState(t, cfg, nil)

			logs := runProvidersCycle(t, cfg, providers, true, tc.full, clock)
			if provider.enrichCalls != 3 {
				t.Fatalf("first cycle enrichCalls = %d, want 3", provider.enrichCalls)
			}
			events := readInboxEvents(t, cfg)
			if len(events) != 1 || events[0].Posting.ID != "alpha:1" {
				t.Fatalf("inbox events = %+v", events)
			}
			if got := len(inboxFiles(t, cfg)); got != 1 {
				t.Fatalf("first cycle inbox files = %d, want 1", got)
			}
			calls := readHookCalls(t, hookLog)
			if len(calls) != 1 || calls[0].EventID != events[0].EventID {
				t.Fatalf("hook calls = %+v", calls)
			}
			mu.Lock()
			gotNotifications := append([]capturedNotification(nil), notifications...)
			mu.Unlock()
			if len(gotNotifications) != 1 {
				t.Fatalf("notification requests = %d, want 1", len(gotNotifications))
			}
			if !strings.Contains(gotNotifications[0].body, "Posting ID: alpha:1") {
				t.Fatalf("notification body = %s", gotNotifications[0].body)
			}
			if strings.Contains(gotNotifications[0].body, "alpha:2") || strings.Contains(gotNotifications[0].body, "alpha:3") {
				t.Fatalf("filtered posting notification leaked: %s", gotNotifications[0].body)
			}

			st := readStateFile(t, cfg)
			if len(st.PendingDelivery) != 0 {
				t.Fatalf("pending deliveries = %+v, want none", st.PendingDelivery)
			}
			if se := st.Seen["alpha:1"]; se.DeliveryStatus != state.StatusDelivered || se.EventID != events[0].EventID || !se.DetailComplete {
				t.Fatalf("allowed seen entry = %+v", se)
			}
			for _, id := range []string{"alpha:2", "alpha:3"} {
				se, ok := st.Seen[id]
				if !ok {
					t.Fatalf("filtered entry %s missing from seen", id)
				}
				if se.DeliveryStatus != state.StatusFiltered || se.EventID != "" || se.DetectedAt != "" ||
					!se.DetailComplete || se.Discovery != tc.wantDiscovery ||
					se.FirstSeenAt == "" || se.LastSeenAt == "" {
					t.Fatalf("filtered entry %s = %+v", id, se)
				}
			}

			parsed := parseLogs(t, logs)
			var filtered []map[string]any
			for _, l := range parsed {
				if l["event"] == "event_filtered" {
					filtered = append(filtered, l)
				}
				if !tc.full && l["event"] == "fast_pass" && l["source"] == "alpha" {
					if l["new"] != float64(1) {
						t.Fatalf("fast_pass.new = %v, want 1", l["new"])
					}
				}
			}
			if len(filtered) != 2 {
				t.Fatalf("event_filtered records = %d, want 2: %v", len(filtered), filtered)
			}
			gotFilteredIDs := map[string]bool{}
			for _, l := range filtered {
				for k := range l {
					switch k {
					case "ts", "level", "event", "message", "posting_id", "source", "discovery":
					default:
						t.Fatalf("event_filtered has unexpected field %q: %v", k, l)
					}
				}
				if l["level"] != "info" || l["source"] != "alpha" || l["discovery"] != tc.wantDiscovery {
					t.Fatalf("event_filtered metadata = %v", l)
				}
				id, _ := l["posting_id"].(string)
				gotFilteredIDs[id] = true
			}
			if len(gotFilteredIDs) != 2 || !gotFilteredIDs["alpha:2"] || !gotFilteredIDs["alpha:3"] {
				t.Fatalf("event_filtered posting ids = %v", gotFilteredIDs)
			}
			if strings.Contains(logs, "Infrastructure Engineer") || strings.Contains(logs, "Senior Manager Analyst") ||
				strings.Contains(logs, "analyst") || strings.Contains(logs, "manager") {
				t.Fatalf("logs leaked posting text or filter tokens: %s", logs)
			}

			clock.Advance(time.Second)
			logs2 := runProvidersCycle(t, cfg, providers, true, tc.full, clock)
			if provider.enrichCalls != 3 {
				t.Fatalf("rerun enrichCalls = %d, want 3", provider.enrichCalls)
			}
			if got := len(inboxFiles(t, cfg)); got != 1 {
				t.Fatalf("rerun inbox files = %d, want 1", got)
			}
			if got := len(readHookCalls(t, hookLog)); got != 1 {
				t.Fatalf("rerun hook calls = %d, want 1", got)
			}
			mu.Lock()
			gotNotificationCount := len(notifications)
			mu.Unlock()
			if gotNotificationCount != 1 {
				t.Fatalf("rerun notification requests = %d, want 1", gotNotificationCount)
			}
			for _, l := range parseLogs(t, logs2) {
				if l["event"] == "event_emitted" || l["event"] == "event_filtered" {
					t.Fatalf("rerun produced event log: %v", l)
				}
			}
		})
	}
}

func TestFilterUsesFallbackPosting(t *testing.T) {
	clock := newFakeClock()
	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("alpha")
	cfg.Polling.BackfillEmit = true
	cfg.Filter = titleFilter([]string{"ANALYST"}, nil)
	hookScript, _, hookLog, _ := makeHookScripts(t)
	cfg.Delivery.Hook.Cmd = []string{hookScript}
	provider := &fakeProvider{
		items: []source.Item{{ExternalID: "1", URL: "https://example.test/job/1", Title: "Senior Analyst"}},
		enrichFunc: func(source.Item) (event.Posting, error) {
			return event.Posting{}, errors.New("detail unavailable")
		},
	}
	providers := map[string]source.Provider{"alpha": provider}
	seedState(t, cfg, nil)

	logs := runProvidersCycle(t, cfg, providers, true, false, clock)
	if provider.enrichCalls != 3 {
		t.Fatalf("enrichCalls = %d, want 3", provider.enrichCalls)
	}
	events := readInboxEvents(t, cfg)
	if len(events) != 1 {
		t.Fatalf("inbox events = %+v", events)
	}
	e := events[0]
	if e.Posting.ID != "alpha:1" || e.Posting.DetailComplete ||
		e.Posting.Title == nil || *e.Posting.Title != "Senior Analyst" {
		t.Fatalf("fallback event posting = %+v", e.Posting)
	}
	if got := len(readHookCalls(t, hookLog)); got != 1 {
		t.Fatalf("hook calls = %d, want 1", got)
	}
	if !strings.Contains(logs, `"event":"detail_failed"`) {
		t.Fatalf("missing detail_failed log: %s", logs)
	}
	st := readStateFile(t, cfg)
	if se := st.Seen["alpha:1"]; se.DeliveryStatus != state.StatusDelivered || se.DetailComplete {
		t.Fatalf("seen entry = %+v", se)
	}

	clock.Advance(time.Second)
	runProvidersCycle(t, cfg, providers, true, false, clock)
	if provider.enrichCalls != 3 {
		t.Fatalf("rerun enrichCalls = %d, want 3", provider.enrichCalls)
	}
	if got := len(inboxFiles(t, cfg)); got != 1 {
		t.Fatalf("rerun inbox files = %d, want 1", got)
	}
}

func TestFilterRejectsFallbackPosting(t *testing.T) {
	clock := newFakeClock()
	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("alpha")
	cfg.Polling.BackfillEmit = true
	cfg.Filter = titleFilter([]string{"analyst"}, nil)
	hookScript, _, hookLog, _ := makeHookScripts(t)
	cfg.Delivery.Hook.Cmd = []string{hookScript}
	provider := &fakeProvider{
		items: []source.Item{{ExternalID: "1", URL: "https://example.test/job/1", Title: "Infrastructure Engineer"}},
		enrichFunc: func(source.Item) (event.Posting, error) {
			return event.Posting{}, errors.New("detail unavailable")
		},
	}
	providers := map[string]source.Provider{"alpha": provider}
	seedState(t, cfg, nil)

	logs := runProvidersCycle(t, cfg, providers, true, false, clock)
	if provider.enrichCalls != 3 {
		t.Fatalf("enrichCalls = %d, want 3", provider.enrichCalls)
	}
	if got := len(inboxFiles(t, cfg)); got != 0 {
		t.Fatalf("inbox files = %d, want 0", got)
	}
	if got := len(readHookCalls(t, hookLog)); got != 0 {
		t.Fatalf("hook calls = %d, want 0", got)
	}
	st := readStateFile(t, cfg)
	se, ok := st.Seen["alpha:1"]
	if !ok || se.DeliveryStatus != state.StatusFiltered || se.EventID != "" ||
		se.DetectedAt != "" || se.DetailComplete || se.Discovery != "widgets" {
		t.Fatalf("fallback filtered seen entry = %+v (found=%v)", se, ok)
	}
	if !strings.Contains(logs, `"event":"event_filtered"`) {
		t.Fatalf("missing event_filtered log: %s", logs)
	}
}

func TestFilterPrecedesPerPostingOutboxGate(t *testing.T) {
	clock := newFakeClock()
	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("alpha")
	cfg.Polling.BackfillEmit = true
	cfg.Delivery.Outbox.MaxEvents = 1
	cfg.Filter = titleFilter([]string{"analyst"}, []string{"manager"})
	hookScript := writeScript(t, t.TempDir(), "fail.sh", "echo failing >&2\nexit 1\n")
	cfg.Delivery.Hook.Cmd = []string{hookScript}
	provider := &fakeProvider{items: []source.Item{
		{ExternalID: "1", URL: "https://example.test/job/1", Title: "Analyst"},
		{ExternalID: "2", URL: "https://example.test/job/2", Title: "Manager Analyst"},
		{ExternalID: "3", URL: "https://example.test/job/3", Title: "Analyst"},
	}}
	providers := map[string]source.Provider{"alpha": provider}
	seedState(t, cfg, nil)

	logs := runProvidersCycle(t, cfg, providers, true, false, clock)
	events := readInboxEvents(t, cfg)
	if len(events) != 1 || events[0].Posting.ID != "alpha:1" {
		t.Fatalf("inbox events = %+v", events)
	}
	if got := len(inboxFiles(t, cfg)); got != 1 {
		t.Fatalf("inbox files = %d, want 1", got)
	}
	st := readStateFile(t, cfg)
	if len(st.PendingDelivery) != 1 {
		t.Fatalf("pending deliveries = %+v, want 1", st.PendingDelivery)
	}
	for _, p := range st.PendingDelivery {
		if p.PostingID != "alpha:1" {
			t.Fatalf("unexpected pending delivery = %+v", p)
		}
	}
	if se := st.Seen["alpha:1"]; se.DeliveryStatus != state.StatusPending {
		t.Fatalf("alpha:1 seen = %+v", se)
	}
	se2, ok := st.Seen["alpha:2"]
	if !ok || se2.DeliveryStatus != state.StatusFiltered || se2.EventID != "" || se2.DetectedAt != "" || !se2.DetailComplete {
		t.Fatalf("alpha:2 seen = %+v (found=%v)", se2, ok)
	}
	if _, ok := st.Seen["alpha:3"]; ok {
		t.Fatalf("blocked allowed item should remain unseen: %+v", st.Seen["alpha:3"])
	}
	if !strings.Contains(logs, `"event":"outbox_full"`) {
		t.Fatalf("missing outbox_full log: %s", logs)
	}
	for _, l := range parseLogs(t, logs) {
		if l["event"] == "fast_pass" && l["source"] == "alpha" && l["outbox_full"] != true {
			t.Fatalf("fast_pass log missing outbox_full: %v", l)
		}
	}
}

func TestBackfillSeedingIgnoresFilter(t *testing.T) {
	clock := newFakeClock()
	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("alpha")
	cfg.Polling.BackfillEmit = false
	cfg.Filter = titleFilter([]string{"analyst"}, nil)
	provider := &fakeProvider{items: []source.Item{
		{ExternalID: "1", URL: "https://example.test/job/1", Title: "Infrastructure Engineer"},
	}}
	providers := map[string]source.Provider{"alpha": provider}

	logs := runProvidersCycle(t, cfg, providers, true, false, clock)
	if provider.enrichCalls != 0 {
		t.Fatalf("baseline seeding enrichCalls = %d, want 0", provider.enrichCalls)
	}
	if got := len(inboxFiles(t, cfg)); got != 0 {
		t.Fatalf("inbox files = %d, want 0", got)
	}
	st := readStateFile(t, cfg)
	se, ok := st.Seen["alpha:1"]
	if !ok || se.DeliveryStatus != state.StatusDelivered || !se.DetailComplete ||
		se.EventID != "" || se.DetectedAt != "" || se.Discovery != "sitemap" {
		t.Fatalf("baseline seen entry = %+v (found=%v)", se, ok)
	}
	if len(st.PendingDelivery) != 0 {
		t.Fatalf("pending deliveries = %+v, want none", st.PendingDelivery)
	}
	for _, l := range parseLogs(t, logs) {
		if l["event"] == "event_emitted" || l["event"] == "event_filtered" {
			t.Fatalf("baseline seeding produced event log: %v", l)
		}
	}
}

func TestFilterAppliesToRBC(t *testing.T) {
	clock := newFakeClock()
	var detailRequests atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/widgets":
			_ = decodeWidgetsBody(t, r)
			writeWidgetsResponse(w, 1, []fakeWidgetJob{
				makeWidgetJob("R-0000195394", "Director, Transaction Services", "TORONTO, Ontario, Canada", "2026-12-01T00:00:00.000+0000"),
			})
		case "/ca/en/job/R-0000195394/Director-Transaction-Services":
			detailRequests.Add(1)
			_, _ = w.Write([]byte(detailHTMLFor(
				"R-0000195394", "Director, Transaction Services", "TORONTO, Ontario, Canada",
				"2026-12-01T00:00:00.000+0000", "2027-01-31",
				[]string{"2026-12-01T00:00:00.000+0000"},
				"<div><p>Job Description</p></div>",
			)))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := testConfig(t, srv.URL)
	hookScript, _, hookLog, _ := makeHookScripts(t)
	cfg.Delivery.Hook.Cmd = []string{hookScript}
	setSlices(t, &cfg, srv.URL, testSlice{Name: "ottawa", SelectedFields: map[string][]string{"city": {"OTTAWA"}}})
	cfg.Filter = titleFilter([]string{"does-not-match"}, nil)
	seedState(t, cfg, nil)

	logs := runCycle(t, cfg, true, false, clock)
	if got := detailRequests.Load(); got != 1 {
		t.Fatalf("detail requests = %d, want 1", got)
	}
	if got := len(inboxFiles(t, cfg)); got != 0 {
		t.Fatalf("inbox files = %d, want 0", got)
	}
	if got := len(readHookCalls(t, hookLog)); got != 0 {
		t.Fatalf("hook calls = %d, want 0", got)
	}
	st := readStateFile(t, cfg)
	se, ok := st.Seen["rbc:R-0000195394"]
	if !ok || se.DeliveryStatus != state.StatusFiltered || se.EventID != "" ||
		se.DetectedAt != "" || se.Discovery != "widgets" || !se.DetailComplete {
		t.Fatalf("RBC filtered seen entry = %+v (found=%v)", se, ok)
	}
	if len(st.PendingDelivery) != 0 {
		t.Fatalf("pending deliveries = %+v, want none", st.PendingDelivery)
	}
	foundLog := false
	for _, l := range parseLogs(t, logs) {
		if l["event"] == "event_filtered" && l["posting_id"] == "rbc:R-0000195394" &&
			l["source"] == "rbc" && l["discovery"] == "widgets" {
			foundLog = true
		}
	}
	if !foundLog {
		t.Fatalf("missing event_filtered log: %s", logs)
	}

	clock.Advance(time.Second)
	runCycle(t, cfg, true, false, clock)
	if got := detailRequests.Load(); got != 1 {
		t.Fatalf("rerun detail requests = %d, want 1", got)
	}
	if got := len(inboxFiles(t, cfg)); got != 0 {
		t.Fatalf("rerun inbox files = %d, want 0", got)
	}
	if got := len(readHookCalls(t, hookLog)); got != 0 {
		t.Fatalf("rerun hook calls = %d, want 0", got)
	}
}

func TestFilterAppliesToScotiabank(t *testing.T) {
	clock := newFakeClock()
	detail, err := os.ReadFile("../../testdata/scotiabank_detail.html")
	if err != nil {
		t.Fatal(err)
	}
	var detailRequests atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sitemap_index.xml":
			_, _ = io.WriteString(w, `<rss version="2.0" xmlns:g="http://base.google.com/ns/1.0"><channel><item><title>Example Job</title><link>`+srv.URL+`/job/Example-Job/123456789/</link><guid>123456789</guid><g:id>123456789</g:id><g:location>Toronto, ON, CA, M5H 1H1</g:location></item></channel></rss>`)
		case "/search/":
			_, _ = io.WriteString(w, `<table id="searchresults"><tbody><tr><td class="colTitle"><a class="jobTitle-link" href="/job/Example-Job/123456789/">Example Job</a></td><td class="colDate hidden-phone"><span class="jobDate">Dec 30, 2026</span></td><td class="colLocation hidden-phone"><span class="jobLocation">Toronto, ON, CA, M5H 1H1</span></td></tr></tbody></table>`)
		case "/job/Example-Job/123456789/":
			detailRequests.Add(1)
			_, _ = w.Write(detail)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	options, err := json.Marshal(map[string]string{"base_url": srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(t, srv.URL)
	cfg.Sources = []config.SourceConfig{{ID: "scotiabank", Type: "scotiabank", Options: options}}
	cfg.Polling.BackfillEmit = true
	hookScript, _, hookLog, _ := makeHookScripts(t)
	cfg.Delivery.Hook.Cmd = []string{hookScript}
	cfg.Filter = titleFilter([]string{"does-not-match"}, nil)

	logs := runCycle(t, cfg, true, false, clock)
	if got := detailRequests.Load(); got != 1 {
		t.Fatalf("detail requests = %d, want 1", got)
	}
	if got := len(inboxFiles(t, cfg)); got != 0 {
		t.Fatalf("inbox files = %d, want 0", got)
	}
	if got := len(readInboxEvents(t, cfg)); got != 0 {
		t.Fatalf("inbox events = %d, want 0", got)
	}
	if got := len(readHookCalls(t, hookLog)); got != 0 {
		t.Fatalf("hook calls = %d, want 0", got)
	}
	st := readStateFile(t, cfg)
	se, ok := st.Seen["scotiabank:123456789"]
	if !ok || se.DeliveryStatus != state.StatusFiltered || se.EventID != "" ||
		se.DetectedAt != "" || se.Discovery != "feed" || !se.DetailComplete {
		t.Fatalf("Scotiabank filtered seen entry = %+v (found=%v)", se, ok)
	}
	if len(st.PendingDelivery) != 0 {
		t.Fatalf("pending deliveries = %+v, want none", st.PendingDelivery)
	}
	foundLog := false
	for _, l := range parseLogs(t, logs) {
		if l["event"] == "event_filtered" && l["posting_id"] == "scotiabank:123456789" &&
			l["source"] == "scotiabank" && l["discovery"] == "feed" {
			foundLog = true
		}
	}
	if !foundLog {
		t.Fatalf("missing event_filtered log: %s", logs)
	}

	clock.Advance(time.Second)
	runCycle(t, cfg, true, true, clock)
	if got := detailRequests.Load(); got != 1 {
		t.Fatalf("second Full+Fast detail requests = %d, want 1", got)
	}
	if got := len(inboxFiles(t, cfg)); got != 0 {
		t.Fatalf("second cycle inbox files = %d, want 0", got)
	}
	if got := len(readHookCalls(t, hookLog)); got != 0 {
		t.Fatalf("second cycle hook calls = %d, want 0", got)
	}
}
