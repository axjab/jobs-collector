package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"syscall"
	"time"

	"jobscollector/internal/config"
	"jobscollector/internal/state"
)

const (
	stopPollInterval = 100 * time.Millisecond
	stopInfoWait     = time.Second
	stopTimeout      = 30 * time.Second
)

// runStop asks the running daemon to shut down and waits for it. It never
// force-kills.
func runStop(resolved configPathResolution, stdout, stderr io.Writer) int {
	fail := func(format string, args ...any) int {
		fmt.Fprintf(stderr, "jobs-collector: "+format+"\n", args...)
		return 1
	}
	notRunning := func() int {
		fmt.Fprintln(stdout, "jobs-collector: not running")
		return 0
	}
	cfg, err := config.Load(resolved.Path)
	if err != nil {
		return fail("%v", err)
	}
	stateDir := cfg.Paths.StateDir

	status, err := state.InspectLock(stateDir)
	for deadline := time.Now().Add(stopInfoWait); err == nil && status.Held && status.Info == nil && time.Now().Before(deadline); {
		time.Sleep(stopPollInterval)
		status, err = state.InspectLock(stateDir)
	}
	switch {
	case err != nil:
		return fail("%v", err)
	case !status.Held:
		return notRunning()
	case status.Info == nil:
		return fail("lock is held by a process that recorded no PID; stop it manually")
	case status.Info.Mode != state.ModeDaemon:
		return fail("a one-shot run (pid %d) holds the lock; not stopping it", status.Info.PID)
	}
	pid := status.Info.PID
	signalFailed := func(err error) int {
		if errors.Is(err, fs.ErrPermission) {
			return fail("permission denied for pid %d; run as the user that owns the daemon", pid)
		}
		return fail("%v", err)
	}

	// Take the process handle before checking that it holds the lock, so a
	// reused PID or a PID from another container is never signalled.
	process, err := os.FindProcess(pid)
	if err != nil {
		return signalFailed(err)
	}
	defer process.Release()
	holds, err := state.HoldsLock(stateDir, pid)
	if err != nil {
		return signalFailed(err)
	}
	if !holds {
		status, err = state.InspectLock(stateDir)
		switch {
		case err != nil:
			return fail("%v", err)
		case !status.Held:
			return notRunning()
		}
		return fail("pid %d does not hold the lock from here (different PID namespace?)", pid)
	}
	if err := process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return signalFailed(err)
	}
	for deadline := time.Now().Add(stopTimeout); time.Now().Before(deadline); time.Sleep(stopPollInterval) {
		status, err = state.InspectLock(stateDir)
		if err != nil {
			return fail("%v", err)
		}
		if !status.Held || (status.Info != nil && status.Info.PID != pid) {
			fmt.Fprintf(stdout, "jobs-collector: stopped (pid %d)\n", pid)
			return 0
		}
	}
	return fail("pid %d is still shutting down after %.0fs", pid, stopTimeout.Seconds())
}
