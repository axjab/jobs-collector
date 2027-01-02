package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	xterm "github.com/charmbracelet/x/term"

	"jobscollector/internal/config"
	"jobscollector/internal/doctor"
)

// runDoctor reports on the daemon and its environment. resolveErr is the
// failure to find a config file, which is itself reported.
func runDoctor(resolved configPathResolution, resolveErr error, asJSON bool, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "jobs-collector: %v\n", err)
		return 1
	}
	var cfg config.Config
	err := resolveErr
	if err == nil {
		cfg, err = config.Load(resolved.Path)
	}

	var report doctor.Report
	if err != nil {
		report = configFailureReport(err, configArg(resolved))
	} else {
		sections := doctor.Sections(cfg, doctor.Options{
			ConfigPath:    resolved.Path,
			ConfigSource:  resolved.Source,
			Filter:        describeFilter(cfg),
			CommandSuffix: configArg(resolved),
		})
		term := os.Getenv("TERM")
		if !asJSON && term != "" && term != "dumb" && canInteract(os.Stdin, stdout) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			model := newDoctorModel(ctx, cancel, sections)
			_, err := tea.NewProgram(model, tea.WithOutput(stdout)).Run()
			switch {
			case errors.Is(err, tea.ErrInterrupted):
				return 130
			case err != nil:
				return fail(err)
			case model.interrupted || model.left > 0: // SIGTERM quits early
				return 130
			}
			report = doctor.NewReport(model.sections)
		} else {
			report = doctor.Collect(context.Background(), sections)
		}
	}

	if asJSON {
		encoder := json.NewEncoder(stdout)
		encoder.SetEscapeHTML(false)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(report); err != nil {
			return fail(err)
		}
	} else if _, err := fmt.Fprintln(colorprofile.NewWriter(stdout, os.Environ()), renderDoctorReport(report, reportWidth(stdout))); err != nil {
		return fail(err)
	}
	if report.Status == doctor.Fail {
		return 1
	}
	return 0
}

func configFailureReport(err error, commandSuffix string) doctor.Report {
	return doctor.NewReport([]doctor.Section{{Title: "Configuration", Checks: []doctor.Check{{
		Name:    "config",
		Label:   "File",
		Status:  doctor.Fail,
		Message: err.Error(),
		Advice:  "Fix the file, then check it with: jobs-collector validate" + commandSuffix,
	}}}})
}

// reportWidth is the terminal width of stdout, or 80 when it is not a terminal.
func reportWidth(stdout io.Writer) int {
	if out, ok := stdout.(interface{ Fd() uintptr }); ok && xterm.IsTerminal(out.Fd()) {
		if width, _, err := xterm.GetSize(out.Fd()); err == nil && width > 0 {
			return width
		}
	}
	return 80
}
