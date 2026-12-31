package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"jobscollector/internal/config"
	"jobscollector/internal/daemon"
	"jobscollector/internal/termui"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}

func run(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("jobs-collector", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var configPath string
	var once, full bool
	fs.StringVar(&configPath, "config", "", "path to YAML or JSON config file (required)")
	fs.BoolVar(&once, "once", false, "run a single cycle and exit")
	fs.BoolVar(&full, "full", false, "force the full pass first (only with --once)")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "usage: jobs-collector --config <path> [--once] [--full]\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "jobs-collector: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if configPath == "" {
		fmt.Fprintln(stderr, "jobs-collector: --config is required")
		fs.Usage()
		return 2
	}
	if full && !once {
		fmt.Fprintln(stderr, "jobs-collector: --full requires --once")
		return 2
	}
	output := termui.NewOutput(stderr)
	defer output.Close()
	cfg, err := config.Load(configPath)
	if err != nil {
		writeError(output, err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := daemon.Run(ctx, cfg, once, full, output); err != nil {
		writeError(output, err)
		return 1
	}
	return 0
}

func writeError(w io.Writer, err error) {
	line := map[string]any{
		"ts":      time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		"level":   "error",
		"event":   "fatal",
		"message": err.Error(),
	}
	b, mErr := json.Marshal(line)
	if mErr != nil {
		fmt.Fprintf(w, "jobs-collector: %v\n", err)
		return
	}
	fmt.Fprintln(w, string(b))
}
