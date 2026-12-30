package rbc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"rbcjobs/internal/config"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("../../testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func testConfig(baseURL string) config.Config {
	return config.Config{
		StateDir:              "/tmp/rbc-test-state",
		InboxDir:              "/tmp/rbc-test-inbox",
		BaseURL:               baseURL,
		UserAgent:             "TestBrowser/1.0",
		FastIntervalSeconds:   45,
		FullIntervalSeconds:   3600,
		RequestTimeoutSeconds: 5,
		MaxRetries:            2,
		DetailMinIntervalMS:   0,
		DetailRetryBatch:      10,
		SummonTimeoutSeconds:  5,
		SummonCmd:             []string{"/bin/true"},
	}
}

func TestWidgetsRequestHeadersBodyAndParse(t *testing.T) {
	var gotBody map[string]any
	var gotUA, gotCT, gotAccept, gotReferer, gotOrigin string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/widgets" || r.Method != http.MethodPost {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		gotUA = r.Header.Get("User-Agent")
		gotCT = r.Header.Get("Content-Type")
		gotAccept = r.Header.Get("Accept")
		gotReferer = r.Header.Get("Referer")
		gotOrigin = r.Header.Get("Origin")
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &gotBody); err != nil {
			t.Errorf("request body json: %v", err)
		}
		w.Write(fixture(t, "widgets_refine.json"))
	}))
	defer srv.Close()

	cfg := testConfig(srv.URL)
	c := NewClient(cfg, nil)
	total, jobs, err := c.WidgetsPage(context.Background(), WidgetsQuery{
		Keywords:       "advisor",
		SelectedFields: map[string][]string{"city": {"OTTAWA", "GATINEAU"}},
		From:           10,
		Size:           100,
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotUA != cfg.UserAgent {
		t.Errorf("UA = %q", gotUA)
	}
	if gotCT != "application/json" {
		t.Errorf("Content-Type = %q", gotCT)
	}
	if gotAccept != "application/json" {
		t.Errorf("Accept = %q", gotAccept)
	}
	if gotReferer != srv.URL+"/ca/en/search-results" {
		t.Errorf("Referer = %q", gotReferer)
	}
	if gotOrigin != srv.URL {
		t.Errorf("Origin = %q", gotOrigin)
	}
	if gotBody["ddoKey"] != "refineSearch" || gotBody["pageName"] != "search-results" {
		t.Errorf("body ddoKey/pageName = %v %v", gotBody["ddoKey"], gotBody["pageName"])
	}
	if gotBody["keywords"] != "advisor" {
		t.Errorf("keywords = %v", gotBody["keywords"])
	}
	if int(gotBody["from"].(float64)) != 10 {
		t.Errorf("from = %v", gotBody["from"])
	}
	if int(gotBody["size"].(float64)) != 100 {
		t.Errorf("size = %v", gotBody["size"])
	}
	sf := gotBody["selected_fields"].(map[string]any)
	cities := sf["city"].([]any)
	if len(cities) != 2 || cities[0] != "OTTAWA" || cities[1] != "GATINEAU" {
		t.Errorf("selected_fields.city = %#v", cities)
	}

	if total != 2 || len(jobs) != 2 {
		t.Fatalf("total=%d jobs=%d", total, len(jobs))
	}
	if jobs[0].ReqID != "R-0000195394" || jobs[0].Title != "Director, Transaction Services" ||
		jobs[0].Location != "TORONTO, Ontario, Canada" ||
		jobs[0].PostedAt != "2026-12-01T00:00:00.000+0000" ||
		jobs[0].JobSeqNo != "RBCAA0088R0000195394EXTERNALENCA" {
		t.Errorf("job0 = %+v", jobs[0])
	}
	if jobs[1].Location != "OTTAWA, Ontario, Canada" {
		t.Errorf("location fallback = %q", jobs[1].Location)
	}
}

func TestWidgetsRetries(t *testing.T) {
	cases := []struct {
		name       string
		statuses   []int
		maxRetries int
		wantErr    bool
		wantReqs   int32
	}{
		{"429 then 200", []int{429, 200}, 2, false, 2},
		{"503 twice then 200", []int{503, 503, 200}, 2, false, 3},
		{"400 fails immediately", []int{400}, 2, true, 1},
		{"403 fails immediately", []int{403}, 2, true, 1},
		{"exhausts retries", []int{503, 503, 503, 503}, 2, true, 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var n atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				i := int(n.Add(1)) - 1
				code := tc.statuses[len(tc.statuses)-1]
				if i < len(tc.statuses) {
					code = tc.statuses[i]
				}
				if code == 429 || code == 503 {
					w.Header().Set("Retry-After", "0")
				}
				w.WriteHeader(code)
				if code == 200 {
					w.Write(fixture(t, "widgets_refine.json"))
				}
			}))
			defer srv.Close()
			cfg := testConfig(srv.URL)
			cfg.MaxRetries = tc.maxRetries
			c := NewClient(cfg, nil)
			_, _, err := c.WidgetsPage(context.Background(), WidgetsQuery{Size: 10})
			if tc.wantErr && err == nil {
				t.Fatalf("expected error")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := n.Load(); got != tc.wantReqs {
				t.Fatalf("requests = %d, want %d", got, tc.wantReqs)
			}
		})
	}
}

func TestWidgetsBadResponse(t *testing.T) {
	bodies := []string{
		`{`,
		`{"refineSearch":{"status":500,"totalHits":0,"data":{"jobs":[]}}}`,
		`{"refineSearch":{"status":200,"totalHits":0,"data":{}}}`,
		`{"refineSearch":{"status":200,"totalHits":0,"data":{"jobs":null}}}`,
		`{"refineSearch":{"status":200,"totalHits":0,"data":{"jobs":{}}}}`,
	}
	for _, body := range bodies {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte(body))
		}))
		cfg := testConfig(srv.URL)
		cfg.MaxRetries = 0
		c := NewClient(cfg, nil)
		_, _, err := c.WidgetsPage(context.Background(), WidgetsQuery{Size: 10})
		srv.Close()
		if !errors.Is(err, ErrBadResponse) {
			t.Fatalf("body %q: err = %v, want ErrBadResponse", body, err)
		}
	}
}

func TestTotalHitsRequest(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.Write(fixture(t, "widgets_refine.json"))
	}))
	defer srv.Close()
	c := NewClient(testConfig(srv.URL), nil)
	total, err := c.TotalHits(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 {
		t.Fatalf("total = %d", total)
	}
	if int(body["size"].(float64)) != 1 {
		t.Errorf("size = %v, want 1", body["size"])
	}
	if body["keywords"] != "" {
		t.Errorf("keywords = %v", body["keywords"])
	}
	sf, ok := body["selected_fields"].(map[string]any)
	if !ok || len(sf) != 0 {
		t.Errorf("selected_fields = %#v", body["selected_fields"])
	}
}

func TestSitemapIndexAndLocs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "TestBrowser/1.0" {
			t.Errorf("UA = %q", r.Header.Get("User-Agent"))
		}
		switch r.URL.Path {
		case "/sitemap_index.xml":
			if r.Header.Get("Accept") != "application/xml" {
				t.Errorf("Accept = %q", r.Header.Get("Accept"))
			}
			w.Write(fixture(t, "sitemap_index.xml"))
		case "/ca/en/sitemap1.xml":
			if r.Header.Get("Accept") != "application/xml" {
				t.Errorf("Accept = %q", r.Header.Get("Accept"))
			}
			w.Write(fixture(t, "sitemap1.xml"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := NewClient(testConfig(srv.URL), nil)
	locs, err := c.SitemapIndex(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(locs) != 2 || locs[0] != "https://jobs.rbc.com/ca/en/sitemap1.xml" || locs[1] != "https://jobs.rbc.com/ca/en/sitemap2.xml" {
		t.Fatalf("sitemap index locs = %#v", locs)
	}
	urls, err := c.SitemapLocs(context.Background(), srv.URL+"/ca/en/sitemap1.xml")
	if err != nil {
		t.Fatal(err)
	}
	if len(urls) != 4 {
		t.Fatalf("sitemap locs = %#v", urls)
	}
}

func TestReqIDFromJobURL(t *testing.T) {
	req, slug, ok := ReqIDFromJobURL(
		"https://jobs.rbc.com",
		"https://jobs.rbc.com/ca/en/job/RBCAA0088R0000195394EXTERNALENCA/Director-Transaction-Services",
	)
	if !ok || req != "R-0000195394" || slug != "Director-Transaction-Services" {
		t.Fatalf("got req=%q slug=%q ok=%v", req, slug, ok)
	}
	rejects := []string{
		"https://jobs.rbc.com/ca/en/technology-operations",
		"https://example.com/ca/en/job/RBCAA0088R0000195394EXTERNALENCA/Director-Transaction-Services",
		"https://jobs.rbc.com/ca/en/job/RBCAA0088R0000195394EXTERNALENCA/",
		"https://jobs.rbc.com/ca/en/job/NOPE/Slug",
		"not a url",
	}
	for _, loc := range rejects {
		if r, s, ok := ReqIDFromJobURL("https://jobs.rbc.com", loc); ok {
			t.Errorf("accepted %q -> %q %q", loc, r, s)
		}
	}
}

func TestExtractDetail(t *testing.T) {
	body := fixture(t, "detail.html")
	job, err := ExtractDetail(body)
	if err != nil {
		t.Fatal(err)
	}
	if job.ReqID != "R-0000195394" || job.Title != "Director, Transaction Services" ||
		job.Location != "TORONTO, Ontario, Canada" ||
		job.PostedAt != "2026-12-01T00:00:00.000+0000" ||
		job.PostingEndDate != "2027-01-31" ||
		len(job.PostedDateTrack) != 2 ||
		!bytes.Contains([]byte(job.Description), []byte("Job Description")) {
		t.Fatalf("detail = %+v", job)
	}
	if _, err := ExtractDetail([]byte("<html>no ddo</html>")); err == nil {
		t.Fatal("expected error without phApp.ddo")
	}
	if _, err := ExtractDetail([]byte(`<script>phApp.ddo = {"jobDetail":{"data":{}}}; other();</script>`)); err == nil {
		t.Fatal("expected error without job")
	}
}

func TestDetailBodyLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(bytes.Repeat([]byte("a"), detailBodyCap+1))
	}))
	defer srv.Close()
	cfg := testConfig(srv.URL)
	cfg.MaxRetries = 0
	c := NewClient(cfg, nil)
	if _, err := c.Detail(context.Background(), "R-0000195394", "Director-Transaction-Services"); err == nil {
		t.Fatal("expected body limit error")
	}
}

func TestDetailThrottleAndHeaders(t *testing.T) {
	var mu sync.Mutex
	var times []time.Time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "text/html" {
			t.Errorf("Accept = %q", r.Header.Get("Accept"))
		}
		if r.Header.Get("User-Agent") != "TestBrowser/1.0" {
			t.Errorf("UA = %q", r.Header.Get("User-Agent"))
		}
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
		w.Write(fixture(t, "detail.html"))
	}))
	defer srv.Close()
	cfg := testConfig(srv.URL)
	cfg.DetailMinIntervalMS = 30
	c := NewClient(cfg, nil)
	for range 2 {
		if _, err := c.Detail(context.Background(), "R-0000195394", "Director-Transaction-Services"); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(times) != 2 {
		t.Fatalf("requests = %d", len(times))
	}
	if gap := times[1].Sub(times[0]); gap < 20*time.Millisecond {
		t.Fatalf("detail requests too close: %v", gap)
	}
}
