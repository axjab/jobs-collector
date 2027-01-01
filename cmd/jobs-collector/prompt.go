package main

import (
	"errors"
	"io"

	"charm.land/huh/v2"
	xterm "github.com/charmbracelet/x/term"
)

const defaultRunChoice = "no"

var errPromptAborted = errors.New("prompt aborted")

func runChoiceOptions() []huh.Option[string] {
	return []huh.Option[string]{
		huh.NewOption("yes", "yes"),
		huh.NewOption("no", "no"),
		huh.NewOption("help", "help"),
	}
}

func canInteract(stdin io.Reader, output io.Writer) bool {
	in, ok := stdin.(interface{ Fd() uintptr })
	if !ok || !xterm.IsTerminal(in.Fd()) {
		return false
	}
	out, ok := output.(interface{ Fd() uintptr })
	if !ok || !xterm.IsTerminal(out.Fd()) {
		return false
	}
	return true
}

func promptRunChoice(summary string, input io.Reader, output io.Writer) (string, error) {
	choice := defaultRunChoice
	form := huh.NewForm(
		huh.NewGroup(
			huh.NewNote().
				Title("jobs-collector").
				Description(summary),
			huh.NewSelect[string]().
				Title("Run jobs-collector with this configuration?").
				Value(&choice).
				Options(runChoiceOptions()...),
		),
	).WithInput(input).WithOutput(output).WithShowHelp(false)
	if err := form.Run(); err != nil {
		if errors.Is(err, huh.ErrUserAborted) {
			return "", errPromptAborted
		}
		return "", err
	}
	return choice, nil
}
