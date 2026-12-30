package termui

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"sync"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	xterm "github.com/charmbracelet/x/term"
)

type outputMode int

const (
	modePassthrough outputMode = iota
	modePlain
	modeInline
)

// Output presents daemon log records written to it. Non-terminal writers
// receive the original bytes unchanged.
type Output struct {
	w       io.Writer
	mode    outputMode
	profile colorprofile.Profile

	mu             sync.Mutex
	partial        []byte
	closed         bool
	fallbackWarned bool

	program  *tea.Program
	resultCh chan error
	finished bool
}

// NewOutput wraps w with human-readable presentation when w is an interactive
// terminal. Redirected or non-terminal writers act as a byte-for-byte
// passthrough.
func NewOutput(w io.Writer) *Output {
	terminal := false
	if f, ok := w.(interface{ Fd() uintptr }); ok {
		terminal = xterm.IsTerminal(f.Fd())
	}
	return newOutput(w, terminal, os.Getenv("TERM"), os.Environ())
}

func newOutput(w io.Writer, terminal bool, termName string, env []string) *Output {
	if !terminal {
		return &Output{w: w, mode: modePassthrough}
	}
	if termName == "" || termName == "dumb" {
		return &Output{w: w, mode: modePlain, profile: colorprofile.ASCII}
	}
	return newInteractiveOutput(w, colorprofile.Detect(w, env), tea.WithEnvironment(env))
}

func newInteractiveOutput(w io.Writer, profile colorprofile.Profile, opts ...tea.ProgramOption) *Output {
	o := &Output{
		w:        w,
		mode:     modeInline,
		profile:  profile,
		resultCh: make(chan error, 1),
	}
	ready := make(chan struct{})
	programOpts := []tea.ProgramOption{
		tea.WithInput(nil),
		tea.WithOutput(w),
		tea.WithEnvironment(os.Environ()),
		tea.WithoutSignalHandler(),
	}
	programOpts = append(programOpts, opts...)
	p := tea.NewProgram(inlineLogModel{ready: ready}, programOpts...)
	o.program = p
	go func() {
		_, err := p.Run()
		o.resultCh <- err
	}()
	select {
	case <-ready:
	case err := <-o.resultCh:
		o.finished = true
		o.program = nil
		o.mode = modePlain
		o.profile = colorprofile.ASCII
		o.writeFallbackWarningLocked(err)
	}
	return o
}

type inlineLogModel struct {
	ready chan struct{}
}

func (m inlineLogModel) Init() tea.Cmd {
	close(m.ready)
	return nil
}

func (m inlineLogModel) Update(tea.Msg) (tea.Model, tea.Cmd) {
	return m, nil
}

func (m inlineLogModel) View() tea.View {
	return tea.NewView("")
}

func (o *Output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.mode == modePassthrough {
		return o.w.Write(p)
	}
	if o.closed {
		return 0, io.ErrClosedPipe
	}
	if o.mode == modeInline {
		o.checkProgramLocked()
	}
	o.partial = append(o.partial, p...)
	for {
		idx := bytes.IndexByte(o.partial, '\n')
		if idx < 0 {
			break
		}
		line := o.partial[:idx]
		o.processLineLocked(line)
		o.partial = o.partial[idx+1:]
	}
	if len(o.partial) == 0 {
		o.partial = nil
	}
	return len(p), nil
}

func (o *Output) Close() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.mode == modePassthrough {
		return
	}
	if o.closed {
		return
	}
	if o.mode == modeInline {
		o.checkProgramLocked()
	}
	if len(o.partial) > 0 {
		line := o.partial
		o.partial = nil
		o.processLineLocked(line)
	}
	if o.mode == modeInline && o.program != nil && !o.finished {
		p := o.program
		p.Quit()
		p.Wait()
		err := <-o.resultCh
		o.finished = true
		o.program = nil
		if err != nil {
			o.mode = modePlain
			o.profile = colorprofile.ASCII
			o.writeFallbackWarningLocked(err)
		}
	}
	o.closed = true
}

func (o *Output) processLineLocked(line []byte) {
	if o.mode == modeInline {
		o.checkProgramLocked()
	}
	text, ok := formatLogLine(line, o.profile)
	if !ok {
		text = sanitizeControls(string(line))
	}
	switch o.mode {
	case modeInline:
		o.program.Println(text)
	case modePlain:
		_, _ = fmt.Fprintln(o.w, text)
	}
}

func (o *Output) checkProgramLocked() {
	if o.mode != modeInline || o.finished {
		return
	}
	select {
	case err := <-o.resultCh:
		o.finished = true
		o.program = nil
		o.mode = modePlain
		o.profile = colorprofile.ASCII
		o.writeFallbackWarningLocked(err)
	default:
	}
}

func (o *Output) writeFallbackWarningLocked(err error) {
	if o.fallbackWarned {
		return
	}
	o.fallbackWarned = true
	reason := "renderer stopped"
	if err != nil {
		reason = err.Error()
	}
	_, _ = fmt.Fprintf(o.w, "jobs-ingress: terminal UI unavailable: %s; using plain output\n", sanitizeControls(reason))
}
