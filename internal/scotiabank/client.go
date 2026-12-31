package scotiabank

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"jobscollector/internal/source"
)

const (
	searchBodyCap = 2 << 20
	detailBodyCap = 2 << 20
	feedBodyCap   = 64 << 20
)

// ErrBadResponse marks malformed or semantically invalid Scotiabank responses.
var ErrBadResponse = errors.New("scotiabank: bad response")

// Client talks to the Scotiabank SuccessFactors endpoints.
type Client struct {
	baseURL    string
	base       *url.URL
	settings   source.HTTPSettings
	httpClient *http.Client

	detailMu        sync.Mutex
	lastDetailStart time.Time
}

// NewClient creates a Scotiabank client.
func NewClient(baseURL string, settings source.HTTPSettings) *Client {
	base, _ := url.Parse(baseURL)
	return &Client{
		baseURL:    baseURL,
		base:       base,
		settings:   settings,
		httpClient: &http.Client{Timeout: time.Duration(settings.RequestTimeoutSeconds) * time.Second},
	}
}

func (c *Client) searchURL() string {
	return c.baseURL + "/search/?q=&sortColumn=referencedate&sortDirection=desc&startrow=0"
}

func (c *Client) feedURL() string {
	return c.baseURL + "/sitemap_index.xml"
}

// Search fetches the first page of SuccessFactors search results as HTML.
func (c *Client) Search(ctx context.Context) ([]byte, error) {
	headers := map[string]string{"Accept": "text/html,application/xhtml+xml"}
	return c.do(ctx, http.MethodGet, c.searchURL(), headers, searchBodyCap, false)
}

// Feed fetches and incrementally parses the RSS postings feed.
func (c *Client) Feed(ctx context.Context) ([]source.Item, int, error) {
	if c.base == nil || c.base.Scheme == "" || c.base.Host == "" {
		return nil, 0, errors.New("scotiabank: invalid base URL")
	}
	var items []source.Item
	var invalid int
	headers := map[string]string{"Accept": "application/rss+xml,application/xml;q=0.9,text/xml;q=0.8"}
	err := c.stream(ctx, http.MethodGet, c.feedURL(), headers, feedBodyCap, false, func(r io.Reader) error {
		var parseErr error
		items, invalid, parseErr = parseFeed(r, c.base)
		return parseErr
	})
	if err != nil {
		return items, invalid, err
	}
	return items, invalid, nil
}

// Detail fetches a job detail page. Detail GETs are globally throttled to
// detail_min_interval_ms between request starts.
func (c *Client) Detail(ctx context.Context, rawURL string) ([]byte, error) {
	headers := map[string]string{"Accept": "text/html,application/xhtml+xml"}
	return c.do(ctx, http.MethodGet, rawURL, headers, detailBodyCap, true)
}

func retryableStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests, http.StatusInternalServerError,
		http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

func (c *Client) retryDelay(attempt int, header http.Header) time.Duration {
	if header != nil {
		if h := strings.TrimSpace(header.Get("Retry-After")); h != "" {
			if secs, err := strconv.Atoi(h); err == nil {
				if secs < 0 {
					secs = 0
				}
				d := time.Duration(secs) * time.Second
				if d > 120*time.Second {
					d = 120 * time.Second
				}
				return d
			}
		}
	}
	// attempt is the 1-based retry number: 2s, 4s, 8s, 16s, capped at 30s.
	d := 2 * time.Second
	for i := 1; i < attempt; i++ {
		if d >= 30*time.Second {
			return 30 * time.Second
		}
		d *= 2
	}
	if d > 30*time.Second {
		d = 30 * time.Second
	}
	return d
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (c *Client) waitDetail(ctx context.Context) error {
	c.detailMu.Lock()
	defer c.detailMu.Unlock()
	if !c.lastDetailStart.IsZero() {
		wait := time.Duration(c.settings.DetailMinIntervalMS)*time.Millisecond - time.Since(c.lastDetailStart)
		if wait > 0 {
			t := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				t.Stop()
				return ctx.Err()
			case <-t.C:
			}
		}
	}
	c.lastDetailStart = time.Now()
	return nil
}

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("response body exceeds %d bytes", limit)
	}
	return data, nil
}

type limitCountReader struct {
	r        io.Reader
	limit    int64
	consumed int64
}

func (l *limitCountReader) Read(p []byte) (int, error) {
	n, err := l.r.Read(p)
	if n > 0 {
		l.consumed += int64(n)
		if l.consumed > l.limit {
			return 0, fmt.Errorf("response body exceeds %d bytes", l.limit)
		}
	}
	return n, err
}

func (c *Client) newRequest(ctx context.Context, method, rawURL string, body []byte, headers map[string]string) (*http.Request, error) {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.settings.UserAgent)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return req, nil
}

func (c *Client) maxAttempts() int {
	n := 1 + c.settings.MaxRetries
	if n < 1 {
		return 1
	}
	return n
}

func (c *Client) do(ctx context.Context, method, rawURL string, headers map[string]string, limit int64, throttleDetail bool) ([]byte, error) {
	maxAttempts := c.maxAttempts()
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if throttleDetail {
			if err := c.waitDetail(ctx); err != nil {
				return nil, err
			}
		}
		req, err := c.newRequest(ctx, method, rawURL, nil, headers)
		if err != nil {
			return nil, err
		}
		resp, err := c.httpClient.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			lastErr = err
			if attempt == maxAttempts-1 {
				break
			}
			if err := sleepCtx(ctx, c.retryDelay(attempt+1, nil)); err != nil {
				return nil, err
			}
			continue
		}
		if retryableStatus(resp.StatusCode) {
			resp.Body.Close()
			lastErr = fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
			if attempt == maxAttempts-1 {
				break
			}
			if err := sleepCtx(ctx, c.retryDelay(attempt+1, resp.Header)); err != nil {
				return nil, err
			}
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
		}
		data, readErr := readLimited(resp.Body, limit)
		resp.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		return data, nil
	}
	if lastErr == nil {
		lastErr = errors.New("request failed")
	}
	return nil, lastErr
}

func (c *Client) stream(ctx context.Context, method, rawURL string, headers map[string]string, limit int64, throttleDetail bool, fn func(io.Reader) error) error {
	maxAttempts := c.maxAttempts()
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if throttleDetail {
			if err := c.waitDetail(ctx); err != nil {
				return err
			}
		}
		req, err := c.newRequest(ctx, method, rawURL, nil, headers)
		if err != nil {
			return err
		}
		resp, err := c.httpClient.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			lastErr = err
			if attempt == maxAttempts-1 {
				break
			}
			if err := sleepCtx(ctx, c.retryDelay(attempt+1, nil)); err != nil {
				return err
			}
			continue
		}
		if retryableStatus(resp.StatusCode) {
			resp.Body.Close()
			lastErr = fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
			if attempt == maxAttempts-1 {
				break
			}
			if err := sleepCtx(ctx, c.retryDelay(attempt+1, resp.Header)); err != nil {
				return err
			}
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
		}
		limited := &limitCountReader{r: io.LimitReader(resp.Body, limit+1), limit: limit}
		parseErr := fn(limited)
		resp.Body.Close()
		if parseErr != nil {
			return parseErr
		}
		return nil
	}
	if lastErr == nil {
		lastErr = errors.New("request failed")
	}
	return lastErr
}
