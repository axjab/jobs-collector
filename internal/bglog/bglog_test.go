package bglog

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func line(i int) string { return fmt.Sprintf("line %02d %s\n", i, strings.Repeat("x", 20)) }

func writeLines(t *testing.T, w *Writer, from, to int) {
	t.Helper()
	for i := from; i < to; i++ {
		if _, err := w.Write([]byte(line(i))); err != nil {
			t.Fatal(err)
		}
	}
}

func joined(from, to int) string {
	var b strings.Builder
	for i := from; i < to; i++ {
		b.WriteString(line(i))
	}
	return b.String()
}

func TestWriterRotates(t *testing.T) {
	path := Path(t.TempDir())
	rotations := 0
	w, err := Open(path, 100, func(*os.File) error { rotations++; return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	writeLines(t, w, 0, 5) // 29 bytes each: three per file
	old, err := os.ReadFile(path + ".1")
	if err != nil {
		t.Fatal(err)
	}
	current, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(old) != joined(0, 3) || string(current) != joined(3, 5) || rotations != 1 {
		t.Fatalf("old %q current %q rotations %d", old, current, rotations)
	}

	var out strings.Builder
	if err := Print(context.Background(), path, 4, false, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != joined(1, 5) {
		t.Fatalf("Print = %q", out.String())
	}
}

func TestPrintMissing(t *testing.T) {
	err := Print(context.Background(), Path(t.TempDir()), 10, false, &strings.Builder{})
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v", err)
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func (s *syncBuffer) waitFor(t *testing.T, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for s.String() != want {
		if time.Now().After(deadline) {
			t.Fatalf("output = %q, want %q", s.String(), want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestPrintFollowAcrossRotation(t *testing.T) {
	path := Path(t.TempDir())
	w, err := Open(path, 100, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	writeLines(t, w, 0, 1)

	ctx, cancel := context.WithCancel(context.Background())
	out := &syncBuffer{}
	done := make(chan error, 1)
	go func() { done <- Print(ctx, path, 10, true, out) }()
	out.waitFor(t, joined(0, 1))
	writeLines(t, w, 1, 5) // rotates after the third line
	out.waitFor(t, joined(0, 5))
	if _, err := w.Write([]byte("partial")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * pollInterval)
	out.waitFor(t, joined(0, 5))
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
