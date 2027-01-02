package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jobscollector/internal/config"
	"jobscollector/internal/state"
)

const topic = "private-topic-1234"

func testConfig(t *testing.T) config.Config {
	t.Helper()
	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)
	dir := t.TempDir()
	cfg := config.Config{
		Paths:   config.PathsConfig{StateDir: filepath.Join(dir, "state"), SpoolDir: filepath.Join(dir, "spool")},
		Polling: config.PollingConfig{FastIntervalSeconds: 45},
		Delivery: config.DeliveryConfig{
			Mode:   "spool",
			Outbox: config.OutboxConfig{MaxEvents: 10, MaxBytes: 1 << 20},
		},
		Notifications: config.NotificationsConfig{Channels: []config.NotificationConfig{{Type: "ntfy", URL: server.URL + "/" + topic}}},
		Sources:       []config.SourceConfig{rbcSource("rbc", server.URL)},
	}
	return cfg
}

func rbcSource(id, baseURL string) config.SourceConfig {
	return config.SourceConfig{ID: id, Type: "rbc", Options: json.RawMessage(
		fmt.Sprintf(`{"base_url":%q,"slices":[{"name":"a","selected_fields":{"city":["OTTAWA"]}}]}`, baseURL))}
}

// hold takes the state lock as a process described by info.
func hold(t *testing.T, cfg config.Config, info state.LockInfo) *state.Store {
	t.Helper()
	store, err := state.Open(cfg.Paths.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	info.PID = os.Getpid()
	if err := store.WriteLockInfo(info); err != nil {
		t.Fatal(err)
	}
	return store
}

func daemonInfo(started time.Time, healthAddr string) state.LockInfo {
	return state.LockInfo{StartedAt: started.UTC().Format("2006-01-02T15:04:05.000Z"), Mode: state.ModeDaemon, HealthAddr: healthAddr}
}

// collect runs every section and checks the advice invariant.
func collect(t *testing.T, cfg config.Config, opts Options) (Report, map[string]Check) {
	t.Helper()
	report := Collect(context.Background(), Sections(cfg, opts))
	checks := map[string]Check{}
	for _, section := range report.Sections {
		for _, c := range section.Checks {
			if (c.Status == Warn || c.Status == Fail) && c.Advice == "" {
				t.Errorf("%s is %s without advice", c.Name, c.Status)
			}
			checks[c.Name] = c
		}
	}
	return report, checks
}

func want(t *testing.T, checks map[string]Check, name string, status Status, contains string) {
	t.Helper()
	c, ok := checks[name]
	if !ok || c.Status != status || !strings.Contains(c.Message, contains) {
		t.Errorf("%s = %q %q, want %q containing %q", name, c.Status, c.Message, status, contains)
	}
}

func TestDaemonNotRunning(t *testing.T) {
	cfg := testConfig(t)
	report, checks := collect(t, cfg, Options{CommandSuffix: " --config c.json"})
	want(t, checks, "daemon", Fail, "not running")
	want(t, checks, "health", Info, "not checked")
	want(t, checks, "activity", Info, "not checked")
	want(t, checks, "state", Info, "no state yet")
	want(t, checks, "state_dir", OK, "will be created")
	want(t, checks, "source:rbc", OK, "reachable")
	want(t, checks, "notify:0", OK, "reachable")
	if report.Status != Fail || checks["daemon"].Advice != "Start it: jobs-collector run -d --config c.json" {
		t.Fatalf("status %s advice %q", report.Status, checks["daemon"].Advice)
	}
	if _, err := os.Stat(cfg.Paths.StateDir); !os.IsNotExist(err) {
		t.Fatalf("doctor created the state dir: %v", err)
	}
}

func TestUncleanExitAndOneShot(t *testing.T) {
	cfg := testConfig(t)
	if err := os.MkdirAll(cfg.Paths.StateDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.Paths.StateDir, "lock"), []byte(`{"pid":77,"mode":"daemon"}`), 0o640); err != nil {
		t.Fatal(err)
	}
	_, checks := collect(t, cfg, Options{})
	want(t, checks, "daemon", Fail, "pid 77 exited without a clean shutdown")

	info := daemonInfo(time.Now(), "")
	info.Mode = state.ModeOnce
	hold(t, cfg, info)
	_, checks = collect(t, cfg, Options{})
	want(t, checks, "daemon", Fail, "one-shot run")
	want(t, checks, "health", Info, "not checked")
}

func TestHealthStatuses(t *testing.T) {
	cases := []struct {
		name, body string
		code       int
		status     Status
		contains   string
	}{
		{"ok", `{"status":"ok"}`, 200, OK, "ok"},
		{"starting", `{"status":"starting"}`, 503, Warn, "starting"},
		{"stale", `{"status":"stale","reason":"stale"}`, 503, Warn, "stale"},
		{"degraded", `{"status":"degraded","reason":"outbox_full"}`, 503, Fail, "outbox_full"},
		{"unknown", `{"status":"odd"}`, 200, Fail, "odd"},
		{"error", `nope`, 500, Fail, "500"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.code)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			cfg := testConfig(t)
			hold(t, cfg, daemonInfo(time.Now(), server.Listener.Addr().String()))
			_, checks := collect(t, cfg, Options{})
			want(t, checks, "daemon", OK, "running in foreground")
			want(t, checks, "health", tc.status, tc.contains)
		})
	}
}

func TestActivity(t *testing.T) {
	cfg := testConfig(t)
	now := time.Now()
	store := hold(t, cfg, daemonInfo(now.Add(-time.Hour), ""))
	if err := store.Save(); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(cfg.Paths.StateDir, "state.json")
	old := now.Add(-20 * time.Minute)
	if err := os.Chtimes(statePath, old, old); err != nil {
		t.Fatal(err)
	}
	opts := Options{Now: func() time.Time { return now }}
	_, checks := collect(t, cfg, opts)
	want(t, checks, "activity", Fail, "no progress for 20m0s")
	want(t, checks, "health", Info, "endpoint disabled")

	// A daemon restarted a moment ago has not saved yet.
	restarted := daemonInfo(now.Add(-time.Second), "")
	restarted.PID = os.Getpid()
	if err := store.WriteLockInfo(restarted); err != nil {
		t.Fatal(err)
	}
	_, checks = collect(t, cfg, opts)
	want(t, checks, "activity", OK, "ago")
}

func TestConfigChangedSinceStart(t *testing.T) {
	cfg := testConfig(t)
	hold(t, cfg, daemonInfo(time.Now().Add(-time.Hour), ""))
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, checks := collect(t, cfg, Options{ConfigPath: path})
	want(t, checks, "daemon", Warn, "config changed")
}

func TestOutbox(t *testing.T) {
	pending := func(n int, sink string, attempts int) map[string]state.PendingDelivery {
		m := map[string]state.PendingDelivery{}
		for i := range n {
			m[fmt.Sprint(i)] = state.PendingDelivery{PostingID: fmt.Sprintf("rbc:%d", i), Sink: sink, Attempts: attempts, Event: "{}"}
		}
		return m
	}
	cases := []struct {
		name     string
		pending  map[string]state.PendingDelivery
		status   Status
		contains string
	}{
		{"empty", pending(0, state.SinkSpool, 0), OK, "empty"},
		{"full", pending(10, state.SinkNATS, 1), Fail, "full"},
		{"mismatch", pending(2, state.SinkNATS, 1), Warn, "2 pending for nats"},
		{"retrying", pending(1, state.SinkSpool, 3), Warn, "1 retrying"},
		{"near", pending(8, state.SinkSpool, 0), Warn, "8 of 10 events"},
		{"some", pending(7, state.SinkSpool, 0), OK, "7 pending"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig(t)
			store, err := state.Open(cfg.Paths.StateDir)
			if err != nil {
				t.Fatal(err)
			}
			store.State().PendingDelivery = tc.pending
			if err := store.Save(); err != nil {
				t.Fatal(err)
			}
			store.Close()
			_, checks := collect(t, cfg, Options{})
			want(t, checks, "outbox", tc.status, tc.contains)
			want(t, checks, "state", Warn, "first full pass pending: rbc")
		})
	}
}

func TestBrokenStateAndCommands(t *testing.T) {
	cfg := testConfig(t)
	if err := os.MkdirAll(cfg.Paths.StateDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.Paths.StateDir, "state.json"), []byte("{"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.Paths.StateDir, "hook.sh"), []byte("#!/bin/sh\n"), 0o750); err != nil {
		t.Fatal(err)
	}
	cfg.Delivery.Hook.Cmd = []string{"./hook.sh"}
	cfg.Notifications.AlertCmd = []string{"jobs-collector-no-such-command"}
	_, checks := collect(t, cfg, Options{})
	want(t, checks, "state", Fail, "parse state.json")
	want(t, checks, "outbox", Info, "not checked")
	want(t, checks, "hook", OK, "hook.sh")
	want(t, checks, "alert_cmd", Fail, "not found")
}

func TestUnwritableDirectory(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores permissions")
	}
	cfg := testConfig(t)
	locked := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	cfg.Paths.SpoolDir = locked
	_, checks := collect(t, cfg, Options{})
	want(t, checks, "spool_dir", Fail, "no write access")
	cfg.Paths.SpoolDir = filepath.Join(locked, "spool")
	_, checks = collect(t, cfg, Options{})
	want(t, checks, "spool_dir", Fail, "no write access")
}

func closedAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	return "http://" + address
}

func TestUnreachable(t *testing.T) {
	cfg := testConfig(t)
	down := closedAddress(t)
	cfg.Sources = append(cfg.Sources, rbcSource("other", down))
	cfg.Notifications.Channels[0].URL = down + "/" + topic
	_, checks := collect(t, cfg, Options{})
	want(t, checks, "source:rbc", OK, "reachable")
	want(t, checks, "source:other", Warn, "unreachable")
	want(t, checks, "notify:0", Warn, "unreachable")

	cfg.Sources = []config.SourceConfig{rbcSource("rbc", down), rbcSource("other", down)}
	_, checks = collect(t, cfg, Options{})
	want(t, checks, "source:rbc", Fail, "unreachable")
	want(t, checks, "source:other", Fail, "unreachable")
}

func TestNATSStream(t *testing.T) {
	cfg := testConfig(t)
	cfg.Delivery.Mode = "nats"
	cfg.Delivery.NATS.Stream = "JOBS"
	check := func(exists bool, err error) Options {
		return Options{CheckStream: func(context.Context, config.Config) (bool, error) { return exists, err }}
	}
	_, checks := collect(t, cfg, check(false, nil))
	want(t, checks, "nats", Warn, "stream JOBS does not exist yet")
	_, checks = collect(t, cfg, check(true, nil))
	want(t, checks, "nats", OK, "ready")
	_, checks = collect(t, cfg, check(false, errors.New("refused")))
	want(t, checks, "nats", Fail, "refused")
}

func TestJSONHidesSecrets(t *testing.T) {
	t.Setenv("JOBS_COLLECTOR_DELIVERY_NATS_URL", "nats://user:hunter2@example.invalid")
	cfg := testConfig(t)
	report, checks := collect(t, cfg, Options{})
	want(t, checks, "environment", Info, "JOBS_COLLECTOR_DELIVERY_NATS_URL")
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{topic, "hunter2"} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("report leaks %q: %s", secret, data)
		}
	}
	cfg.Notifications.Channels[0].URL = closedAddress(t) + "/" + topic
	report, _ = collect(t, cfg, Options{})
	if data, _ = json.Marshal(report); strings.Contains(string(data), topic) {
		t.Fatalf("unreachable channel leaks topic: %s", data)
	}
}
