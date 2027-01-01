// Package deliver provides atomic event-file publication and subprocess
// execution helpers. Delivery and outbox orchestration lives in internal/daemon.
package deliver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// WriteAtomic writes data to dir/name atomically (temp + fsync + rename +
// dir fsync) with mode 0640 and returns the absolute path and sha256 hex of the
// exact bytes written.
func WriteAtomic(dir, name string, data []byte) (absPath, sum string, err error) {
	if name == "" || filepath.Base(name) != name || name == "." || name == ".." {
		return "", "", fmt.Errorf("deliver: invalid event file name %q", name)
	}
	if err := os.MkdirAll(dir, 0750); err != nil {
		return "", "", fmt.Errorf("deliver: create dir: %w", err)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", "", fmt.Errorf("deliver: abs dir: %w", err)
	}
	target := filepath.Join(absDir, name)
	tmpName := filepath.Join(absDir, fmt.Sprintf(".tmp-%s-%d", name, os.Getpid()))
	tmp, err := os.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0640)
	if err != nil {
		return "", "", fmt.Errorf("deliver: temp file: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0640); err != nil {
		_ = tmp.Close()
		return "", "", fmt.Errorf("deliver: chmod temp: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", "", fmt.Errorf("deliver: write temp: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", "", fmt.Errorf("deliver: sync temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", "", fmt.Errorf("deliver: close temp: %w", err)
	}
	if err := os.Rename(tmpName, target); err != nil {
		return "", "", fmt.Errorf("deliver: rename: %w", err)
	}
	cleanup = false
	dirFile, err := os.Open(absDir)
	if err != nil {
		return "", "", fmt.Errorf("deliver: open dir: %w", err)
	}
	syncErr := dirFile.Sync()
	closeErr := dirFile.Close()
	if syncErr != nil {
		return "", "", fmt.Errorf("deliver: sync dir: %w", syncErr)
	}
	if closeErr != nil {
		return "", "", fmt.Errorf("deliver: close dir: %w", closeErr)
	}
	h := sha256.Sum256(data)
	return target, hex.EncodeToString(h[:]), nil
}

// Hook executes hook_cmd with three appended positional args: eventID,
// absolute event path, and sha256 hex. Working directory is stateDir.
func Hook(ctx context.Context, argv []string, timeout time.Duration, stateDir, eventID, path, sha string) error {
	if len(argv) == 0 {
		return errors.New("deliver: empty hook command")
	}
	return runHook(ctx, argv, timeout, stateDir, eventID, path, sha)
}

// Alert executes alert_cmd with two appended positional args: kind and
// message. Empty argv is a no-op.
func Alert(ctx context.Context, argv []string, timeout time.Duration, kind, message string) error {
	if len(argv) == 0 {
		return nil
	}
	return runHook(ctx, argv, timeout, "", kind, message)
}

func runHook(ctx context.Context, argv []string, timeout time.Duration, dir string, args ...string) error {
	if len(argv) == 0 || argv[0] == "" {
		return errors.New("deliver: empty hook command")
	}
	cmdArgs := make([]string, 0, len(argv)-1+len(args))
	cmdArgs = append(cmdArgs, argv[1:]...)
	cmdArgs = append(cmdArgs, args...)

	cmd := exec.Command(argv[0], cmdArgs...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Stdout = io.Discard
	var stderr limitedBuffer
	cmd.Stderr = &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := ctx.Err(); err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("deliver: start hook %s: %w", argv[0], err)
	}
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	var timerC <-chan time.Time
	if timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		timerC = timer.C
	}
	select {
	case err := <-waitCh:
		if err != nil {
			if msg := strings.TrimSpace(stderr.String()); msg != "" {
				return fmt.Errorf("deliver: hook %s: %v: %s", argv[0], err, msg)
			}
			return fmt.Errorf("deliver: hook %s: %v", argv[0], err)
		}
		return nil
	case <-timerC:
		killGroup(cmd.Process.Pid)
		<-waitCh
		return fmt.Errorf("deliver: hook %s timed out after %s", argv[0], timeout)
	case <-ctx.Done():
		killGroup(cmd.Process.Pid)
		<-waitCh
		return ctx.Err()
	}
}

func killGroup(pid int) {
	_ = syscall.Kill(-pid, syscall.SIGKILL)
}

type limitedBuffer struct {
	buf bytes.Buffer
}

const stderrCaptureLimit = 512

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := stderrCaptureLimit - b.buf.Len(); room > 0 {
		if len(p) > room {
			b.buf.Write(p[:room])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}
