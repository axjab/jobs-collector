package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunNonTerminalFatalStaysJSON(t *testing.T) {
	var stderr bytes.Buffer
	missing := filepath.Join(t.TempDir(), "missing.json")
	code := run([]string{"--config", missing}, &stderr)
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
