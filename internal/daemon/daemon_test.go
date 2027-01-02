package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"jobscollector/internal/config"
	"jobscollector/internal/event"
	"jobscollector/internal/registry"
	"jobscollector/internal/source"
	"jobscollector/internal/state"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 12, 29, 21, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func run(ctx context.Context, cfg config.Config, once, full bool, stderr io.Writer, now func() time.Time) error {
	providers, err := registry.Build(cfg)
	if err != nil {
		return err
	}
	return runWithProviders(ctx, cfg, providers, once, full, stderr, now)
}

func runWithProviders(ctx context.Context, cfg config.Config, providers map[string]source.Provider, once, full bool, stderr io.Writer, now func() time.Time) error {
	return runWithProvidersSink(ctx, cfg, providers, once, full, stderr, now, defaultPublisherFactory)
}

func runWithProvidersSink(ctx context.Context, cfg config.Config, providers map[string]source.Provider, once, full bool, stderr io.Writer, now func() time.Time, sinkFactory publisherFactory) error {
	return runWithProvidersSinkTarget(ctx, cfg, providers, RunOptions{Once: once, Full: full}, stderr, now, sinkFactory, nil)
}

type testSlice struct {
	Name           string              `json:"name"`
	Keywords       string              `json:"keywords,omitempty"`
	SelectedFields map[string][]string `json:"selected_fields,omitempty"`
}

type testRBCOptions struct {
	BaseURL string      `json:"base_url"`
	Slices  []testSlice `json:"slices"`
}

func testConfig(t *testing.T, baseURL string, slices ...testSlice) config.Config {
	t.Helper()
	root := t.TempDir()
	options, err := json.Marshal(testRBCOptions{BaseURL: baseURL, Slices: slices})
	if err != nil {
		t.Fatal(err)
	}
	return config.Config{
		Paths: config.PathsConfig{
			StateDir: filepath.Join(root, "state"),
			SpoolDir: filepath.Join(root, "spool"),
		},
		Polling: config.PollingConfig{
			FastIntervalSeconds: 45,
			FullIntervalSeconds: 3600,
		},
		HTTP: config.HTTPConfig{
			UserAgent:             "TestBrowser/1.0",
			RequestTimeoutSeconds: 5,
			MaxRetries:            2,
			DetailMinIntervalMS:   0,
		},
		Delivery: config.DeliveryConfig{
			Mode:                  config.DefaultDeliveryMode,
			MaxAgeSeconds:         config.DefaultDeliveryMaxAgeSeconds,
			EventRetentionSeconds: config.DefaultEventRetentionSeconds,
			Outbox: config.OutboxConfig{
				MaxEvents: config.DefaultOutboxMaxEvents,
				MaxBytes:  config.DefaultOutboxMaxBytes,
			},
			Hook: config.HookConfig{
				TimeoutSeconds: 5,
				Cmd:            []string{"/bin/true"},
			},
			NATS: config.NATSConfig{
				Stream:                config.DefaultNatsStream,
				SubjectPrefix:         config.DefaultNatsSubjectPrefix,
				PublishTimeoutSeconds: config.DefaultNatsPublishTimeoutSecs,
			},
		},
		Sources: []config.SourceConfig{{
			ID:      "rbc",
			Type:    "rbc",
			Options: options,
		}},
	}
}

func setSlices(t *testing.T, cfg *config.Config, baseURL string, slices ...testSlice) {
	t.Helper()
	options, err := json.Marshal(testRBCOptions{BaseURL: baseURL, Slices: slices})
	if err != nil {
		t.Fatal(err)
	}
	cfg.Sources[0].Options = options
}

func writeScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0755); err != nil {
		t.Fatal(err)
	}
	return p
}

func makeHookScripts(t *testing.T) (hookScript, alertScript, hookLog, alertLog string) {
	t.Helper()
	dir := t.TempDir()
	hookLog = filepath.Join(dir, "hook.log")
	alertLog = filepath.Join(dir, "alert.log")
	t.Setenv("HOOK_LOG", hookLog)
	t.Setenv("ALERT_LOG", alertLog)
	hookScript = writeScript(t, dir, "hook.sh",
		"printf '%s\\t%s\\t%s\\n' \"$1\" \"$2\" \"$3\" >> \"$HOOK_LOG\"\n")
	alertScript = writeScript(t, dir, "alert.sh",
		"printf '%s\\t%s\\n' \"$1\" \"$2\" >> \"$ALERT_LOG\"\n")
	return
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	return strings.Split(strings.TrimRight(string(data), "\n"), "\n")
}

type hookCall struct {
	EventID string
	Path    string
	SHA256  string
}

func readHookCalls(t *testing.T, path string) []hookCall {
	t.Helper()
	lines := readLines(t, path)
	out := make([]hookCall, 0, len(lines))
	for _, line := range lines {
		parts := strings.Split(line, "\t")
		if len(parts) != 3 {
			t.Fatalf("bad hook line %q", line)
		}
		out = append(out, hookCall{EventID: parts[0], Path: parts[1], SHA256: parts[2]})
	}
	return out
}

type alertCall struct {
	Kind    string
	Message string
}

func readAlertCalls(t *testing.T, path string) []alertCall {
	t.Helper()
	lines := readLines(t, path)
	out := make([]alertCall, 0, len(lines))
	for _, line := range lines {
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) != 2 {
			t.Fatalf("bad alert line %q", line)
		}
		out = append(out, alertCall{Kind: parts[0], Message: parts[1]})
	}
	return out
}

func parseLogs(t *testing.T, s string) []map[string]any {
	t.Helper()
	if strings.TrimSpace(s) == "" {
		return nil
	}
	lines := strings.Split(strings.TrimSpace(s), "\n")
	out := make([]map[string]any, 0, len(lines))
	for _, line := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("bad log line %q: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}

func findAnomaly(logs []map[string]any, kind string) map[string]any {
	for _, m := range logs {
		if m["event"] == "anomaly" && m["kind"] == kind {
			return m
		}
	}
	return nil
}

func runCycle(t *testing.T, cfg config.Config, once, full bool, clock *fakeClock) string {
	t.Helper()
	var buf bytes.Buffer
	if err := run(context.Background(), cfg, once, full, &buf, clock.Now); err != nil {
		t.Fatalf("run(once=%v full=%v): %v", once, full, err)
	}
	return buf.String()
}

func runProvidersCycle(t *testing.T, cfg config.Config, providers map[string]source.Provider, once, full bool, clock *fakeClock) string {
	t.Helper()
	var buf bytes.Buffer
	if err := runWithProviders(context.Background(), cfg, providers, once, full, &buf, clock.Now); err != nil {
		t.Fatalf("runWithProviders(once=%v full=%v): %v", once, full, err)
	}
	return buf.String()
}

func seedState(t *testing.T, cfg config.Config, fn func(*state.State)) {
	t.Helper()
	st, err := state.Open(cfg.Paths.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if st.State().Meta.Providers == nil {
		st.State().Meta.Providers = map[string]state.ProviderMeta{}
	}
	for _, sc := range cfg.Sources {
		st.State().Meta.Providers[sc.ID] = state.ProviderMeta{BackfillDone: true}
	}
	if fn != nil {
		fn(st.State())
	}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
}

func readStateFile(t *testing.T, cfg config.Config) *state.State {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(cfg.Paths.StateDir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var st state.State
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatal(err)
	}
	return &st
}

func spoolFiles(t *testing.T, cfg config.Config) []string {
	t.Helper()
	entries, err := os.ReadDir(cfg.Paths.SpoolDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, filepath.Join(cfg.Paths.SpoolDir, e.Name()))
	}
	return out
}

func baselineEntry(postingID, nowStr string) state.SeenEntry {
	return state.SeenEntry{
		FirstSeenAt:    nowStr,
		Discovery:      "sitemap",
		DetailComplete: true,
		DeliveryStatus: state.StatusDelivered,
		LastSeenAt:     nowStr,
	}
}

type fakeWidgetsBody struct {
	Keywords       string              `json:"keywords"`
	SelectedFields map[string][]string `json:"selected_fields"`
	From           int                 `json:"from"`
	Size           int                 `json:"size"`
}

func decodeWidgetsBody(t *testing.T, r *http.Request) fakeWidgetsBody {
	t.Helper()
	var b fakeWidgetsBody
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatalf("widgets body: %v (%s)", err, raw)
	}
	return b
}

type fakeWidgetJob struct {
	ReqID            string `json:"reqId"`
	JobID            string `json:"jobId"`
	Title            string `json:"title"`
	Location         string `json:"location"`
	CityStateCountry string `json:"cityStateCountry"`
	PostedDate       string `json:"postedDate"`
	JobSeqNo         string `json:"jobSeqNo"`
}

func makeWidgetJob(reqID, title, location, postedDate string) fakeWidgetJob {
	digits := strings.TrimPrefix(reqID, "R-")
	return fakeWidgetJob{
		ReqID:            reqID,
		JobID:            reqID,
		Title:            title,
		Location:         location,
		CityStateCountry: location,
		PostedDate:       postedDate,
		JobSeqNo:         "RBCAA0088R" + digits + "EXTERNALENCA",
	}
}

func writeWidgetsResponse(w http.ResponseWriter, totalHits int, jobs []fakeWidgetJob) {
	if jobs == nil {
		jobs = []fakeWidgetJob{}
	}
	body, _ := json.Marshal(map[string]any{
		"refineSearch": map[string]any{
			"status":    200,
			"totalHits": totalHits,
			"data":      map[string]any{"jobs": jobs},
		},
	})
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

func writeSitemapIndex(w http.ResponseWriter, baseURL string, paths []string) {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">`)
	for _, p := range paths {
		fmt.Fprintf(&b, `<sitemap><loc>%s%s</loc></sitemap>`, baseURL, p)
	}
	b.WriteString(`</sitemapindex>`)
	w.Header().Set("Content-Type", "application/xml")
	_, _ = w.Write([]byte(b.String()))
}

func writeSitemapURLs(w http.ResponseWriter, baseURL string, reqIDs []string) {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">`)
	fmt.Fprintf(&b, `<url><loc>%s/ca/en/technology-operations</loc></url>`, baseURL)
	for _, reqID := range reqIDs {
		digits := strings.TrimPrefix(reqID, "R-")
		seq := "RBCAA0088R" + digits + "EXTERNALENCA"
		fmt.Fprintf(&b, `<url><loc>%s/ca/en/job/%s/Job-%s</loc></url>`, baseURL, seq, digits)
	}
	b.WriteString(`</urlset>`)
	w.Header().Set("Content-Type", "application/xml")
	_, _ = w.Write([]byte(b.String()))
}

func detailHTMLFor(reqID, title, location, postedDate, postingEndDate string, track []string, description string) string {
	job := map[string]any{
		"reqId":            reqID,
		"jobId":            reqID,
		"title":            title,
		"location":         location,
		"cityStateCountry": location,
		"postedDate":       postedDate,
		"postingEndDate":   postingEndDate,
		"postedDateTrack":  track,
		"description":      description,
	}
	ddo := map[string]any{
		"jobDetail": map[string]any{
			"status": 200,
			"data":   map[string]any{"job": job},
		},
	}
	b, _ := json.Marshal(ddo)
	return `<html><script>var phApp = phApp || {}; phApp.ddo = ` + string(b) + `; phApp.experimentData = {};</script></html>`
}

func defaultDetailHTML(reqID string) string {
	return detailHTMLFor(
		reqID,
		"Director, Transaction Services",
		"TORONTO, Ontario, Canada",
		"2026-12-01T00:00:00.000+0000",
		"2027-01-31",
		[]string{"2026-09-09T00:00:00.000Z", "2026-12-01T00:00:00.000+0000"},
		"<div><p>Job Description</p><p>Line&nbsp;one<br/>Line &amp; two</p></div>",
	)
}

func detailReqID(path string) string {
	rest := strings.TrimPrefix(path, "/ca/en/job/")
	parts := strings.Split(rest, "/")
	if len(parts) == 0 {
		return ""
	}
	return parts[0]
}

func hasAlert(calls []alertCall, kind string) bool {
	for _, c := range calls {
		if c.Kind == kind {
			return true
		}
	}
	return false
}

func TestBackfillSeedsBaseline(t *testing.T) {
	clock := newFakeClock()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sitemap_index.xml":
			writeSitemapIndex(w, srv.URL, []string{"/ca/en/sitemap1.xml"})
		case "/ca/en/sitemap1.xml":
			writeSitemapURLs(w, srv.URL, []string{"R-0000195394", "R-0000122857", "R-0000187024"})
		case "/widgets":
			b := decodeWidgetsBody(t, r)
			jobs := []fakeWidgetJob{
				makeWidgetJob("R-0000195394", "Director", "TORONTO, Ontario, Canada", "2026-12-01T00:00:00.000+0000"),
				makeWidgetJob("R-0000122857", "Banking Advisor", "OTTAWA, Ontario, Canada", "2026-05-01T00:00:00.000+0000"),
				makeWidgetJob("R-0000187024", "Data Scientist", "TORONTO, Ontario, Canada", "2026-11-24T00:00:00.000+0000"),
			}
			if b.Size == 1 {
				writeWidgetsResponse(w, 3, nil)
			} else {
				writeWidgetsResponse(w, 3, jobs)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := testConfig(t, srv.URL)
	hookScript, alertScript, hookLog, alertLog := makeHookScripts(t)
	cfg.Delivery.Hook.Cmd = []string{hookScript}
	cfg.Notifications.AlertCmd = []string{alertScript}
	setSlices(t, &cfg, srv.URL, testSlice{Name: "ottawa-gatineau", SelectedFields: map[string][]string{"city": {"OTTAWA", "GATINEAU"}}})

	logs := runCycle(t, cfg, true, true, clock)
	st := readStateFile(t, cfg)
	pm := st.Meta.Providers["rbc"]
	if !pm.BackfillDone || pm.LastFullAt == "" {
		t.Fatalf("provider meta = %+v", pm)
	}
	if len(st.Seen) != 3 {
		t.Fatalf("seen count = %d, want 3", len(st.Seen))
	}
	for id, e := range st.Seen {
		if !strings.HasPrefix(id, "rbc:") || e.EventID != "" || e.DetectedAt != "" || e.Discovery != "sitemap" || !e.DetailComplete || e.DeliveryStatus != state.StatusDelivered || e.FirstSeenAt == "" || e.LastSeenAt == "" {
			t.Errorf("baseline entry %s = %+v", id, e)
		}
	}
	if files := spoolFiles(t, cfg); len(files) != 0 {
		t.Fatalf("spool should be empty, got %v", files)
	}
	if calls := readHookCalls(t, hookLog); len(calls) != 0 {
		t.Fatalf("hook should not run, got %v", calls)
	}
	if calls := readAlertCalls(t, alertLog); len(calls) != 0 {
		t.Fatalf("no alerts expected, got %v", calls)
	}
	foundFull := false
	for _, l := range parseLogs(t, logs) {
		if l["event"] == "anomaly" {
			t.Fatalf("unexpected anomaly: %v", l)
		}
		if l["event"] == "full_pass" {
			foundFull = true
			if l["source"] != "rbc" || l["discovery"] != "sitemap" || l["complete"] != true || l["backfill_done"] != true {
				t.Errorf("full_pass log = %v", l)
			}
			if l["sitemap_unique"] != float64(3) || l["widgets_total"] != float64(3) {
				t.Errorf("full_pass stats = %v", l)
			}
		}
	}
	if !foundFull {
		t.Fatalf("missing full_pass log: %s", logs)
	}
}

func TestFastPassEmitsOnce(t *testing.T) {
	t.Run("single slice and rerun", func(t *testing.T) {
		clock := newFakeClock()
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/widgets":
				_ = decodeWidgetsBody(t, r)
				writeWidgetsResponse(w, 1, []fakeWidgetJob{
					makeWidgetJob("R-0000195394", "Director, Transaction Services", "TORONTO, Ontario, Canada", "2026-12-01T00:00:00.000+0000"),
				})
			case "/ca/en/job/R-0000195394/Director-Transaction-Services":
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
		hookScript, alertScript, hookLog, alertLog := makeHookScripts(t)
		cfg.Delivery.Hook.Cmd = []string{hookScript}
		cfg.Notifications.AlertCmd = []string{alertScript}
		setSlices(t, &cfg, srv.URL, testSlice{Name: "ottawa", SelectedFields: map[string][]string{"city": {"OTTAWA"}}})
		seedState(t, cfg, nil)

		logs := runCycle(t, cfg, true, false, clock)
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
		if e.EventID+".json" != filepath.Base(files[0]) {
			t.Fatalf("event id %q does not match file %q", e.EventID, files[0])
		}
		if e.Job.ObservedAt != formatTime(clock.Now()) {
			t.Fatalf("event envelope = %+v", e)
		}
		j := e.Job
		if j.ID != rbcJobID(t, srv.URL, "R-0000195394") ||
			j.URL != srv.URL+"/ca/en/job/R-0000195394/Director-Transaction-Services" ||
			*j.Company.Name != "RBC" || j.Title != "Director, Transaction Services" ||
			len(j.Locations) != 1 || j.Locations[0].Text != "TORONTO, Ontario, Canada" || *j.Locations[0].City != "Toronto" ||
			*j.PostedOn != "2026-12-01" || *j.ClosesOn != "2027-01-31" ||
			*j.Description != "Job Description" || !j.DescriptionComplete || j.Status != event.StatusOpen {
			t.Fatalf("job = %+v", j)
		}
		calls := readHookCalls(t, hookLog)
		if len(calls) != 1 {
			t.Fatalf("hook calls = %v", calls)
		}
		if calls[0].EventID != e.EventID || calls[0].Path != files[0] || calls[0].SHA256 != sha256Hex(data) {
			t.Fatalf("hook args = %+v, want event=%s path=%s sha=%s", calls[0], e.EventID, files[0], sha256Hex(data))
		}
		st := readStateFile(t, cfg)
		se := st.Seen["rbc:R-0000195394"]
		if se.Discovery != "widgets" || se.EventID != e.EventID || !se.DetailComplete || se.DeliveryStatus != state.StatusDelivered || len(st.PendingDelivery) != 0 {
			t.Fatalf("state = %+v pending=%v", se, st.PendingDelivery)
		}
		if findAnomaly(parseLogs(t, logs), "widgets_failed") != nil {
			t.Fatal("unexpected anomaly")
		}

		clock.Advance(time.Second)
		runCycle(t, cfg, true, false, clock)
		if got := len(spoolFiles(t, cfg)); got != 1 {
			t.Fatalf("spool after rerun = %d", got)
		}
		if got := len(readHookCalls(t, hookLog)); got != 1 {
			t.Fatalf("hook after rerun = %d", got)
		}
		if got := len(readAlertCalls(t, alertLog)); got != 0 {
			t.Fatalf("alerts after rerun = %d", got)
		}
	})

	t.Run("two slices same new reqId emit once", func(t *testing.T) {
		clock := newFakeClock()
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/widgets":
				_ = decodeWidgetsBody(t, r)
				writeWidgetsResponse(w, 1, []fakeWidgetJob{
					makeWidgetJob("R-0000195394", "Director, Transaction Services", "TORONTO, Ontario, Canada", "2026-12-01T00:00:00.000+0000"),
				})
			case strings.HasPrefix(r.URL.Path, "/ca/en/job/"):
				_, _ = w.Write([]byte(defaultDetailHTML(detailReqID(r.URL.Path))))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		cfg := testConfig(t, srv.URL)
		hookScript, _, hookLog, _ := makeHookScripts(t)
		cfg.Delivery.Hook.Cmd = []string{hookScript}
		setSlices(t, &cfg, srv.URL,
			testSlice{Name: "slice-a", Keywords: "advisor"},
			testSlice{Name: "slice-b", Keywords: "banking"},
		)
		seedState(t, cfg, nil)
		runCycle(t, cfg, true, false, clock)
		if got := len(spoolFiles(t, cfg)); got != 1 {
			t.Fatalf("spool files = %d, want 1", got)
		}
		if got := len(readHookCalls(t, hookLog)); got != 1 {
			t.Fatalf("hook calls = %d, want 1", got)
		}
		st := readStateFile(t, cfg)
		if len(st.Seen) != 1 {
			t.Fatalf("seen count = %d", len(st.Seen))
		}
	})
}

func TestSitemapDiscoversNew(t *testing.T) {
	clock := newFakeClock()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/sitemap_index.xml":
			writeSitemapIndex(w, srv.URL, []string{"/ca/en/sitemap1.xml"})
		case r.URL.Path == "/ca/en/sitemap1.xml":
			writeSitemapURLs(w, srv.URL, []string{"R-0000187024", "R-0000122857", "R-0000195394"})
		case r.URL.Path == "/widgets":
			_ = decodeWidgetsBody(t, r)
			writeWidgetsResponse(w, 3, nil)
		case strings.HasPrefix(r.URL.Path, "/ca/en/job/"):
			_, _ = w.Write([]byte(defaultDetailHTML(detailReqID(r.URL.Path))))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := testConfig(t, srv.URL)
	hookScript, _, hookLog, _ := makeHookScripts(t)
	cfg.Delivery.Hook.Cmd = []string{hookScript}
	nowStr := formatTime(clock.Now())
	seedState(t, cfg, func(st *state.State) {
		st.Seen["rbc:R-0000187024"] = baselineEntry("R-0000187024", nowStr)
		st.Seen["rbc:R-0000122857"] = baselineEntry("R-0000122857", nowStr)
	})

	runCycle(t, cfg, true, true, clock)
	files := spoolFiles(t, cfg)
	if len(files) != 1 {
		t.Fatalf("spool files = %v", files)
	}
	data, _ := os.ReadFile(files[0])
	var e event.Event
	if err := json.Unmarshal(data, &e); err != nil {
		t.Fatal(err)
	}
	j := e.Job
	if j.Source.PostingID != "R-0000195394" || j.Source.Provider != "phenom" ||
		j.Title != "Director, Transaction Services" ||
		len(j.Locations) != 1 || j.Locations[0].Text != "TORONTO, Ontario, Canada" ||
		*j.PostedOn != "2026-12-01" || *j.ClosesOn != "2027-01-31" ||
		*j.Description != "Job Description\n\nLine one\nLine & two" || !j.DescriptionComplete {
		t.Fatalf("job = %+v", j)
	}
	st := readStateFile(t, cfg)
	se := st.Seen["rbc:R-0000195394"]
	if se.Discovery != "sitemap" || se.EventID != e.EventID || !se.DetailComplete || se.DeliveryStatus != state.StatusDelivered {
		t.Fatalf("state entry = %+v", se)
	}
	if len(readHookCalls(t, hookLog)) != 1 {
		t.Fatalf("hook calls = %v", readHookCalls(t, hookLog))
	}

	clock.Advance(time.Hour)
	runCycle(t, cfg, true, true, clock)
	if got := len(spoolFiles(t, cfg)); got != 1 {
		t.Fatalf("spool after rerun = %d", got)
	}
	if got := len(readHookCalls(t, hookLog)); got != 1 {
		t.Fatalf("hook after rerun = %d", got)
	}
}

func TestCountMismatchAlert(t *testing.T) {
	clock := newFakeClock()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/sitemap_index.xml":
			writeSitemapIndex(w, srv.URL, []string{"/ca/en/sitemap1.xml"})
		case r.URL.Path == "/ca/en/sitemap1.xml":
			writeSitemapURLs(w, srv.URL, []string{"R-0000187024", "R-0000122857", "R-0000195394"})
		case r.URL.Path == "/widgets":
			_ = decodeWidgetsBody(t, r)
			writeWidgetsResponse(w, 4, nil)
		case strings.HasPrefix(r.URL.Path, "/ca/en/job/"):
			_, _ = w.Write([]byte(defaultDetailHTML(detailReqID(r.URL.Path))))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := testConfig(t, srv.URL)
	hookScript, alertScript, hookLog, alertLog := makeHookScripts(t)
	cfg.Delivery.Hook.Cmd = []string{hookScript}
	cfg.Notifications.AlertCmd = []string{alertScript}
	nowStr := formatTime(clock.Now())
	seedState(t, cfg, func(st *state.State) {
		st.Seen["rbc:R-0000187024"] = baselineEntry("R-0000187024", nowStr)
		st.Seen["rbc:R-0000122857"] = baselineEntry("R-0000122857", nowStr)
	})

	logs := runCycle(t, cfg, true, true, clock)
	anom := findAnomaly(parseLogs(t, logs), "count_mismatch")
	if anom == nil {
		t.Fatalf("missing count_mismatch log anomaly: %s", logs)
	}
	if anom["source"] != "rbc" {
		t.Fatalf("count_mismatch source = %v", anom["source"])
	}
	msg, _ := anom["message"].(string)
	if !strings.Contains(msg, "3") || !strings.Contains(msg, "4") {
		t.Fatalf("count_mismatch message = %q", msg)
	}
	calls := readAlertCalls(t, alertLog)
	if !hasAlert(calls, "count_mismatch") {
		t.Fatalf("alert log = %v", calls)
	}
	for _, c := range calls {
		if c.Kind == "count_mismatch" {
			if !strings.HasPrefix(c.Message, "[rbc] ") {
				t.Fatalf("alert message missing source prefix = %q", c.Message)
			}
			if !strings.Contains(c.Message, "3") || !strings.Contains(c.Message, "4") {
				t.Fatalf("alert message = %q", c.Message)
			}
		}
	}
	if got := len(spoolFiles(t, cfg)); got != 1 {
		t.Fatalf("unseen req should still emit, spool=%d", got)
	}
	if got := len(readHookCalls(t, hookLog)); got != 1 {
		t.Fatalf("hook calls = %d", got)
	}
}

func TestSitemapFailureAnomaly(t *testing.T) {
	clock := newFakeClock()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sitemap_index.xml":
			writeSitemapIndex(w, srv.URL, []string{"/ca/en/sitemap1.xml", "/ca/en/sitemap2.xml"})
		case "/ca/en/sitemap1.xml":
			writeSitemapURLs(w, srv.URL, []string{"R-0000187024", "R-0000122857"})
		case "/ca/en/sitemap2.xml":
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(500)
		case "/widgets":
			_ = decodeWidgetsBody(t, r)
			writeWidgetsResponse(w, 2, nil)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := testConfig(t, srv.URL)
	_, alertScript, _, alertLog := makeHookScripts(t)
	cfg.Notifications.AlertCmd = []string{alertScript}

	logs := runCycle(t, cfg, true, true, clock)
	if findAnomaly(parseLogs(t, logs), "sitemap_fetch_failed") == nil {
		t.Fatalf("missing sitemap_fetch_failed log: %s", logs)
	}
	if !hasAlert(readAlertCalls(t, alertLog), "sitemap_fetch_failed") {
		t.Fatalf("missing alert: %v", readAlertCalls(t, alertLog))
	}
	st := readStateFile(t, cfg)
	if st.Meta.Providers["rbc"].BackfillDone {
		t.Fatal("backfill_done must stay false on incomplete pass")
	}
	if len(st.Seen) != 2 {
		t.Fatalf("discovered postings should be seeded, seen=%v", st.Seen)
	}
	for id, e := range st.Seen {
		if !strings.HasPrefix(id, "rbc:") || e.EventID != "" || e.Discovery != "sitemap" || !e.DetailComplete || e.DeliveryStatus != state.StatusDelivered {
			t.Errorf("seeded entry %s = %+v", id, e)
		}
	}
	if len(spoolFiles(t, cfg)) != 0 {
		t.Fatal("spool should be empty")
	}
}

func TestWidgetsPageCap(t *testing.T) {
	clock := newFakeClock()
	var requests atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/widgets" {
			http.NotFound(w, r)
			return
		}
		requests.Add(1)
		_ = decodeWidgetsBody(t, r)
		jobs := make([]fakeWidgetJob, 0, 100)
		for range 100 {
			jobs = append(jobs, makeWidgetJob("R-0000000001", "Seen", "Loc", "2026-01-01T00:00:00.000+0000"))
		}
		writeWidgetsResponse(w, 5000, jobs)
	}))
	defer srv.Close()

	cfg := testConfig(t, srv.URL)
	_, alertScript, _, alertLog := makeHookScripts(t)
	cfg.Notifications.AlertCmd = []string{alertScript}
	setSlices(t, &cfg, srv.URL, testSlice{Name: "cap-slice", Keywords: "advisor"})
	nowStr := formatTime(clock.Now())
	seedState(t, cfg, func(st *state.State) {
		st.Seen["rbc:R-0000000001"] = baselineEntry("R-0000000001", nowStr)
	})

	logs := runCycle(t, cfg, true, false, clock)
	if got := requests.Load(); got != 20 {
		t.Fatalf("widgets requests = %d, want 20", got)
	}
	if findAnomaly(parseLogs(t, logs), "widgets_page_cap") == nil {
		t.Fatalf("missing widgets_page_cap log: %s", logs)
	}
	if !hasAlert(readAlertCalls(t, alertLog), "widgets_page_cap") {
		t.Fatalf("missing alert: %v", readAlertCalls(t, alertLog))
	}
	if len(spoolFiles(t, cfg)) != 0 {
		t.Fatal("spool should be empty")
	}
}

func TestWidgetsRetryAndFailure(t *testing.T) {
	clock := newFakeClock()
	var mu sync.Mutex
	counts := map[string]int{}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/widgets":
			b := decodeWidgetsBody(t, r)
			mu.Lock()
			counts[b.Keywords]++
			n := counts[b.Keywords]
			mu.Unlock()
			switch b.Keywords {
			case "forbidden":
				w.WriteHeader(403)
			case "flaky":
				if n == 1 {
					w.Header().Set("Retry-After", "0")
					w.WriteHeader(429)
					return
				}
				writeWidgetsResponse(w, 1, []fakeWidgetJob{
					makeWidgetJob("R-0000000001", "Seen", "Loc", "2026-01-01T00:00:00.000+0000"),
				})
			case "bad":
				w.WriteHeader(200)
				_, _ = w.Write([]byte(`{"refineSearch":{"status":500,"totalHits":0,"data":{"jobs":[]}}}`))
			case "good":
				writeWidgetsResponse(w, 1, []fakeWidgetJob{
					makeWidgetJob("R-0000195394", "Director, Transaction Services", "TORONTO, Ontario, Canada", "2026-12-01T00:00:00.000+0000"),
				})
			default:
				http.NotFound(w, r)
			}
		case strings.HasPrefix(r.URL.Path, "/ca/en/job/"):
			_, _ = w.Write([]byte(defaultDetailHTML(detailReqID(r.URL.Path))))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := testConfig(t, srv.URL)
	hookScript, alertScript, hookLog, alertLog := makeHookScripts(t)
	cfg.Delivery.Hook.Cmd = []string{hookScript}
	cfg.Notifications.AlertCmd = []string{alertScript}
	setSlices(t, &cfg, srv.URL,
		testSlice{Name: "forbidden-slice", Keywords: "forbidden"},
		testSlice{Name: "flaky-slice", Keywords: "flaky"},
		testSlice{Name: "bad-slice", Keywords: "bad"},
		testSlice{Name: "good-slice", Keywords: "good"},
	)
	nowStr := formatTime(clock.Now())
	seedState(t, cfg, func(st *state.State) {
		st.Seen["rbc:R-0000000001"] = baselineEntry("R-0000000001", nowStr)
	})

	logs := runCycle(t, cfg, true, false, clock)
	mu.Lock()
	gotCounts := map[string]int{}
	for k, v := range counts {
		gotCounts[k] = v
	}
	mu.Unlock()
	if gotCounts["forbidden"] != 1 || gotCounts["flaky"] != 2 || gotCounts["bad"] != 1 || gotCounts["good"] != 1 {
		t.Fatalf("request counts = %v", gotCounts)
	}
	parsed := parseLogs(t, logs)
	if findAnomaly(parsed, "widgets_failed") == nil {
		t.Fatalf("missing widgets_failed anomaly: %s", logs)
	}
	if findAnomaly(parsed, "widgets_bad_response") == nil {
		t.Fatalf("missing widgets_bad_response anomaly: %s", logs)
	}
	calls := readAlertCalls(t, alertLog)
	if !hasAlert(calls, "widgets_failed") || !hasAlert(calls, "widgets_bad_response") {
		t.Fatalf("alerts = %v", calls)
	}
	if got := len(spoolFiles(t, cfg)); got != 1 {
		t.Fatalf("good slice should emit, spool=%d", got)
	}
	if got := len(readHookCalls(t, hookLog)); got != 1 {
		t.Fatalf("hook calls = %d", got)
	}
}

func TestDetailFailureEmitsFinalDegradedEvent(t *testing.T) {
	clock := newFakeClock()
	var detailRequests atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/widgets":
			_ = decodeWidgetsBody(t, r)
			writeWidgetsResponse(w, 1, []fakeWidgetJob{
				makeWidgetJob("R-0000195394", "Director, Transaction Services", "TORONTO, Ontario, Canada", "2026-12-01T00:00:00.000+0000"),
			})
		case strings.HasPrefix(r.URL.Path, "/ca/en/job/"):
			detailRequests.Add(1)
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(500)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := testConfig(t, srv.URL)
	cfg.HTTP.MaxRetries = 0
	hookScript, _, hookLog, _ := makeHookScripts(t)
	cfg.Delivery.Hook.Cmd = []string{hookScript}
	setSlices(t, &cfg, srv.URL, testSlice{Name: "ottawa", Keywords: "advisor"})
	seedState(t, cfg, nil)

	runCycle(t, cfg, true, false, clock)
	files := spoolFiles(t, cfg)
	if len(files) != 1 {
		t.Fatalf("spool files = %v", files)
	}
	oldPath := files[0]
	oldBytes, err := os.ReadFile(oldPath)
	if err != nil {
		t.Fatal(err)
	}
	var oldEvent event.Event
	if err := json.Unmarshal(oldBytes, &oldEvent); err != nil {
		t.Fatal(err)
	}
	if oldEvent.Job.Source.PostingID != "R-0000195394" {
		t.Fatalf("detail failure envelope = %+v", oldEvent)
	}
	if detailRequests.Load() != 3 {
		t.Fatalf("detail requests = %d, want 3", detailRequests.Load())
	}
	if oldEvent.Job.Description != nil || oldEvent.Job.ClosesOn != nil || oldEvent.Job.DescriptionComplete || oldEvent.Job.Status != event.StatusUnknown {
		t.Fatalf("detail failure posting should be incomplete with nulls: %+v", oldEvent.Job)
	}
	if oldEvent.Job.Title != "Director, Transaction Services" ||
		len(oldEvent.Job.Locations) != 1 || oldEvent.Job.Locations[0].Text != "TORONTO, Ontario, Canada" ||
		oldEvent.Job.PostedOn == nil || *oldEvent.Job.PostedOn != "2026-12-01" {
		t.Fatalf("fallback fields = %+v", oldEvent.Job)
	}
	oldEventID := oldEvent.EventID
	st := readStateFile(t, cfg)
	se := st.Seen["rbc:R-0000195394"]
	if se.EventID != oldEventID || se.DetailComplete || se.DeliveryStatus != state.StatusDelivered {
		t.Fatalf("state after detail failure = %+v", se)
	}
	if len(st.PendingDelivery) != 0 {
		t.Fatalf("pending should be empty after hook delivery: %v", st.PendingDelivery)
	}
	calls := readHookCalls(t, hookLog)
	if len(calls) != 1 || calls[0].EventID != oldEventID || calls[0].SHA256 != sha256Hex(oldBytes) {
		t.Fatalf("hook calls = %v", calls)
	}

	clock.Advance(time.Second)
	runCycle(t, cfg, true, false, clock)
	files = spoolFiles(t, cfg)
	if len(files) != 1 {
		t.Fatalf("spool after rerun = %v", files)
	}
	thirdBytes, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(thirdBytes, oldBytes) {
		t.Fatal("rerun must not rewrite the finalized event")
	}
	if got := len(readHookCalls(t, hookLog)); got != 1 {
		t.Fatalf("rerun hook calls = %d, want 1", got)
	}
	if detailRequests.Load() != 3 {
		t.Fatalf("rerun retried detail enrichment: requests = %d", detailRequests.Load())
	}
}

func TestHookRetrySameEventID(t *testing.T) {
	clock := newFakeClock()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/widgets":
			_ = decodeWidgetsBody(t, r)
			writeWidgetsResponse(w, 1, []fakeWidgetJob{
				makeWidgetJob("R-0000195394", "Director, Transaction Services", "TORONTO, Ontario, Canada", "2026-12-01T00:00:00.000+0000"),
			})
		case strings.HasPrefix(r.URL.Path, "/ca/en/job/"):
			_, _ = w.Write([]byte(defaultDetailHTML(detailReqID(r.URL.Path))))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := testConfig(t, srv.URL)
	dir := t.TempDir()
	hookLog := filepath.Join(dir, "hook.log")
	t.Setenv("HOOK_LOG", hookLog)
	hookScript := writeScript(t, dir, "hook.sh",
		"printf '%s\\t%s\\t%s\\n' \"$1\" \"$2\" \"$3\" >> \"$HOOK_LOG\"\n"+
			"c=$(wc -l < \"$HOOK_LOG\" | tr -d ' ')\n"+
			"[ \"$c\" -ge 2 ] || exit 1\n")
	cfg.Delivery.Hook.Cmd = []string{hookScript}
	setSlices(t, &cfg, srv.URL, testSlice{Name: "ottawa", Keywords: "advisor"})
	seedState(t, cfg, nil)

	runCycle(t, cfg, true, false, clock)
	files := spoolFiles(t, cfg)
	if len(files) != 1 {
		t.Fatalf("spool files = %v", files)
	}
	eventPath := files[0]
	infoBefore, err := os.Stat(eventPath)
	if err != nil {
		t.Fatal(err)
	}
	inodeBefore := infoBefore.Sys().(*syscall.Stat_t).Ino

	calls := readHookCalls(t, hookLog)
	if len(calls) != 1 {
		t.Fatalf("hook calls = %v", calls)
	}
	st := readStateFile(t, cfg)
	if len(st.PendingDelivery) != 1 {
		t.Fatalf("pending = %v", st.PendingDelivery)
	}
	var pending state.PendingDelivery
	for _, p := range st.PendingDelivery {
		pending = p
	}
	if pending.PostingID != "rbc:R-0000195394" || pending.Sink != state.SinkSpool || pending.Attempts != 1 ||
		pending.NextTryAt != formatTime(clock.Now().Add(30*time.Second)) ||
		pending.ExpiresAt != formatTime(clock.Now().Add(24*time.Hour)) {
		t.Fatalf("pending after first failure = %+v", pending)
	}
	if st.Seen["rbc:R-0000195394"].DeliveryStatus != state.StatusPending {
		t.Fatalf("delivery status after hook failure = %q", st.Seen["rbc:R-0000195394"].DeliveryStatus)
	}

	clock.Advance(29 * time.Second)
	runCycle(t, cfg, true, false, clock)
	if got := len(readHookCalls(t, hookLog)); got != 1 {
		t.Fatalf("hook retried before backoff: %d", got)
	}
	st = readStateFile(t, cfg)
	if len(st.PendingDelivery) != 1 {
		t.Fatalf("pending cleared early: %v", st.PendingDelivery)
	}

	clock.Advance(2 * time.Second)
	logs := runCycle(t, cfg, true, false, clock)
	calls = readHookCalls(t, hookLog)
	if len(calls) != 2 {
		t.Fatalf("hook calls after retry = %v", calls)
	}
	if calls[1] != calls[0] {
		t.Fatalf("retry changed args: %+v vs %+v", calls[0], calls[1])
	}
	infoAfter, err := os.Stat(eventPath)
	if err != nil {
		t.Fatal(err)
	}
	if inodeAfter := infoAfter.Sys().(*syscall.Stat_t).Ino; inodeAfter != inodeBefore {
		t.Fatalf("event file was rewritten on retry (inode %d -> %d)", inodeBefore, inodeAfter)
	}
	st = readStateFile(t, cfg)
	if len(st.PendingDelivery) != 0 || st.Seen["rbc:R-0000195394"].DeliveryStatus != state.StatusDelivered {
		t.Fatalf("state after retry = pending=%v seen=%+v", st.PendingDelivery, st.Seen["rbc:R-0000195394"])
	}
	found := false
	for _, l := range parseLogs(t, logs) {
		if l["event"] == "hook_ok" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing hook_ok log: %s", logs)
	}
}

func TestPendingRecreatesMissingFile(t *testing.T) {
	clock := newFakeClock()
	cfg := testConfig(t, "https://jobs.rbc.com")
	hookScript, _, hookLog, _ := makeHookScripts(t)
	cfg.Delivery.Hook.Cmd = []string{hookScript}
	eventID := "5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43"
	// An event queued by a v3 daemon is delivered byte for byte after upgrade.
	payload := `{"event_id":"` + eventID + `","detected_at":"2026-12-29T21:00:00.000Z","source":"rbc","posting":{"id":"rbc:R-0000195394","url":"https://jobs.rbc.com/ca/en/job/R-0000195394/Job","canonical_url":"https://jobs.rbc.com/ca/en/job/R-0000195394/Job","apply_url":null,"company":"RBC","title":"Title","locations":[{"label":"Loc","city":null,"region":null,"country":null}],"work_mode":null,"posted_at":null,"closes_at":null,"description_text":null,"extra":{},"detail_complete":true}}` + "\n"
	sum := sha256Hex([]byte(payload))
	nowStr := formatTime(clock.Now())
	eventPath := filepath.Join(cfg.Paths.SpoolDir, eventID+".json")
	seedState(t, cfg, func(st *state.State) {
		st.Seen["rbc:R-0000195394"] = state.SeenEntry{
			FirstSeenAt:    nowStr,
			DetectedAt:     nowStr,
			Discovery:      "widgets",
			EventID:        eventID,
			DetailComplete: true,
			DeliveryStatus: state.StatusPending,
			LastSeenAt:     nowStr,
		}
		st.PendingDelivery[eventID] = state.PendingDelivery{
			PostingID: "rbc:R-0000195394",
			Path:      eventPath,
			SHA256:    sum,
			Sink:      state.SinkSpool,
			Attempts:  0,
			NextTryAt: nowStr,
			ExpiresAt: formatTime(clock.Now().Add(24 * time.Hour)),
			Event:     payload,
		}
	})
	if _, err := os.Stat(eventPath); !os.IsNotExist(err) {
		t.Fatalf("test setup: event file should be missing, err=%v", err)
	}

	runCycle(t, cfg, true, false, clock)
	data, err := os.ReadFile(eventPath)
	if err != nil {
		t.Fatalf("event file not recreated: %v", err)
	}
	if string(data) != payload {
		t.Fatalf("recreated payload = %q", data)
	}
	calls := readHookCalls(t, hookLog)
	if len(calls) != 1 || calls[0].EventID != eventID || calls[0].Path != eventPath || calls[0].SHA256 != sum {
		t.Fatalf("hook calls = %v", calls)
	}
	st := readStateFile(t, cfg)
	if len(st.PendingDelivery) != 0 || st.Seen["rbc:R-0000195394"].DeliveryStatus != state.StatusDelivered {
		t.Fatalf("state after recreate = pending=%v seen=%+v", st.PendingDelivery, st.Seen["rbc:R-0000195394"])
	}
}

func TestCorruptStateFatal(t *testing.T) {
	cfg := testConfig(t, "https://jobs.rbc.com")
	if err := os.MkdirAll(cfg.Paths.StateDir, 0750); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(cfg.Paths.StateDir, "state.json")
	body := []byte("{not valid json")
	if err := os.WriteFile(p, body, 0640); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), cfg, RunOptions{Once: true}, io.Discard); err == nil {
		t.Fatal("Run should fail on corrupt state")
	}
	got, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("corrupt state modified: %q", got)
	}
}

func TestNoWritesOutsideStateAndSpool(t *testing.T) {
	root := t.TempDir()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/widgets":
			_ = decodeWidgetsBody(t, r)
			writeWidgetsResponse(w, 1, []fakeWidgetJob{
				makeWidgetJob("R-0000195394", "Director, Transaction Services", "TORONTO, Ontario, Canada", "2026-12-01T00:00:00.000+0000"),
			})
		case strings.HasPrefix(r.URL.Path, "/ca/en/job/"):
			_, _ = w.Write([]byte(defaultDetailHTML(detailReqID(r.URL.Path))))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := testConfig(t, srv.URL)
	cfg.Paths.StateDir = filepath.Join(root, "state")
	cfg.Paths.SpoolDir = filepath.Join(root, "spool")
	hookScript, _, _, _ := makeHookScripts(t)
	cfg.Delivery.Hook.Cmd = []string{hookScript}
	setSlices(t, &cfg, srv.URL, testSlice{Name: "ottawa", Keywords: "advisor"})
	seedState(t, cfg, nil)

	runCycle(t, cfg, true, false, newFakeClock())
	allowed := map[string]bool{
		"state":            true,
		"state/lock":       true,
		"state/state.json": true,
		"spool":            true,
	}
	var found []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, "spool/") && strings.HasSuffix(rel, ".json") && !strings.Contains(rel, ".tmp") {
			found = append(found, "spool/*.json")
			return nil
		}
		if allowed[rel] {
			found = append(found, rel)
			return nil
		}
		return fmt.Errorf("unexpected path created/modified: %s", rel)
	})
	if err != nil {
		t.Fatal(err)
	}
	spoolCount := 0
	for _, f := range found {
		if f == "spool/*.json" {
			spoolCount++
		}
	}
	if spoolCount != 1 {
		t.Fatalf("spool files found = %d (%v)", spoolCount, found)
	}
}

func TestConfigExampleValid(t *testing.T) {
	cfg, err := config.Load("../../etc/config.yaml")
	if err != nil {
		t.Fatalf("etc/config.yaml invalid: %v", err)
	}
	if cfg.Paths.StateDir != "/var/lib/jobs-collector" || cfg.Paths.SpoolDir != "/var/lib/jobs-collector/spool" ||
		cfg.Delivery.Mode != "nats" || cfg.Delivery.NATS.URL != "nats://127.0.0.1:4222" ||
		len(cfg.Delivery.Hook.Cmd) != 0 ||
		cfg.Delivery.MaxAgeSeconds != 86400 || cfg.Delivery.Outbox.MaxEvents != 1000 ||
		cfg.Delivery.Outbox.MaxBytes != 67108864 || cfg.Delivery.EventRetentionSeconds != 604800 {
		t.Fatalf("unexpected example delivery settings: %+v", cfg.Delivery)
	}
	if len(cfg.Notifications.Channels) != 1 || cfg.Notifications.Channels[0].Type != "ntfy" ||
		cfg.Notifications.Channels[0].URL != config.DefaultNtfyURL ||
		cfg.Notifications.Channels[0].TimeoutSeconds != 10 {
		t.Fatalf("unexpected example notifications: %+v", cfg.Notifications.Channels)
	}
	if cfg.Notifications.AnomalyCooldownSeconds != config.DefaultNotifyAnomalyCooldown ||
		cfg.Notifications.CountMismatch {
		t.Fatalf("unexpected example notification policy: cooldown=%d count_mismatch=%v",
			cfg.Notifications.AnomalyCooldownSeconds, cfg.Notifications.CountMismatch)
	}
	providers, err := registry.Build(cfg)
	if err != nil {
		t.Fatalf("registry.Build example config: %v", err)
	}
	for _, id := range []string{"rbc", "scotiabank", "td", "bmo", "cibc", "desjardins", "nbc"} {
		if p, ok := providers[id]; !ok || p == nil {
			t.Fatalf("example config missing %s provider: %+v", id, providers)
		}
	}
}

func readSpoolEvents(t *testing.T, cfg config.Config) []event.Event {
	t.Helper()
	files := spoolFiles(t, cfg)
	out := make([]event.Event, 0, len(files))
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var e event.Event
		if err := json.Unmarshal(data, &e); err != nil {
			t.Fatalf("parse event %s: %v", f, err)
		}
		out = append(out, e)
	}
	return out
}

type fakeProvider struct {
	board       string
	items       []source.Item
	anomalies   []source.Anomaly
	enrichCalls int
	enrichFunc  func(source.Item) (event.Job, error)
}

func (f *fakeProvider) Fast(context.Context) source.Result {
	return source.Result{
		Items:     append([]source.Item(nil), f.items...),
		Discovery: "widgets",
		Stats:     map[string]any{"items": len(f.items)},
		Anomalies: append([]source.Anomaly(nil), f.anomalies...),
	}
}

func (f *fakeProvider) Full(context.Context) source.Result {
	return source.Result{
		Items:     append([]source.Item(nil), f.items...),
		Complete:  true,
		Discovery: "sitemap",
		Stats:     map[string]any{"items": len(f.items)},
		Anomalies: append([]source.Anomaly(nil), f.anomalies...),
	}
}

func (f *fakeProvider) job(item source.Item, url string) event.Job {
	board := f.board
	if board == "" {
		board = "board"
	}
	j := event.Job{
		Source:  event.Source{Provider: "fake", Board: board, PostingID: "bogus", URL: url},
		URL:     url,
		Title:   item.Title,
		Company: event.Company{Name: new("ACME")},
	}
	if item.Location != "" {
		j.Locations = []event.Location{{Text: item.Location}}
	}
	return j
}

func (f *fakeProvider) Posting(item source.Item) event.Job {
	return f.job(item, "https://example.test/job/"+item.ExternalID)
}

func (f *fakeProvider) Enrich(_ context.Context, item source.Item) (event.Job, error) {
	f.enrichCalls++
	if f.enrichFunc != nil {
		return f.enrichFunc(item)
	}
	return f.job(item, item.URL), nil
}

func fakeSources(ids ...string) []config.SourceConfig {
	out := make([]config.SourceConfig, 0, len(ids))
	for _, id := range ids {
		out = append(out, config.SourceConfig{ID: id, Type: "fake", Options: json.RawMessage(`{}`)})
	}
	return out
}

func TestProviderScopedIDsAndEmitOnce(t *testing.T) {
	clock := newFakeClock()
	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("alpha", "beta")
	cfg.Polling.BackfillEmit = true
	hookScript, _, hookLog, _ := makeHookScripts(t)
	cfg.Delivery.Hook.Cmd = []string{hookScript}
	alpha := &fakeProvider{board: "alpha", items: []source.Item{{ExternalID: "42", URL: "https://example.test/job/42", Title: "Role 42"}}}
	beta := &fakeProvider{board: "beta", items: []source.Item{{ExternalID: "42", URL: "https://example.test/job/42", Title: "Role 42"}}}
	providers := map[string]source.Provider{"alpha": alpha, "beta": beta}

	runProvidersCycle(t, cfg, providers, true, true, clock)
	events := readSpoolEvents(t, cfg)
	if len(events) != 2 {
		t.Fatalf("events = %d, want 2: %+v", len(events), events)
	}
	got := map[string]bool{}
	for _, e := range events {
		got[e.Job.ID] = true
		if e.Job.Title != "Role 42" {
			t.Fatalf("job title = %q", e.Job.Title)
		}
	}
	if len(got) != 2 || !got["fake:alpha:42"] || !got["fake:beta:42"] {
		t.Fatalf("event identities = %v", got)
	}
	st := readStateFile(t, cfg)
	if len(st.Seen) != 2 || len(st.PendingDelivery) != 0 {
		t.Fatalf("state after first cycle = seen:%v pending:%v", st.Seen, st.PendingDelivery)
	}
	for _, id := range []string{"alpha:42", "beta:42"} {
		se, ok := st.Seen[id]
		if !ok || se.DeliveryStatus != state.StatusDelivered || !se.DetailComplete || se.EventID == "" {
			t.Fatalf("seen[%s] = %+v (ok=%v)", id, se, ok)
		}
	}
	if calls := readHookCalls(t, hookLog); len(calls) != 2 {
		t.Fatalf("hook calls = %d, want 2", len(calls))
	}

	runProvidersCycle(t, cfg, providers, true, true, clock)
	if got := len(readSpoolEvents(t, cfg)); got != 2 {
		t.Fatalf("events after second cycle = %d, want 2", got)
	}
	if got := len(readHookCalls(t, hookLog)); got != 2 {
		t.Fatalf("hook calls after second cycle = %d, want 2", got)
	}
}

func TestProviderBackfillIndependent(t *testing.T) {
	clock := newFakeClock()
	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("alpha", "beta")
	cfg.Polling.BackfillEmit = false
	hookScript, _, hookLog, _ := makeHookScripts(t)
	cfg.Delivery.Hook.Cmd = []string{hookScript}
	alpha := &fakeProvider{items: []source.Item{{ExternalID: "1", URL: "https://example.test/job/1", Title: "Alpha 1"}}}
	beta := &fakeProvider{items: []source.Item{{ExternalID: "42", URL: "https://example.test/job/42", Title: "Beta 42"}}}
	providers := map[string]source.Provider{"alpha": alpha, "beta": beta}
	old := "2026-12-01T00:00:00.000Z"
	alphaSeen := state.SeenEntry{
		FirstSeenAt:    old,
		DetectedAt:     old,
		Discovery:      "sitemap",
		EventID:        "alpha-event",
		DetailComplete: true,
		DeliveryStatus: state.StatusDelivered,
		LastSeenAt:     old,
	}
	seedState(t, cfg, func(st *state.State) {
		st.Meta.Providers["alpha"] = state.ProviderMeta{BackfillDone: true, LastFastAt: old, LastFullAt: old}
		st.Meta.Providers["beta"] = state.ProviderMeta{}
		st.Seen["alpha:1"] = alphaSeen
	})

	runProvidersCycle(t, cfg, providers, true, false, clock)
	if got := len(spoolFiles(t, cfg)); got != 0 {
		t.Fatalf("first cycle should seed beta silently, spool=%d", got)
	}
	if got := len(readHookCalls(t, hookLog)); got != 0 {
		t.Fatalf("first cycle hook calls = %d, want 0", got)
	}
	st := readStateFile(t, cfg)
	if !st.Meta.Providers["beta"].BackfillDone {
		t.Fatal("beta should be backfilled independently")
	}
	betaSeen, ok := st.Seen["beta:42"]
	if !ok || betaSeen.EventID != "" || betaSeen.DetectedAt != "" || betaSeen.Discovery != "sitemap" || !betaSeen.DetailComplete || betaSeen.DeliveryStatus != state.StatusDelivered || betaSeen.FirstSeenAt == "" || betaSeen.LastSeenAt == "" {
		t.Fatalf("beta baseline entry = %+v (ok=%v)", betaSeen, ok)
	}
	if st.Seen["alpha:1"] != alphaSeen {
		t.Fatalf("alpha seen changed during beta baseline: %+v", st.Seen["alpha:1"])
	}
	if st.Meta.Providers["alpha"].LastFullAt != old {
		t.Fatalf("alpha full meta changed: %+v", st.Meta.Providers["alpha"])
	}

	beta.items = append(beta.items, source.Item{ExternalID: "43", URL: "https://example.test/job/43", Title: "Beta 43"})
	clock.Advance(time.Minute)
	runProvidersCycle(t, cfg, providers, true, false, clock)
	events := readSpoolEvents(t, cfg)
	if len(events) != 1 || events[0].Job.ID != "fake:board:43" {
		t.Fatalf("second cycle events = %+v", events)
	}
	if got := len(readHookCalls(t, hookLog)); got != 1 {
		t.Fatalf("second cycle hook calls = %d, want 1", got)
	}
	st = readStateFile(t, cfg)
	if st.Seen["beta:43"].DeliveryStatus != state.StatusDelivered || st.Seen["beta:43"].EventID != events[0].EventID {
		t.Fatalf("beta new entry = %+v", st.Seen["beta:43"])
	}
	if st.Seen["alpha:1"] != alphaSeen {
		t.Fatalf("alpha seen bumped by beta event: %+v", st.Seen["alpha:1"])
	}
	if st.Meta.Providers["alpha"].LastFullAt != old {
		t.Fatalf("alpha full meta changed by beta event: %+v", st.Meta.Providers["alpha"])
	}
}

func TestProviderAnomalyIncludesSource(t *testing.T) {
	clock := newFakeClock()
	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("alpha", "beta")
	_, alertScript, _, alertLog := makeHookScripts(t)
	cfg.Notifications.AlertCmd = []string{alertScript}
	alpha := &fakeProvider{anomalies: []source.Anomaly{{Kind: "widgets_page_cap", Message: "same message", Fields: map[string]any{"slice": "alpha-slice"}}}}
	beta := &fakeProvider{anomalies: []source.Anomaly{{Kind: "widgets_page_cap", Message: "same message", Fields: map[string]any{"slice": "beta-slice"}}}}
	providers := map[string]source.Provider{"alpha": alpha, "beta": beta}
	seedState(t, cfg, nil)

	logs := runProvidersCycle(t, cfg, providers, true, false, clock)
	sources := map[string]bool{}
	for _, l := range parseLogs(t, logs) {
		if l["event"] != "anomaly" {
			continue
		}
		if l["kind"] != "widgets_page_cap" {
			t.Fatalf("anomaly kind = %v", l["kind"])
		}
		src, _ := l["source"].(string)
		sources[src] = true
		if msg, _ := l["message"].(string); !strings.HasPrefix(msg, "["+src+"] ") {
			t.Fatalf("anomaly message missing source prefix: %v", l)
		}
	}
	if len(sources) != 2 || !sources["alpha"] || !sources["beta"] {
		t.Fatalf("anomaly sources = %v", sources)
	}
	alerts := readAlertCalls(t, alertLog)
	if len(alerts) != 2 {
		t.Fatalf("alert calls = %+v, want 2", alerts)
	}
	prefixed := map[string]bool{}
	for _, a := range alerts {
		if a.Kind != "widgets_page_cap" {
			t.Fatalf("alert kind = %q", a.Kind)
		}
		for _, src := range []string{"alpha", "beta"} {
			if strings.HasPrefix(a.Message, "["+src+"] ") {
				prefixed[src] = true
			}
		}
	}
	if len(prefixed) != 2 {
		t.Fatalf("alert messages not source-qualified: %+v", alerts)
	}
}

func TestProviderInvalidItemSkipped(t *testing.T) {
	clock := newFakeClock()
	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("alpha")
	hookScript, _, hookLog, _ := makeHookScripts(t)
	cfg.Delivery.Hook.Cmd = []string{hookScript}
	alpha := &fakeProvider{items: []source.Item{
		{ExternalID: "", Title: "Bad"},
		{ExternalID: "7", URL: "https://example.test/job/7", Title: "Good"},
	}}
	providers := map[string]source.Provider{"alpha": alpha}
	seedState(t, cfg, nil)

	logs := runProvidersCycle(t, cfg, providers, true, false, clock)
	events := readSpoolEvents(t, cfg)
	if len(events) != 1 || events[0].Job.ID != "fake:board:7" {
		t.Fatalf("events = %+v", events)
	}
	if got := len(readHookCalls(t, hookLog)); got != 1 {
		t.Fatalf("hook calls = %d, want 1", got)
	}
	found := false
	for _, l := range parseLogs(t, logs) {
		if l["event"] == "invalid_item" {
			found = true
			if l["level"] != "warn" || l["source"] != "alpha" || l["discovery"] != "widgets" {
				t.Fatalf("invalid_item log = %v", l)
			}
		}
	}
	if !found {
		t.Fatalf("missing invalid_item warning: %s", logs)
	}
}

func TestScotiabankSourceEndToEnd(t *testing.T) {
	clock := newFakeClock()
	detail, err := os.ReadFile("../../testdata/scotiabank_detail.html")
	if err != nil {
		t.Fatal(err)
	}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/sitemap_index.xml":
			_, _ = io.WriteString(w, `<rss version="2.0" xmlns:g="http://base.google.com/ns/1.0"><channel><item><title>Example Job</title><link>`+srv.URL+`/job/Example-Job/123456789/</link><guid>123456789</guid><g:id>123456789</g:id><g:location>Toronto, ON, CA, M5H 1H1</g:location></item></channel></rss>`)
		case r.URL.Path == "/search/":
			if r.URL.RawQuery != "q=&sortColumn=referencedate&sortDirection=desc&startrow=0" {
				t.Errorf("search query = %q", r.URL.RawQuery)
			}
			_, _ = io.WriteString(w, `<table id="searchresults"><tbody><tr><td class="colTitle"><a class="jobTitle-link" href="/job/Example-Job/123456789/">Example Job</a></td><td class="colDate hidden-phone"><span class="jobDate">Dec 30, 2026</span></td><td class="colLocation hidden-phone"><span class="jobLocation">Toronto, ON, CA, M5H 1H1</span></td></tr></tbody></table>`)
		case r.URL.Path == "/job/Example-Job/123456789/":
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
	hookScript, alertScript, hookLog, alertLog := makeHookScripts(t)
	cfg.Delivery.Hook.Cmd = []string{hookScript}
	cfg.Notifications.AlertCmd = []string{alertScript}

	logs := runCycle(t, cfg, true, false, clock)
	emitted := 0
	foundFull, foundFast := false, false
	for _, l := range parseLogs(t, logs) {
		switch l["event"] {
		case "event_emitted":
			if l["posting_id"] == "scotiabank:123456789" {
				emitted++
				if l["source"] != "scotiabank" || l["detail_complete"] != true || l["discovery"] != "feed" {
					t.Errorf("event_emitted log = %v", l)
				}
			}
		case "full_pass":
			if l["source"] == "scotiabank" {
				foundFull = true
				if l["discovery"] != "feed" || l["complete"] != true || l["backfill_done"] != true || l["jobs"] != float64(1) {
					t.Errorf("full_pass log = %v", l)
				}
			}
		case "fast_pass":
			if l["source"] == "scotiabank" {
				foundFast = true
				if l["discovery"] != "search" || l["pages"] != float64(1) || l["jobs"] != float64(1) || l["new"] != float64(0) {
					t.Errorf("fast_pass log = %v", l)
				}
			}
		case "anomaly":
			t.Errorf("unexpected anomaly: %v", l)
		}
	}
	if emitted != 1 || !foundFull || !foundFast {
		t.Fatalf("logs missing expected events: emitted=%d full=%v fast=%v logs=%s", emitted, foundFull, foundFast, logs)
	}

	events := readSpoolEvents(t, cfg)
	if len(events) != 1 {
		t.Fatalf("events = %+v", events)
	}
	e := events[0]
	url := srv.URL + "/job/Example-Job/123456789/"
	j := e.Job
	if j.Source.Provider != "successfactors" || j.Source.PostingID != "123456789" || j.URL != url {
		t.Fatalf("job identity = %+v", j)
	}
	if *j.Company.Name != "Scotiabank" || j.Title != "Example Job" {
		t.Fatalf("job company/title = %+v", j)
	}
	if len(j.Locations) != 1 || j.Locations[0].Text != "Toronto, ON, CA" || *j.Locations[0].City != "Toronto" ||
		*j.Locations[0].Region != "ON" || *j.Locations[0].Country != "CA" {
		t.Fatalf("job locations = %+v", j.Locations)
	}
	if j.ApplyURL != nil || j.PostedOn == nil || *j.PostedOn != "2026-12-03" || j.ClosesOn != nil || j.WorkMode != nil ||
		j.Description == nil || *j.Description != "Example & Description" || !j.DescriptionComplete || len(j.Extra) != 0 {
		t.Fatalf("job = %+v", j)
	}
	calls := readHookCalls(t, hookLog)
	if len(calls) != 1 || calls[0].EventID != e.EventID {
		t.Fatalf("hook calls = %+v", calls)
	}
	if len(readAlertCalls(t, alertLog)) != 0 {
		t.Fatalf("unexpected alerts: %+v", readAlertCalls(t, alertLog))
	}
	st := readStateFile(t, cfg)
	se, ok := st.Seen["scotiabank:123456789"]
	if !ok || se.Discovery != "feed" || se.EventID != e.EventID || !se.DetailComplete || se.DeliveryStatus != state.StatusDelivered {
		t.Fatalf("seen entry = %+v (found=%v)", se, ok)
	}
	if len(st.PendingDelivery) != 0 {
		t.Fatalf("pending deliveries = %+v", st.PendingDelivery)
	}
	pm := st.Meta.Providers["scotiabank"]
	if !pm.BackfillDone || pm.LastFullAt == "" || pm.LastFastAt == "" {
		t.Fatalf("provider meta = %+v", pm)
	}

	clock.Advance(time.Second)
	logs2 := runCycle(t, cfg, true, false, clock)
	for _, l := range parseLogs(t, logs2) {
		if l["event"] == "event_emitted" {
			t.Fatalf("unexpected duplicate event_emitted: %v", l)
		}
	}
	if len(spoolFiles(t, cfg)) != 1 || len(readHookCalls(t, hookLog)) != 1 || len(readAlertCalls(t, alertLog)) != 0 {
		t.Fatalf("second cycle produced duplicates: files=%v hooks=%v alerts=%v", spoolFiles(t, cfg), readHookCalls(t, hookLog), readAlertCalls(t, alertLog))
	}
	st2 := readStateFile(t, cfg)
	if se2 := st2.Seen["scotiabank:123456789"]; se2.EventID != e.EventID {
		t.Fatalf("second cycle changed seen event id: %+v", se2)
	}
}

func TestUnknownSourceTypeLeavesNoDirectories(t *testing.T) {
	cfg := testConfig(t, "https://jobs.rbc.com")
	cfg.Sources = []config.SourceConfig{{ID: "bad", Type: "unknown", Options: json.RawMessage(`{}`)}}
	err := Run(context.Background(), cfg, RunOptions{Once: true}, io.Discard)
	if err == nil {
		t.Fatal("expected unknown source type error")
	}
	if !strings.Contains(err.Error(), `source "bad": unknown source type "unknown"`) {
		t.Fatalf("error = %q", err)
	}
	if _, err := os.Stat(cfg.Paths.StateDir); !os.IsNotExist(err) {
		t.Fatalf("state dir should not be created: %v", err)
	}
	if _, err := os.Stat(cfg.Paths.SpoolDir); !os.IsNotExist(err) {
		t.Fatalf("spool dir should not be created: %v", err)
	}
}

// rbcJobID is the record id of an RBC posting served by a test server.
func rbcJobID(t *testing.T, baseURL, reqID string) string {
	t.Helper()
	u, err := url.Parse(baseURL)
	if err != nil {
		t.Fatal(err)
	}
	return "phenom:" + strings.ReplaceAll(u.Host, ":", "%3A") + ":" + reqID
}

type brokenFullProvider struct{ fakeProvider }

func (f *brokenFullProvider) Full(context.Context) source.Result {
	return source.Result{Discovery: "listing"}
}

// A source whose first full pass fails has no baseline yet; its newest page
// must not be announced as new.
func TestFastPassWaitsForBaseline(t *testing.T) {
	clock := newFakeClock()
	cfg := testConfig(t, "https://example.invalid")
	cfg.Sources = fakeSources("alpha")
	provider := &brokenFullProvider{fakeProvider{items: []source.Item{{ExternalID: "1", URL: "https://example.test/job/1", Title: "Analyst"}}}}
	providers := map[string]source.Provider{"alpha": provider}
	runProvidersCycle(t, cfg, providers, true, false, clock)
	if got := len(spoolFiles(t, cfg)); got != 0 || provider.enrichCalls != 0 {
		t.Fatalf("spool files = %d, enrich calls = %d, want 0", got, provider.enrichCalls)
	}
}
