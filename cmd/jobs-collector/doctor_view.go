package main

import (
	"context"
	"strings"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"

	"jobscollector/internal/doctor"
)

type sectionDoneMsg struct {
	index  int
	checks []doctor.Check
}

// doctorModel is the live view: one line per section while the checks run. It
// clears itself at the end, because the report that follows can be taller than
// the terminal, and Bubble Tea would cut off its top.
type doctorModel struct {
	ctx         context.Context
	cancel      context.CancelFunc
	sections    []doctor.Section
	done        []bool
	left        int
	spin        spinner.Model
	interrupted bool
}

func newDoctorModel(ctx context.Context, cancel context.CancelFunc, sections []doctor.Section) *doctorModel {
	return &doctorModel{
		ctx:      ctx,
		cancel:   cancel,
		sections: sections,
		done:     make([]bool, len(sections)),
		left:     len(sections),
		spin:     spinner.New(spinner.WithSpinner(spinner.Dot), spinner.WithStyle(doctorAccent)),
	}
}

func (m *doctorModel) Init() tea.Cmd {
	cmds := []tea.Cmd{m.spin.Tick}
	for i, section := range m.sections {
		cmds = append(cmds, func() tea.Msg { return sectionDoneMsg{i, section.Run(m.ctx)} })
	}
	return tea.Batch(cmds...)
}

func (m *doctorModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch msg.String() {
		case "ctrl+c", "esc", "q":
			m.interrupted = true
			m.cancel()
			return m, tea.Quit
		}
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd
	case sectionDoneMsg:
		m.sections[msg.index].Checks = msg.checks
		m.done[msg.index] = true
		if m.left--; m.left == 0 {
			return m, tea.Quit
		}
	}
	return m, nil
}

func (m *doctorModel) View() tea.View {
	if m.left == 0 || m.interrupted {
		return tea.NewView("")
	}
	var b strings.Builder
	b.WriteString(doctorHeader() + "\n\n")
	for i, section := range m.sections {
		mark := m.spin.View()
		if m.done[i] {
			mark = doctorMark(section.Worst()) + " "
		}
		b.WriteString("  " + mark + doctorName.Render(section.Title) + "\n")
	}
	return tea.NewView(b.String())
}
