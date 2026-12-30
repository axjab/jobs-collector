package rbc

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"rbcjobs/internal/config"
)

const (
	widgetsBodyCap = 5 << 20
	detailBodyCap  = 5 << 20
	sitemapBodyCap = 10 << 20
)

// ErrBadResponse marks malformed or semantically invalid RBC widget responses.
var ErrBadResponse = errors.New("rbc: bad response")

// Client talks to the RBC Phenom endpoints.
type Client struct {
	cfg  config.Config
	now  func() time.Time
	http *http.Client

	detailMu        sync.Mutex
	lastDetailStart time.Time
}

// NewClient creates an RBC client. now defaults to time.Now.
func NewClient(cfg config.Config, now func() time.Time) *Client {
	if now == nil {
		now = time.Now
	}
	return &Client{
		cfg:  cfg,
		now:  now,
		http: &http.Client{Timeout: time.Duration(cfg.RequestTimeoutSeconds) * time.Second},
	}
}

// WidgetsQuery describes one refineSearch request.
type WidgetsQuery struct {
	Keywords       string
	SelectedFields map[string][]string
	From           int
	Size           int
}

// ListJob is a job entry from a widgets listing response.
type ListJob struct {
	ReqID    string
	Title    string
	Location string
	PostedAt string
	JobSeqNo string
}

type widgetsRequest struct {
	Lang           string              `json:"lang"`
	DeviceType     string              `json:"deviceType"`
	Country        string              `json:"country"`
	PageName       string              `json:"pageName"`
	DDOKey         string              `json:"ddoKey"`
	From           int                 `json:"from"`
	Jobs           bool                `json:"jobs"`
	Counts         bool                `json:"counts"`
	AllFields      []string            `json:"all_fields"`
	Size           int                 `json:"size"`
	ClearAll       bool                `json:"clearAll"`
	JDs            []any               `json:"jds"`
	Keywords       string              `json:"keywords"`
	SelectedFields map[string][]string `json:"selected_fields"`
}

type widgetsJob struct {
	ReqID            string `json:"reqId"`
	JobID            string `json:"jobId"`
	Title            string `json:"title"`
	Location         string `json:"location"`
	CityStateCountry string `json:"cityStateCountry"`
	PostedDate       string `json:"postedDate"`
	JobSeqNo         string `json:"jobSeqNo"`
}

// WidgetsPage performs one POST /widgets refineSearch request.
func (c *Client) WidgetsPage(ctx context.Context, q WidgetsQuery) (int, []ListJob, error) {
	size := q.Size
	if size <= 0 {
		size = 100
	}
	if size > 100 {
		size = 100
	}
	fields := q.SelectedFields
	if fields == nil {
		fields = map[string][]string{}
	}
	body, err := json.Marshal(widgetsRequest{
		Lang:           "en_us",
		DeviceType:     "desktop",
		Country:        "us",
		PageName:       "search-results",
		DDOKey:         "refineSearch",
		From:           q.From,
		Jobs:           true,
		Counts:         false,
		AllFields:      []string{"category", "country", "state", "city", "type"},
		Size:           size,
		ClearAll:       false,
		JDs:            []any{},
		Keywords:       q.Keywords,
		SelectedFields: fields,
	})
	if err != nil {
		return 0, nil, err
	}
	headers := map[string]string{
		"Content-Type": "application/json",
		"Accept":       "application/json",
		"Referer":      c.cfg.BaseURL + "/ca/en/search-results",
		"Origin":       c.cfg.BaseURL,
	}
	data, err := c.do(ctx, http.MethodPost, c.cfg.BaseURL+"/widgets", body, headers, widgetsBodyCap, false)
	if err != nil {
		return 0, nil, err
	}

	var top struct {
		RefineSearch json.RawMessage `json:"refineSearch"`
	}
	if err := json.Unmarshal(data, &top); err != nil {
		return 0, nil, fmt.Errorf("%w: widgets json: %v", ErrBadResponse, err)
	}
	if len(bytes.TrimSpace(top.RefineSearch)) == 0 || string(bytes.TrimSpace(top.RefineSearch)) == "null" {
		return 0, nil, fmt.Errorf("%w: refineSearch missing", ErrBadResponse)
	}
	var rs struct {
		Status    int                        `json:"status"`
		TotalHits int                        `json:"totalHits"`
		Data      map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(top.RefineSearch, &rs); err != nil {
		return 0, nil, fmt.Errorf("%w: refineSearch parse: %v", ErrBadResponse, err)
	}
	if rs.Status != 200 {
		return 0, nil, fmt.Errorf("%w: refineSearch.status=%d", ErrBadResponse, rs.Status)
	}
	rawJobs, ok := rs.Data["jobs"]
	if !ok || len(bytes.TrimSpace(rawJobs)) == 0 || string(bytes.TrimSpace(rawJobs)) == "null" {
		return 0, nil, fmt.Errorf("%w: data.jobs missing", ErrBadResponse)
	}
	var wjobs []widgetsJob
	if err := json.Unmarshal(rawJobs, &wjobs); err != nil {
		return 0, nil, fmt.Errorf("%w: data.jobs parse: %v", ErrBadResponse, err)
	}
	jobs := make([]ListJob, 0, len(wjobs))
	for _, j := range wjobs {
		reqID, ok := NormalizeReqID(j.ReqID)
		if !ok {
			reqID, ok = NormalizeReqID(j.JobID)
		}
		if !ok {
			continue
		}
		loc := j.Location
		if loc == "" {
			loc = j.CityStateCountry
		}
		jobs = append(jobs, ListJob{
			ReqID:    reqID,
			Title:    j.Title,
			Location: loc,
			PostedAt: j.PostedDate,
			JobSeqNo: j.JobSeqNo,
		})
	}
	return rs.TotalHits, jobs, nil
}

// TotalHits probes the total posting count with size 1 and no filters.
func (c *Client) TotalHits(ctx context.Context) (int, error) {
	total, _, err := c.WidgetsPage(ctx, WidgetsQuery{From: 0, Size: 1})
	return total, err
}

// SitemapIndex returns sitemap URLs from /sitemap_index.xml.
func (c *Client) SitemapIndex(ctx context.Context) ([]string, error) {
	data, err := c.do(ctx, http.MethodGet, c.cfg.BaseURL+"/sitemap_index.xml", nil,
		map[string]string{"Accept": "application/xml"}, sitemapBodyCap, false)
	if err != nil {
		return nil, err
	}
	var idx struct {
		XMLName  xml.Name `xml:"sitemapindex"`
		Sitemaps []struct {
			Loc string `xml:"loc"`
		} `xml:"sitemap"`
	}
	if err := xml.Unmarshal(data, &idx); err != nil {
		return nil, fmt.Errorf("sitemap index parse: %w", err)
	}
	locs := make([]string, 0, len(idx.Sitemaps))
	for _, s := range idx.Sitemaps {
		if loc := strings.TrimSpace(s.Loc); loc != "" {
			locs = append(locs, loc)
		}
	}
	if len(locs) == 0 {
		return nil, errors.New("sitemap index: no sitemap locs")
	}
	return locs, nil
}

// SitemapLocs returns all <loc> values from a sitemap file.
func (c *Client) SitemapLocs(ctx context.Context, sitemapURL string) ([]string, error) {
	data, err := c.do(ctx, http.MethodGet, sitemapURL, nil,
		map[string]string{"Accept": "application/xml"}, sitemapBodyCap, false)
	if err != nil {
		return nil, err
	}
	var set struct {
		XMLName xml.Name `xml:"urlset"`
		URLs    []struct {
			Loc string `xml:"loc"`
		} `xml:"url"`
	}
	if err := xml.Unmarshal(data, &set); err != nil {
		return nil, fmt.Errorf("sitemap parse: %w", err)
	}
	locs := make([]string, 0, len(set.URLs))
	for _, u := range set.URLs {
		if loc := strings.TrimSpace(u.Loc); loc != "" {
			locs = append(locs, loc)
		}
	}
	return locs, nil
}

// Detail fetches and parses a job detail page. Detail GETs are globally
// throttled to detail_min_interval_ms between request starts.
func (c *Client) Detail(ctx context.Context, reqID, slug string) (DetailJob, error) {
	if slug == "" {
		slug = "job"
	}
	u := c.cfg.BaseURL + "/ca/en/job/" + url.PathEscape(reqID) + "/" + url.PathEscape(slug)
	data, err := c.do(ctx, http.MethodGet, u, nil,
		map[string]string{"Accept": "text/html"}, detailBodyCap, true)
	if err != nil {
		return DetailJob{}, err
	}
	return ExtractDetail(data)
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
		wait := time.Duration(c.cfg.DetailMinIntervalMS)*time.Millisecond - time.Since(c.lastDetailStart)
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

func (c *Client) do(ctx context.Context, method, rawURL string, body []byte, headers map[string]string, limit int64, throttleDetail bool) ([]byte, error) {
	maxAttempts := 1 + c.cfg.MaxRetries
	if maxAttempts < 1 {
		maxAttempts = 1
	}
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
		var rdr io.Reader
		if body != nil {
			rdr = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, rawURL, rdr)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", c.cfg.UserAgent)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := c.http.Do(req)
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
		data, readErr := readLimited(resp.Body, limit)
		resp.Body.Close()
		if retryableStatus(resp.StatusCode) {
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
			return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
		}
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
