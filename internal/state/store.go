package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// State is the version 1 persistent state file.
type State struct {
	Version       int                      `json:"version"`
	Seen          map[string]SeenEntry     `json:"seen"`
	PendingSummon map[string]PendingSummon `json:"pending_summon"`
	Meta          Meta                     `json:"meta"`
}

// SeenEntry records a posting identity seen at least once.
type SeenEntry struct {
	FirstSeenAt string `json:"first_seen_at"`
	DetectedAt  string `json:"detected_at"`
	Source      string `json:"source"`
	EventID     string `json:"event_id"`
	DetailDone  bool   `json:"detail_done"`
	Delivered   bool   `json:"delivered"`
	LastSeenAt  string `json:"last_seen_at"`
}

// PendingSummon records an event file waiting for hook acknowledgement.
type PendingSummon struct {
	ReqID     string `json:"req_id"`
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	Attempts  int    `json:"attempts"`
	NextTryAt string `json:"next_try_at"`
	Event     string `json:"event"`
}

// Meta holds loop bookkeeping and reconciliation counters.
type Meta struct {
	BackfillDone      bool   `json:"backfill_done"`
	LastFastAt        string `json:"last_fast_at"`
	LastFullAt        string `json:"last_full_at"`
	LastWidgetsTotal  int    `json:"last_widgets_total"`
	LastSitemapUnique int    `json:"last_sitemap_unique"`
}

// Store owns the exclusive lock and in-memory state for one state directory.
type Store struct {
	stateDir  string
	statePath string
	lockFile  *os.File
	state     *State
}

func freshState() *State {
	return &State{
		Version:       1,
		Seen:          map[string]SeenEntry{},
		PendingSummon: map[string]PendingSummon{},
	}
}

// Open creates stateDir (0750), acquires a non-blocking exclusive flock on
// {stateDir}/lock, and loads {stateDir}/state.json. A missing state file yields
// fresh version 1 state; malformed JSON or unknown version returns an error
// without modifying the file.
func Open(stateDir string) (*Store, error) {
	if err := os.MkdirAll(stateDir, 0750); err != nil {
		return nil, fmt.Errorf("state: create state_dir: %w", err)
	}
	lockPath := filepath.Join(stateDir, "lock")
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0640)
	if err != nil {
		return nil, fmt.Errorf("state: open lock: %w", err)
	}
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lockFile.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, fmt.Errorf("state: lock held on %s", lockPath)
		}
		return nil, fmt.Errorf("state: flock: %w", err)
	}
	release := func() {
		_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
		_ = lockFile.Close()
	}

	statePath := filepath.Join(stateDir, "state.json")
	data, err := os.ReadFile(statePath)
	if err != nil {
		if os.IsNotExist(err) {
			return &Store{stateDir: stateDir, statePath: statePath, lockFile: lockFile, state: freshState()}, nil
		}
		release()
		return nil, fmt.Errorf("state: read state.json: %w", err)
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	st := &State{}
	if err := dec.Decode(st); err != nil {
		release()
		return nil, fmt.Errorf("state: parse state.json: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		release()
		if err == nil {
			return nil, errors.New("state: state.json has trailing data")
		}
		return nil, fmt.Errorf("state: parse state.json: %w", err)
	}
	if st.Version != 1 {
		release()
		return nil, fmt.Errorf("state: unsupported state version %d", st.Version)
	}
	if st.Seen == nil {
		st.Seen = map[string]SeenEntry{}
	}
	if st.PendingSummon == nil {
		st.PendingSummon = map[string]PendingSummon{}
	}
	return &Store{stateDir: stateDir, statePath: statePath, lockFile: lockFile, state: st}, nil
}

// State returns the mutable in-memory state.
func (s *Store) State() *State {
	return s.state
}

// Save atomically writes state.json via temp file, fsync, rename and directory
// fsync.
func (s *Store) Save() error {
	if s.state == nil {
		return errors.New("state: nil state")
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s.state); err != nil {
		return fmt.Errorf("state: encode: %w", err)
	}
	tmp, err := os.CreateTemp(s.stateDir, ".state-*.tmp")
	if err != nil {
		return fmt.Errorf("state: temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0640); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("state: chmod temp: %w", err)
	}
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("state: write temp: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("state: sync temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("state: close temp: %w", err)
	}
	if err := os.Rename(tmpName, s.statePath); err != nil {
		return fmt.Errorf("state: rename: %w", err)
	}
	cleanup = false
	dir, err := os.Open(s.stateDir)
	if err != nil {
		return fmt.Errorf("state: open dir: %w", err)
	}
	syncErr := dir.Sync()
	closeErr := dir.Close()
	if syncErr != nil {
		return fmt.Errorf("state: sync dir: %w", syncErr)
	}
	if closeErr != nil {
		return fmt.Errorf("state: close dir: %w", closeErr)
	}
	return nil
}

// Close releases the lock and closes the lock file.
func (s *Store) Close() {
	if s == nil || s.lockFile == nil {
		return
	}
	_ = syscall.Flock(int(s.lockFile.Fd()), syscall.LOCK_UN)
	_ = s.lockFile.Close()
	s.lockFile = nil
}
