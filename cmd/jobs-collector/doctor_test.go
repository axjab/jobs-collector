package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"jobscollector/internal/doctor"
)

func sampleReport(path string) doctor.Report {
	return doctor.NewReport([]doctor.Section{
		{Title: "Daemon", Checks: []doctor.Check{{Name: "daemon", Label: "Process", Status: doctor.OK, Message: "running in background · log " + path}}},
		{Title: "Delivery", Checks: []doctor.Check{{Name: "state", Label: "State", Status: doctor.Warn, Message: "pending", Advice: "New postings count only after the first full pass of a source."}}},
		{Title: "Network", Checks: []doctor.Check{{Name: "source:x", Label: "a-very-long-source-identifier", Status: doctor.Fail, Message: "unreachable", Advice: "Check the network, or whether the site is down."}}},
	})
}

func TestDoctorReportLayout(t *testing.T) {
	path := "/" + strings.Repeat("abcdefghi-", 20)
	for _, width := range []int{32, 80, 200} {
		text := ansi.Strip(renderDoctorReport(sampleReport(path), width))
		cardWidth := 0
		var messages strings.Builder
		for _, line := range strings.Split(text, "\n") {
			got := lipgloss.Width(line)
			if got > reportMaxWidth {
				t.Fatalf("width %d: line is %d columns: %q", width, got, line)
			}
			switch {
			case strings.HasPrefix(line, "╭"):
				cardWidth = got
			case strings.HasPrefix(line, "│"), strings.HasPrefix(line, "╰"):
				if got != cardWidth {
					t.Fatalf("width %d: line is %d columns, card is %d: %q", width, got, cardWidth, line)
				}
			}
			// The message column of a row, without borders and padding.
			if inner := []rune(strings.TrimPrefix(line, "│ ")); strings.HasPrefix(line, "│ ") && len(inner) > messageColumn {
				messages.WriteString(strings.TrimRight(string(inner[messageColumn:len(inner)-2]), " "))
			}
		}
		if !strings.Contains(messages.String(), path) {
			t.Fatalf("width %d: path did not survive wrapping:\n%s", width, text)
		}
		verdict := text[strings.LastIndex(text, "╭"):]
		fail, warn := strings.Index(verdict, "1. Network"), strings.Index(verdict, "!  Delivery")
		if !strings.Contains(verdict, "✗ 1 thing to fix") || fail < 0 || warn < fail {
			t.Fatalf("width %d: verdict must list fails before warns:\n%s", width, verdict)
		}
	}
}

func testModel(cancel context.CancelFunc) *doctorModel {
	return newDoctorModel(context.Background(), cancel, []doctor.Section{{Title: "A"}, {Title: "B"}})
}

func TestDoctorModelQuitsWhenAllSectionsAreDone(t *testing.T) {
	m := testModel(func() {})
	if _, cmd := m.Update(sectionDoneMsg{index: 1}); cmd != nil || m.View().Content == "" {
		t.Fatalf("quit or blank before the last section")
	}
	_, cmd := m.Update(sectionDoneMsg{index: 0})
	if cmd == nil || m.View().Content != "" || m.interrupted {
		t.Fatalf("cmd=%v view=%q interrupted=%v", cmd, m.View().Content, m.interrupted)
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatalf("cmd is not quit")
	}
}

func TestDoctorModelInterrupt(t *testing.T) {
	cancelled := false
	m := testModel(func() { cancelled = true })
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	if cmd == nil || !m.interrupted || !cancelled || m.View().Content != "" {
		t.Fatalf("cmd=%v interrupted=%v cancelled=%v", cmd, m.interrupted, cancelled)
	}
}

func TestDoctorCommand(t *testing.T) {
	dir := t.TempDir()
	config := writeBackgroundConfig(t, dir, "127.0.0.1:0")
	code, stdout, stderr := runCLI("doctor", "--config", config)
	if code != 1 || stderr != "" || strings.Contains(stdout, "\x1b") || !strings.Contains(stdout, "not running") {
		t.Fatalf("doctor = %d, %q %q", code, stdout, stderr)
	}
	for _, args := range [][]string{
		{"doctor", "--json", "--config", config},
		{"doctor", "--json", "--config", dir + "/missing.json"},
	} {
		code, stdout, _ = runCLI(args...)
		var report doctor.Report
		if err := json.Unmarshal([]byte(stdout), &report); err != nil || code != 1 || report.Status != doctor.Fail {
			t.Fatalf("%v = %d, %v: %s", args, code, err, stdout)
		}
	}
}
