package deliver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWriteAtomic(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inbox")
	data := []byte(`{"event_id":"x"}` + "\n")
	absPath, sum, err := WriteAtomic(dir, "event.json", data)
	if err != nil {
		t.Fatal(err)
	}
	wantSum := sha256.Sum256(data)
	if sum != hex.EncodeToString(wantSum[:]) {
		t.Fatalf("sha = %s", sum)
	}
	wantPath, _ := filepath.Abs(filepath.Join(dir, "event.json"))
	if absPath != wantPath {
		t.Fatalf("path = %s, want %s", absPath, wantPath)
	}
	got, err := os.ReadFile(absPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(data) {
		t.Fatalf("content = %q", got)
	}
	info, err := os.Stat(absPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0640 {
		t.Fatalf("mode = %o, want 640", info.Mode().Perm())
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "event.json" {
		t.Fatalf("dir contents = %v", entries)
	}

	data2 := []byte("replacement\n")
	_, sum2, err := WriteAtomic(dir, "event.json", data2)
	if err != nil {
		t.Fatal(err)
	}
	h2 := sha256.Sum256(data2)
	if sum2 != hex.EncodeToString(h2[:]) {
		t.Fatalf("sha2 = %s", sum2)
	}
	got, _ = os.ReadFile(absPath)
	if string(got) != string(data2) {
		t.Fatalf("overwrite content = %q", got)
	}
	entries, _ = os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("temp file left: %v", entries)
	}
}

func writeScript(t *testing.T, dir, body string) string {
	t.Helper()
	p := filepath.Join(dir, "hook-"+strings.ReplaceAll(t.Name(), "/", "_")+".sh")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSummonArgsAndWorkdir(t *testing.T) {
	root := t.TempDir()
	out := filepath.Join(root, "out.txt")
	t.Setenv("HOOK_OUT", out)
	script := writeScript(t, root, `printf '%s\n' "$#" > "$HOOK_OUT"
printf '%s\n' "$1" >> "$HOOK_OUT"
printf '%s\n' "$2" >> "$HOOK_OUT"
printf '%s\n' "$3" >> "$HOOK_OUT"
pwd >> "$HOOK_OUT"
`)
	stateDir := filepath.Join(root, "state")
	if err := os.MkdirAll(stateDir, 0750); err != nil {
		t.Fatal(err)
	}
	err := Summon(context.Background(), []string{script}, 5*time.Second, stateDir, "eid-1", "/abs/eid-1.json", "deadbeef")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("out = %q", data)
	}
	want := []string{"3", "eid-1", "/abs/eid-1.json", "deadbeef", stateDir}
	for i := range want {
		if lines[i] != want[i] {
			t.Errorf("line %d = %q, want %q", i, lines[i], want[i])
		}
	}
}

func TestSummonFailureAndTimeout(t *testing.T) {
	root := t.TempDir()
	failScript := writeScript(t, root, "exit 3\n")
	if err := Summon(context.Background(), []string{failScript}, 5*time.Second, root, "e", "p", "s"); err == nil {
		t.Fatal("expected error for exit 3")
	}
	slowScript := writeScript(t, root, "sleep 5\n")
	start := time.Now()
	err := Summon(context.Background(), []string{slowScript}, 100*time.Millisecond, root, "e", "p", "s")
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("timeout kill took too long: %v", elapsed)
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err = %v", err)
	}
}

func TestAlertArgsAndEmpty(t *testing.T) {
	root := t.TempDir()
	out := filepath.Join(root, "alert.txt")
	t.Setenv("ALERT_OUT", out)
	script := writeScript(t, root, `printf '%s\n' "$#" > "$ALERT_OUT"
printf '%s\n' "$1" >> "$ALERT_OUT"
printf '%s\n' "$2" >> "$ALERT_OUT"
`)
	if err := Alert(context.Background(), []string{script}, 5*time.Second, "count_mismatch", "3 != 4"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) != 3 || lines[0] != "2" || lines[1] != "count_mismatch" || lines[2] != "3 != 4" {
		t.Fatalf("alert args = %q", data)
	}
	if err := Alert(context.Background(), nil, time.Second, "k", "m"); err != nil {
		t.Fatalf("empty alert argv should no-op: %v", err)
	}
}
