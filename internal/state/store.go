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
	"time"

	"jobscollector/internal/source"
)

const (
	StatusPending   = "pending"
	StatusDelivered = "delivered"
	StatusExpired   = "expired"
	StatusFailed    = "failed"
	StatusFiltered  = "filtered"

	// SinkSpool is the local-spool sink (file write, with optional hook).
	SinkSpool = "spool"
	SinkNATS  = "nats"
)

const legacySinkHook = "hook"

const (
	stateFileName  = "state.json"
	lockAttempts   = 3
	lockRetryDelay = 50 * time.Millisecond
)

// State is the version 4 persistent state file.
type State struct {
	Version         int                        `json:"version"`
	Seen            map[string]SeenEntry       `json:"seen"`
	PendingDelivery map[string]PendingDelivery `json:"pending_delivery"`
	Meta            Meta                       `json:"meta"`
}

// SeenEntry records a posting identity seen at least once. DeliveryStatus is
// sink acceptance status; baseline entries use "delivered" as a settled/no-event
// sentinel.
type SeenEntry struct {
	FirstSeenAt    string `json:"first_seen_at"`
	DetectedAt     string `json:"detected_at"`
	Discovery      string `json:"discovery"`
	EventID        string `json:"event_id"`
	DetailComplete bool   `json:"detail_complete"`
	DeliveryStatus string `json:"delivery_status"`
	LastSeenAt     string `json:"last_seen_at"`
}

// PendingDelivery is an outbox entry waiting for sink acceptance: a local
// spool write (with optional hook) or a NATS JetStream publisher
// acknowledgement. It does not track downstream consumer processing.
type PendingDelivery struct {
	PostingID string `json:"posting_id"`
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	Sink      string `json:"sink"`
	Attempts  int    `json:"attempts"`
	NextTryAt string `json:"next_try_at"`
	ExpiresAt string `json:"expires_at"`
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
		Version:         4,
		Seen:            map[string]SeenEntry{},
		PendingDelivery: map[string]PendingDelivery{},
		Meta:            Meta{Providers: map[string]ProviderMeta{}},
	}
}

// Open creates stateDir (0750), acquires a non-blocking exclusive flock on
// {stateDir}/lock, and loads {stateDir}/state.json. A missing state file yields
// fresh version 4 state; malformed JSON, unsupported versions, unknown fields or
// malformed posting IDs return an error without modifying the file. Version 3
// and version 2 state are migrated in memory: seen/meta are preserved, v3
// pending sink "hook" becomes "spool", and v2 pending_summon records become
// spool pending deliveries.
func Open(stateDir string) (*Store, error) {
	if err := os.MkdirAll(stateDir, 0750); err != nil {
		return nil, fmt.Errorf("state: create state_dir: %w", err)
	}
	lockPath := filepath.Join(stateDir, lockFileName)
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0640)
	if err != nil {
		return nil, fmt.Errorf("state: open lock: %w", err)
	}
	if err := lockExclusive(lockFile); err != nil {
		lockFile.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("state: lock held on %s", lockPath)
		}
		return nil, fmt.Errorf("state: flock: %w", err)
	}
	st, _, err := Load(stateDir)
	if err != nil {
		_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
		_ = lockFile.Close()
		return nil, err
	}
	return &Store{stateDir: stateDir, statePath: filepath.Join(stateDir, stateFileName), lockFile: lockFile, state: st}, nil
}

// lockExclusive takes the exclusive flock without blocking. It retries briefly
// because an InspectLock probe holds a shared lock for an instant.
func lockExclusive(f *os.File) error {
	var err error
	for attempt := range lockAttempts {
		if attempt > 0 {
			time.Sleep(lockRetryDelay)
		}
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			break
		}
	}
	return err
}

// Load reads {stateDir}/state.json without locking or writing, applying the
// same migration and validation as Open. A missing file yields fresh state with
// exists false. Reading without the lock is safe because Save renames
// atomically.
func Load(stateDir string) (st *State, exists bool, err error) {
	statePath := filepath.Join(stateDir, stateFileName)
	data, err := os.ReadFile(statePath)
	if err != nil {
		if os.IsNotExist(err) {
			return freshState(), false, nil
		}
		return nil, false, fmt.Errorf("state: read state.json: %w", err)
	}

	var head struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return nil, false, fmt.Errorf("state: parse state.json: %w", err)
	}

	switch head.Version {
	case 4:
		st = &State{}
		if err := decodeStrict(data, st); err != nil {
			return nil, false, err
		}
	case 3:
		st = &State{}
		if err := decodeStrict(data, st); err != nil {
			return nil, false, err
		}
		migrateV3(st)
	case 2:
		var old stateV2
		if err := decodeStrict(data, &old); err != nil {
			return nil, false, err
		}
		st = migrateV2(old)
	default:
		return nil, false, fmt.Errorf("state: unsupported state version %d", head.Version)
	}

	normalizeState(st)
	if err := validateState(st); err != nil {
		return nil, false, err
	}
	return st, true, nil
}

type stateV2 struct {
	Version       int                        `json:"version"`
	Seen          map[string]seenV2          `json:"seen"`
	PendingSummon map[string]pendingSummonV2 `json:"pending_summon"`
	Meta          Meta                       `json:"meta"`
}

type seenV2 struct {
	FirstSeenAt string `json:"first_seen_at"`
	DetectedAt  string `json:"detected_at"`
	Discovery   string `json:"discovery"`
	EventID     string `json:"event_id"`
	DetailDone  bool   `json:"detail_done"`
	Delivered   bool   `json:"delivered"`
	LastSeenAt  string `json:"last_seen_at"`
}

func migrateV3(st *State) {
	st.Version = 4
	for eventID, p := range st.PendingDelivery {
		if p.Sink == legacySinkHook {
			p.Sink = SinkSpool
			st.PendingDelivery[eventID] = p
		}
	}
}

type pendingSummonV2 struct {
	PostingID string `json:"posting_id"`
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	Attempts  int    `json:"attempts"`
	NextTryAt string `json:"next_try_at"`
	Event     string `json:"event"`
}

func migrateV2(old stateV2) *State {
	pending := make(map[string]PendingDelivery, len(old.PendingSummon))
	for eventID, p := range old.PendingSummon {
		pending[eventID] = PendingDelivery{
			PostingID: p.PostingID,
			Path:      p.Path,
			SHA256:    p.SHA256,
			Sink:      SinkSpool,
			Attempts:  p.Attempts,
			NextTryAt: p.NextTryAt,
			Event:     p.Event,
		}
	}
	seen := make(map[string]SeenEntry, len(old.Seen))
	for postingID, e := range old.Seen {
		status := StatusFailed
		switch {
		case e.Delivered:
			status = StatusDelivered
		case e.EventID != "":
			if _, ok := pending[e.EventID]; ok {
				status = StatusPending
			}
		case e.EventID == "":
			status = StatusDelivered
		}
		seen[postingID] = SeenEntry{
			FirstSeenAt:    e.FirstSeenAt,
			DetectedAt:     e.DetectedAt,
			Discovery:      e.Discovery,
			EventID:        e.EventID,
			DetailComplete: e.DetailDone,
			DeliveryStatus: status,
			LastSeenAt:     e.LastSeenAt,
		}
	}
	return &State{
		Version:         4,
		Seen:            seen,
		PendingDelivery: pending,
		Meta:            old.Meta,
	}
}

func decodeStrict(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("state: parse state.json: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("state: state.json has trailing data")
		}
		return fmt.Errorf("state: parse state.json: %w", err)
	}
	return nil
}

func normalizeState(st *State) {
	if st.Seen == nil {
		st.Seen = map[string]SeenEntry{}
	}
	if st.PendingDelivery == nil {
		st.PendingDelivery = map[string]PendingDelivery{}
	}
	if st.Meta.Providers == nil {
		st.Meta.Providers = map[string]ProviderMeta{}
	}
}

func validateState(st *State) error {
	if st.Version != 4 {
		return fmt.Errorf("state: unsupported state version %d", st.Version)
	}
	for id, e := range st.Seen {
		if _, _, ok := source.SplitID(id); !ok {
			return fmt.Errorf("state: invalid posting id %q", id)
		}
		switch e.DeliveryStatus {
		case StatusPending, StatusDelivered, StatusExpired, StatusFailed, StatusFiltered:
		default:
			return fmt.Errorf("state: invalid delivery status %q for %q", e.DeliveryStatus, id)
		}
	}
	for eventID, p := range st.PendingDelivery {
		if _, _, ok := source.SplitID(p.PostingID); !ok {
			return fmt.Errorf("state: invalid posting id %q", p.PostingID)
		}
		switch p.Sink {
		case SinkSpool, SinkNATS:
		default:
			return fmt.Errorf("state: invalid delivery sink %q for %q", p.Sink, eventID)
		}
	}
	return nil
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

// Close clears the lock owner record, releases the lock and closes the file.
func (s *Store) Close() {
	if s == nil || s.lockFile == nil {
		return
	}
	_ = s.lockFile.Truncate(0)
	_ = syscall.Flock(int(s.lockFile.Fd()), syscall.LOCK_UN)
	_ = s.lockFile.Close()
	s.lockFile = nil
}
