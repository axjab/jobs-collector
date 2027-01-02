package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os/signal"
	"path/filepath"
	"syscall"

	"jobscollector/internal/bglog"
	"jobscollector/internal/config"
	"jobscollector/internal/termui"
)

const logsLines = 100

// runLogs prints, and optionally follows, the background log.
func runLogs(resolved configPathResolution, follow bool, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "jobs-collector: %v\n", err)
		return 1
	}
	cfg, err := config.Load(resolved.Path)
	if err != nil {
		return fail(err)
	}
	stateDir, err := filepath.Abs(cfg.Paths.StateDir)
	if err != nil {
		return fail(err)
	}
	path := bglog.Path(stateDir)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	output := termui.NewOutput(stdout)
	defer output.Close()
	if err := bglog.Print(ctx, path, logsLines, follow, output); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fail(fmt.Errorf("no background log at %s; a systemd service logs to the journal (journalctl -u jobs-collector)", path))
		}
		return fail(err)
	}
	return 0
}
