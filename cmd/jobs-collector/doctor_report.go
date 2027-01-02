package main

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"jobscollector/internal/doctor"
)

const (
	reportMaxWidth = 84 // wider lines are harder to read
	reportMinWidth = 32
	labelWidth     = 14
	messageColumn  = labelWidth + 3 // mark, space, label, space
)

// The Charm palette, as in axjab/bloodborne's doctor.
var (
	doctorPurple = lipgloss.Color("#7D56F4")
	doctorPink   = lipgloss.Color("#F25D94")
	doctorMint   = lipgloss.Color("#04B575")
	doctorAmber  = lipgloss.Color("#FFB86C")
	doctorRed    = lipgloss.Color("#FF5F5F")
	doctorGray   = lipgloss.Color("#767676")
	doctorCream  = lipgloss.Color("#FFFDF5")

	doctorBadge  = lipgloss.NewStyle().Bold(true).Foreground(doctorCream).Background(doctorPurple).Padding(0, 1)
	doctorAccent = lipgloss.NewStyle().Bold(true).Foreground(doctorPink)
	doctorName   = lipgloss.NewStyle().Bold(true)
	doctorOK     = lipgloss.NewStyle().Foreground(doctorMint)
	doctorWarn   = lipgloss.NewStyle().Foreground(doctorAmber)
	doctorBad    = lipgloss.NewStyle().Foreground(doctorRed)
	doctorFaint  = lipgloss.NewStyle().Foreground(doctorGray)
)

func doctorHeader() string {
	return doctorBadge.Render("jobs-collector") + " " + doctorAccent.Render("doctor") + doctorFaint.Render(" · job postings")
}

func doctorMark(status doctor.Status) string {
	switch status {
	case doctor.OK:
		return doctorOK.Render("✓")
	case doctor.Warn:
		return doctorWarn.Render("!")
	case doctor.Fail:
		return doctorBad.Render("✗")
	}
	return doctorFaint.Render("·")
}

// namedCheck is a check together with the title of its card.
type namedCheck struct {
	section string
	doctor.Check
}

// renderDoctorReport draws one card per section, then the verdict with
// everything there is to do.
func renderDoctorReport(report doctor.Report, width int) string {
	width = max(reportMinWidth, min(width, reportMaxWidth))
	var fixes, notes []namedCheck
	out := []string{doctorHeader(), ""}
	for _, section := range report.Sections {
		var lines []string
		for _, check := range section.Checks {
			lines = append(lines, checkRow(check, width-4)...)
			switch check.Status {
			case doctor.Fail:
				fixes = append(fixes, namedCheck{section.Title, check})
			case doctor.Warn:
				notes = append(notes, namedCheck{section.Title, check})
			}
		}
		out = append(out, reportCard(doctorName.Render(section.Title), lines, width, doctorFaint))
	}
	return strings.Join(append(out, verdictCard(fixes, notes, width)), "\n")
}

// checkRow is a mark, a label and a message, wrapped under the message column
// so that paths and errors stay complete.
func checkRow(check doctor.Check, w int) []string {
	label := padTo(ansi.Truncate(check.Label, labelWidth, "…"), labelWidth)
	prefix := doctorMark(check.Status) + " " + doctorFaint.Render(label) + " "
	var lines []string
	for i, line := range strings.Split(ansi.Wrap(check.Message, w-messageColumn, ""), "\n") {
		switch check.Status {
		case doctor.Warn:
			line = doctorWarn.Render(line)
		case doctor.Fail:
			line = doctorBad.Render(line)
		}
		if i > 0 {
			prefix = strings.Repeat(" ", messageColumn)
		}
		lines = append(lines, prefix+line)
	}
	return lines
}

func verdictCard(fixes, notes []namedCheck, width int) string {
	var title string
	var frame lipgloss.Style
	switch {
	case len(fixes) > 0:
		things := "things"
		if len(fixes) == 1 {
			things = "thing"
		}
		title, frame = fmt.Sprintf("✗ %d %s to fix", len(fixes), things), doctorBad
	case len(notes) > 0:
		noun := "notes"
		if len(notes) == 1 {
			noun = "note"
		}
		title, frame = fmt.Sprintf("! Running · %d %s", len(notes), noun), doctorWarn
	default:
		title, frame = "✓ Daemon healthy", doctorOK
	}
	var lines []string
	for i, check := range fixes {
		lines = append(lines, todoLines(doctorBad.Render(fmt.Sprintf("%d.", i+1)), check, width-4)...)
	}
	if len(fixes) > 0 && len(notes) > 0 {
		lines = append(lines, "")
	}
	for _, check := range notes {
		lines = append(lines, todoLines(doctorWarn.Render("! "), check, width-4)...)
	}
	if len(lines) == 0 {
		lines = []string{"Nothing to fix."}
	}
	return reportCard(frame.Bold(true).Render(title), lines, width, frame)
}

// todoLines is a bold card and label with the advice wrapped underneath.
func todoLines(mark string, check namedCheck, w int) []string {
	lines := []string{ansi.Truncate(mark+" "+doctorName.Render(check.section+" · "+check.Label), w, "…")}
	for _, line := range strings.Split(ansi.Wrap(check.Advice, w-3, ""), "\n") {
		lines = append(lines, "   "+line)
	}
	return lines
}

// reportCard draws a rounded box with its title in the top border. Every line
// must already fit in width-4 columns: two borders and two spaces.
func reportCard(title string, lines []string, width int, frame lipgloss.Style) string {
	title = ansi.Truncate(title, width-6, "…")
	fill := width - 5 - lipgloss.Width(title)
	out := []string{frame.Render("╭─") + " " + title + " " + frame.Render(strings.Repeat("─", fill)+"╮")}
	for _, line := range lines {
		out = append(out, frame.Render("│")+" "+padTo(line, width-4)+" "+frame.Render("│"))
	}
	return strings.Join(append(out, frame.Render("╰"+strings.Repeat("─", width-2)+"╯")), "\n")
}

// padTo fills s with spaces to n columns, counting what the terminal shows.
func padTo(s string, n int) string {
	return s + strings.Repeat(" ", max(0, n-lipgloss.Width(s)))
}
