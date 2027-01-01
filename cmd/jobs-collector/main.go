package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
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

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("jobs-collector", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var configPath string
	var once, full, shortHelp, longHelp bool
	fs.StringVar(&configPath, "config", "", "path to YAML or JSON config file (optional if a default exists)")
	fs.BoolVar(&once, "once", false, "run a single cycle and exit")
	fs.BoolVar(&full, "full", false, "force the full pass first (only with --once)")
	fs.BoolVar(&shortHelp, "h", false, "print short usage and exit")
	fs.BoolVar(&longHelp, "help", false, "print long manual-style help and exit")
	fs.Usage = func() {
		printShortUsage(fs.Output(), fs)
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if longHelp {
		fmt.Fprint(stdout, manualPage)
		return 0
	}
	if shortHelp {
		printShortUsage(stdout, fs)
		return 0
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "jobs-collector: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	configExplicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "config" {
			configExplicit = true
		}
	})
	resolvedConfig, err := resolveConfigPath(configPath, configExplicit, systemConfigPathEnv())
	if err != nil {
		fmt.Fprintf(stderr, "jobs-collector: %v\n", err)
		fs.Usage()
		return 2
	}
	configPath = resolvedConfig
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

func printShortUsage(w io.Writer, fs *flag.FlagSet) {
	fmt.Fprint(w, "usage: jobs-collector [--config <path>] [--once] [--full]\n       jobs-collector -h | --help\n")
	old := fs.Output()
	fs.SetOutput(w)
	fs.PrintDefaults()
	fs.SetOutput(old)
}

type configPathEnv struct {
	lookupEnv func(string) (string, bool)
	getwd     func() (string, error)
	stat      func(string) (os.FileInfo, error)
}

func systemConfigPathEnv() configPathEnv {
	return configPathEnv{
		lookupEnv: os.LookupEnv,
		getwd:     os.Getwd,
		stat:      os.Stat,
	}
}

func resolveConfigPath(flagPath string, flagExplicit bool, env configPathEnv) (string, error) {
	if flagExplicit {
		if strings.TrimSpace(flagPath) == "" {
			return "", fmt.Errorf("--config must be a non-empty path")
		}
		return flagPath, nil
	}
	if envPath, ok := env.lookupEnv("JOBS_COLLECTOR_CONFIG"); ok {
		if strings.TrimSpace(envPath) == "" {
			return "", fmt.Errorf("JOBS_COLLECTOR_CONFIG must be a non-empty path")
		}
		return envPath, nil
	}
	candidates := defaultConfigCandidates(env)
	for _, candidate := range candidates {
		info, err := env.stat(candidate)
		if err == nil && info != nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("no config file found (use --config <path> or JOBS_COLLECTOR_CONFIG; searched %s)", strings.Join(candidates, ", "))
}

func defaultConfigCandidates(env configPathEnv) []string {
	var dirs []string
	if cwd, err := env.getwd(); err == nil && cwd != "" {
		dirs = append(dirs, cwd)
	}
	if xdg, ok := env.lookupEnv("XDG_CONFIG_HOME"); ok && strings.TrimSpace(xdg) != "" {
		dirs = append(dirs, filepath.Join(xdg, "jobs-collector"))
	} else if home, ok := env.lookupEnv("HOME"); ok && strings.TrimSpace(home) != "" {
		dirs = append(dirs, filepath.Join(home, ".config", "jobs-collector"))
	}
	dirs = append(dirs, "/etc/jobs-collector")
	names := []string{"config.yaml", "config.yml", "config.json"}
	candidates := make([]string, 0, len(dirs)*len(names))
	for _, dir := range dirs {
		for _, name := range names {
			candidates = append(candidates, filepath.Join(dir, name))
		}
	}
	return candidates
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
