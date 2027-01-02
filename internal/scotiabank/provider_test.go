package scotiabank

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"jobscollector/internal/event"
	"jobscollector/internal/source"
)

func providerSettings() source.HTTPSettings {
	return source.HTTPSettings{
		UserAgent:             "TestBrowser/1.0",
		RequestTimeoutSeconds: 5,
		MaxRetries:            0,
		DetailMinIntervalMS:   0,
	}
}

func TestNewProviderValidAndInvalidOptions(t *testing.T) {
	valid := `{"base_url":"https://jobs.scotiabank.com"}`
	p, err := NewProvider(json.RawMessage(valid), providerSettings())
	if err != nil {
		t.Fatalf("NewProvider valid: %v", err)
	}
	if p == nil || p.baseURL != "https://jobs.scotiabank.com" {
		t.Fatalf("provider = %+v", p)
	}

	cases := []struct {
		name    string
		options string
		wantSub string
	}{
		{"unknown field", `{"base_url":"https://jobs.scotiabank.com","mystery":1}`, "unknown field"},
		{"empty base_url", `{"base_url":""}`, "base_url"},
		{"trailing slash", `{"base_url":"https://jobs.scotiabank.com/"}`, "trailing slash"},
		{"malformed json", `{`, "options"},
		{"trailing data", `{"base_url":"https://jobs.scotiabank.com"} {}`, "trailing"},
		{"null options", `null`, "base_url"},
		{"non-absolute", `{"base_url":"jobs.scotiabank.com"}`, "absolute"},
		{"bad scheme", `{"base_url":"ftp://jobs.scotiabank.com"}`, "http"},
		{"missing host", `{"base_url":"https:jobs.scotiabank.com"}`, "host"},
		{"user info", `{"base_url":"https://user@jobs.scotiabank.com"}`, "user info"},
		{"query", `{"base_url":"https://jobs.scotiabank.com?x=1"}`, "query"},
		{"fragment", `{"base_url":"https://jobs.scotiabank.com#x"}`, "fragment"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewProvider(json.RawMessage(tc.options), providerSettings())
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("error = %q, want substring %q", err, tc.wantSub)
			}
		})
	}
}

func TestFastSuccess(t *testing.T) {
	var gotPath, gotQuery, gotAccept, gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotAccept = r.Header.Get("Accept")
		gotUA = r.Header.Get("User-Agent")
		w.Write(fixture(t, "scotiabank_search.html"))
	}))
	defer srv.Close()

	p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`"}`), providerSettings())
	if err != nil {
		t.Fatal(err)
	}
	res := p.Fast(context.Background())
	if gotPath != "/search/" || gotQuery != "q=&sortColumn=referencedate&sortDirection=desc&startrow=0" {
		t.Fatalf("search request = %s?%s", gotPath, gotQuery)
	}
	if gotAccept != "text/html,application/xhtml+xml" {
		t.Fatalf("Accept = %q", gotAccept)
	}
	if gotUA != "TestBrowser/1.0" {
		t.Fatalf("UA = %q", gotUA)
	}
	if res.Discovery != "search" || !res.Complete {
		t.Fatalf("result = %+v", res)
	}
	if len(res.Items) != 2 {
		t.Fatalf("items = %+v", res.Items)
	}
	if res.Stats["pages"] != 1 || res.Stats["jobs"] != 2 || res.Stats["invalid_items"] != 0 {
		t.Fatalf("stats = %+v", res.Stats)
	}
	if len(res.Anomalies) != 0 {
		t.Fatalf("anomalies = %+v", res.Anomalies)
	}
	want := source.Item{
		ExternalID: "123456789",
		URL:        srv.URL + "/job/Example-Job/123456789/",
		Title:      "Example Job",
		Location:   "Toronto, ON, CA, M5H 1H1",
		PostedAt:   "Dec 30, 2026",
	}
	if res.Items[0] != want {
		t.Fatalf("item[0] = %+v, want %+v", res.Items[0], want)
	}
	if res.Items[1].ExternalID != "987654321" || res.Items[1].Title != "Second & Job" {
		t.Fatalf("item[1] = %+v", res.Items[1])
	}
}

func TestFastSortDedupAndInvalidAggregate(t *testing.T) {
	body := `<table id="searchresults"><tbody>
<tr><td class="colTitle"><a class="jobTitle-link" href="/job/Second/987654321/">Second</a></td></tr>
<tr><td class="colTitle"><a class="jobTitle-link" href="/job/First/123456789/">First</a></td></tr>
<tr><td class="colTitle"><a class="jobTitle-link" href="/job/First-Dup/123456789/">First Dup</a></td></tr>
<tr><td class="colTitle"><a class="jobTitle-link" href="https://example.com/job/Bad/111111111/">Cross Host</a></td></tr>
<tr><td class="colTitle"><a class="jobTitle-link" href="/job/Bad/not-numeric/">Bad ID</a></td></tr>
</tbody></table>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`"}`), providerSettings())
	if err != nil {
		t.Fatal(err)
	}
	res := p.Fast(context.Background())
	if !res.Complete || len(res.Items) != 2 {
		t.Fatalf("result = %+v", res)
	}
	if res.Items[0].ExternalID != "123456789" || res.Items[0].Title != "First" || res.Items[1].ExternalID != "987654321" {
		t.Fatalf("items = %+v", res.Items)
	}
	if res.Stats["jobs"] != 2 || res.Stats["invalid_items"] != 2 {
		t.Fatalf("stats = %+v", res.Stats)
	}
	if len(res.Anomalies) != 1 {
		t.Fatalf("anomalies = %+v", res.Anomalies)
	}
	an := res.Anomalies[0]
	if an.Kind != "invalid_item" || an.Message != "Scotiabank search skipped invalid items" || an.Fields["count"] != 2 {
		t.Fatalf("anomaly = %+v", an)
	}
}

func TestFastFailures(t *testing.T) {
	t.Run("500 exhausts with error diagnostic", func(t *testing.T) {
		var n atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n.Add(1)
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("SECRETBODY"))
		}))
		defer srv.Close()
		settings := providerSettings()
		settings.MaxRetries = 1
		p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`"}`), settings)
		if err != nil {
			t.Fatal(err)
		}
		res := p.Fast(context.Background())
		if n.Load() != 2 {
			t.Fatalf("requests = %d, want 2", n.Load())
		}
		if res.Complete || len(res.Items) != 0 {
			t.Fatalf("result = %+v", res)
		}
		if len(res.Anomalies) != 1 {
			t.Fatalf("anomalies = %+v", res.Anomalies)
		}
		an := res.Anomalies[0]
		if an.Kind != "search_failed" || an.Message != "Scotiabank search discovery failed" {
			t.Fatalf("anomaly = %+v", an)
		}
		errStr, _ := an.Fields["error"].(string)
		if !strings.Contains(errStr, "HTTP 500") || strings.Contains(errStr, "SECRETBODY") {
			t.Fatalf("error field = %q", errStr)
		}
	})

	t.Run("403 no retry", func(t *testing.T) {
		var n atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n.Add(1)
			w.WriteHeader(http.StatusForbidden)
		}))
		defer srv.Close()
		settings := providerSettings()
		settings.MaxRetries = 2
		p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`"}`), settings)
		if err != nil {
			t.Fatal(err)
		}
		res := p.Fast(context.Background())
		if n.Load() != 1 {
			t.Fatalf("requests = %d, want 1", n.Load())
		}
		if res.Complete || len(res.Anomalies) != 1 || res.Anomalies[0].Kind != "search_failed" {
			t.Fatalf("result = %+v", res)
		}
	})

	t.Run("challenge html is search_failed", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("<html><body>Verify you are human</body></html>"))
		}))
		defer srv.Close()
		p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`"}`), providerSettings())
		if err != nil {
			t.Fatal(err)
		}
		res := p.Fast(context.Background())
		if res.Complete || len(res.Items) != 0 || len(res.Anomalies) != 1 {
			t.Fatalf("result = %+v", res)
		}
		errStr, _ := res.Anomalies[0].Fields["error"].(string)
		if !strings.Contains(errStr, "table missing") {
			t.Fatalf("error field = %q", errStr)
		}
	})

	t.Run("context canceled has no failure anomaly", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("request should not be sent for canceled context")
		}))
		defer srv.Close()
		p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`"}`), providerSettings())
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		res := p.Fast(ctx)
		if res.Complete || len(res.Items) != 0 || len(res.Anomalies) != 0 {
			t.Fatalf("result = %+v", res)
		}
	})
}

func TestFullSuccess(t *testing.T) {
	var gotPath, gotAccept, gotUA string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAccept = r.Header.Get("Accept")
		gotUA = r.Header.Get("User-Agent")
		body := bytes.ReplaceAll(fixture(t, "scotiabank_feed.xml"), []byte("https://jobs.scotiabank.com"), []byte(srv.URL))
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`"}`), providerSettings())
	if err != nil {
		t.Fatal(err)
	}
	res := p.Full(context.Background())
	if gotPath != "/sitemap_index.xml" {
		t.Fatalf("feed path = %q", gotPath)
	}
	if gotAccept != "application/rss+xml,application/xml;q=0.9,text/xml;q=0.8" {
		t.Fatalf("Accept = %q", gotAccept)
	}
	if gotUA != "TestBrowser/1.0" {
		t.Fatalf("UA = %q", gotUA)
	}
	if res.Discovery != "feed" || !res.Complete {
		t.Fatalf("result = %+v", res)
	}
	if res.Stats["jobs"] != 2 || res.Stats["invalid_items"] != 0 {
		t.Fatalf("stats = %+v", res.Stats)
	}
	if len(res.Anomalies) != 0 {
		t.Fatalf("anomalies = %+v", res.Anomalies)
	}
	if len(res.Items) != 2 {
		t.Fatalf("items = %+v", res.Items)
	}
	want := source.Item{
		ExternalID: "123456789",
		URL:        srv.URL + "/job/Example-Job/123456789/",
		Title:      "Example Job",
		Location:   "Toronto, ON, CA, M5H 1H1",
	}
	if res.Items[0] != want {
		t.Fatalf("item[0] = %+v, want %+v", res.Items[0], want)
	}
	if res.Items[1].ExternalID != "987654321" || res.Items[1].Title != "Second Job" || res.Items[1].Location != "Ottawa, ON, CA" {
		t.Fatalf("item[1] = %+v", res.Items[1])
	}
}

func TestFullGzipFeed(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		body := bytes.ReplaceAll(fixture(t, "scotiabank_feed.xml"), []byte("https://jobs.scotiabank.com"), []byte(srv.URL))
		gz := gzip.NewWriter(w)
		_, _ = gz.Write(body)
		if err := gz.Close(); err != nil {
			t.Errorf("gzip close: %v", err)
		}
	}))
	defer srv.Close()
	p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`"}`), providerSettings())
	if err != nil {
		t.Fatal(err)
	}
	res := p.Full(context.Background())
	if !res.Complete || len(res.Items) != 2 || len(res.Anomalies) != 0 {
		t.Fatalf("result = %+v", res)
	}
}

func TestFullEmptyAndInvalidAggregate(t *testing.T) {
	t.Run("empty feed is complete", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`<rss version="2.0"><channel><title>Jobs</title></channel></rss>`))
		}))
		defer srv.Close()
		p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`"}`), providerSettings())
		if err != nil {
			t.Fatal(err)
		}
		res := p.Full(context.Background())
		if !res.Complete || len(res.Items) != 0 || len(res.Anomalies) != 0 {
			t.Fatalf("result = %+v", res)
		}
		if res.Stats["jobs"] != 0 || res.Stats["invalid_items"] != 0 {
			t.Fatalf("stats = %+v", res.Stats)
		}
	})

	t.Run("dedup sort and invalid aggregate", func(t *testing.T) {
		body := `<rss version="2.0" xmlns:g="http://base.google.com/ns/1.0"><channel>
<item><link>/job/Second/987654321/</link><title>Second</title></item>
<item><link>/job/First/123456789/</link><title>First</title><guid>123456789</guid><g:id>123456789</g:id></item>
<item><link>/job/First-Dup/123456789/</link><title>Dup</title></item>
<item><link>https://example.com/job/Bad/111111111/</link><title>Cross Host</title></item>
<item><link>/job/Bad/abc/</link><title>Bad ID</title></item>
<item><link>/job/Mismatch/222222222/</link><title>Mismatch</title><guid>999999999</guid></item>
</channel></rss>`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		defer srv.Close()
		p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`"}`), providerSettings())
		if err != nil {
			t.Fatal(err)
		}
		res := p.Full(context.Background())
		if !res.Complete || len(res.Items) != 2 {
			t.Fatalf("result = %+v", res)
		}
		if res.Items[0].ExternalID != "123456789" || res.Items[0].Title != "First" ||
			res.Items[1].ExternalID != "987654321" || res.Items[1].Title != "Second" {
			t.Fatalf("items = %+v", res.Items)
		}
		if res.Stats["jobs"] != 2 || res.Stats["invalid_items"] != 3 {
			t.Fatalf("stats = %+v", res.Stats)
		}
		if len(res.Anomalies) != 1 {
			t.Fatalf("anomalies = %+v", res.Anomalies)
		}
		an := res.Anomalies[0]
		if an.Kind != "invalid_item" || an.Message != "Scotiabank feed skipped invalid items" || an.Fields["count"] != 3 {
			t.Fatalf("anomaly = %+v", an)
		}
	})
}

func TestFullFailures(t *testing.T) {
	t.Run("403 feed_failed", func(t *testing.T) {
		var n atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n.Add(1)
			w.WriteHeader(http.StatusForbidden)
		}))
		defer srv.Close()
		settings := providerSettings()
		settings.MaxRetries = 2
		p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`"}`), settings)
		if err != nil {
			t.Fatal(err)
		}
		res := p.Full(context.Background())
		if n.Load() != 1 {
			t.Fatalf("requests = %d, want 1", n.Load())
		}
		if res.Complete || len(res.Items) != 0 || len(res.Anomalies) != 1 {
			t.Fatalf("result = %+v", res)
		}
		an := res.Anomalies[0]
		if an.Kind != "feed_failed" || an.Message != "Scotiabank RSS discovery failed" {
			t.Fatalf("anomaly = %+v", an)
		}
		errStr, _ := an.Fields["error"].(string)
		if !strings.Contains(errStr, "HTTP 403") {
			t.Fatalf("error field = %q", errStr)
		}
	})

	t.Run("truncated xml returns partial items incomplete", func(t *testing.T) {
		body := `<rss version="2.0"><channel>
<item><link>/job/First/123456789/</link><title>First</title></item>
<item><link>/job/Second/987654321/</link><title>Second`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		defer srv.Close()
		p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`"}`), providerSettings())
		if err != nil {
			t.Fatal(err)
		}
		res := p.Full(context.Background())
		if res.Complete {
			t.Fatalf("expected incomplete: %+v", res)
		}
		if len(res.Items) != 1 || res.Items[0].ExternalID != "123456789" {
			t.Fatalf("partial items = %+v", res.Items)
		}
		if res.Stats["jobs"] != 1 {
			t.Fatalf("stats = %+v", res.Stats)
		}
		if len(res.Anomalies) != 1 || res.Anomalies[0].Kind != "feed_failed" {
			t.Fatalf("anomalies = %+v", res.Anomalies)
		}
	})

	t.Run("wrong root and missing channel", func(t *testing.T) {
		for _, body := range []string{
			`<sitemapindex><sitemap><loc>https://jobs.scotiabank.com/x.xml</loc></sitemap></sitemapindex>`,
			`<rss version="2.0"></rss>`,
		} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(body))
			}))
			p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`"}`), providerSettings())
			if err != nil {
				srv.Close()
				t.Fatal(err)
			}
			res := p.Full(context.Background())
			srv.Close()
			if res.Complete || len(res.Items) != 0 || len(res.Anomalies) != 1 || res.Anomalies[0].Kind != "feed_failed" {
				t.Fatalf("body %q result = %+v", body, res)
			}
		}
	})

	t.Run("context canceled has no failure anomaly", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("request should not be sent for canceled context")
		}))
		defer srv.Close()
		p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`"}`), providerSettings())
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		res := p.Full(ctx)
		if res.Complete || len(res.Items) != 0 || len(res.Anomalies) != 0 {
			t.Fatalf("result = %+v", res)
		}
	})
}

func TestPostingFallback(t *testing.T) {
	p, err := NewProvider(json.RawMessage(`{"base_url":"https://jobs.scotiabank.com"}`), providerSettings())
	if err != nil {
		t.Fatal(err)
	}
	url := "https://jobs.scotiabank.com/job/Example-Job/123456789/"
	item := source.Item{
		ID:         "scotiabank:123456789",
		ExternalID: "123456789",
		URL:        url,
		Title:      "Example Job",
		Location:   "Toronto, ON, CA, M5H 1H1",
		PostedAt:   "Dec 30, 2026",
	}
	got := p.Posting(item)
	if got.Source.PostingID != "123456789" || got.Source.Provider != "successfactors" || got.URL != url || got.Source.URL != url {
		t.Fatalf("identity = %+v", got)
	}
	if got.Company.Name == nil || *got.Company.Name != "Scotiabank" || got.Title != "Example Job" {
		t.Fatalf("company/title = %+v", got)
	}
	if len(got.Locations) != 1 || got.Locations[0].Text != "Toronto, ON, CA, M5H 1H1" ||
		ptrString(got.Locations[0].City) != "Toronto" || ptrString(got.Locations[0].Region) != "ON" ||
		ptrString(got.Locations[0].Country) != "CA" || ptrString(got.Locations[0].PostalCode) != "M5H 1H1" {
		t.Fatalf("locations = %+v", got.Locations)
	}
	if ptrString(got.PostedOn) != "2026-12-30" {
		t.Fatalf("posted_on = %v", got.PostedOn)
	}
	if got.ApplyURL != nil || got.ClosesOn != nil || got.WorkMode != nil || got.Description != nil {
		t.Fatalf("nullable fields = %+v", got)
	}
	empty := p.Posting(source.Item{ID: "scotiabank:1", ExternalID: "1", URL: "https://jobs.scotiabank.com/job/X/1/", PostedAt: "not-a-date"})
	if empty.Title != "" || empty.PostedOn != nil || len(empty.Locations) != 0 {
		t.Fatalf("empty fallback = %+v", empty)
	}
}

func TestItemFromURLTargetEscaping(t *testing.T) {
	const targetPath = "/job/Ottawa-Customer-Experience-Associate-%2837_5-hours-week%29-Southga%20te-Shopping-Centre-ON-K1V8R9/609148417/"
	var requests atomic.Int32
	var gotRequestURI string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		gotRequestURI = r.RequestURI
		_, _ = w.Write(fixture(t, "scotiabank_detail.html"))
	}))
	defer srv.Close()

	p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`"}`), providerSettings())
	if err != nil {
		t.Fatal(err)
	}
	wantURL := srv.URL + targetPath
	item, err := p.ItemFromURL(wantURL)
	if err != nil {
		t.Fatalf("ItemFromURL(%q): %v", wantURL, err)
	}
	if requests.Load() != 0 {
		t.Fatalf("ItemFromURL made %d requests, want 0", requests.Load())
	}
	if item.ExternalID != "609148417" || item.URL != wantURL {
		t.Fatalf("item = %+v, want external id 609148417 and exact URL %q", item, wantURL)
	}
	if item.ID != "" || item.Title != "" || item.Location != "" || item.PostedAt != "" {
		t.Fatalf("ItemFromURL derived metadata = %+v, want identity only", item)
	}

	item.ID = source.PostingID("scotiabank", item.ExternalID)
	posting, err := p.Enrich(context.Background(), item)
	if err != nil {
		t.Fatalf("Enrich: %v", err)
	}
	if requests.Load() != 1 || gotRequestURI != targetPath {
		t.Fatalf("detail request = %q (count %d), want exact escaped path %q", gotRequestURI, requests.Load(), targetPath)
	}
	if posting.Source.PostingID != "609148417" || posting.URL != wantURL || posting.Source.URL != wantURL {
		t.Fatalf("posting = %+v", posting)
	}

	invalid := []struct {
		name string
		url  string
	}{
		{"wrong origin", "https://example.com" + targetPath},
		{"userinfo", strings.Replace(srv.URL, "http://", "http://user@", 1) + targetPath},
		{"query", wantURL + "?tracking=1"},
		{"fragment", wantURL + "#apply"},
		{"relative input", targetPath},
		{"nonnumeric ID", srv.URL + "/job/Example-Job/not-numeric/"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := p.ItemFromURL(tc.url); err == nil || err.Error() != "scotiabank: invalid detail URL" {
				t.Fatalf("ItemFromURL(%q) error = %v, want scotiabank: invalid detail URL", tc.url, err)
			}
		})
	}
	if requests.Load() != 1 {
		t.Fatalf("invalid URL conversions made requests; total = %d, want 1", requests.Load())
	}
}

func TestEnrichSuccess(t *testing.T) {
	var gotPath, gotAccept, gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAccept = r.Header.Get("Accept")
		gotUA = r.Header.Get("User-Agent")
		_, _ = w.Write(fixture(t, "scotiabank_detail.html"))
	}))
	defer srv.Close()
	p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`"}`), providerSettings())
	if err != nil {
		t.Fatal(err)
	}
	url := srv.URL + "/job/Example-Job/123456789/"
	item := source.Item{
		ID:         "scotiabank:123456789",
		ExternalID: "123456789",
		URL:        url,
		Title:      "Listing Title",
		Location:   "Toronto, ON, CA, M5H 1H1",
		PostedAt:   "Dec 30, 2026",
	}
	got, err := p.Enrich(context.Background(), item)
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/job/Example-Job/123456789/" {
		t.Fatalf("detail path = %q", gotPath)
	}
	if gotAccept != "text/html,application/xhtml+xml" || gotUA != "TestBrowser/1.0" {
		t.Fatalf("headers = Accept:%q UA:%q", gotAccept, gotUA)
	}
	if got.Source.PostingID != "123456789" || got.URL != url {
		t.Fatalf("identity = %+v", got)
	}
	if got.ApplyURL != nil {
		t.Fatalf("apply_url without ATS context = %q", *got.ApplyURL)
	}
	if ptrString(got.Company.Name) != "Scotiabank" {
		t.Fatalf("company = %v", got.Company)
	}
	if got.Title != "Example Job" {
		t.Fatalf("title = %v", got.Title)
	}
	if len(got.Locations) != 1 || got.Locations[0].Text != "Toronto, ON, CA" ||
		got.Locations[0].City == nil || *got.Locations[0].City != "Toronto" ||
		got.Locations[0].Region == nil || *got.Locations[0].Region != "ON" ||
		got.Locations[0].Country == nil || *got.Locations[0].Country != "CA" {
		t.Fatalf("locations = %+v", got.Locations)
	}
	if got.WorkMode != nil {
		t.Fatalf("work_mode = %q", *got.WorkMode)
	}
	if ptrString(got.PostedOn) != "2026-12-03" {
		t.Fatalf("posted_at = %v", got.PostedOn)
	}
	if got.ClosesOn != nil {
		t.Fatalf("closes_on = %v", got.ClosesOn)
	}
	if ptrString(got.Description) != "Example & Description" {
		t.Fatalf("description_text = %q", ptrString(got.Description))
	}
}

func TestEnrichEmitsPageCanonicalTitleAndATSContext(t *testing.T) {
	const badPath = "/job/Ottawa-Customer-Experience-Associate-%2837_5-hours-week%29-Southga%20te-Shopping-Centre-ON-K1V8R9/609148417/"
	const canonicalPath = "/job/Ottawa-Customer-Experience-Associate-%2837_5-hours-week%29-Southgate-Shopping-Centre-ON-K1V8R9/609148417/"
	body := `<html><head>
<link rel="canonical" href="CANONICAL_ORIGIN` + canonicalPath + `" />
</head><body>
<h1><span class="joblayouttoken-label">Title: </span><span itemprop="title">Customer Experience Associate - (37.5 hours / week) - Southgate Shopping Centre</span></h1>
<span itemprop="description">Requisition ID: 282762<br>Join a purpose driven winning team.</span>
<a class="dialogApplyBtn" href="/talentcommunity/apply/609148417/?locale=en_US">Apply</a>
<script>j2w.init({ssoCompanyId: 'scotiabank', ssoUrl: 'https://career17.sapsf.com'});</script>
</body></html>`
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.ReplaceAll(body, "CANONICAL_ORIGIN", srvURL)))
	}))
	defer srv.Close()
	srvURL = srv.URL
	p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`"}`), providerSettings())
	if err != nil {
		t.Fatal(err)
	}
	item := source.Item{
		ID:         "scotiabank:609148417",
		ExternalID: "609148417",
		URL:        srv.URL + badPath,
	}
	got, err := p.Enrich(context.Background(), item)
	if err != nil {
		t.Fatal(err)
	}
	if got.Source.URL != srv.URL+badPath {
		t.Fatalf("source.url = %q, want requested item URL", got.Source.URL)
	}
	if got.URL != srv.URL+canonicalPath {
		t.Fatalf("url = %q, want page canonical %q", got.URL, srv.URL+canonicalPath)
	}
	if got.Title != "Customer Experience Associate - (37.5 hours / week) - Southgate Shopping Centre" {
		t.Fatalf("title = %v", got.Title)
	}
	wantATS := "https://career17.sapsf.com/careers?company=scotiabank&career_ns=job_application&career_job_req_id=282762"
	if ptrString(got.ApplyURL) != wantATS || ptrString(got.RequisitionID) != "282762" {
		t.Fatalf("apply_url/requisition_id = %q/%q", ptrString(got.ApplyURL), ptrString(got.RequisitionID))
	}
	if h := got.Employment.HoursPerWeek; h == nil || *h.Min != 37.5 || *h.Max != 37.5 {
		t.Fatalf("hours_per_week = %+v", h)
	}

	t.Run("canonical id mismatch falls back to item URL", func(t *testing.T) {
		badBody := `<html><head><link rel="canonical" href="CANONICAL_ORIGIN/job/Other/999999999/"></head><body>
<h1>Title</h1><span itemprop="description">Text</span></body></html>`
		var srv2URL string
		srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(strings.ReplaceAll(badBody, "CANONICAL_ORIGIN", srv2URL)))
		}))
		defer srv2.Close()
		p2, err := NewProvider(json.RawMessage(`{"base_url":"`+srv2.URL+`"}`), providerSettings())
		if err != nil {
			t.Fatal(err)
		}
		srv2URL = srv2.URL
		wantURL := srv2.URL + "/job/Title/777777777/"
		got2, err := p2.Enrich(context.Background(), source.Item{
			ID: "scotiabank:777777777", ExternalID: "777777777", URL: wantURL,
		})
		if err != nil {
			t.Fatal(err)
		}
		if got2.URL != wantURL {
			t.Fatalf("url = %q, want fallback %q", got2.URL, wantURL)
		}
	})
}

func TestEnrichMetadataOverridesFallbacksAndDescriptionScope(t *testing.T) {
	t.Run("metadata overrides and validThrough", func(t *testing.T) {
		body := `<html><head>
<meta itemprop="addressLocality" content="Vancouver">
<meta itemprop="addressRegion" content="BC">
<meta itemprop="addressCountry" content="CA">
<meta itemprop="hiringOrganization" content="Scotiabank Test">
<meta itemprop="validThrough" content="2027-02-22">
</head><body>
<h1>Detail Title</h1>
<span itemprop="description">In &amp; <b>Out</b><script>bad()</script><img src="data:image/png;base64,AAA"></span>
<p>Outside page text</p>
<a class="dialogApplyBtn" href="/apply/42">Apply</a>
</body></html>`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		defer srv.Close()
		p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`"}`), providerSettings())
		if err != nil {
			t.Fatal(err)
		}
		url := srv.URL + "/job/Detail/555555555/"
		item := source.Item{
			ID:         "scotiabank:555555555",
			ExternalID: "555555555",
			URL:        url,
			Title:      "Listing Title",
			Location:   "Toronto, ON, CA, M5H 1H1",
			PostedAt:   "Dec 30, 2026",
		}
		got, err := p.Enrich(context.Background(), item)
		if err != nil {
			t.Fatal(err)
		}
		if got.Title != "Detail Title" {
			t.Fatalf("title = %v", got.Title)
		}
		if ptrString(got.Company.Name) != "Scotiabank Test" {
			t.Fatalf("company = %v", got.Company)
		}
		if len(got.Locations) != 1 || got.Locations[0].Text != "Vancouver, BC, CA" ||
			*locsCity(got.Locations[0]) != "Vancouver" || *locsRegion(got.Locations[0]) != "BC" || *locsCountry(got.Locations[0]) != "CA" {
			t.Fatalf("locations = %+v", got.Locations)
		}
		if ptrString(got.PostedOn) != "2026-12-30" {
			t.Fatalf("posted_at fallback = %v", got.PostedOn)
		}
		if ptrString(got.ClosesOn) != "2027-02-22" {
			t.Fatalf("closes_on = %v", got.ClosesOn)
		}
		if ptrString(got.Description) != "In & Out" {
			t.Fatalf("description_text = %q", ptrString(got.Description))
		}
		if strings.Contains(*got.Description, "Outside") || strings.Contains(*got.Description, "AAA") || strings.Contains(*got.Description, "bad()") {
			t.Fatalf("description leaked page content: %q", *got.Description)
		}
	})

	t.Run("empty h1 and missing apply fall back", func(t *testing.T) {
		body := `<html><body><h1> </h1><span itemprop="description">Description</span>
<a class="dialogApplyBtn" href="https://example.com/apply">Apply</a></body></html>`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		defer srv.Close()
		p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`"}`), providerSettings())
		if err != nil {
			t.Fatal(err)
		}
		url := srv.URL + "/job/Fallback/666666666/"
		item := source.Item{
			ID:         "scotiabank:666666666",
			ExternalID: "666666666",
			URL:        url,
			Title:      "Listing Title",
			Location:   "Ottawa, ON, CA",
			PostedAt:   "Dec 28, 2026",
		}
		got, err := p.Enrich(context.Background(), item)
		if err != nil {
			t.Fatal(err)
		}
		if got.Title != "Listing Title" {
			t.Fatalf("title fallback = %v", got.Title)
		}
		if ptrString(got.Company.Name) != "Scotiabank" {
			t.Fatalf("company default = %v", got.Company)
		}
		if len(got.Locations) != 1 || *got.Locations[0].City != "Ottawa" || *got.Locations[0].Region != "ON" || *got.Locations[0].Country != "CA" {
			t.Fatalf("locations fallback = %+v", got.Locations)
		}
		if ptrString(got.PostedOn) != "2026-12-28" {
			t.Fatalf("posted_at fallback = %v", got.PostedOn)
		}
	})
}

func locsCity(l event.Location) *string    { return l.City }
func locsRegion(l event.Location) *string  { return l.Region }
func locsCountry(l event.Location) *string { return l.Country }

func TestEnrichRejectsInvalidIdentity(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		_, _ = w.Write(fixture(t, "scotiabank_detail.html"))
	}))
	defer srv.Close()
	p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`"}`), providerSettings())
	if err != nil {
		t.Fatal(err)
	}
	cases := []source.Item{
		{ID: "scotiabank:123456789", ExternalID: "123456789", URL: srv.URL + "/job/Mismatch/999999999/"},
		{ID: "scotiabank:123456789", ExternalID: "123456789", URL: "https://example.com/job/Example-Job/123456789/"},
		{ID: "scotiabank:123456789", ExternalID: "123456789", URL: "/job/Example-Job/123456789/"},
		{ID: "scotiabank:123456789", ExternalID: "123456789", URL: srv.URL + "/job/Example-Job/123456789/?tracking=1"},
	}
	for _, item := range cases {
		_, err := p.Enrich(context.Background(), item)
		if err == nil {
			t.Fatalf("expected identity error for %q", item.URL)
		}
		if strings.Contains(err.Error(), item.URL) || strings.Contains(err.Error(), "Example & Description") {
			t.Fatalf("error leaked data: %q", err.Error())
		}
	}
	if n.Load() != 0 {
		t.Fatalf("detail requests = %d, want 0", n.Load())
	}
}

func TestEnrichMissingMarkersErrorsWithoutLeakingData(t *testing.T) {
	for _, name := range []string{"missing h1", "missing description"} {
		t.Run(name, func(t *testing.T) {
			body := `<html><body><span itemprop="description">HIDDEN DESCRIPTION</span></body></html>`
			if name == "missing description" {
				body = `<html><body><h1>Title</h1><p>HIDDEN DESCRIPTION</p></body></html>`
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(body))
			}))
			defer srv.Close()
			p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`"}`), providerSettings())
			if err != nil {
				t.Fatal(err)
			}
			url := srv.URL + "/job/Broken/777777777/"
			_, err = p.Enrich(context.Background(), source.Item{
				ID: "scotiabank:777777777", ExternalID: "777777777", URL: url,
			})
			if err == nil {
				t.Fatal("expected detail error")
			}
			if strings.Contains(err.Error(), "HIDDEN DESCRIPTION") || strings.Contains(err.Error(), url) || strings.Contains(err.Error(), srv.URL) {
				t.Fatalf("error leaked description/URL data: %q", err.Error())
			}
		})
	}
}

// A posting must hash the same however it was discovered, or consumers would
// read a targeted refetch as an edit.
func TestEnrichHashIndependentOfDiscovery(t *testing.T) {
	body := `<html><head><meta itemprop="addressLocality" content="Ottawa"><meta itemprop="addressRegion" content="ON">
<meta itemprop="addressCountry" content="CA"><meta itemprop="datePosted" content="Fri Dec 18 00:00:00 UTC 2026"></head><body>
<h1><span itemprop="title">Associate - (18.75-22.5 hours/week)</span></h1>
<span itemprop="description"><p>Location(s):  Canada : Ontario : Ottawa <br><br>About us</p></span></body></html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`"}`), providerSettings())
	if err != nil {
		t.Fatal(err)
	}
	direct := source.Item{ExternalID: "5", URL: srv.URL + "/job/A/5/"}
	listed := direct
	listed.Title, listed.Location, listed.PostedAt = "Listing", "Ottawa, ON, CA, K1V8R9", "Dec 30, 2026"
	var jobs []event.Job
	for _, item := range []source.Item{direct, listed} {
		j, err := p.Enrich(context.Background(), item)
		if err != nil {
			t.Fatal(err)
		}
		if err := event.Seal(&j); err != nil {
			t.Fatal(err)
		}
		jobs = append(jobs, j)
	}
	if jobs[0].ContentHash != jobs[1].ContentHash {
		t.Fatalf("hash differs by discovery:\n%+v\n%+v", jobs[0], jobs[1])
	}
	if jobs[0].Locations[0].Text != "Canada : Ontario : Ottawa" {
		t.Fatalf("location text = %q", jobs[0].Locations[0].Text)
	}
	if h := jobs[0].Employment.HoursPerWeek; h == nil || *h.Min != 18.75 || *h.Max != 22.5 {
		t.Fatalf("hours_per_week = %+v", h)
	}
}
