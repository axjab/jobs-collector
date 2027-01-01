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
		"usage: jobs-collector [--config <path>]",
		"-config",
		"-h\t",
		"-help\n",
		"print long manual-style help and exit",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("short help missing %q; output=%s", want, out)
		}
	}
	if strings.Contains(out, "CONFIG LOAD ORDER") {
		t.Fatalf("short help unexpectedly contains long manual: %s", out)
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
