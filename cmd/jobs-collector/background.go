package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"jobscollector/internal/bglog"
	"jobscollector/internal/config"
	"jobscollector/internal/daemon"
	"jobscollector/internal/state"
)

// readyFDEnv marks the background child and names the descriptor on which it
// reports "ready" or "error: <message>" to its parent.
const readyFDEnv = "JOBS_COLLECTOR_READY_FD"

// startBackground starts the foreground daemon as a detached child and returns
// once the child is ready or has failed.
func startBackground(resolved configPathResolution, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "jobs-collector: %v\n", err)
		return 1
	}
	cfg, err := config.Load(resolved.Path)
	if err != nil {
		return fail(err)
	}
	status, err := state.InspectLock(cfg.Paths.StateDir)
	if err != nil {
		return fail(err)
	}
	if status.Held {
		if status.Info != nil {
			return fail(fmt.Errorf("already running (pid %d)", status.Info.PID))
		}
		return fail(errors.New("already running"))
	}
	stateDir, err := filepath.Abs(cfg.Paths.StateDir)
	if err != nil {
		return fail(err)
	}
	if err := os.MkdirAll(stateDir, 0750); err != nil {
		return fail(err)
	}
	logPath := bglog.Path(stateDir)
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0640)
	if err != nil {
		return fail(err)
	}
	defer logFile.Close()
	executable, err := os.Executable()
	if err != nil {
		return fail(err)
	}
	readyRead, readyWrite, err := os.Pipe()
	if err != nil {
		return fail(err)
	}
	defer readyRead.Close()

	// The working directory is inherited: relative paths in the config resolve
	// from it.
	child := exec.Command(executable, "run", "--config="+resolved.Path)
	child.Stdout = logFile
	child.Stderr = logFile
	child.ExtraFiles = []*os.File{readyWrite} // descriptor 3
	child.Env = append(os.Environ(), readyFDEnv+"=3")
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(signals)
	err = child.Start()
	_ = readyWrite.Close()
	if err != nil {
		return fail(err)
	}

	reply := make(chan string, 1)
	go func() {
		data, _ := io.ReadAll(readyRead)
		reply <- string(data)
	}()
	var message string
	select {
	case <-signals:
		_ = child.Process.Signal(syscall.SIGTERM)
		_ = child.Wait()
		return 130
	case message = <-reply:
	}

	if message == "ready\n" {
		pid := child.Process.Pid
		_ = child.Process.Release()
		fmt.Fprintf(stdout, "jobs-collector: running in background (pid %d)\n", pid)
		fmt.Fprintf(stdout, "jobs-collector: log: %s\n", logPath)
		fmt.Fprintf(stdout, "jobs-collector: stop with: jobs-collector stop%s\n", configArg(resolved))
		return 0
	}
	_ = child.Wait()
	if reason, ok := strings.CutPrefix(message, "error: "); ok {
		return fail(errors.New(strings.TrimSuffix(reason, "\n")))
	}
	return fail(fmt.Errorf("background process exited before it was ready; see %s", logPath))
}

// runBackgroundChild runs the daemon with its log in the state directory and
// reports startup success or failure to the parent.
func runBackgroundChild(resolved configPathResolution, fdValue string, stderr io.Writer) int {
	// Hooks inherit the environment and open descriptors; they must get neither.
	_ = os.Unsetenv(readyFDEnv)
	fd, err := strconv.Atoi(fdValue)
	if err != nil || fd < 3 {
		fmt.Fprintf(stderr, "jobs-collector: invalid %s %q\n", readyFDEnv, fdValue)
		return 2
	}
	syscall.CloseOnExec(fd)
	pipe := os.NewFile(uintptr(fd), "ready")
	reported := false
	report := func(message string) {
		if reported {
			return
		}
		reported = true
		_, _ = io.WriteString(pipe, message)
		_ = pipe.Close()
	}
	fail := func(err error) int {
		report("error: " + err.Error() + "\n")
		writeError(stderr, err)
		return 1
	}

	cfg, err := config.Load(resolved.Path)
	if err != nil {
		return fail(err)
	}
	stateDir, err := filepath.Abs(cfg.Paths.StateDir)
	if err != nil {
		return fail(err)
	}
	logPath := bglog.Path(stateDir)
	// Descriptors 1 and 2 follow each rotation, so panics land in the current log.
	log, err := bglog.Open(logPath, bglog.MaxBytes, func(f *os.File) error {
		return errors.Join(
			syscall.Dup3(int(f.Fd()), 1, 0),
			syscall.Dup3(int(f.Fd()), 2, 0),
		)
	})
	if err != nil {
		return fail(err)
	}
	defer log.Close()

	return runDaemonFunc(cfg, log, func(ctx context.Context, out io.Writer) error {
		ready := func() {
			// A stop during startup cancels ctx, and Run still gets this far.
			if ctx.Err() != nil {
				report("error: stopped before startup finished\n")
				return
			}
			report("ready\n")
		}
		err := daemon.Run(ctx, cfg, daemon.RunOptions{LogPath: logPath, Ready: ready}, out)
		if err != nil {
			report("error: " + err.Error() + "\n")
		}
		return err
	})
}
