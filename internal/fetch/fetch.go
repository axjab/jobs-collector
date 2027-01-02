// Package fetch is the paced, retrying HTTP client shared by adapters that page
// through listings.
package fetch

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strconv"
	"strings"
	"sync"
	"time"

	"jobscollector/internal/source"
)

// bodyCap bounds every response body.
const bodyCap = 4 << 20

// Client keeps the cookies a site sets, spaces request starts by
// detail_min_interval_ms and retries throttled or failed requests.
type Client struct {
	settings source.HTTPSettings
	http     *http.Client

	mu        sync.Mutex
	lastStart time.Time
}

// New creates a client.
func New(settings source.HTTPSettings) *Client {
	jar, _ := cookiejar.New(nil) // fails only for invalid options
	return &Client{
		settings: settings,
		http:     &http.Client{Jar: jar, Timeout: time.Duration(settings.RequestTimeoutSeconds) * time.Second},
	}
}

// Do performs one request and returns the body of a 200 response. A non-nil
// body is sent as JSON.
func (c *Client) Do(ctx context.Context, method, rawURL string, body []byte, accept string) ([]byte, error) {
	attempts := max(1+c.settings.MaxRetries, 1)
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		if err := c.pace(ctx); err != nil {
			return nil, err
		}
		data, retryAfter, err := c.once(ctx, method, rawURL, body, accept)
		if err == nil {
			return data, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		lastErr = err
		if retryAfter < 0 || attempt == attempts {
			break
		}
		// Double the wait on each attempt, up to half a minute.
		if err := sleep(ctx, min(retryAfter<<(attempt-1), max(retryAfter, 30*time.Second))); err != nil {
			return nil, err
		}
	}
	return nil, lastErr
}

// once returns the delay before a retry: negative when the failure is final,
// zero when the server allows an immediate retry.
func (c *Client) once(ctx context.Context, method, rawURL string, body []byte, accept string) ([]byte, time.Duration, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, reader)
	if err != nil {
		return nil, -1, err
	}
	req.Header.Set("User-Agent", c.settings.UserAgent)
	req.Header.Set("Accept", accept)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 2 * time.Second, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		err := fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
		switch resp.StatusCode {
		case http.StatusTooManyRequests, http.StatusInternalServerError,
			http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return nil, retryDelay(resp.Header), err
		}
		return nil, -1, err
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, bodyCap+1))
	if err != nil {
		return nil, 2 * time.Second, err
	}
	if len(data) > bodyCap {
		return nil, -1, fmt.Errorf("response body exceeds %d bytes", bodyCap)
	}
	return data, 0, nil
}

func retryDelay(header http.Header) time.Duration {
	if secs, err := strconv.Atoi(strings.TrimSpace(header.Get("Retry-After"))); err == nil && secs >= 0 {
		return min(time.Duration(secs)*time.Second, 2*time.Minute)
	}
	return 5 * time.Second
}

func (c *Client) pace(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.lastStart.IsZero() {
		wait := time.Duration(c.settings.DetailMinIntervalMS)*time.Millisecond - time.Since(c.lastStart)
		if err := sleep(ctx, wait); err != nil {
			return err
		}
	}
	c.lastStart = time.Now()
	return ctx.Err()
}

func sleep(ctx context.Context, d time.Duration) error {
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
