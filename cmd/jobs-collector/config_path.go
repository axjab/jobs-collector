package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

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

type configPathResolution struct {
	Path   string
	Source string
}

// configArg is the --config argument to append to commands suggested to the
// user, empty when the config is found without it.
func configArg(resolved configPathResolution) string {
	if resolved.Source != "--config" {
		return ""
	}
	return " --config " + resolved.Path
}

type configCandidate struct {
	path   string
	source string
}

func resolveConfigPath(flagPath string, flagExplicit bool, env configPathEnv) (string, error) {
	res, err := resolveConfigPathDetails(flagPath, flagExplicit, env)
	return res.Path, err
}

func resolveConfigPathDetails(flagPath string, flagExplicit bool, env configPathEnv) (configPathResolution, error) {
	if flagExplicit {
		if strings.TrimSpace(flagPath) == "" {
			return configPathResolution{}, fmt.Errorf("--config must be a non-empty path")
		}
		return configPathResolution{Path: flagPath, Source: "--config"}, nil
	}
	if envPath, ok := env.lookupEnv("JOBS_COLLECTOR_CONFIG"); ok {
		if strings.TrimSpace(envPath) == "" {
			return configPathResolution{}, fmt.Errorf("JOBS_COLLECTOR_CONFIG must be a non-empty path")
		}
		return configPathResolution{Path: envPath, Source: "JOBS_COLLECTOR_CONFIG"}, nil
	}
	candidates := configCandidates(env)
	paths := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		paths = append(paths, candidate.path)
		info, err := env.stat(candidate.path)
		if err == nil && info != nil && !info.IsDir() {
			return configPathResolution{Path: candidate.path, Source: candidate.source}, nil
		}
	}
	return configPathResolution{}, fmt.Errorf("no config file found (use --config <path> or JOBS_COLLECTOR_CONFIG; searched %s)", strings.Join(paths, ", "))
}

func defaultConfigCandidates(env configPathEnv) []string {
	candidates := configCandidates(env)
	out := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		out = append(out, candidate.path)
	}
	return out
}

func configCandidates(env configPathEnv) []configCandidate {
	type configDir struct {
		path   string
		source string
	}
	var dirs []configDir
	if cwd, err := env.getwd(); err == nil && cwd != "" {
		dirs = append(dirs, configDir{path: cwd, source: "./"})
	}
	if xdg, ok := env.lookupEnv("XDG_CONFIG_HOME"); ok && strings.TrimSpace(xdg) != "" {
		dirs = append(dirs, configDir{path: filepath.Join(xdg, "jobs-collector"), source: "$XDG_CONFIG_HOME"})
	} else if home, ok := env.lookupEnv("HOME"); ok && strings.TrimSpace(home) != "" {
		dirs = append(dirs, configDir{path: filepath.Join(home, ".config", "jobs-collector"), source: "~/.config"})
	}
	dirs = append(dirs, configDir{path: "/etc/jobs-collector", source: "/etc"})

	names := []string{"config.yaml", "config.yml", "config.json"}
	candidates := make([]configCandidate, 0, len(dirs)*len(names))
	for _, dir := range dirs {
		for _, name := range names {
			candidates = append(candidates, configCandidate{
				path:   filepath.Join(dir.path, name),
				source: dir.source,
			})
		}
	}
	return candidates
}
