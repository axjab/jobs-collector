package daemon

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"jobscollector/internal/config"
	"jobscollector/internal/source"
	"jobscollector/internal/state"
)

func replaceFilterFile(t *testing.T, path, content string) {
	t.Helper()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

func newFilterReloadRunner(t *testing.T, cfg config.Config, providers map[string]source.Provider, clock *fakeClock) (*runner, *bytes.Buffer) {
	t.Helper()
	seedState(t, cfg, nil)
	store, err := state.Open(cfg.Paths.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	if err := os.MkdirAll(cfg.Paths.InboxDir, 0750); err != nil {
		t.Fatal(err)
	}
	inboxAbs, err := filepath.Abs(cfg.Paths.InboxDir)
	if err != nil {
		t.Fatal(err)
	}
	filterState, _, err := newRunnerFilter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	sourceIDs := make([]string, 0, len(providers))
	for id := range providers {
		sourceIDs = append(sourceIDs, id)
	}
	sort.Strings(sourceIDs)
	var logs bytes.Buffer
	r := &runner{
		cfg:             cfg,
		st:              store,
		filter:          filterState,
		providers:       providers,
		sourceIDs:       sourceIDs,
		now:             clock.Now,
		stderr:          &logs,
		inboxAbs:        inboxAbs,
		health:          newHealthTracker(clock.Now, 2*time.Duration(cfg.Polling.FastIntervalSeconds)*time.Second),
		anomalyNotified: make(map[string]time.Time),
	}
	return r, &logs
}

func TestFilterReloadAtPassBoundary(t *testing.T) {
	clock := newFakeClock()
	filterPath := filepath.Join(t.TempDir(), "filter.yaml")
	replaceFilterFile(t, filterPath, "include:\n  - { field: title, containing: [analyst] }\n")
	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("alpha")
	cfg.Polling.BackfillEmit = true
	cfg.FilterFile = filterPath
	cfg.Delivery.Hook.Cmd = nil
	provider := &fakeProvider{items: []source.Item{
		{ExternalID: "1", URL: "https://example.test/job/1", Title: "Senior Analyst"},
		{ExternalID: "2", URL: "https://example.test/job/2", Title: "Engineer"},
	}}
	providers := map[string]source.Provider{"alpha": provider}
	r, logs := newFilterReloadRunner(t, cfg, providers, clock)
	ctx := context.Background()

	if err := r.fastPass(ctx, "alpha"); err != nil {
		t.Fatalf("first fastPass: %v", err)
	}
	if eventIDs := eventPostingIDs(t, cfg); len(eventIDs) != 1 || eventIDs[0] != "alpha:1" {
		t.Fatalf("first events = %v, want [alpha:1]", eventIDs)
	}
	if strings.Contains(logs.String(), `"event":"filter_reloaded"`) {
		t.Fatalf("unchanged filter logged reload: %s", logs)
	}

	if err := os.WriteFile(filterPath, []byte("include:\n  - { field: title, containing: [engineer] }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Second)
	provider.items = []source.Item{
		{ExternalID: "1", URL: "https://example.test/job/1", Title: "Senior Analyst"},
		{ExternalID: "2", URL: "https://example.test/job/2", Title: "Engineer"},
		{ExternalID: "3", URL: "https://example.test/job/3", Title: "Engineer"},
		{ExternalID: "4", URL: "https://example.test/job/4", Title: "Analyst"},
	}
	if err := r.fastPass(ctx, "alpha"); err != nil {
		t.Fatalf("second fastPass: %v", err)
	}
	if eventIDs := eventPostingIDs(t, cfg); len(eventIDs) != 2 || eventIDs[0] != "alpha:1" || eventIDs[1] != "alpha:3" {
		t.Fatalf("second events = %v, want [alpha:1 alpha:3]", eventIDs)
	}
	st := readStateFile(t, cfg)
	for id, want := range map[string]string{
		"alpha:1": state.StatusDelivered,
		"alpha:2": state.StatusFiltered,
		"alpha:3": state.StatusDelivered,
		"alpha:4": state.StatusFiltered,
	} {
		if got := st.Seen[id].DeliveryStatus; got != want {
			t.Fatalf("seen %s = %q, want %q", id, got, want)
		}
	}
	if !strings.Contains(logs.String(), `"event":"filter_reloaded"`) {
		t.Fatalf("missing filter_reloaded log: %s", logs)
	}
	if strings.Contains(logs.String(), "analyst") || strings.Contains(logs.String(), "engineer") {
		t.Fatalf("logs leaked filter tokens: %s", logs)
	}
}

func TestFilterReloadFailureKeepsPreviousMatcher(t *testing.T) {
	clock := newFakeClock()
	filterPath := filepath.Join(t.TempDir(), "filter.yaml")
	replaceFilterFile(t, filterPath, "include:\n  - { field: title, containing: [analyst] }\nexclude:\n  - { field: title, containing: [manager] }\n")
	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("alpha")
	cfg.Polling.BackfillEmit = true
	cfg.FilterFile = filterPath
	provider := &fakeProvider{items: []source.Item{
		{ExternalID: "1", URL: "https://example.test/job/1", Title: "Senior Analyst"},
	}}
	providers := map[string]source.Provider{"alpha": provider}
	r, logs := newFilterReloadRunner(t, cfg, providers, clock)
	ctx := context.Background()

	if err := r.fastPass(ctx, "alpha"); err != nil {
		t.Fatalf("first fastPass: %v", err)
	}
	replaceFilterFile(t, filterPath, "include:\n  - { field: work_mode, one_of: [secret-bad-token] }\n")
	clock.Advance(time.Second)
	provider.items = []source.Item{
		{ExternalID: "2", URL: "https://example.test/job/2", Title: "Second Analyst"},
		{ExternalID: "3", URL: "https://example.test/job/3", Title: "Manager Analyst"},
	}
	if err := r.fastPass(ctx, "alpha"); err != nil {
		t.Fatalf("invalid reload fastPass: %v", err)
	}
	if eventIDs := eventPostingIDs(t, cfg); len(eventIDs) != 2 || eventIDs[0] != "alpha:1" || eventIDs[1] != "alpha:2" {
		t.Fatalf("events after invalid reload = %v, want [alpha:1 alpha:2]", eventIDs)
	}
	if !strings.Contains(logs.String(), `"event":"filter_reload_failed"`) {
		t.Fatalf("missing filter_reload_failed log: %s", logs)
	}
	if strings.Contains(logs.String(), "secret-bad-token") {
		t.Fatalf("reload error leaked token: %s", logs)
	}

	clock.Advance(time.Second)
	provider.items = []source.Item{
		{ExternalID: "4", URL: "https://example.test/job/4", Title: "Third Analyst"},
	}
	if err := r.fastPass(ctx, "alpha"); err != nil {
		t.Fatalf("repeated invalid reload fastPass: %v", err)
	}
	if got := strings.Count(logs.String(), `"event":"filter_reload_failed"`); got != 1 {
		t.Fatalf("filter_reload_failed count = %d, want 1 on unchanged failure: %s", got, logs)
	}
	if eventIDs := eventPostingIDs(t, cfg); len(eventIDs) != 3 || eventIDs[2] != "alpha:4" {
		t.Fatalf("events after repeated failure = %v, want alpha:4 emitted under old matcher", eventIDs)
	}

	if err := os.Remove(filterPath); err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Second)
	provider.items = []source.Item{
		{ExternalID: "5", URL: "https://example.test/job/5", Title: "Fourth Analyst"},
	}
	if err := r.fastPass(ctx, "alpha"); err != nil {
		t.Fatalf("missing filter fastPass: %v", err)
	}
	if eventIDs := eventPostingIDs(t, cfg); len(eventIDs) != 4 || eventIDs[3] != "alpha:5" {
		t.Fatalf("events after missing filter = %v, want alpha:5 emitted under old matcher", eventIDs)
	}
	if got := strings.Count(logs.String(), `"event":"filter_reload_failed"`); got < 2 {
		t.Fatalf("missing failure log for missing file: %s", logs)
	}

	replaceFilterFile(t, filterPath, "include:\n  - { field: title, containing: [engineer] }\n")
	clock.Advance(time.Second)
	provider.items = []source.Item{
		{ExternalID: "6", URL: "https://example.test/job/6", Title: "Engineer"},
	}
	if err := r.fastPass(ctx, "alpha"); err != nil {
		t.Fatalf("recovered filter fastPass: %v", err)
	}
	if eventIDs := eventPostingIDs(t, cfg); len(eventIDs) != 5 || eventIDs[4] != "alpha:6" {
		t.Fatalf("events after recovered filter = %v, want alpha:6", eventIDs)
	}
	if !strings.Contains(logs.String(), `"event":"filter_reloaded"`) {
		t.Fatalf("missing filter_reloaded after recovery: %s", logs)
	}
}

func TestFilterReloadEmptyWarns(t *testing.T) {
	clock := newFakeClock()
	filterPath := filepath.Join(t.TempDir(), "filter.yaml")
	replaceFilterFile(t, filterPath, "exclude:\n  - { field: title, containing: [manager] }\n")
	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("alpha")
	cfg.Polling.BackfillEmit = true
	cfg.FilterFile = filterPath
	provider := &fakeProvider{items: []source.Item{
		{ExternalID: "1", URL: "https://example.test/job/1", Title: "Manager"},
	}}
	providers := map[string]source.Provider{"alpha": provider}
	r, logs := newFilterReloadRunner(t, cfg, providers, clock)
	ctx := context.Background()
	if err := r.fastPass(ctx, "alpha"); err != nil {
		t.Fatalf("first fastPass: %v", err)
	}
	if eventIDs := eventPostingIDs(t, cfg); len(eventIDs) != 0 {
		t.Fatalf("events = %v, want none", eventIDs)
	}

	replaceFilterFile(t, filterPath, "{}\n")
	clock.Advance(time.Second)
	provider.items = []source.Item{
		{ExternalID: "2", URL: "https://example.test/job/2", Title: "Manager"},
	}
	if err := r.fastPass(ctx, "alpha"); err != nil {
		t.Fatalf("empty filter fastPass: %v", err)
	}
	if eventIDs := eventPostingIDs(t, cfg); len(eventIDs) != 1 || eventIDs[0] != "alpha:2" {
		t.Fatalf("events after empty reload = %v, want [alpha:2]", eventIDs)
	}
	parsed := parseLogs(t, logs.String())
	foundReloaded, foundEmpty := false, false
	for _, l := range parsed {
		switch l["event"] {
		case "filter_reloaded":
			foundReloaded = true
		case "filter_empty":
			foundEmpty = true
			if l["level"] != "warn" {
				t.Fatalf("filter_empty level = %v, want warn", l["level"])
			}
		}
	}
	if !foundReloaded || !foundEmpty {
		t.Fatalf("missing reload logs: reloaded=%v empty=%v logs=%s", foundReloaded, foundEmpty, logs)
	}
	st := readStateFile(t, cfg)
	if st.Seen["alpha:1"].DeliveryStatus != state.StatusFiltered {
		t.Fatalf("previously filtered entry changed: %+v", st.Seen["alpha:1"])
	}
}

func eventPostingIDs(t *testing.T, cfg config.Config) []string {
	t.Helper()
	events := readInboxEvents(t, cfg)
	ids := make([]string, 0, len(events))
	for _, e := range events {
		ids = append(ids, e.Posting.ID)
	}
	sort.Strings(ids)
	return ids
}
