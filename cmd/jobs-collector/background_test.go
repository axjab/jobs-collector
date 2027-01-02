package main

import (
	"bytes"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"jobscollector/internal/state"
)

// TestMain lets the test binary act as the background child that run -d starts.
func TestMain(m *testing.M) {
	if os.Getenv("JOBS_COLLECTOR_TEST_MAIN") == "1" {
		os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

func TestRunBackgroundUsageErrors(t *testing.T) {
	dir := t.TempDir()
	config := writeCLIConfig(t, dir)
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"validate", "-d"}, "-d is only valid with run"},
		{[]string{"stop", "-d"}, "-d is only valid with run"},
		{[]string{"-d"}, "-d is only valid with run"},
		{[]string{"run", "-d", "--once"}, "-d cannot be used with --once or --full"},
		{[]string{"run", "-d", "--full"}, "-d cannot be used with --once or --full"},
		{[]string{"run", "-d", "https://jobs.rbc.com/x"}, "-d cannot be used with a posting URL"},
		{[]string{"run", "--json"}, "--json is only valid with doctor"},
		{[]string{"run", "-f"}, "-f is only valid with logs"},
		{[]string{"stop", "--once"}, "--once and --full are only valid with run"},
	}
	for _, tc := range cases {
		// Flags must precede the positional URL.
		args := append([]string{}, tc.args...)
		at := min(1, len(args))
		if strings.HasPrefix(args[0], "-") {
			at = 0
		}
		args = append(args[:at], append([]string{"--config", config}, args[at:]...)...)
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != 2 {
			t.Errorf("%v: exit = %d, want 2; stderr=%q", tc.args, code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "jobs-collector: "+tc.want+"\n") {
			t.Errorf("%v: stderr = %q, want %q", tc.args, stderr.String(), tc.want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "state")); !os.IsNotExist(err) {
		t.Fatalf("state dir must not exist: %v", err)
	}
}

// writeBackgroundConfig points the only source at a local server.
func writeBackgroundConfig(t *testing.T, dir, healthAddr string) string {
	t.Helper()
	server := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(server.Close)
	path := writeCLIConfig(t, dir)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	content := strings.Replace(string(data), "https://jobs.rbc.com", server.URL, 1)
	content = strings.Replace(content, `"notifications": {`, `"health": {"addr": "`+healthAddr+`"}, "notifications": {"channels": [], `, 1)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func runCLI(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestBackgroundStartStop(t *testing.T) {
	t.Setenv("JOBS_COLLECTOR_TEST_MAIN", "1")
	dir := t.TempDir()
	config := writeBackgroundConfig(t, dir, "127.0.0.1:0")
	stateDir := filepath.Join(dir, "state")
	t.Cleanup(func() { runCLI("stop", "--config", config) })

	code, stdout, stderr := runCLI("run", "-d", "--config", config)
	if code != 0 {
		t.Fatalf("run -d exit = %d; stderr=%q", code, stderr)
	}
	if !regexp.MustCompile(`running in background \(pid \d+\)`).MatchString(stdout) {
		t.Fatalf("-d stdout = %q", stdout)
	}
	status, err := state.InspectLock(stateDir)
	if err != nil || !status.Held || status.Info == nil || status.Info.Mode != state.ModeDaemon ||
		status.Info.HealthAddr == "" || status.Info.LogPath != filepath.Join(stateDir, "jobs-collector.log") {
		t.Fatalf("lock = %+v %+v, %v", status, status.Info, err)
	}

	code, _, stderr = runCLI("run", "-d", "--config", config)
	if code != 1 || !strings.Contains(stderr, "already running (pid ") {
		t.Fatalf("second -d = %d, %q", code, stderr)
	}
	code, stdout, stderr = runCLI("stop", "--config", config)
	if code != 0 || !strings.Contains(stdout, "stopped (pid ") {
		t.Fatalf("stop = %d, %q %q", code, stdout, stderr)
	}
	status, err = state.InspectLock(stateDir)
	if err != nil || status.Held {
		t.Fatalf("lock after stop = %+v, %v", status, err)
	}
	code, stdout, _ = runCLI("stop", "--config", config)
	if code != 0 || stdout != "jobs-collector: not running\n" {
		t.Fatalf("second stop = %d, %q", code, stdout)
	}
	code, stdout, stderr = runCLI("logs", "--config", config)
	if code != 0 || !strings.Contains(stdout, "daemon started") || !strings.Contains(stdout, `"event":"run_done"`) {
		t.Fatalf("logs = %d, %q %q", code, stdout, stderr)
	}
}

func TestBackgroundStartFailureIsReported(t *testing.T) {
	t.Setenv("JOBS_COLLECTOR_TEST_MAIN", "1")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	dir := t.TempDir()
	config := writeBackgroundConfig(t, dir, listener.Addr().String())
	t.Cleanup(func() { runCLI("stop", "--config", config) })

	code, stdout, stderr := runCLI("run", "-d", "--config", config)
	if code != 1 || stdout != "" || !strings.Contains(stderr, "listen health.addr") {
		t.Fatalf("-d = %d, %q %q", code, stdout, stderr)
	}
}

// A stop that arrives while startup is still connecting must not let run -d report
// a daemon that is about to exit.
func TestBackgroundStopDuringStartup(t *testing.T) {
	t.Setenv("JOBS_COLLECTOR_TEST_MAIN", "1")
	// A NATS server that accepts and stays silent holds the child in startup.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	config := writeBackgroundConfig(t, dir, "127.0.0.1:0")
	data, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	content := strings.Replace(string(data), `"mode": "spool"`, `"mode": "nats"`, 1)
	content = strings.Replace(content, `"url": ""`, `"url": "nats://`+listener.Addr().String()+`"`, 1)
	if err := os.WriteFile(config, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	stopped := make(chan string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			stopped <- err.Error()
			return
		}
		defer conn.Close()
		_, stdout, stderr := runCLI("stop", "--config", config)
		stopped <- stdout + stderr
	}()
	t.Cleanup(func() { runCLI("stop", "--config", config) })
	t.Cleanup(func() { _ = listener.Close() })

	code, stdout, stderr := runCLI("run", "-d", "--config", config)
	if code != 1 || stdout != "" || !strings.Contains(stderr, "stopped before startup finished") {
		t.Fatalf("-d = %d, %q %q", code, stdout, stderr)
	}
	if out := <-stopped; !strings.Contains(out, "stopped (pid ") {
		t.Fatalf("stop = %q", out)
	}
}

func TestLogsWithoutBackgroundLog(t *testing.T) {
	config := writeCLIConfig(t, t.TempDir())
	code, _, stderr := runCLI("logs", "--config", config)
	if code != 1 || !strings.Contains(stderr, "journalctl -u jobs-collector") {
		t.Fatalf("logs = %d, %q", code, stderr)
	}
}
