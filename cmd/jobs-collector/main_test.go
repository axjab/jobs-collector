package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunNonTerminalFatalStaysJSON(t *testing.T) {
	var stdout, stderr bytes.Buffer
	missing := filepath.Join(t.TempDir(), "missing.json")
	code := run([]string{"--config", missing}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, stderr.String())
	}
	out := stderr.String()
	if strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
		t.Fatalf("stderr must be exactly one newline-terminated record: %q", out)
	}
	if strings.ContainsAny(out, "\x1b\r") {
		t.Fatalf("redirected fatal contains terminal control bytes: %q", out)
	}
	var rec struct {
		TS      string `json:"ts"`
		Level   string `json:"level"`
		Event   string `json:"event"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSuffix(out, "\n")), &rec); err != nil {
		t.Fatalf("redirected fatal is not valid JSON: %v; raw=%q", err, out)
	}
	if rec.Level != "error" || rec.Event != "fatal" {
		t.Fatalf("level/event = %q/%q, want error/fatal", rec.Level, rec.Event)
	}
	if !strings.Contains(rec.Message, "no such file or directory") {
		t.Fatalf("message = %q, want original filesystem error", rec.Message)
	}
}

func TestRunLongHelpPrintsEmbeddedManual(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"--help"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"JOBS-COLLECTOR(1)",
		"COMMANDS",
		"jobs-collector validate [--config <path>]",
		"jobs-collector run [--config <path>]",
		"verbatim options yes, no, help",
		"CONFIG FILE (first existing wins; never merged)",
		"1. --config <path>",
		"2. JOBS_COLLECTOR_CONFIG",
		"./config.yaml, ./config.yml, ./config.json",
		"$XDG_CONFIG_HOME/jobs-collector/config.yaml|yml|json",
		"~/.config/jobs-collector/config.yaml|yml|json",
		"/etc/jobs-collector/config.yaml|yml|json",
		"VALUE PRIORITY (highest first)",
		"FILTER PRIORITY (highest first)",
		"JOBS_COLLECTOR_FILTER_FILE",
		"LOAD SEQUENCE",
		"FILTER FILE",
		"Do NOT wrap it in filter:",
		"filter_file_discovered",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("long help missing %q; output=%s", want, out)
		}
	}
}

func TestRunShortHelpPrintsUsage(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"-h"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"jobs-collector run [--config <path>] [--once] [--full]",
		"jobs-collector validate [--config <path>]",
		"Validate silently, then run the daemon",
		"Validate config and filter, print the summary, exit 0/1/2",
		"On a terminal, show config and prompt yes/no/help",
		"  --config <path>  YAML or JSON config file",
		"  --once           Run one cycle and exit",
		"  --full           Force the full pass first (requires --once)",
		"  -h               Print this short help and exit",
		"  --help           Print the full manual and exit",
		"EXAMPLES",
		"jobs-collector run --once --full --config config.yaml",
		"Run 'jobs-collector --help' for",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("short help missing %q; output=%s", want, out)
		}
	}
	commands := strings.Index(out, "COMMANDS")
	options := strings.Index(out, "OPTIONS")
	if commands < 0 || options < 0 || commands > options {
		t.Fatalf("subcommands must be the first section; output=%s", out)
	}
	if strings.Contains(out, "\t") {
		t.Fatalf("short help should be space-aligned, not tab-separated: %q", out)
	}
	if strings.Contains(out, "\x1b") {
		t.Fatalf("non-terminal short help contains ANSI escapes: %q", out)
	}
	if !strings.HasSuffix(out, "\n") {
		t.Fatalf("short help must end with a newline: %q", out)
	}
	if strings.Contains(out, "CONFIG LOAD ORDER") {
		t.Fatalf("short help unexpectedly contains long manual: %s", out)
	}
}

func TestRunNoArgsNonTerminal(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(nil, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2; stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "interactive mode requires a terminal") {
		t.Fatalf("stderr = %q, want terminal guard message", stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", stdout.String())
	}
}

const validCLIConfig = `{
  "paths": {"state_dir": "/tmp/jobs-collector-state", "inbox_dir": "/tmp/jobs-collector-inbox"},
  "polling": {"fast_interval_seconds": 45, "full_interval_seconds": 3600, "backfill_emit": false},
  "http": {"user_agent": "TestAgent/1.0", "request_timeout_seconds": 20, "max_retries": 3, "detail_min_interval_ms": 1000},
  "delivery": {
    "mode": "spool", "max_age_seconds": 86400, "event_retention_seconds": 604800,
    "outbox": {"max_events": 1000, "max_bytes": 67108864},
    "hook": {"timeout_seconds": 60, "cmd": []},
    "nats": {"url": "", "stream": "JOBS", "subject_prefix": "jobs.posting", "creds_file": "", "publish_timeout_seconds": 5}
  },
  "notifications": {"alert_cmd": [], "anomaly_cooldown_seconds": 120, "count_mismatch": true},
  "sources": [{"id": "rbc", "type": "rbc", "options": {"base_url": "https://jobs.rbc.com", "slices": [{"name": "ottawa-gatineau", "selected_fields": {"city": ["OTTAWA", "GATINEAU"]}}]}}]
}`

func writeCLIConfig(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "config.json")
	content := strings.ReplaceAll(validCLIConfig, "/tmp/jobs-collector-state", filepath.Join(dir, "state"))
	content = strings.ReplaceAll(content, "/tmp/jobs-collector-inbox", filepath.Join(dir, "inbox"))
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunValidatePrintsPathsAndFilter(t *testing.T) {
	dir := t.TempDir()
	configPath := writeCLIConfig(t, dir)
	filterPath := filepath.Join(dir, "filter.yml")
	if err := os.WriteFile(filterPath, []byte("exclude:\n  - { field: title, containing: [manager] }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := run([]string{"validate", "--config", configPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"Config: " + configPath + " (--config)",
		"Filter: " + filterPath + " (discovered, hot-reloaded)",
		"Status: valid",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("validate output missing %q: %s", want, out)
		}
	}
	if strings.Contains(out, "\x1b") {
		t.Fatalf("non-terminal validate output contains ANSI escapes: %q", out)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("validate output has %d lines, want 3: %q", len(lines), out)
	}
}

func TestRunValidateInvalidConfig(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte(`{"paths":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := run([]string{"validate", "--config", bad}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr=%q", code, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", stdout.String())
	}
	if !strings.Contains(stderr.String(), "jobs-collector:") {
		t.Fatalf("stderr = %q, want validation error", stderr.String())
	}
}

func TestRunChoiceOptionsVerbatim(t *testing.T) {
	opts := runChoiceOptions()
	want := []string{"yes", "no", "help"}
	if len(opts) != len(want) {
		t.Fatalf("choice options = %v, want %v", opts, want)
	}
	for i, key := range want {
		if opts[i].Key != key || opts[i].Value != key {
			t.Fatalf("choice option[%d] = %+v, want key/value %q", i, opts[i], key)
		}
	}
	if defaultRunChoice != "no" {
		t.Fatalf("default choice = %q, want no", defaultRunChoice)
	}
}

func testConfigPathEnv(t *testing.T, cwd string, vars map[string]string) configPathEnv {
	t.Helper()
	return configPathEnv{
		lookupEnv: func(key string) (string, bool) {
			v, ok := vars[key]
			return v, ok
		},
		getwd: func() (string, error) { return cwd, nil },
		stat:  os.Stat,
	}
}

func writeTestFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestResolveConfigPathPriority(t *testing.T) {
	t.Run("explicit flag wins", func(t *testing.T) {
		cwd := t.TempDir()
		writeTestFile(t, filepath.Join(cwd, "config.yaml"))
		env := testConfigPathEnv(t, cwd, map[string]string{
			"JOBS_COLLECTOR_CONFIG": "/env/config.yaml",
			"XDG_CONFIG_HOME":       "/xdg",
		})
		got, err := resolveConfigPath("/flag/config.yaml", true, env)
		if err != nil || got != "/flag/config.yaml" {
			t.Fatalf("resolve = %q, %v; want /flag/config.yaml", got, err)
		}
	})

	t.Run("env path wins over defaults", func(t *testing.T) {
		cwd := t.TempDir()
		writeTestFile(t, filepath.Join(cwd, "config.yaml"))
		env := testConfigPathEnv(t, cwd, map[string]string{
			"JOBS_COLLECTOR_CONFIG": "/env/config.yaml",
			"XDG_CONFIG_HOME":       "/xdg",
		})
		got, err := resolveConfigPath("", false, env)
		if err != nil || got != "/env/config.yaml" {
			t.Fatalf("resolve = %q, %v; want /env/config.yaml", got, err)
		}
	})

	t.Run("cwd default", func(t *testing.T) {
		cwd := t.TempDir()
		want := filepath.Join(cwd, "config.yml")
		writeTestFile(t, want)
		env := testConfigPathEnv(t, cwd, map[string]string{})
		got, err := resolveConfigPath("", false, env)
		if err != nil || got != want {
			t.Fatalf("resolve = %q, %v; want %q", got, err, want)
		}
	})

	t.Run("xdg default", func(t *testing.T) {
		cwd := t.TempDir()
		xdg := t.TempDir()
		home := t.TempDir()
		want := filepath.Join(xdg, "jobs-collector", "config.yaml")
		writeTestFile(t, want)
		writeTestFile(t, filepath.Join(home, ".config", "jobs-collector", "config.yaml"))
		env := testConfigPathEnv(t, cwd, map[string]string{
			"XDG_CONFIG_HOME": xdg,
			"HOME":            home,
		})
		got, err := resolveConfigPath("", false, env)
		if err != nil || got != want {
			t.Fatalf("resolve = %q, %v; want %q", got, err, want)
		}
	})

	t.Run("home dot config fallback", func(t *testing.T) {
		cwd := t.TempDir()
		home := t.TempDir()
		want := filepath.Join(home, ".config", "jobs-collector", "config.json")
		writeTestFile(t, want)
		env := testConfigPathEnv(t, cwd, map[string]string{
			"XDG_CONFIG_HOME": "",
			"HOME":            home,
		})
		got, err := resolveConfigPath("", false, env)
		if err != nil || got != want {
			t.Fatalf("resolve = %q, %v; want %q", got, err, want)
		}
	})

	t.Run("no config found reports searched paths", func(t *testing.T) {
		cwd := t.TempDir()
		xdg := t.TempDir()
		env := testConfigPathEnv(t, cwd, map[string]string{"XDG_CONFIG_HOME": xdg})
		got, err := resolveConfigPath("", false, env)
		if got != "" || err == nil {
			t.Fatalf("resolve = %q, %v; want empty and error", got, err)
		}
		for _, want := range []string{filepath.Join(cwd, "config.yaml"), filepath.Join(xdg, "jobs-collector", "config.yaml"), "/etc/jobs-collector/config.yaml"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("error = %q, want searched path %q", err, want)
			}
		}
	})

	t.Run("empty explicit path rejected", func(t *testing.T) {
		env := testConfigPathEnv(t, t.TempDir(), map[string]string{})
		if _, err := resolveConfigPath("  ", true, env); err == nil {
			t.Fatal("empty explicit path succeeded")
		}
	})

	t.Run("empty env path rejected", func(t *testing.T) {
		env := testConfigPathEnv(t, t.TempDir(), map[string]string{"JOBS_COLLECTOR_CONFIG": ""})
		if _, err := resolveConfigPath("", false, env); err == nil || !strings.Contains(err.Error(), "JOBS_COLLECTOR_CONFIG") {
			t.Fatalf("empty env path error = %v", err)
		}
	})
}

func TestDefaultConfigCandidates(t *testing.T) {
	env := testConfigPathEnv(t, "/work", map[string]string{"XDG_CONFIG_HOME": "/xdg", "HOME": "/home/u"})
	got := defaultConfigCandidates(env)
	want := []string{
		"/work/config.yaml",
		"/work/config.yml",
		"/work/config.json",
		"/xdg/jobs-collector/config.yaml",
		"/xdg/jobs-collector/config.yml",
		"/xdg/jobs-collector/config.json",
		"/etc/jobs-collector/config.yaml",
		"/etc/jobs-collector/config.yml",
		"/etc/jobs-collector/config.json",
	}
	if len(got) != len(want) {
		t.Fatalf("candidates = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("candidate[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}
