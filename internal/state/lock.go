package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

const lockFileName = "lock"

// Lock modes recorded in LockInfo.Mode.
const (
	ModeDaemon   = "daemon"
	ModeOnce     = "once"
	ModeTargeted = "targeted"
)

// LockInfo identifies the process holding the state lock.
type LockInfo struct {
	PID        int    `json:"pid"`
	StartedAt  string `json:"started_at"`            // daemon.formatTime layout
	Mode       string `json:"mode"`                  // ModeDaemon | ModeOnce | ModeTargeted
	HealthAddr string `json:"health_addr,omitempty"` // actual bound address
	LogPath    string `json:"log_path,omitempty"`    // non-empty only for run -d
}

// LockStatus is a point-in-time view of the state lock.
type LockStatus struct {
	Held bool
	// Info is nil when the lock file is empty or unparsable. Info on a free
	// lock means the last owner died without a clean shutdown.
	Info *LockInfo
}

// WriteLockInfo records the owner of the lock held by s.
func (s *Store) WriteLockInfo(info LockInfo) error {
	data, err := json.Marshal(info)
	if err != nil {
		return fmt.Errorf("state: encode lock info: %w", err)
	}
	if err := s.lockFile.Truncate(0); err != nil {
		return fmt.Errorf("state: truncate lock: %w", err)
	}
	if _, err := s.lockFile.WriteAt(data, 0); err != nil {
		return fmt.Errorf("state: write lock info: %w", err)
	}
	return nil
}

// InspectLock reports whether the state lock is held and by whom, without
// creating the lock file or taking the exclusive lock.
func InspectLock(stateDir string) (LockStatus, error) {
	f, err := os.Open(filepath.Join(stateDir, lockFileName))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return LockStatus{}, nil
		}
		return LockStatus{}, fmt.Errorf("state: open lock: %w", err)
	}
	defer f.Close()

	var status LockStatus
	switch err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); {
	case err == nil:
		// Closing f releases the shared lock; release early so a starting
		// daemon waits as little as possible.
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
			return LockStatus{}, fmt.Errorf("state: unlock: %w", err)
		}
	case errors.Is(err, syscall.EWOULDBLOCK):
		status.Held = true
	default:
		return LockStatus{}, fmt.Errorf("state: flock: %w", err)
	}

	data, err := io.ReadAll(f)
	if err != nil {
		return LockStatus{}, fmt.Errorf("state: read lock: %w", err)
	}
	var info LockInfo
	if json.Unmarshal(data, &info) == nil && info.PID > 0 {
		status.Info = &info
	}
	return status, nil
}

// HoldsLock reports whether process pid has the lock file of stateDir open.
func HoldsLock(stateDir string, pid int) (bool, error) {
	lock, err := os.Stat(filepath.Join(stateDir, lockFileName))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("state: stat lock: %w", err)
	}
	fdDir := filepath.Join("/proc", strconv.Itoa(pid), "fd")
	entries, err := os.ReadDir(fdDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("state: list descriptors: %w", err)
	}
	for _, entry := range entries {
		info, err := os.Stat(filepath.Join(fdDir, entry.Name()))
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return false, fmt.Errorf("state: stat descriptor: %w", err)
		}
		if os.SameFile(lock, info) {
			return true, nil
		}
	}
	return false, nil
}
