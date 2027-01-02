package daemon

import (
	"context"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"jobscollector/internal/config"
	"jobscollector/internal/event"
	"jobscollector/internal/proximity"
	"jobscollector/internal/source"
	"jobscollector/internal/state"
)

// townProvider returns postings located in the Ontario town their title names.
func townProvider(towns ...string) *fakeProvider {
	p := &fakeProvider{}
	for i, town := range towns {
		id := string(rune('1' + i))
		p.items = append(p.items, source.Item{ExternalID: id, URL: "https://example.test/job/" + id, Title: town})
	}
	p.enrichFunc = func(item source.Item) (event.Job, error) {
		j := p.job(item, item.URL)
		j.Locations = []event.Location{{Text: item.Title + ", ON", City: new(item.Title), Region: new("ON"), Country: new("CA")}}
		return j, nil
	}
	return p
}

func TestDistanceFilterEmitsNearbyPosting(t *testing.T) {
	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("alpha")
	cfg.Polling.BackfillEmit = true
	cfg.Home = proximity.Settings{Lat: new(45.4112), Lon: new(-75.6981), Country: "CA", Region: "ON"}
	cfg.Filter = config.FilterConfig{Include: []config.FilterCondition{{Field: config.FilterFieldDistance, Within: new(100)}}}
	seedState(t, cfg, nil)

	// Gatineau is a few kilometres away but outside the home province.
	towns := townProvider("Brockville", "Toronto", "Gatineau")
	ontario := towns.enrichFunc
	towns.enrichFunc = func(item source.Item) (event.Job, error) {
		j, err := ontario(item)
		if item.Title == "Gatineau" {
			j.Locations[0].Region = new("QC")
		}
		return j, err
	}
	providers := map[string]source.Provider{"alpha": towns}
	runProvidersCycle(t, cfg, providers, true, false, newFakeClock())

	files := spoolFiles(t, cfg)
	if len(files) != 1 {
		t.Fatalf("spool files = %v, want one", files)
	}
	events := readSpoolEvents(t, cfg)
	e := events[0]
	if e.Job.Title != "Brockville" || e.Remote != nil || e.DistanceKM == nil || math.Abs(*e.DistanceKM-91.2) > 0.3 {
		t.Fatalf("event = %+v", e)
	}
	st := readStateFile(t, cfg)
	for _, id := range []string{"alpha:2", "alpha:3"} {
		if st.Seen[id].DeliveryStatus != state.StatusFiltered {
			t.Fatalf("%s seen = %+v", id, st.Seen[id])
		}
	}
}

func TestReloadDistanceFilterWithoutHomeKeepsPrevious(t *testing.T) {
	filterPath := filepath.Join(t.TempDir(), "filter.yaml")
	replaceFilterFile(t, filterPath, "include:\n  - { field: title, containing: [Brockville] }\n")
	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("alpha")
	cfg.Polling.BackfillEmit = true
	cfg.FilterFile = filterPath
	cfg.Delivery.Hook.Cmd = nil
	providers := map[string]source.Provider{"alpha": townProvider("Brockville", "Toronto")}
	r, logs := newFilterReloadRunner(t, cfg, providers, newFakeClock())

	replaceFilterFile(t, filterPath, "include:\n  - { field: distance, within: 5000 }\n")
	if err := r.fastPass(context.Background(), "alpha"); err != nil {
		t.Fatal(err)
	}
	if ids := eventPostingIDs(t, cfg); len(ids) != 1 || ids[0] != "1" {
		t.Fatalf("events = %v, want [1]", ids)
	}
	if !strings.Contains(logs.String(), `"event":"filter_reload_failed"`) ||
		!strings.Contains(logs.String(), `filter field \"distance\" requires home`) {
		t.Fatalf("logs = %s", logs)
	}

	if _, _, err := newRunnerFilter(cfg); err == nil || err.Error() != `filter field "distance" requires home` {
		t.Fatalf("startup error = %v", err)
	}
}
