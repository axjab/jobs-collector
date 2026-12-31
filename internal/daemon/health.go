package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"
)

type healthTracker struct {
	now            func() time.Time
	staleAfter     time.Duration
	mu             sync.RWMutex
	lastSuccess    time.Time
	degradedReason string
	delivery       healthDelivery
}

func newHealthTracker(now func() time.Time, staleAfter time.Duration) *healthTracker {
	return &healthTracker{now: now, staleAfter: staleAfter}
}

func (h *healthTracker) markSuccess() {
	h.mu.Lock()
	h.lastSuccess = h.now()
	h.mu.Unlock()
}

func (h *healthTracker) setSnapshot(d healthDelivery, degradedReason string) {
	h.mu.Lock()
	h.delivery = d
	h.degradedReason = degradedReason
	h.mu.Unlock()
}

type healthDelivery struct {
	Sink            string  `json:"sink"`
	PendingEvents   int     `json:"pending_events"`
	PendingBytes    int64   `json:"pending_bytes"`
	OldestPendingAt *string `json:"oldest_pending_at"`
	NatsConnected   *bool   `json:"nats_connected,omitempty"`
}

type healthResponse struct {
	Status        string          `json:"status"`
	LastSuccessAt *string         `json:"last_success_at"`
	Reason        string          `json:"reason,omitempty"`
	Delivery      *healthDelivery `json:"delivery,omitempty"`
}

const healthIndexText = "jobs-collector\n\n  ʕ•ᴥ•ʔ\n\nProbe: GET /health\n"

func serveHealthIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	_, _ = fmt.Fprint(w, healthIndexText)
}

func (h *healthTracker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(healthResponse{Status: "method_not_allowed"})
		return
	}
	h.mu.RLock()
	last := h.lastSuccess
	degraded := h.degradedReason
	delivery := h.delivery
	h.mu.RUnlock()

	resp := healthResponse{}
	if delivery.Sink != "" {
		resp.Delivery = &delivery
	}
	if !last.IsZero() {
		ts := formatTime(last)
		resp.LastSuccessAt = &ts
	}
	code := http.StatusOK
	switch {
	case degraded != "":
		code = http.StatusServiceUnavailable
		resp.Status = "degraded"
		resp.Reason = degraded
	case last.IsZero():
		code = http.StatusServiceUnavailable
		resp.Status = "starting"
	case h.now().Sub(last) > h.staleAfter:
		code = http.StatusServiceUnavailable
		resp.Status = "stale"
		resp.Reason = "stale"
	default:
		resp.Status = "ok"
	}
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(resp)
}

type healthServer struct {
	srv *http.Server
	ln  net.Listener
}

func (s *healthServer) Addr() string {
	return s.ln.Addr().String()
}

func startHealthServer(addr string, handler http.Handler, onError func(error)) (*healthServer, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("daemon: listen health_addr: %w", err)
	}
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}
	s := &healthServer{srv: srv, ln: ln}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			if onError != nil {
				onError(fmt.Errorf("daemon: serve health endpoint: %w", err))
			}
		}
	}()
	return s, nil
}

func (s *healthServer) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.srv.Shutdown(ctx)
}
