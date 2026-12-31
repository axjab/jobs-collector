package scotiabank

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSearchRequestAndBody(t *testing.T) {
	var gotMethod, gotPath, gotQuery, gotAccept, gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotAccept = r.Header.Get("Accept")
		gotUA = r.Header.Get("User-Agent")
		_, _ = w.Write(fixture(t, "scotiabank_search.html"))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, providerSettings())
	body, err := c.Search(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodGet || gotPath != "/search/" || gotQuery != "q=&sortColumn=referencedate&sortDirection=desc&startrow=0" {
		t.Fatalf("request = %s %s?%s", gotMethod, gotPath, gotQuery)
	}
	if gotAccept != "text/html,application/xhtml+xml" || gotUA != "TestBrowser/1.0" {
		t.Fatalf("headers = Accept:%q UA:%q", gotAccept, gotUA)
	}
	if !bytes.Equal(body, fixture(t, "scotiabank_search.html")) {
		t.Fatal("search body mismatch")
	}
}

func TestFeedRequestAndParse(t *testing.T) {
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
	c := NewClient(srv.URL, providerSettings())
	items, invalid, err := c.Feed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/sitemap_index.xml" {
		t.Fatalf("feed path = %q", gotPath)
	}
	if gotAccept != "application/rss+xml,application/xml;q=0.9,text/xml;q=0.8" || gotUA != "TestBrowser/1.0" {
		t.Fatalf("headers = Accept:%q UA:%q", gotAccept, gotUA)
	}
	if invalid != 0 || len(items) != 2 {
		t.Fatalf("items=%d invalid=%d", len(items), invalid)
	}
	if items[0].ExternalID != "123456789" || items[0].URL != srv.URL+"/job/Example-Job/123456789/" || items[0].Location != "Toronto, ON, CA, M5H 1H1" {
		t.Fatalf("item[0] = %+v", items[0])
	}
}

func TestFeedGzipDecoded(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			t.Errorf("Accept-Encoding = %q", r.Header.Get("Accept-Encoding"))
		}
		w.Header().Set("Content-Encoding", "gzip")
		body := bytes.ReplaceAll(fixture(t, "scotiabank_feed.xml"), []byte("https://jobs.scotiabank.com"), []byte(srv.URL))
		gz := gzip.NewWriter(w)
		_, _ = gz.Write(body)
		if err := gz.Close(); err != nil {
			t.Errorf("gzip close: %v", err)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL, providerSettings())
	items, invalid, err := c.Feed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if invalid != 0 || len(items) != 2 {
		t.Fatalf("items=%d invalid=%d", len(items), invalid)
	}
}

func TestSearchRetries(t *testing.T) {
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
					_, _ = w.Write(fixture(t, "scotiabank_search.html"))
				}
			}))
			defer srv.Close()
			settings := providerSettings()
			settings.MaxRetries = tc.maxRetries
			c := NewClient(srv.URL, settings)
			_, err := c.Search(context.Background())
			if tc.wantErr && err == nil {
				t.Fatal("expected error")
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

func TestFeedRetryThenStream(t *testing.T) {
	var n atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		body := bytes.ReplaceAll(fixture(t, "scotiabank_feed.xml"), []byte("https://jobs.scotiabank.com"), []byte(srv.URL))
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	settings := providerSettings()
	settings.MaxRetries = 1
	c := NewClient(srv.URL, settings)
	items, invalid, err := c.Feed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n.Load() != 2 || invalid != 0 || len(items) != 2 {
		t.Fatalf("requests=%d items=%d invalid=%d", n.Load(), len(items), invalid)
	}
}

func TestRetryDelay(t *testing.T) {
	c := NewClient("https://jobs.scotiabank.com", providerSettings())
	h := http.Header{}
	h.Set("Retry-After", "999")
	if got := c.retryDelay(1, h); got != 120*time.Second {
		t.Fatalf("Retry-After cap = %v", got)
	}
	h.Set("Retry-After", "5")
	if got := c.retryDelay(1, h); got != 5*time.Second {
		t.Fatalf("Retry-After seconds = %v", got)
	}
	h.Set("Retry-After", "0")
	if got := c.retryDelay(1, h); got != 0 {
		t.Fatalf("Retry-After zero = %v", got)
	}
	for attempt, want := range map[int]time.Duration{1: 2 * time.Second, 2: 4 * time.Second, 3: 8 * time.Second, 4: 16 * time.Second, 5: 30 * time.Second, 10: 30 * time.Second} {
		if got := c.retryDelay(attempt, nil); got != want {
			t.Errorf("retryDelay(%d) = %v, want %v", attempt, got, want)
		}
	}
}

func TestNon200ErrorDoesNotLeakBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("SECRETBODY"))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, providerSettings())
	_, err := c.Search(context.Background())
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "HTTP 403") || strings.Contains(err.Error(), "SECRETBODY") {
		t.Fatalf("error = %q", err.Error())
	}
}

func TestDetailThrottleAndHeaders(t *testing.T) {
	var mu sync.Mutex
	var times []time.Time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "text/html,application/xhtml+xml" {
			t.Errorf("Accept = %q", r.Header.Get("Accept"))
		}
		if r.Header.Get("User-Agent") != "TestBrowser/1.0" {
			t.Errorf("UA = %q", r.Header.Get("User-Agent"))
		}
		if r.URL.Path != "/job/Example-Job/123456789/" {
			t.Errorf("path = %q", r.URL.Path)
		}
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
		_, _ = w.Write(fixture(t, "scotiabank_detail.html"))
	}))
	defer srv.Close()
	settings := providerSettings()
	settings.DetailMinIntervalMS = 30
	c := NewClient(srv.URL, settings)
	url := srv.URL + "/job/Example-Job/123456789/"
	for range 2 {
		body, err := c.Detail(context.Background(), url)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(body, []byte("Example Job")) {
			t.Fatal("detail body missing fixture content")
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

func TestDetailContextCancellationDuringThrottle(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		_, _ = w.Write(fixture(t, "scotiabank_detail.html"))
	}))
	defer srv.Close()
	settings := providerSettings()
	settings.DetailMinIntervalMS = 1000
	c := NewClient(srv.URL, settings)
	url := srv.URL + "/job/Example-Job/123456789/"
	if _, err := c.Detail(context.Background(), url); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.Detail(ctx, url)
	if err == nil {
		t.Fatal("expected cancellation error")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("throttle cancellation took %v", elapsed)
	}
	if n.Load() != 1 {
		t.Fatalf("requests = %d, want 1", n.Load())
	}
}

func TestBackoffContextCancellation(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.Header().Set("Retry-After", "10")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	settings := providerSettings()
	settings.MaxRetries = 3
	c := NewClient(srv.URL, settings)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.Search(ctx)
	if err == nil {
		t.Fatal("expected cancellation error")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("backoff cancellation took %v", elapsed)
	}
	if n.Load() != 1 {
		t.Fatalf("requests = %d, want 1", n.Load())
	}
}

func TestBodyCaps(t *testing.T) {
	t.Run("search cap", func(t *testing.T) {
		var n atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n.Add(1)
			_, _ = w.Write(bytes.Repeat([]byte("a"), searchBodyCap+1))
		}))
		defer srv.Close()
		settings := providerSettings()
		settings.MaxRetries = 0
		c := NewClient(srv.URL, settings)
		_, err := c.Search(context.Background())
		if err == nil || !strings.Contains(err.Error(), "exceeds") {
			t.Fatalf("error = %v", err)
		}
		if n.Load() != 1 {
			t.Fatalf("requests = %d, want 1", n.Load())
		}
	})

	t.Run("detail cap", func(t *testing.T) {
		var n atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n.Add(1)
			_, _ = w.Write(bytes.Repeat([]byte("a"), detailBodyCap+1))
		}))
		defer srv.Close()
		settings := providerSettings()
		settings.MaxRetries = 0
		c := NewClient(srv.URL, settings)
		_, err := c.Detail(context.Background(), srv.URL+"/job/Example-Job/123456789/")
		if err == nil || !strings.Contains(err.Error(), "exceeds") {
			t.Fatalf("error = %v", err)
		}
		if n.Load() != 1 {
			t.Fatalf("requests = %d, want 1", n.Load())
		}
	})

	t.Run("feed cap on decoded xml", func(t *testing.T) {
		var n atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n.Add(1)
			w.Header().Set("Content-Encoding", "gzip")
			gz := gzip.NewWriter(w)
			_, _ = io.WriteString(gz, `<rss version="2.0"><channel><item><link>/job/Big/123/</link><description>`)
			chunk := bytes.Repeat([]byte("a"), 1<<20)
			for range 65 {
				if _, err := gz.Write(chunk); err != nil {
					_ = gz.Close()
					return
				}
			}
			_, _ = io.WriteString(gz, `</description></item></channel></rss>`)
			_ = gz.Close()
		}))
		defer srv.Close()
		settings := providerSettings()
		settings.MaxRetries = 0
		settings.RequestTimeoutSeconds = 30
		c := NewClient(srv.URL, settings)
		items, _, err := c.Feed(context.Background())
		if err == nil || !strings.Contains(err.Error(), "exceeds 67108864 bytes") {
			t.Fatalf("error = %v", err)
		}
		if len(items) != 0 {
			t.Fatalf("items = %+v", items)
		}
		if n.Load() != 1 {
			t.Fatalf("requests = %d, want 1", n.Load())
		}
	})
}
