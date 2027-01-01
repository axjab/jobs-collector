package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"jobscollector/internal/config"
	"jobscollector/internal/daemon"
	"jobscollector/internal/termui"
)

//go:embed manpage.txt
var manualPage string

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

type cliOptions struct {
	configPath     string
	configExplicit bool
	once           bool
	full           bool
	shortHelp      bool
	longHelp       bool
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return runInteractive(stdout, stderr)
	}

	command := ""
	rest := args
	switch args[0] {
	case "run", "validate":
		command = args[0]
		rest = args[1:]
	}

	fs, opts, code := parseCLIFlags(rest, stderr)
	if code != 0 {
		return code
	}
	if opts.longHelp {
		fmt.Fprint(stdout, manualPage)
		return 0
	}
	if opts.shortHelp {
		printShortUsage(stdout, fs)
		return 0
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "jobs-collector: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if command == "validate" && (opts.once || opts.full) {
		fmt.Fprintln(stderr, "jobs-collector: --once and --full are only valid with run")
		return 2
	}
	if opts.full && !opts.once {
		fmt.Fprintln(stderr, "jobs-collector: --full requires --once")
		return 2
	}

	resolved, err := resolveConfigPathDetails(opts.configPath, opts.configExplicit, systemConfigPathEnv())
	if err != nil {
		fmt.Fprintf(stderr, "jobs-collector: %v\n", err)
		fs.Usage()
		return 2
	}
	if command == "validate" {
		return validateConfig(resolved, stdout, stderr)
	}
	return runResolvedConfig(resolved, opts.once, opts.full, stderr)
}

func parseCLIFlags(args []string, stderr io.Writer) (*flag.FlagSet, cliOptions, int) {
	fs := flag.NewFlagSet("jobs-collector", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var opts cliOptions
	fs.StringVar(&opts.configPath, "config", "", "path to YAML or JSON config file (optional if a default exists)")
	fs.BoolVar(&opts.once, "once", false, "run a single cycle and exit")
	fs.BoolVar(&opts.full, "full", false, "force the full pass first (only with --once)")
	fs.BoolVar(&opts.shortHelp, "h", false, "print short usage and exit")
	fs.BoolVar(&opts.longHelp, "help", false, "print long manual-style help and exit")
	fs.Usage = func() {
		printShortUsage(fs.Output(), fs)
	}
	if err := fs.Parse(args); err != nil {
		return fs, opts, 2
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "config" {
			opts.configExplicit = true
		}
	})
	return fs, opts, 0
}

func validateConfig(resolved configPathResolution, stdout, stderr io.Writer) int {
	cfg, err := config.Load(resolved.Path)
	if err != nil {
		fmt.Fprintf(stderr, "jobs-collector: %v\n", err)
		return 1
	}
	fmt.Fprint(stdout, formatConfigSummary(resolved, cfg))
	return 0
}

func runResolvedConfig(resolved configPathResolution, once, full bool, stderr io.Writer) int {
	cfg, err := config.Load(resolved.Path)
	if err != nil {
		output := termui.NewOutput(stderr)
		defer output.Close()
		writeError(output, err)
		return 1
	}
	return runDaemon(cfg, once, full, stderr)
}

func runDaemon(cfg config.Config, once, full bool, stderr io.Writer) int {
	output := termui.NewOutput(stderr)
	defer output.Close()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := daemon.Run(ctx, cfg, once, full, output); err != nil {
		writeError(output, err)
		return 1
	}
	return 0
}

func runInteractive(stdout, stderr io.Writer) int {
	if !canInteract(os.Stdin, stderr) {
		fmt.Fprintln(stderr, "jobs-collector: interactive mode requires a terminal; use 'jobs-collector run' or 'jobs-collector validate'")
		return 2
	}
	resolved, err := resolveConfigPathDetails("", false, systemConfigPathEnv())
	if err != nil {
		fmt.Fprintf(stderr, "jobs-collector: %v\n", err)
		return 2
	}
	cfg, err := config.Load(resolved.Path)
	if err != nil {
		fmt.Fprintf(stderr, "jobs-collector: %v\n", err)
		return 1
	}
	choice, err := promptRunChoice(formatConfigSummary(resolved, cfg), os.Stdin, stderr)
	if err != nil {
		if errors.Is(err, errPromptAborted) {
			return 130
		}
		fmt.Fprintf(stderr, "jobs-collector: %v\n", err)
		return 1
	}
	switch choice {
	case "yes":
		return runDaemon(cfg, false, false, stderr)
	case "no":
		return 0
	case "help":
		fmt.Fprint(stdout, manualPage)
		return 0
	default:
		fmt.Fprintf(stderr, "jobs-collector: unknown choice %q\n", choice)
		return 1
	}
}

func formatConfigSummary(resolved configPathResolution, cfg config.Config) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Config: %s (%s)\n", resolved.Path, resolved.Source)
	fmt.Fprintf(&b, "Filter: %s\n", describeFilter(cfg))
	b.WriteString("Status: valid\n")
	return b.String()
}

func describeFilter(cfg config.Config) string {
	if cfg.FilterFile != "" {
		source := "configured"
		if cfg.FilterFileDiscovered() {
			source = "discovered"
		}
		return fmt.Sprintf("%s (%s, hot-reloaded)", cfg.FilterFile, source)
	}
	if cfg.Filter.ExplicitlyEmpty() {
		return "inline (empty; matches all)"
	}
	if len(cfg.Filter.Include) > 0 || len(cfg.Filter.Exclude) > 0 {
		return fmt.Sprintf("inline (%d include, %d exclude)", len(cfg.Filter.Include), len(cfg.Filter.Exclude))
	}
	return "none (matches all)"
}

func printShortUsage(w io.Writer, fs *flag.FlagSet) {
	fmt.Fprint(w, "usage: jobs-collector [--config <path>] [--once] [--full]\n       jobs-collector run [--config <path>] [--once] [--full]\n       jobs-collector validate [--config <path>]\n       jobs-collector -h | --help\n")
	old := fs.Output()
	fs.SetOutput(w)
	fs.PrintDefaults()
	fs.SetOutput(old)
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
