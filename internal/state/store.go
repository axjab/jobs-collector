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

	"jobsingress/internal/source"
)

// State is the version 2 persistent state file.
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
	Discovery   string `json:"discovery"`
	EventID     string `json:"event_id"`
	DetailDone  bool   `json:"detail_done"`
	Delivered   bool   `json:"delivered"`
	LastSeenAt  string `json:"last_seen_at"`
}

// PendingSummon records an event file waiting for hook acknowledgement.
type PendingSummon struct {
	PostingID string `json:"posting_id"`
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	Attempts  int    `json:"attempts"`
	NextTryAt string `json:"next_try_at"`
	Event     string `json:"event"`
}

// Meta holds per-provider loop bookkeeping.
type Meta struct {
	Providers map[string]ProviderMeta `json:"providers"`
}

// ProviderMeta records per-source completeness and timestamps.
type ProviderMeta struct {
	BackfillDone bool   `json:"backfill_done"`
	LastFastAt   string `json:"last_fast_at"`
	LastFullAt   string `json:"last_full_at"`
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
		Version:       2,
		Seen:          map[string]SeenEntry{},
		PendingSummon: map[string]PendingSummon{},
		Meta:          Meta{Providers: map[string]ProviderMeta{}},
	}
}

// Open creates stateDir (0750), acquires a non-blocking exclusive flock on
// {stateDir}/lock, and loads {stateDir}/state.json. A missing state file yields
// fresh version 2 state; malformed JSON, non-v2 versions, unknown fields or
// malformed posting IDs return an error without modifying the file.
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

	var head struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		release()
		return nil, fmt.Errorf("state: parse state.json: %w", err)
	}
	if head.Version != 2 {
		release()
		return nil, fmt.Errorf("state: unsupported state version %d", head.Version)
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
	if st.Version != 2 {
		release()
		return nil, fmt.Errorf("state: unsupported state version %d", st.Version)
	}
	if st.Seen == nil {
		st.Seen = map[string]SeenEntry{}
	}
	if st.PendingSummon == nil {
		st.PendingSummon = map[string]PendingSummon{}
	}
	if st.Meta.Providers == nil {
		st.Meta.Providers = map[string]ProviderMeta{}
	}
	for id := range st.Seen {
		if _, _, ok := source.SplitID(id); !ok {
			release()
			return nil, fmt.Errorf("state: invalid posting id %q", id)
		}
	}
	for _, p := range st.PendingSummon {
		if _, _, ok := source.SplitID(p.PostingID); !ok {
			release()
			return nil, fmt.Errorf("state: invalid posting id %q", p.PostingID)
		}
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
