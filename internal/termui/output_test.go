package termui

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
)

const (
	fastPassLine     = `{"ts":"2026-12-30T13:40:33.415Z","level":"info","event":"fast_pass","message":"fast pass completed","new":0,"pages":3,"slices":2,"source":"rbc"}`
	fastPassHuman    = "2026-12-30 13:40:33.415Z  INFO   fast pass completed · new=0 · pages=3 · slices=2 · source=rbc"
	summonFailedLine = `{"ts":"2026-12-30T13:41:17.155Z","level":"warn","event":"summon_failed","message":"summon command failed","attempts":1,"event_id":"00000000-0000-4000-8000-000000000001","posting_id":"rbc:R-0000187978"}`
	summonFailedText = "2026-12-30 13:41:17.155Z  WARN   summon command failed · attempts=1 · event_id=00000000-0000-4000-8000-000000000001 · posting_id=rbc:R-0000187978"
)

func newTestInteractiveOutput(buf *bytes.Buffer) *Output {
	return newInteractiveOutput(buf, colorprofile.ASCII,
		tea.WithWindowSize(80, 24),
		tea.WithEnvironment([]string{"TERM=xterm-256color"}),
	)
}

func mustComplete(t *testing.T, name string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s: timed out (Bubble Tea shutdown deadlock?)", name)
	}
}

// visibleText strips ANSI escape sequences and non-text control bytes emitted
// by the renderer so tests can assert on content rather than cursor movement.
func visibleText(s string) string {
	var stripped strings.Builder
	for i := 0; i < len(s); {
		if s[i] != 0x1b {
			stripped.WriteByte(s[i])
			i++
			continue
		}
		i++
		if i >= len(s) {
			break
		}
		switch s[i] {
		case '[':
			i++
			for i < len(s) && !(s[i] >= 0x40 && s[i] <= 0x7e) {
				i++
			}
			if i < len(s) {
				i++
			}
		case ']':
			i++
			for i < len(s) {
				if s[i] == 0x07 {
					i++
					break
				}
				if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
					i += 2
					break
				}
				i++
			}
		default:
			i++
		}
	}
	var out strings.Builder
	for _, r := range stripped.String() {
		if r == '\n' || r == '\t' {
			out.WriteRune(r)
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		out.WriteRune(r)
	}
	return out.String()
}

func TestOutputPassthroughNonTerminal(t *testing.T) {
	var buf bytes.Buffer
	out := NewOutput(&buf)
	writes := []string{
		`{"ts":"2026-12-30T13:40:33.415Z","level":"info","event":"fast_pass","message":"fast pass completed","new":0}`,
		"\nnot json \x1b]0;title\x07\n{\"partial\":",
		`"value"}`,
		"\n",
	}
	for _, write := range writes {
		n, err := out.Write([]byte(write))
		if err != nil {
			t.Fatalf("Write(%q) error: %v", write, err)
		}
		if n != len(write) {
			t.Fatalf("Write(%q) count = %d, want %d", write, n, len(write))
		}
	}
	out.Close()
	out.Close()
	want := strings.Join(writes, "")
	if got := buf.String(); got != want {
		t.Fatalf("passthrough mutated output:\n got: %q\nwant: %q", got, want)
	}
}

func TestOutputInlineWritesAndFlushesOnClose(t *testing.T) {
	var buf bytes.Buffer
	var out *Output
	mustComplete(t, "inline writes and close", func() {
		out = newTestInteractiveOutput(&buf)
		_, _ = out.Write([]byte(fastPassLine[:20]))
		_, _ = out.Write([]byte(fastPassLine[20:] + "\n"))
		_, _ = out.Write([]byte(summonFailedLine))
		out.Close()
	})
	visible := visibleText(buf.String())
	for _, want := range []string{fastPassHuman, summonFailedText} {
		if !strings.Contains(visible, want) {
			t.Fatalf("inline output missing formatted line %q:\n%s", want, visible)
		}
	}
	for _, forbidden := range []string{`"event"`, `"ts"`, `{"ts"`, "fast_pass", "summon_failed"} {
		if strings.Contains(visible, forbidden) {
			t.Fatalf("inline output leaked raw JSON token %q:\n%s", forbidden, visible)
		}
	}
}

func TestOutputInlinePreservesInvalidText(t *testing.T) {
	var buf bytes.Buffer
	invalid := []byte("first fragment \x1b]0;title\x07 still here and second\x1b[31m red")
	mustComplete(t, "inline invalid text", func() {
		out := newTestInteractiveOutput(&buf)
		_, _ = out.Write(invalid[:10])
		_, _ = out.Write(append(append([]byte(nil), invalid[10:]...), '\n'))
		out.Close()
	})
	raw := buf.String()
	for _, injected := range []string{"\x1b]0;title", "title\x07", "\x1b[31m"} {
		if strings.Contains(raw, injected) {
			t.Fatalf("invalid input injected raw sequence %q into output", injected)
		}
	}
	const wantLine = "first fragment  ]0;title  still here and second [31m red"
	if visible := visibleText(raw); !strings.Contains(visible, wantLine) {
		t.Fatalf("invalid text not preserved as one sanitized line:\n got: %q\nwant substring: %q", visible, wantLine)
	}
}

func TestOutputDumbTerminalUsesPlainText(t *testing.T) {
	for _, termName := range []string{"dumb", ""} {
		t.Run("TERM="+termName, func(t *testing.T) {
			var buf bytes.Buffer
			out := newOutput(&buf, true, termName, []string{"TERM=" + termName})
			if n, err := out.Write([]byte(fastPassLine + "\n")); err != nil || n != len(fastPassLine)+1 {
				t.Fatalf("Write = (%d, %v), want (%d, nil)", n, err, len(fastPassLine)+1)
			}
			out.Close()
			got := buf.String()
			if got != fastPassHuman+"\n" {
				t.Fatalf("plain output = %q, want %q", got, fastPassHuman+"\n")
			}
			if strings.ContainsAny(got, "\x1b\r") {
				t.Fatalf("plain output contains terminal control bytes: %q", got)
			}
		})
	}
}

func TestOutputStoppedProgramFallsBackToPlain(t *testing.T) {
	var buf bytes.Buffer
	var out *Output
	mustComplete(t, "stopped program quit", func() {
		out = newTestInteractiveOutput(&buf)
		out.program.Quit()
		out.program.Wait()
	})
	deadline := time.Now().Add(2 * time.Second)
	for len(out.resultCh) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("program result was not buffered after termination")
		}
		time.Sleep(time.Millisecond)
	}
	mustComplete(t, "stopped program fallback writes", func() {
		_, _ = out.Write([]byte(fastPassLine + "\n" + summonFailedLine + "\n"))
		out.Close()
	})
	raw := buf.String()
	if got := strings.Count(raw, "jobs-ingress: terminal UI unavailable:"); got != 1 {
		t.Fatalf("fallback warning count = %d, want 1:\n%s", got, raw)
	}
	if !strings.Contains(raw, "; using plain output\n") {
		t.Fatalf("fallback warning missing plain-output suffix:\n%s", raw)
	}
	visible := visibleText(raw)
	warningIdx := strings.Index(visible, "jobs-ingress: terminal UI unavailable:")
	firstIdx := strings.Index(visible, fastPassHuman)
	secondIdx := strings.Index(visible, summonFailedText)
	if warningIdx < 0 || firstIdx < 0 || secondIdx < 0 {
		t.Fatalf("fallback output missing content (warning=%d first=%d second=%d):\n%s", warningIdx, firstIdx, secondIdx, visible)
	}
	if !(warningIdx < firstIdx && firstIdx < secondIdx) {
		t.Fatalf("fallback output out of order:\n%s", visible)
	}
	for _, forbidden := range []string{`"event"`, `"ts"`, `{"ts"`, "fast_pass", "summon_failed"} {
		if strings.Contains(visible, forbidden) {
			t.Fatalf("fallback output leaked raw JSON token %q:\n%s", forbidden, visible)
		}
	}
}

func TestOutputCloseIdempotent(t *testing.T) {
	var buf bytes.Buffer
	var out *Output
	mustComplete(t, "idempotent close", func() {
		out = newTestInteractiveOutput(&buf)
		_, _ = out.Write([]byte(fastPassLine + "\n"))
		out.Close()
		out.Close()
	})
	visible := visibleText(buf.String())
	if got := strings.Count(visible, fastPassHuman); got != 1 {
		t.Fatalf("formatted line count = %d, want 1:\n%s", got, visible)
	}
	if strings.Contains(visible, "terminal UI unavailable") {
		t.Fatalf("graceful close emitted fallback warning:\n%s", visible)
	}
	var n int
	var err error
	mustComplete(t, "write after close", func() {
		n, err = out.Write([]byte(fastPassLine + "\n"))
	})
	if n != 0 || !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("Write after Close = (%d, %v), want (0, io.ErrClosedPipe)", n, err)
	}
}
