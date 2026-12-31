package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"jobscollector/internal/source"
)

type healthTestLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *healthTestLog) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *healthTestLog) lines() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := string(b.buf.Bytes())
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return strings.Split(strings.TrimRight(s, "\n"), "\n")
}

type healthBody struct {
	Status        string  `json:"status"`
	LastSuccessAt *string `json:"last_success_at"`
}

type gatedProvider struct {
	*fakeProvider
	once    sync.Once
	entered chan struct{}
	release chan struct{}
}

func (g *gatedProvider) Fast(ctx context.Context) source.Result {
	g.once.Do(func() {
		close(g.entered)
		select {
		case <-g.release:
		case <-ctx.Done():
		}
	})
	return g.fakeProvider.Fast(ctx)
}

func TestHealthEndpointLifecycle(t *testing.T) {
	clock := newFakeClock()
	cfg := testConfig(t, "https://example.invalid")
	cfg.Health.Addr = "127.0.0.1:0"
	seedState(t, cfg, nil)

	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseFn()
	gated := &gatedProvider{
		fakeProvider: &fakeProvider{},
		entered:      make(chan struct{}),
		release:      release,
	}
	providers := map[string]source.Provider{"rbc": gated}
	logs := &healthTestLog{}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		errCh <- runWithProviders(ctx, cfg, providers, false, false, logs, clock.Now)
	}()

	select {
	case <-gated.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("provider fast call did not start")
	}

	var addr string
	deadline := time.Now().Add(2 * time.Second)
	for addr == "" {
		for _, line := range logs.lines() {
			var m map[string]any
			if err := json.Unmarshal([]byte(line), &m); err != nil {
				continue
			}
			if m["event"] != "health_listening" {
				continue
			}
			s, _ := m["addr"].(string)
			if s != "" {
				addr = s
			}
		}
		if addr == "" {
			if time.Now().After(deadline) {
				t.Fatal("health_listening log line not observed")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	baseURL := "http://" + addr
	client := &http.Client{Timeout: time.Second}

	getHealth := func(path string) (int, http.Header, healthBody) {
		t.Helper()
		resp, err := client.Get(baseURL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
			t.Fatalf("GET %s Content-Type = %q", path, ct)
		}
		if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("GET %s Cache-Control = %q", path, cc)
		}
		var body healthBody
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatalf("decode %s body %q: %v", path, raw, err)
		}
		return resp.StatusCode, resp.Header, body
	}

	code, _, body := getHealth("/health")
	if code != http.StatusServiceUnavailable || body.Status != "starting" || body.LastSuccessAt != nil {
		t.Fatalf("before first cycle = %d %+v, want 503 starting null", code, body)
	}

	rootResp, err := client.Get(baseURL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	rootRaw, err := io.ReadAll(rootResp.Body)
	rootResp.Body.Close()
	if err != nil {
		t.Fatalf("read /: %v", err)
	}
	const wantRoot = "jobs-collector\n\n  ʕ•ᴥ•ʔ\n\nProbe: GET /health\n"
	if rootResp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", rootResp.StatusCode)
	}
	if ct := rootResp.Header.Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Fatalf("GET / Content-Type = %q, want text/plain; charset=utf-8", ct)
	}
	if string(rootRaw) != wantRoot {
		t.Fatalf("GET / body = %q, want %q", rootRaw, wantRoot)
	}

	postRoot, err := client.Post(baseURL+"/", "text/plain", nil)
	if err != nil {
		t.Fatalf("POST /: %v", err)
	}
	_, _ = io.Copy(io.Discard, postRoot.Body)
	postRoot.Body.Close()
	if postRoot.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST / status = %d, want 405", postRoot.StatusCode)
	}
	if allow := postRoot.Header.Get("Allow"); allow != "GET" {
		t.Fatalf("POST / Allow = %q, want GET", allow)
	}

	notFound, err := client.Get(baseURL + "/unknown")
	if err != nil {
		t.Fatalf("GET unknown path: %v", err)
	}
	_, _ = io.Copy(io.Discard, notFound.Body)
	notFound.Body.Close()
	if notFound.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown path status = %d, want 404", notFound.StatusCode)
	}

	postResp, err := client.Post(baseURL+"/health", "application/json", nil)
	if err != nil {
		t.Fatalf("POST /health: %v", err)
	}
	_, _ = io.Copy(io.Discard, postResp.Body)
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /health status = %d, want 405", postResp.StatusCode)
	}
	if allow := postResp.Header.Get("Allow"); allow != "GET" {
		t.Fatalf("POST /health Allow = %q, want GET", allow)
	}

	releaseFn()
	wantTS := formatTime(clock.Now())
	var okBody healthBody
	deadline = time.Now().Add(2 * time.Second)
	for {
		resp, err := client.Get(baseURL + "/health")
		if err == nil {
			raw, rerr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if rerr != nil {
				t.Fatalf("read health: %v", rerr)
			}
			if resp.StatusCode == http.StatusOK {
				if err := json.Unmarshal(raw, &okBody); err != nil {
					t.Fatalf("decode health body %q: %v", raw, err)
				}
				if okBody.Status != "ok" {
					t.Fatalf("ok status = %q, want ok", okBody.Status)
				}
				if okBody.LastSuccessAt == nil || *okBody.LastSuccessAt != wantTS {
					t.Fatalf("last_success_at = %v, want %q", okBody.LastSuccessAt, wantTS)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("health did not become 200: last status %d body %s", resp.StatusCode, raw)
			}
		} else if time.Now().After(deadline) {
			t.Fatalf("poll health: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}

	clock.Advance(2*time.Duration(cfg.Polling.FastIntervalSeconds)*time.Second + time.Nanosecond)
	code, _, body = getHealth("/health")
	if code != http.StatusServiceUnavailable || body.Status != "stale" ||
		body.LastSuccessAt == nil || *body.LastSuccessAt != wantTS {
		t.Fatalf("after staleness threshold = %d %+v, want 503 stale %q", code, body, wantTS)
	}

	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("runWithProviders returned %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("daemon did not stop within 2s after cancel")
	}
}

func TestHealthListenFailure(t *testing.T) {
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()

	srv, err := startHealthServer(held.Addr().String(), http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), nil)
	if err == nil {
		if srv != nil {
			_ = srv.Close()
		}
		t.Fatal("startHealthServer on occupied address succeeded, want bind error")
	}
	if srv != nil {
		t.Fatalf("startHealthServer on occupied address returned server %v, want nil", srv)
	}
}
