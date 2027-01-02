package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"jobscollector/internal/config"
	"jobscollector/internal/event"
	"jobscollector/internal/scotiabank"
	"jobscollector/internal/source"
	"jobscollector/internal/state"
)

const (
	targetedURL   = "https://jobs.scotiabank.com/job/Ottawa-Customer-Experience-Associate-%2837_5-hours-week%29-Southga%20te-Shopping-Centre-ON-K1V8R9/609148417/"
	targetedID    = "scotiabank:609148417"
	targetedJobID = "successfactors:jobs.scotiabank.com:609148417"
)

type fakeURLProvider struct {
	item        source.Item
	urlErr      error
	urlCalls    int
	fastCalls   int
	fullCalls   int
	enrichCalls int
	enrichFunc  func(source.Item) (event.Job, error)
}

func (f *fakeURLProvider) Fast(context.Context) source.Result {
	f.fastCalls++
	return source.Result{Discovery: "search"}
}

func (f *fakeURLProvider) Full(context.Context) source.Result {
	f.fullCalls++
	return source.Result{Discovery: "feed"}
}

func (f *fakeURLProvider) ItemFromURL(string) (source.Item, error) {
	f.urlCalls++
	if f.urlErr != nil {
		return source.Item{}, f.urlErr
	}
	return f.item, nil
}

func (f *fakeURLProvider) job(item source.Item, title string) event.Job {
	return event.Job{
		Source:  event.Source{Provider: "successfactors", Board: "jobs.scotiabank.com", URL: item.URL},
		URL:     item.URL,
		Title:   title,
		Company: event.Company{Name: new("Scotiabank")},
	}
}

func (f *fakeURLProvider) Posting(item source.Item) event.Job {
	return f.job(item, item.Title)
}

func (f *fakeURLProvider) Enrich(_ context.Context, item source.Item) (event.Job, error) {
	f.enrichCalls++
	if f.enrichFunc != nil {
		return f.enrichFunc(item)
	}
	j := f.job(item, "Customer Experience Associate (37.5 hours/week)")
	j.Locations = []event.Location{{Text: "Ottawa, ON", City: new("Ottawa"), Region: new("ON"), Country: new("CA")}}
	j.Description = new("UNIQUE-SIMULATION-DESCRIPTION-BODY")
	return j, nil
}

func runTargetLogs(t *testing.T, cfg config.Config, providers map[string]source.Provider, sourceID, rawURL string, clock *fakeClock, fresh bool) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	err := runTargetWithProviders(context.Background(), cfg, providers, sourceID, rawURL, fresh, &buf, clock.Now, nil)
	return buf.String(), err
}

func captureNtfyServer(t *testing.T) (*httptest.Server, func() []capturedNotification) {
	t.Helper()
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
	t.Cleanup(srv.Close)
	return srv, func() []capturedNotification {
		mu.Lock()
		defer mu.Unlock()
		return append([]capturedNotification(nil), got...)
	}
}

func targetEventCount(logs []map[string]any, name string) int {
	n := 0
	for _, l := range logs {
		if l["event"] == name {
			n++
		}
	}
	return n
}

func targetFirstEvent(logs []map[string]any, name string) map[string]any {
	for _, l := range logs {
		if l["event"] == name {
			return l
		}
	}
	return nil
}

func assertTargetedPathsAbsent(t *testing.T, cfg config.Config) {
	t.Helper()
	for _, p := range []string{cfg.Paths.StateDir, cfg.Paths.SpoolDir} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("path %q exists after rejected targeted (stat err = %v)", p, err)
		}
	}
}

func TestTargetedFullPipelineAndDedup(t *testing.T) {
	clock := newFakeClock()
	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("scotiabank")
	cfg.Polling.BackfillEmit = false
	hookScript, _, hookLog, _ := makeHookScripts(t)
	cfg.Delivery.Hook.Cmd = []string{hookScript}
	ntfySrv, ntfyRequests := captureNtfyServer(t)
	cfg.Notifications.Channels = []config.NotificationConfig{{
		Type:           "ntfy",
		URL:            ntfySrv.URL + "/jobs-collector-targeted",
		TimeoutSeconds: 2,
	}}
	provider := &fakeURLProvider{item: source.Item{ExternalID: "609148417", URL: targetedURL}}
	providers := map[string]source.Provider{"scotiabank": provider}

	logs, err := runTargetLogs(t, cfg, providers, "scotiabank", targetedURL, clock, false)
	if err != nil {
		t.Fatalf("simulate first run: %v", err)
	}
	if provider.fastCalls != 0 || provider.fullCalls != 0 {
		t.Fatalf("Fast/Full calls = %d/%d, want 0/0", provider.fastCalls, provider.fullCalls)
	}
	if provider.enrichCalls != 1 {
		t.Fatalf("Enrich calls = %d, want 1", provider.enrichCalls)
	}

	events := readSpoolEvents(t, cfg)
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
	e := events[0]
	if e.EventID == "" {
		t.Fatalf("event envelope = %+v", e)
	}
	if e.Job.ID != targetedJobID || e.Job.URL != targetedURL ||
		!e.Job.DescriptionComplete || e.Job.Title == "" {
		t.Fatalf("event job = %+v", e.Job)
	}

	st := readStateFile(t, cfg)
	if st.Version != 4 {
		t.Fatalf("state version = %d, want 4", st.Version)
	}
	entry, ok := st.Seen[targetedID]
	if !ok {
		t.Fatalf("seen entry missing for %s", targetedID)
	}
	if entry.Discovery != "targeted" || entry.EventID != e.EventID ||
		entry.DeliveryStatus != state.StatusDelivered || !entry.DetailComplete ||
		entry.DetectedAt == "" || entry.FirstSeenAt == "" || entry.LastSeenAt == "" {
		t.Fatalf("seen entry = %+v", entry)
	}
	if len(st.PendingDelivery) != 0 {
		t.Fatalf("pending delivery = %+v, want empty", st.PendingDelivery)
	}
	if pm := st.Meta.Providers["scotiabank"]; pm != (state.ProviderMeta{}) {
		t.Fatalf("provider metadata = %+v, want untouched", pm)
	}

	eventFiles := spoolFiles(t, cfg)
	if len(eventFiles) != 1 {
		t.Fatalf("spool files = %v", eventFiles)
	}
	eventData, err := os.ReadFile(eventFiles[0])
	if err != nil {
		t.Fatal(err)
	}
	hookCalls := readHookCalls(t, hookLog)
	if len(hookCalls) != 1 {
		t.Fatalf("hook calls = %+v, want 1", hookCalls)
	}
	if hookCalls[0].EventID != e.EventID || hookCalls[0].Path != eventFiles[0] ||
		hookCalls[0].SHA256 != sha256Hex(eventData) {
		t.Fatalf("hook call = %+v, want event %s path %s sha %s", hookCalls[0], e.EventID, eventFiles[0], sha256Hex(eventData))
	}

	notifications := ntfyRequests()
	if len(notifications) != 1 {
		t.Fatalf("ntfy requests = %d, want 1", len(notifications))
	}
	n := notifications[0]
	if n.path != "/jobs-collector-targeted" ||
		!strings.Contains(n.body, "Posting ID: "+targetedJobID) ||
		!strings.Contains(n.body, "Event ID: "+e.EventID) {
		t.Fatalf("notification = %+v", n)
	}

	parsed := parseLogs(t, logs)
	if got := targetEventCount(parsed, "event_emitted"); got != 1 {
		t.Fatalf("event_emitted log count = %d, want 1; logs=%s", got, logs)
	}
	emittedLog := targetFirstEvent(parsed, "event_emitted")
	if emittedLog["posting_id"] != targetedID || emittedLog["source"] != "scotiabank" ||
		emittedLog["discovery"] != "targeted" || emittedLog["detail_complete"] != true {
		t.Fatalf("event_emitted log = %v", emittedLog)
	}
	if got := targetEventCount(parsed, "hook_ok"); got != 1 {
		t.Fatalf("hook_ok log count = %d, want 1; logs=%s", got, logs)
	}
	passLog := targetFirstEvent(parsed, "targeted_pass")
	if passLog == nil || passLog["source"] != "scotiabank" || passLog["posting_id"] != targetedID ||
		passLog["discovery"] != "targeted" || passLog["new"] != float64(1) {
		t.Fatalf("targeted_pass log = %v", passLog)
	}
	if got := targetEventCount(parsed, "run_done"); got != 1 {
		t.Fatalf("run_done log count = %d, want 1; logs=%s", got, logs)
	}
	if got := targetEventCount(parsed, "filter_evaluation"); got != 1 {
		t.Fatalf("filter_evaluation log count = %d, want 1; logs=%s", got, logs)
	}
	evalLog := targetFirstEvent(parsed, "filter_evaluation")
	if evalLog["message"] != "targeted posting filter evaluated" ||
		evalLog["source"] != "scotiabank" || evalLog["posting_id"] != targetedID ||
		evalLog["url"] != targetedURL ||
		evalLog["title"] != "Customer Experience Associate (37.5 hours/week)" ||
		evalLog["company"] != "Scotiabank" || evalLog["work_mode"] != nil ||
		evalLog["detail_complete"] != true {
		t.Fatalf("filter_evaluation log = %v", evalLog)
	}
	filterObj, ok := evalLog["filter"].(map[string]any)
	if !ok || filterObj["allowed"] != true || filterObj["reason"] != "allowed" {
		t.Fatalf("filter_evaluation filter = %v", evalLog["filter"])
	}
	for _, field := range []string{"include", "exclude"} {
		arr, ok := filterObj[field].([]any)
		if !ok || len(arr) != 0 {
			t.Fatalf("filter.%s = %v, want non-nil empty array", field, filterObj[field])
		}
	}
	locs, ok := evalLog["locations"].([]any)
	if !ok || len(locs) != 1 {
		t.Fatalf("filter_evaluation locations = %v", evalLog["locations"])
	}
	loc, ok := locs[0].(map[string]any)
	if !ok || loc["city"] != "Ottawa" || loc["region"] != "ON" || loc["country"] != "CA" {
		t.Fatalf("filter_evaluation location = %v", locs[0])
	}

	secondLogs, err := runTargetLogs(t, cfg, providers, "scotiabank", targetedURL, clock, false)
	if err != nil {
		t.Fatalf("simulate second run: %v", err)
	}
	if provider.enrichCalls != 1 || provider.fastCalls != 0 || provider.fullCalls != 0 {
		t.Fatalf("second run calls: enrich=%d fast=%d full=%d, want 1/0/0", provider.enrichCalls, provider.fastCalls, provider.fullCalls)
	}
	if got := len(readSpoolEvents(t, cfg)); got != 1 {
		t.Fatalf("events after second run = %d, want 1", got)
	}
	if got := len(readHookCalls(t, hookLog)); got != 1 {
		t.Fatalf("hook calls after second run = %d, want 1", got)
	}
	if got := len(ntfyRequests()); got != 1 {
		t.Fatalf("ntfy requests after second run = %d, want 1", got)
	}
	secondParsed := parseLogs(t, secondLogs)
	if got := targetEventCount(secondParsed, "event_emitted"); got != 0 {
		t.Fatalf("second run event_emitted count = %d, want 0; logs=%s", got, secondLogs)
	}
	if got := targetEventCount(secondParsed, "hook_ok"); got != 0 {
		t.Fatalf("second run hook_ok count = %d, want 0; logs=%s", got, secondLogs)
	}
	secondPass := targetFirstEvent(secondParsed, "targeted_pass")
	if secondPass == nil || secondPass["already_seen"] != true || secondPass["new"] != float64(0) {
		t.Fatalf("second targeted_pass log = %v", secondPass)
	}
	if got := targetEventCount(secondParsed, "filter_evaluation"); got != 0 {
		t.Fatalf("second run filter_evaluation count = %d, want 0; logs=%s", got, secondLogs)
	}
}

func TestTargetedFiltered(t *testing.T) {
	clock := newFakeClock()
	const filterToken = "jobs-collector-targeted-no-match"
	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("scotiabank")
	cfg.Polling.BackfillEmit = false
	cfg.Filter = config.FilterConfig{Include: []config.FilterCondition{{
		Field:      config.FilterFieldTitle,
		Containing: []string{filterToken},
	}}}
	hookScript, _, hookLog, _ := makeHookScripts(t)
	cfg.Delivery.Hook.Cmd = []string{hookScript}
	ntfySrv, ntfyRequests := captureNtfyServer(t)
	cfg.Notifications.Channels = []config.NotificationConfig{{
		Type:           "ntfy",
		URL:            ntfySrv.URL + "/jobs-collector-targeted-filtered",
		TimeoutSeconds: 2,
	}}
	provider := &fakeURLProvider{item: source.Item{ExternalID: "609148417", URL: targetedURL}}
	providers := map[string]source.Provider{"scotiabank": provider}

	logs, err := runTargetLogs(t, cfg, providers, "scotiabank", targetedURL, clock, false)
	if err != nil {
		t.Fatalf("simulate filtered run: %v", err)
	}
	if provider.enrichCalls != 1 || provider.fastCalls != 0 || provider.fullCalls != 0 {
		t.Fatalf("calls: enrich=%d fast=%d full=%d, want 1/0/0", provider.enrichCalls, provider.fastCalls, provider.fullCalls)
	}
	if files := spoolFiles(t, cfg); len(files) != 0 {
		t.Fatalf("filtered targeted wrote event files: %v", files)
	}
	if calls := readHookCalls(t, hookLog); len(calls) != 0 {
		t.Fatalf("filtered targeted called hook: %+v", calls)
	}
	if got := len(ntfyRequests()); got != 0 {
		t.Fatalf("filtered targeted ntfy requests = %d, want 0", got)
	}

	st := readStateFile(t, cfg)
	entry, ok := st.Seen[targetedID]
	if !ok {
		t.Fatalf("filtered seen entry missing for %s", targetedID)
	}
	if entry.Discovery != "targeted" || entry.EventID != "" || entry.DetectedAt != "" ||
		!entry.DetailComplete || entry.DeliveryStatus != state.StatusFiltered ||
		entry.FirstSeenAt == "" || entry.LastSeenAt == "" {
		t.Fatalf("filtered seen entry = %+v", entry)
	}
	if len(st.PendingDelivery) != 0 {
		t.Fatalf("pending delivery = %+v, want empty", st.PendingDelivery)
	}
	if pm := st.Meta.Providers["scotiabank"]; pm != (state.ProviderMeta{}) {
		t.Fatalf("provider metadata = %+v, want untouched", pm)
	}

	parsed := parseLogs(t, logs)
	if targetFirstEvent(parsed, "event_filtered") == nil {
		t.Fatalf("missing event_filtered log: %s", logs)
	}
	passLog := targetFirstEvent(parsed, "targeted_pass")
	if passLog == nil || passLog["filtered"] != true || passLog["new"] != float64(0) {
		t.Fatalf("targeted_pass log = %v", passLog)
	}
	if got := targetEventCount(parsed, "filter_evaluation"); got != 1 {
		t.Fatalf("filter_evaluation log count = %d, want 1; logs=%s", got, logs)
	}
	evalLog := targetFirstEvent(parsed, "filter_evaluation")
	if evalLog["message"] != "targeted posting filter evaluated" ||
		evalLog["posting_id"] != targetedID || evalLog["url"] != targetedURL ||
		evalLog["detail_complete"] != true {
		t.Fatalf("filter_evaluation log = %v", evalLog)
	}
	filterObj, ok := evalLog["filter"].(map[string]any)
	if !ok || filterObj["allowed"] != false || filterObj["reason"] != "no_include_match" {
		t.Fatalf("filter_evaluation filter = %v", evalLog["filter"])
	}
	incArr, ok := filterObj["include"].([]any)
	if !ok || len(incArr) != 1 {
		t.Fatalf("filter.include = %v, want one condition", filterObj["include"])
	}
	incCond, ok := incArr[0].(map[string]any)
	if !ok || incCond["index"] != float64(0) || incCond["field"] != "title" ||
		incCond["matcher"] != "containing" || incCond["matched"] != false {
		t.Fatalf("filter.include[0] = %v", incArr[0])
	}
	excArr, ok := filterObj["exclude"].([]any)
	if !ok || len(excArr) != 0 {
		t.Fatalf("filter.exclude = %v, want non-nil empty array", filterObj["exclude"])
	}
	for _, forbidden := range []string{"event_emitted", "hook_ok", "notify_failed"} {
		if got := targetEventCount(parsed, forbidden); got != 0 {
			t.Fatalf("filtered targeted logged %s %d times; logs=%s", forbidden, got, logs)
		}
	}
	if strings.Contains(logs, filterToken) {
		t.Fatalf("logs leaked filter token %q: %s", filterToken, logs)
	}
	if strings.Contains(logs, "UNIQUE-SIMULATION-DESCRIPTION-BODY") {
		t.Fatalf("logs leaked description text: %s", logs)
	}
}

func TestTargetedInfersSource(t *testing.T) {
	clock := newFakeClock()

	t.Run("unique match", func(t *testing.T) {
		cfg := testConfig(t, "https://example.invalid")
		cfg.Sources = fakeSources("alpha", "scotiabank")
		nonURL := &fakeProvider{}
		matching := &fakeURLProvider{item: source.Item{ExternalID: "609148417", URL: targetedURL}}
		providers := map[string]source.Provider{"alpha": nonURL, "scotiabank": matching}

		logs, err := runTargetLogs(t, cfg, providers, "", targetedURL, clock, false)
		if err != nil {
			t.Fatalf("inferred simulate: %v", err)
		}
		if nonURL.enrichCalls != 0 {
			t.Fatalf("non-URL provider Enrich calls = %d, want 0", nonURL.enrichCalls)
		}
		if matching.urlCalls != 1 || matching.enrichCalls != 1 || matching.fastCalls != 0 || matching.fullCalls != 0 {
			t.Fatalf("inferred provider calls: url=%d enrich=%d fast=%d full=%d, want 1/1/0/0",
				matching.urlCalls, matching.enrichCalls, matching.fastCalls, matching.fullCalls)
		}

		events := readSpoolEvents(t, cfg)
		if len(events) != 1 {
			t.Fatalf("events = %d, want 1", len(events))
		}
		e := events[0]
		if e.Job.ID != targetedJobID {
			t.Fatalf("job id = %q, want %q", e.Job.ID, targetedJobID)
		}
		parsed := parseLogs(t, logs)
		emittedLog := targetFirstEvent(parsed, "event_emitted")
		if emittedLog == nil || emittedLog["discovery"] != "targeted" ||
			emittedLog["source"] != "scotiabank" || emittedLog["posting_id"] != targetedID {
			t.Fatalf("event_emitted log = %v", emittedLog)
		}
		st := readStateFile(t, cfg)
		entry, ok := st.Seen[targetedID]
		if !ok || entry.Discovery != "targeted" {
			t.Fatalf("inferred seen entry = %+v (present=%v)", entry, ok)
		}
	})

	t.Run("ambiguous match", func(t *testing.T) {
		cfg := testConfig(t, "https://example.invalid")
		cfg.Sources = fakeSources("alpha", "beta")
		providers := map[string]source.Provider{
			"beta":  &fakeURLProvider{item: source.Item{ExternalID: "609148417", URL: targetedURL}},
			"alpha": &fakeURLProvider{item: source.Item{ExternalID: "609148417", URL: targetedURL}},
		}
		logs, err := runTargetLogs(t, cfg, providers, "", targetedURL, clock, false)
		want := `daemon: posting URL matches multiple configured sources ["alpha" "beta"]; specify --source`
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
		if logs != "" {
			t.Fatalf("logs = %q, want empty", logs)
		}
		assertTargetedPathsAbsent(t, cfg)
	})

	t.Run("explicit override", func(t *testing.T) {
		cfg := testConfig(t, "https://example.invalid")
		cfg.Sources = fakeSources("alpha", "beta")
		alpha := &fakeURLProvider{item: source.Item{ExternalID: "609148417", URL: targetedURL}}
		beta := &fakeURLProvider{item: source.Item{ExternalID: "609148417", URL: targetedURL}}
		providers := map[string]source.Provider{"alpha": alpha, "beta": beta}
		logs, err := runTargetLogs(t, cfg, providers, "beta", targetedURL, clock, false)
		if err != nil {
			t.Fatalf("explicit simulate: %v", err)
		}
		if alpha.urlCalls != 0 {
			t.Fatalf("non-selected alpha URL calls = %d, want 0", alpha.urlCalls)
		}
		st := readStateFile(t, cfg)
		if _, ok := st.Seen["beta:609148417"]; !ok {
			t.Fatalf("seen entries = %v, want beta:609148417", st.Seen)
		}
		parsed := parseLogs(t, logs)
		passLog := targetFirstEvent(parsed, "targeted_pass")
		if passLog == nil || passLog["source"] != "beta" || passLog["posting_id"] != "beta:609148417" {
			t.Fatalf("targeted_pass log = %v", passLog)
		}
	})

	t.Run("no URL-capable match", func(t *testing.T) {
		cfg := testConfig(t, "https://example.invalid")
		cfg.Sources = fakeSources("rbc", "scotiabank")
		providers := map[string]source.Provider{
			"rbc":        &fakeProvider{},
			"scotiabank": &fakeURLProvider{urlErr: errors.New("fake: invalid detail URL")},
		}
		want := "daemon: no configured source accepts the posting URL; provide a full posting URL or specify --source"
		for _, raw := range []string{targetedURL, "609148417"} {
			logs, err := runTargetLogs(t, cfg, providers, "", raw, clock, false)
			if err == nil || err.Error() != want {
				t.Fatalf("error for %q = %v, want %q", raw, err, want)
			}
			if logs != "" {
				t.Fatalf("logs for %q = %q, want empty", raw, logs)
			}
			assertTargetedPathsAbsent(t, cfg)
		}
	})
}

func TestTargetedFresh(t *testing.T) {
	clock := newFakeClock()
	assertNoFreshDirs := func(t *testing.T, dir string) {
		t.Helper()
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read dir %q: %v", dir, err)
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".targeted-") {
				t.Fatalf("fresh temp dir left behind in %s: %s", dir, entry.Name())
			}
		}
	}

	t.Run("isolated from lock and persistent state", func(t *testing.T) {
		cfg := testConfig(t, "https://example.invalid")
		cfg.Sources = fakeSources("scotiabank")
		hookScript, _, hookLog, _ := makeHookScripts(t)
		cfg.Delivery.Hook.Cmd = []string{hookScript}
		provider := &fakeURLProvider{item: source.Item{ExternalID: "609148417", URL: targetedURL}}
		providers := map[string]source.Provider{"scotiabank": provider}

		if _, err := runTargetLogs(t, cfg, providers, "scotiabank", targetedURL, clock, false); err != nil {
			t.Fatalf("initial simulate: %v", err)
		}
		firstEvents := readSpoolEvents(t, cfg)
		if len(firstEvents) != 1 {
			t.Fatalf("events after initial run = %d, want 1", len(firstEvents))
		}
		firstEventID := firstEvents[0].EventID
		if got := len(readHookCalls(t, hookLog)); got != 1 {
			t.Fatalf("hook calls after initial run = %d, want 1", got)
		}

		holder, err := state.Open(cfg.Paths.StateDir)
		if err != nil {
			t.Fatalf("hold configured state lock: %v", err)
		}
		defer holder.Close()

		eventIDs := map[string]bool{firstEventID: true}
		for run := 1; run <= 2; run++ {
			freshLogs, err := runTargetLogs(t, cfg, providers, "scotiabank", targetedURL, clock, true)
			if err != nil {
				t.Fatalf("fresh simulate %d while lock held: %v", run, err)
			}
			parsed := parseLogs(t, freshLogs)
			emitted := targetFirstEvent(parsed, "event_emitted")
			if emitted == nil || emitted["posting_id"] != targetedID || emitted["discovery"] != "targeted" {
				t.Fatalf("fresh run %d event_emitted log = %v", run, emitted)
			}
			eventID, ok := emitted["event_id"].(string)
			if !ok || eventID == "" {
				t.Fatalf("fresh run %d event_id = %v", run, emitted["event_id"])
			}
			if eventIDs[eventID] {
				t.Fatalf("fresh run %d reused event_id %q", run, eventID)
			}
			eventIDs[eventID] = true
			pass := targetFirstEvent(parsed, "targeted_pass")
			if pass == nil || pass["fresh"] != true || pass["new"] != float64(1) {
				t.Fatalf("fresh run %d targeted_pass log = %v", run, pass)
			}
		}
		if provider.enrichCalls != 3 || provider.fastCalls != 0 || provider.fullCalls != 0 {
			t.Fatalf("calls after fresh runs: enrich=%d fast=%d full=%d, want 3/0/0",
				provider.enrichCalls, provider.fastCalls, provider.fullCalls)
		}
		if got := len(readHookCalls(t, hookLog)); got != 3 {
			t.Fatalf("hook calls after fresh runs = %d, want 3", got)
		}
		if events := readSpoolEvents(t, cfg); len(events) != 1 || events[0].EventID != firstEventID {
			t.Fatalf("configured spool events changed by fresh runs: %+v", events)
		}
		st := readStateFile(t, cfg)
		entry, ok := st.Seen[targetedID]
		if !ok || entry.EventID != firstEventID || entry.DeliveryStatus != state.StatusDelivered {
			t.Fatalf("configured seen entry changed by fresh runs: %+v (present=%v)", entry, ok)
		}
		if len(st.PendingDelivery) != 0 {
			t.Fatalf("configured pending delivery = %+v, want empty", st.PendingDelivery)
		}
		assertNoFreshDirs(t, cfg.Paths.StateDir)
		assertNoFreshDirs(t, cfg.Paths.SpoolDir)

		holder.Close()
		afterLogs, err := runTargetLogs(t, cfg, providers, "scotiabank", targetedURL, clock, false)
		if err != nil {
			t.Fatalf("post-fresh repeat simulate: %v", err)
		}
		if provider.enrichCalls != 3 {
			t.Fatalf("post-fresh Enrich calls = %d, want 3 (configured dedup preserved)", provider.enrichCalls)
		}
		if got := len(readHookCalls(t, hookLog)); got != 3 {
			t.Fatalf("post-fresh hook calls = %d, want 3", got)
		}
		if pass := targetFirstEvent(parseLogs(t, afterLogs), "targeted_pass"); pass == nil || pass["already_seen"] != true {
			t.Fatalf("post-fresh targeted_pass log = %v, want already_seen", pass)
		}
	})

	t.Run("filtered result stays suppressed", func(t *testing.T) {
		cfg := testConfig(t, "https://example.invalid")
		cfg.Sources = fakeSources("scotiabank")
		cfg.Filter = config.FilterConfig{Include: []config.FilterCondition{{
			Field:      config.FilterFieldTitle,
			Containing: []string{"jobs-collector-fresh-no-match"},
		}}}
		hookScript, _, hookLog, _ := makeHookScripts(t)
		cfg.Delivery.Hook.Cmd = []string{hookScript}
		provider := &fakeURLProvider{item: source.Item{ExternalID: "609148417", URL: targetedURL}}
		providers := map[string]source.Provider{"scotiabank": provider}

		if _, err := runTargetLogs(t, cfg, providers, "scotiabank", targetedURL, clock, false); err != nil {
			t.Fatalf("initial filtered simulate: %v", err)
		}
		freshLogs, err := runTargetLogs(t, cfg, providers, "scotiabank", targetedURL, clock, true)
		if err != nil {
			t.Fatalf("fresh filtered simulate: %v", err)
		}
		if provider.enrichCalls != 2 {
			t.Fatalf("filtered fresh Enrich calls = %d, want 2", provider.enrichCalls)
		}
		if files := spoolFiles(t, cfg); len(files) != 0 {
			t.Fatalf("filtered fresh targeted wrote event files: %v", files)
		}
		if got := len(readHookCalls(t, hookLog)); got != 0 {
			t.Fatalf("filtered fresh hook calls = %d, want 0", got)
		}
		parsed := parseLogs(t, freshLogs)
		if got := targetEventCount(parsed, "filter_evaluation"); got != 1 {
			t.Fatalf("filter_evaluation count = %d, want 1; logs=%s", got, freshLogs)
		}
		if got := targetEventCount(parsed, "event_emitted"); got != 0 {
			t.Fatalf("event_emitted count = %d, want 0; logs=%s", got, freshLogs)
		}
		pass := targetFirstEvent(parsed, "targeted_pass")
		if pass == nil || pass["fresh"] != true || pass["filtered"] != true || pass["new"] != float64(0) {
			t.Fatalf("filtered fresh targeted_pass log = %v", pass)
		}
		st := readStateFile(t, cfg)
		entry, ok := st.Seen[targetedID]
		if !ok || entry.DeliveryStatus != state.StatusFiltered || entry.EventID != "" {
			t.Fatalf("filtered fresh configured seen entry = %+v (present=%v)", entry, ok)
		}
		assertNoFreshDirs(t, cfg.Paths.StateDir)
		assertNoFreshDirs(t, cfg.Paths.SpoolDir)
	})
}

func TestTargetedRejectsTargetBeforeState(t *testing.T) {
	clock := newFakeClock()

	t.Run("missing source", func(t *testing.T) {
		cfg := testConfig(t, "https://example.invalid")
		cfg.Sources = fakeSources("scotiabank")
		providers := map[string]source.Provider{"scotiabank": &fakeURLProvider{}}
		logs, err := runTargetLogs(t, cfg, providers, "missing", targetedURL, clock, false)
		if err == nil || err.Error() != `daemon: source "missing" is not configured` {
			t.Fatalf("error = %v, want missing source error", err)
		}
		if logs != "" {
			t.Fatalf("logs = %q, want empty", logs)
		}
		assertTargetedPathsAbsent(t, cfg)
	})

	t.Run("provider without URL capability", func(t *testing.T) {
		cfg := testConfig(t, "https://example.invalid")
		cfg.Sources = fakeSources("rbc")
		providers := map[string]source.Provider{"rbc": &fakeProvider{}}
		logs, err := runTargetLogs(t, cfg, providers, "rbc", targetedURL, clock, false)
		if err == nil || err.Error() != `daemon: source "rbc" does not support posting URLs` {
			t.Fatalf("error = %v, want unsupported capability error", err)
		}
		if logs != "" {
			t.Fatalf("logs = %q, want empty", logs)
		}
		assertTargetedPathsAbsent(t, cfg)
	})

	t.Run("adapter rejects invalid input", func(t *testing.T) {
		cfg := testConfig(t, "https://example.invalid")
		cfg.Sources = fakeSources("scotiabank")
		p, err := scotiabank.NewProvider(json.RawMessage(`{"base_url":"https://jobs.scotiabank.com"}`), source.HTTPSettings{
			UserAgent:             "TestAgent/1.0",
			RequestTimeoutSeconds: 5,
		})
		if err != nil {
			t.Fatal(err)
		}
		providers := map[string]source.Provider{"scotiabank": p}
		invalid := []string{
			"https://example.com/job/Wrong-Origin/609148417/",
			"https://jobs.scotiabank.com/job/Example-Job/609148417/?tracking=1",
			"https://jobs.scotiabank.com/job/Example-Job/609148417/#apply",
			"/job/Example-Job/609148417/",
			"https://jobs.scotiabank.com/job/Example-Job/not-numeric/",
		}
		for _, rawURL := range invalid {
			logs, err := runTargetLogs(t, cfg, providers, "scotiabank", rawURL, clock, false)
			if err == nil ||
				!strings.Contains(err.Error(), `daemon: source "scotiabank":`) ||
				!strings.Contains(err.Error(), "scotiabank: invalid detail URL") {
				t.Fatalf("error for %q = %v, want wrapped invalid detail URL", rawURL, err)
			}
			if logs != "" {
				t.Fatalf("logs for %q = %q, want empty", rawURL, logs)
			}
			assertTargetedPathsAbsent(t, cfg)
		}
	})
}

// A direct URL has no listing title, so a failed detail fetch leaves nothing to
// emit: the record requires a title. The posting must stay unseen for a retry.
func TestTargetedWithoutTitleStaysUnseen(t *testing.T) {
	clock := newFakeClock()
	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("scotiabank")
	provider := &fakeURLProvider{
		item: source.Item{ExternalID: "609148417", URL: targetedURL},
		enrichFunc: func(source.Item) (event.Job, error) {
			return event.Job{}, errors.New("detail unavailable")
		},
	}
	providers := map[string]source.Provider{"scotiabank": provider}
	seedState(t, cfg, nil)

	logs, err := runTargetLogs(t, cfg, providers, "scotiabank", targetedURL, clock, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(spoolFiles(t, cfg)); got != 0 {
		t.Fatalf("spool files = %d, want 0", got)
	}
	if st := readStateFile(t, cfg); len(st.Seen) != 0 || len(st.PendingDelivery) != 0 {
		t.Fatalf("state = seen:%v pending:%v, want empty", st.Seen, st.PendingDelivery)
	}
	passLog := targetFirstEvent(parseLogs(t, logs), "targeted_pass")
	if passLog == nil || passLog["skipped"] != true {
		t.Fatalf("targeted_pass = %v", passLog)
	}
}
