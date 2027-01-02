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
	sourceID       string
	fresh          bool
	once           bool
	full           bool
	background     bool
	json           bool
	follow         bool
	shortHelp      bool
	longHelp       bool
}

const targetedRunUsageGuidance = "jobs-collector: usage: jobs-collector run [--config <path>] [--source <id>] [--fresh] <posting-url>\n" +
	"jobs-collector: example: jobs-collector run 'https://jobs.scotiabank.com/job/Example/609148417/'\n" +
	"jobs-collector: note: --source optionally selects a configured source ID; --fresh uses isolated temporary state/spool; the final argument must be a full posting URL, not a native ID. See 'jobs-collector --help'.\n"

func targetedRunUsageError(stderr io.Writer, message string) int {
	fmt.Fprintf(stderr, "jobs-collector: %s\n", message)
	fmt.Fprint(stderr, targetedRunUsageGuidance)
	return 2
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return runInteractive(stdout, stderr)
	}

	command := ""
	rest := args
	switch args[0] {
	case "run", "validate", "doctor", "stop", "logs":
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
		printShortUsage(stdout)
		return 0
	}
	if code := checkCommandFlags(command, fs, opts, stderr); code != 0 {
		return code
	}
	switch command {
	case "run":
		if fs.NArg() > 1 {
			return targetedRunUsageError(stderr, fmt.Sprintf("unexpected argument %q", fs.Arg(1)))
		}
		if fs.NArg() == 1 {
			if opts.once || opts.full {
				return targetedRunUsageError(stderr, "--once and --full cannot be used with a posting URL")
			}
		} else {
			if opts.sourceID != "" {
				return targetedRunUsageError(stderr, "--source requires a posting URL")
			}
			if opts.fresh {
				return targetedRunUsageError(stderr, "--fresh requires a posting URL")
			}
			if opts.full && !opts.once {
				fmt.Fprintln(stderr, "jobs-collector: --full requires --once")
				return 2
			}
		}
	default:
		if opts.sourceID != "" {
			fmt.Fprintln(stderr, "jobs-collector: --source is only valid with run <posting-url>")
			return 2
		}
		if opts.fresh {
			fmt.Fprintln(stderr, "jobs-collector: --fresh is only valid with run <posting-url>")
			return 2
		}
		if fs.NArg() > 0 {
			fmt.Fprintf(stderr, "jobs-collector: unexpected argument %q\n", fs.Arg(0))
			return 2
		}
		if command != "" && (opts.once || opts.full) {
			fmt.Fprintln(stderr, "jobs-collector: --once and --full are only valid with run")
			return 2
		}
		if opts.full && !opts.once {
			fmt.Fprintln(stderr, "jobs-collector: --full requires --once")
			return 2
		}
	}

	resolved, err := resolveConfigPathDetails(opts.configPath, opts.configExplicit, systemConfigPathEnv())
	if command == "doctor" {
		return runDoctor(resolved, err, opts.json, stdout, stderr)
	}
	if err != nil {
		fmt.Fprintf(stderr, "jobs-collector: %v\n", err)
		fs.Usage()
		return 2
	}
	switch command {
	case "validate":
		return validateConfig(resolved, stdout, stderr)
	case "stop":
		return runStop(resolved, stdout, stderr)
	case "logs":
		return runLogs(resolved, opts.follow, stdout, stderr)
	case "run":
		if fs.NArg() == 1 {
			return runTargetResolvedConfig(resolved, opts.sourceID, fs.Arg(0), opts.fresh, stderr)
		}
	}
	if opts.background {
		return startBackground(resolved, stdout, stderr)
	}
	return runResolvedConfig(resolved, opts.once, opts.full, stderr)
}

// checkCommandFlags rejects -d, --json and -f where they do not apply.
func checkCommandFlags(command string, fs *flag.FlagSet, opts cliOptions, stderr io.Writer) int {
	var message string
	switch {
	case opts.background && command != "" && command != "run":
		message = "-d is only valid when starting the daemon"
	case opts.background && (opts.once || opts.full):
		message = "-d cannot be used with --once or --full"
	case opts.background && command == "run" && fs.NArg() > 0:
		return targetedRunUsageError(stderr, "-d cannot be used with a posting URL")
	case opts.json && command != "doctor":
		message = "--json is only valid with doctor"
	case opts.follow && command != "logs":
		message = "-f is only valid with logs"
	default:
		return 0
	}
	fmt.Fprintf(stderr, "jobs-collector: %s\n", message)
	return 2
}

func parseCLIFlags(args []string, stderr io.Writer) (*flag.FlagSet, cliOptions, int) {
	fs := flag.NewFlagSet("jobs-collector", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var opts cliOptions
	fs.StringVar(&opts.configPath, "config", "", "path to YAML or JSON config file (optional if a default exists)")
	fs.StringVar(&opts.sourceID, "source", "", "source ID for a targeted posting URL")
	fs.BoolVar(&opts.fresh, "fresh", false, "isolated temporary state/spool for a targeted posting URL")
	fs.BoolVar(&opts.once, "once", false, "run a single cycle and exit")
	fs.BoolVar(&opts.full, "full", false, "force the full pass first (only with --once)")
	fs.BoolVar(&opts.background, "d", false, "run the daemon in the background")
	fs.BoolVar(&opts.json, "json", false, "print the doctor report as JSON")
	fs.BoolVar(&opts.follow, "f", false, "follow the background log")
	fs.BoolVar(&opts.shortHelp, "h", false, "print short usage and exit")
	fs.BoolVar(&opts.longHelp, "help", false, "print long manual-style help and exit")
	fs.Usage = func() {
		printShortUsage(fs.Output())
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
	writeConfigSummary(stdout, resolved, cfg)
	return 0
}

func runResolvedConfig(resolved configPathResolution, once, full bool, stderr io.Writer) int {
	if !once && !full {
		if fd, ok := os.LookupEnv(readyFDEnv); ok {
			return runBackgroundChild(resolved, fd, stderr)
		}
	}
	cfg, err := config.Load(resolved.Path)
	if err != nil {
		output := termui.NewOutput(stderr)
		defer output.Close()
		writeError(output, err)
		return 1
	}
	return runDaemon(cfg, once, full, stderr)
}

func runTargetResolvedConfig(resolved configPathResolution, sourceID, rawURL string, fresh bool, stderr io.Writer) int {
	cfg, err := config.Load(resolved.Path)
	if err != nil {
		output := termui.NewOutput(stderr)
		defer output.Close()
		writeError(output, err)
		return 1
	}
	return runTarget(cfg, sourceID, rawURL, fresh, stderr)
}

func runDaemonFunc(cfg config.Config, stderr io.Writer, invoke func(context.Context, io.Writer) error) int {
	output := termui.NewOutput(stderr)
	defer output.Close()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := invoke(ctx, output); err != nil {
		writeError(output, err)
		return 1
	}
	return 0
}

func runDaemon(cfg config.Config, once, full bool, stderr io.Writer) int {
	return runDaemonFunc(cfg, stderr, func(ctx context.Context, out io.Writer) error {
		return daemon.Run(ctx, cfg, daemon.RunOptions{Once: once, Full: full}, out)
	})
}

func runTarget(cfg config.Config, sourceID, rawURL string, fresh bool, stderr io.Writer) int {
	return runDaemonFunc(cfg, stderr, func(ctx context.Context, out io.Writer) error {
		return daemon.RunTarget(ctx, cfg, sourceID, rawURL, fresh, out)
	})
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
	writeConfigSummary(stderr, resolved, cfg)
	choice, err := promptRunChoice(os.Stdin, stderr)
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
