package state

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLockInfoLifecycle(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := LockInfo{PID: os.Getpid(), StartedAt: "2026-01-02T03:04:05.000Z", Mode: ModeDaemon, HealthAddr: "127.0.0.1:1", LogPath: "/x/log"}
	if err := store.WriteLockInfo(want); err != nil {
		t.Fatal(err)
	}
	status, err := InspectLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Held || status.Info == nil || *status.Info != want {
		t.Fatalf("held status = %+v info %+v", status, status.Info)
	}
	if _, _, err := Load(dir); err != nil {
		t.Fatalf("Load while locked: %v", err)
	}
	if holds, err := HoldsLock(dir, os.Getpid()); err != nil || !holds {
		t.Fatalf("HoldsLock(self) = %v, %v", holds, err)
	}
	if holds, err := HoldsLock(dir, os.Getppid()); err != nil || holds {
		t.Fatalf("HoldsLock(parent) = %v, %v", holds, err)
	}
	store.Close()
	status, err = InspectLock(dir)
	if err != nil || status.Held || status.Info != nil {
		t.Fatalf("closed status = %+v, %v", status, err)
	}
}

func TestInspectLockLeftoverInfo(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "lock"), []byte(`{"pid":42,"started_at":"x","mode":"daemon"}`), 0o640); err != nil {
		t.Fatal(err)
	}
	status, err := InspectLock(dir)
	if err != nil || status.Held || status.Info == nil || status.Info.PID != 42 {
		t.Fatalf("status = %+v, %v", status, err)
	}
}

func TestInspectLockCreatesNothing(t *testing.T) {
	dir := t.TempDir()
	status, err := InspectLock(dir)
	if err != nil || status.Held || status.Info != nil {
		t.Fatalf("status = %+v, %v", status, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("entries = %v, %v", entries, err)
	}
}
