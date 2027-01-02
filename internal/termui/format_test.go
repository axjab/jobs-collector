package termui

import (
	"bytes"
	"strings"
	"testing"
	"unicode"

	"github.com/charmbracelet/colorprofile"
)

func TestFormatLogLineReadable(t *testing.T) {
	tests := []struct {
		name string
		line string
		want string
	}{
		{
			name: "fast pass with sorted context",
			line: `{"event":"fast_pass","level":"info","message":"fast pass completed","discovery":"widgets","new":0,"pages":3,"slices":2,"source":"rbc","ts":"2026-12-30T13:40:33.415Z"}`,
			want: "2026-12-30 13:40:33.415Z  INFO   fast pass completed · discovery=widgets · new=0 · pages=3 · slices=2 · source=rbc",
		},
		{
			name: "no context has no trailing separator",
			line: `{"ts":"2026-12-30T13:40:33.415Z","level":"info","event":"run_done","message":"daemon stopped"}`,
			want: "2026-12-30 13:40:33.415Z  INFO   daemon stopped",
		},
		{
			name: "offset timestamp normalized to UTC",
			line: `{"ts":"2026-12-30T15:40:33.415+02:00","level":"info","event":"run_start","message":"daemon started"}`,
			want: "2026-12-30 13:40:33.415Z  INFO   daemon started",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := formatLogLine([]byte(tt.line), colorprofile.ASCII)
			if !ok {
				t.Fatalf("formatLogLine rejected valid record %q", tt.line)
			}
			if got != tt.want {
				t.Fatalf("unexpected line:\n got: %q\nwant: %q", got, tt.want)
			}
		})
	}
}

func TestFormatLogLineLevelsAndQuoting(t *testing.T) {
	t.Run("levels align the message column", func(t *testing.T) {
		tests := []struct {
			name string
			line string
			want string
		}{
			{
				name: "info",
				line: `{"ts":"2026-12-30T13:41:17.155Z","level":"info","event":"x","message":"boom"}`,
				want: "2026-12-30 13:41:17.155Z  INFO   boom",
			},
			{
				name: "warn",
				line: `{"ts":"2026-12-30T13:41:17.155Z","level":"warn","event":"hook_failed","message":"boom","attempts":1,"event_id":"<uuid>","posting_id":"rbc:R-0000187978"}`,
				want: "2026-12-30 13:41:17.155Z  WARN   boom · attempts=1 · event_id=<uuid> · posting_id=rbc:R-0000187978",
			},
			{
				name: "error",
				line: `{"ts":"2026-12-30T13:41:17.155Z","level":"error","event":"fatal","message":"boom","code":500}`,
				want: "2026-12-30 13:41:17.155Z  ERROR  boom · code=500",
			},
			{
				name: "unknown level uppercased",
				line: `{"ts":"2026-12-30T13:41:17.155Z","level":"debug","event":"x","message":"boom"}`,
				want: "2026-12-30 13:41:17.155Z  DEBUG  boom",
			},
		}
		seen := map[string]int{}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				got, ok := formatLogLine([]byte(tt.line), colorprofile.ASCII)
				if !ok {
					t.Fatalf("formatLogLine rejected valid record %q", tt.line)
				}
				if got != tt.want {
					t.Fatalf("unexpected line:\n got: %q\nwant: %q", got, tt.want)
				}
				seen[tt.name] = strings.Index(got, "boom")
			})
		}
		for _, name := range []string{"info", "warn", "error", "unknown level uppercased"} {
			if seen[name] != seen["info"] {
				t.Fatalf("message column for %s = %d, want %d", name, seen[name], seen["info"])
			}
		}
	})

	t.Run("scalars and quoting", func(t *testing.T) {
		line := `{"ts":"2026-12-30T13:41:17.155Z","level":"warn","event":"x","message":"findings","apostrophe":"it's","attempts":1,"complete":true,"empty":"","mistake":null,"quote":"say \"hi\"","ratio":1.50,"slash":"a\\b","source":"rbc","space":"two words"}`
		want := `2026-12-30 13:41:17.155Z  WARN   findings · apostrophe="it's" · attempts=1 · complete=true · empty="" · mistake=null · quote="say \"hi\"" · ratio=1.50 · slash="a\\b" · source=rbc · space="two words"`
		got, ok := formatLogLine([]byte(line), colorprofile.ASCII)
		if !ok {
			t.Fatalf("formatLogLine rejected valid record %q", line)
		}
		if got != want {
			t.Fatalf("unexpected line:\n got: %q\nwant: %q", got, want)
		}
	})
}

func TestFormatLogLineSanitizesControls(t *testing.T) {
	line := []byte(`{"ts":"2026-12-30T13:40:32.709Z","level":"info","event":"anomaly","message":"line1\nline2\r\u001b]0;title\u0007\u0085\u009b","note":"ctx\n\u001b[31m\u009bpayload"}`)
	original := append([]byte(nil), line...)
	got, ok := formatLogLine(line, colorprofile.ASCII)
	if !ok {
		t.Fatalf("formatLogLine rejected valid record %q", line)
	}
	if !bytes.Equal(line, original) {
		t.Fatalf("formatLogLine modified its input bytes")
	}
	if strings.ContainsAny(got, "\n\r\x1b\x07") {
		t.Fatalf("formatted line retained raw control bytes: %q", got)
	}
	for _, r := range got {
		if unicode.IsControl(r) {
			t.Fatalf("formatted line retained control rune %U: %q", r, got)
		}
	}
	for _, want := range []string{"line1 line2", "]0;title", "note=", "payload"} {
		if !strings.Contains(got, want) {
			t.Fatalf("formatted line dropped readable payload %q: %q", want, got)
		}
	}
}

func TestFormatLogLineRejectsMalformedRecords(t *testing.T) {
	valid := `{"ts":"2026-12-30T13:40:33.415Z","level":"info","event":"fast_pass","message":"fast pass completed"}`
	tests := []struct {
		name string
		line string
	}{
		{name: "empty", line: ""},
		{name: "not json", line: "not json"},
		{name: "trailing json value", line: valid + ` {"ts":"2026-12-30T13:40:33.415Z","level":"info","event":"x","message":"y"}`},
		{name: "trailing garbage", line: valid + " garbage"},
		{name: "invalid timestamp", line: `{"ts":"2026-12-30","level":"info","event":"x","message":"m"}`},
		{name: "missing timestamp", line: `{"level":"info","event":"x","message":"m"}`},
		{name: "missing level", line: `{"ts":"2026-12-30T13:40:33.415Z","event":"x","message":"m"}`},
		{name: "missing event", line: `{"ts":"2026-12-30T13:40:33.415Z","level":"info","message":"m"}`},
		{name: "missing message", line: `{"ts":"2026-12-30T13:40:33.415Z","level":"info","event":"x"}`},
		{name: "wrong field type", line: `{"ts":"2026-12-30T13:40:33.415Z","level":1,"event":"x","message":"m"}`},
		{name: "array", line: `["2026-12-30T13:40:33.415Z","info","x","m"]`},
		{name: "null", line: `null`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := formatLogLine([]byte(tt.line), colorprofile.ASCII)
			if ok {
				t.Fatalf("formatLogLine accepted malformed record %q as %q", tt.line, got)
			}
			if got != "" {
				t.Fatalf("formatLogLine returned partial line %q for malformed record", got)
			}
		})
	}
}

func TestFormatLogLineKeepsComparisonsLiteral(t *testing.T) {
	line := []byte(`{"ts":"2027-01-02T00:00:00.000Z","level":"info","event":"e","message":"m","filter":{"detail":"600 \u003c 14633 km"}}`)
	got, ok := formatLogLine(line, colorprofile.NoTTY)
	if !ok || !strings.Contains(got, `filter={"detail":"600 < 14633 km"}`) {
		t.Fatalf("formatLogLine = %q, %v", got, ok)
	}
}
