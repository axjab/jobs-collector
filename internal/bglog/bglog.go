// Package bglog writes, rotates and follows the background daemon's log file.
package bglog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// MaxBytes is the size at which the background log is rotated.
const MaxBytes = 10 << 20

const (
	fileName     = "jobs-collector.log"
	oldSuffix    = ".1"
	pollInterval = 500 * time.Millisecond
)

// Path returns the background log path for a state directory.
func Path(stateDir string) string { return filepath.Join(stateDir, fileName) }

// Writer appends to a log file and rotates it to path.1 before it would exceed
// its size limit. It has no mutex: termui.Output already serializes writes.
type Writer struct {
	path     string
	maxBytes int64
	size     int64
	file     *os.File
	onRotate func(*os.File) error
}

func openAppend(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0640)
}

// Open opens path for appending. onRotate, if set, receives each new file
// before the previous one is closed.
func Open(path string, maxBytes int64, onRotate func(*os.File) error) (*Writer, error) {
	f, err := openAppend(path)
	if err != nil {
		return nil, fmt.Errorf("bglog: open: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("bglog: stat: %w", err)
	}
	return &Writer{path: path, maxBytes: maxBytes, size: info.Size(), file: f, onRotate: onRotate}, nil
}

// Write appends p, rotating first when it would not fit. A failed rotation is
// logged and p is still written.
func (w *Writer) Write(p []byte) (int, error) {
	if w.size > 0 && w.size+int64(len(p)) > w.maxBytes {
		if err := w.rotate(); err != nil {
			w.reportRotateFailure(err)
		}
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *Writer) rotate() error {
	// A missing path means an earlier rotation renamed it but could not reopen.
	if err := os.Rename(w.path, w.path+oldSuffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	next, err := openAppend(w.path)
	if err != nil {
		return err
	}
	old := w.file
	w.file, w.size = next, 0
	var hookErr error
	if w.onRotate != nil {
		hookErr = w.onRotate(next)
	}
	return errors.Join(hookErr, old.Close())
}

func (w *Writer) reportRotateFailure(cause error) {
	// Reset so the next attempt comes only after another maxBytes.
	w.size = 0
	line, err := json.Marshal(map[string]any{
		"ts":      time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		"level":   "warn",
		"event":   "log_rotate_failed",
		"message": "background log rotation failed",
		"error":   cause.Error(),
	})
	if err != nil {
		return
	}
	n, _ := w.file.Write(append(line, '\n'))
	w.size += int64(n)
}

// Close closes the current file.
func (w *Writer) Close() error { return w.file.Close() }

// Print writes the last complete lines of path to out, reaching into path.1
// when path holds fewer. With follow it then copies new lines, across
// rotations, until ctx is cancelled. A missing path returns an error matching
// os.ErrNotExist.
func Print(ctx context.Context, path string, lines int, follow bool, out io.Writer) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("bglog: open: %w", err)
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(f)
	if err != nil {
		return fmt.Errorf("bglog: read: %w", err)
	}
	// An incomplete last line stays pending until its newline arrives.
	complete := data[:bytes.LastIndexByte(data, '\n')+1]
	pending := data[len(complete):]

	tail, count := lastLines(complete, lines)
	if count < lines {
		old, err := os.ReadFile(path + oldSuffix)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("bglog: read: %w", err)
		}
		older, _ := lastLines(old[:bytes.LastIndexByte(old, '\n')+1], lines-count)
		if err := write(out, older); err != nil {
			return err
		}
	}
	if err := write(out, tail); err != nil {
		return err
	}
	if !follow {
		return nil
	}

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		// Check for rotation before copying, so nothing written to the old
		// file between the two is lost.
		next, err := rotatedTo(path, f)
		if err != nil {
			return err
		}
		pending, err = copyLines(out, f, pending)
		if err != nil {
			if next != nil {
				_ = next.Close()
			}
			return err
		}
		if next == nil {
			continue
		}
		_ = f.Close()
		f, pending = next, nil
		if pending, err = copyLines(out, f, pending); err != nil {
			return err
		}
	}
}

// rotatedTo returns the new file at path when it is no longer current, else nil.
func rotatedTo(path string, current *os.File) (*os.File, error) {
	next, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil // between rename and reopen
		}
		return nil, fmt.Errorf("bglog: open: %w", err)
	}
	a, errA := current.Stat()
	b, errB := next.Stat()
	if err := errors.Join(errA, errB); err != nil {
		_ = next.Close()
		return nil, fmt.Errorf("bglog: stat: %w", err)
	}
	if os.SameFile(a, b) {
		_ = next.Close()
		return nil, nil
	}
	return next, nil
}

// copyLines writes the complete lines available from f, prefixed by pending,
// and returns the new incomplete remainder.
func copyLines(out io.Writer, f *os.File, pending []byte) ([]byte, error) {
	data, err := io.ReadAll(f)
	if err != nil {
		return pending, fmt.Errorf("bglog: read: %w", err)
	}
	if len(pending) > 0 {
		data = append(pending, data...)
	}
	end := bytes.LastIndexByte(data, '\n') + 1
	if err := write(out, data[:end]); err != nil {
		return nil, err
	}
	return data[end:], nil
}

// lastLines returns the last n lines of newline-terminated data and how many
// lines that is.
func lastLines(data []byte, n int) ([]byte, int) {
	if n <= 0 || len(data) == 0 {
		return nil, 0
	}
	start, count := len(data), 0
	for start > 0 && count < n {
		start = bytes.LastIndexByte(data[:start-1], '\n') + 1
		count++
	}
	return data[start:], count
}

// write emits one line per Write call, as line-oriented presenters expect.
func write(out io.Writer, data []byte) error {
	for len(data) > 0 {
		end := bytes.IndexByte(data, '\n') + 1
		if _, err := out.Write(data[:end]); err != nil {
			return fmt.Errorf("bglog: write: %w", err)
		}
		data = data[end:]
	}
	return nil
}
