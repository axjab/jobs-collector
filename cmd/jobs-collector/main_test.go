package main

import (
	"bytes"
	"encoding/json"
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
		"CONFIG PRIORITY (highest first)",
		"1. CLI: --config <path>",
		"2. Environment variables override the main config",
		"5. Fallback filter discovery",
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
		"usage: jobs-collector --config <path>",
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
