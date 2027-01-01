package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func writeFilterDef(t *testing.T, name, content string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func configWithFilterFile(path string) string {
	return strings.Replace(validConfig, `"sources": [`, `"filter_file": `+strconv.Quote(path)+`,"sources": [`, 1)
}

func TestLoadFilterFileConfig(t *testing.T) {
	content := `include:
  - { field: title, containing: [analyst] }
exclude:
  - { field: title, containing: [manager] }
`
	for _, name := range []string{"filters.yaml", "filters.yml", "filters"} {
		t.Run("yaml "+name, func(t *testing.T) {
			path := writeFilterDef(t, name, content)
			cfg, err := Load(writeTemp(t, configWithFilterFile(path)))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.FilterFile != path {
				t.Fatalf("FilterFile = %q, want %q", cfg.FilterFile, path)
			}
			if len(cfg.Filter.Include) != 1 || cfg.Filter.Include[0].Field != FilterFieldTitle ||
				len(cfg.Filter.Exclude) != 1 || cfg.Filter.Exclude[0].Containing[0] != "manager" {
				t.Fatalf("filter = %+v", cfg.Filter)
			}
		})
	}

	t.Run("json", func(t *testing.T) {
		path := writeFilterDef(t, "filters.json", `{"include":[{"field":"company","containing":["RBC"]}]}`)
		cfg, err := Load(writeTemp(t, configWithFilterFile(path)))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if len(cfg.Filter.Include) != 1 || cfg.Filter.Include[0].Field != FilterFieldCompany {
			t.Fatalf("filter = %+v", cfg.Filter)
		}
	})

	t.Run("empty file is explicit empty", func(t *testing.T) {
		path := writeFilterDef(t, "filters.yaml", "{}\n")
		cfg, err := Load(writeTemp(t, configWithFilterFile(path)))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if !cfg.Filter.ExplicitlyEmpty() {
			t.Fatalf("filter should be explicitly empty: %+v", cfg.Filter)
		}
	})

	t.Run("yaml main config", func(t *testing.T) {
		path := writeFilterDef(t, "filters.yaml", content)
		main := strings.Replace(validYAMLConfig, "sources:\n", "filter_file: "+strconv.Quote(path)+"\nsources:\n", 1)
		cfg, err := Load(writeTempYAML(t, ".yaml", main))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.FilterFile != path || len(cfg.Filter.Include) != 1 {
			t.Fatalf("filter = %+v filter_file = %q", cfg.Filter, cfg.FilterFile)
		}
	})
}

func TestLoadFilterFileRejects(t *testing.T) {
	validPath := writeFilterDef(t, "filters.yaml", "exclude:\n  - { field: title, containing: [manager] }\n")
	cases := []struct {
		name    string
		config  string
		wantSub string
		notSub  string
	}{
		{
			name:    "inline and file mutually exclusive",
			config:  strings.Replace(configWithFilterFile(validPath), `"sources": [`, `"filter": {"include":[{"field":"title","containing":["analyst"]}]},"sources": [`, 1),
			wantSub: "mutually exclusive",
		},
		{
			name:    "blank path",
			config:  configWithFilterFile("   "),
			wantSub: "filter_file must be a non-empty path",
		},
		{
			name:    "missing file",
			config:  configWithFilterFile(filepath.Join(t.TempDir(), "missing.yaml")),
			wantSub: "filter_file",
		},
		{
			name:    "unknown field",
			config:  configWithFilterFile(writeFilterDef(t, "unknown.yaml", "include:\n  - { field: title, containing: [analyst], bogus: 1 }\n")),
			wantSub: "filter_file",
		},
		{
			name:    "duplicate yaml key",
			config:  configWithFilterFile(writeFilterDef(t, "dup.yaml", "include: []\ninclude: []\n")),
			wantSub: "filter_file",
		},
		{
			name:    "invalid work mode value is not echoed",
			config:  configWithFilterFile(writeFilterDef(t, "badmode.yaml", "include:\n  - { field: work_mode, one_of: [secret-bad-token] }\n")),
			wantSub: "filter_file",
			notSub:  "secret-bad-token",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTemp(t, tc.config))
			if err == nil {
				t.Fatalf("Load succeeded, want error")
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("error = %q, want substring %q", err, tc.wantSub)
			}
			if tc.notSub != "" && strings.Contains(err.Error(), tc.notSub) {
				t.Fatalf("error = %q, must not contain %q", err, tc.notSub)
			}
		})
	}
}

func TestLoadDefaultFilterFileDiscovery(t *testing.T) {
	def := "include:\n  - { field: title, containing: [analyst] }\n"
	cases := []struct {
		name     string
		fileName string
	}{
		{name: "yaml", fileName: "filter.yaml"},
		{name: "yml", fileName: "filter.yml"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			configPath := writeTemp(t, validConfig)
			filterPath := filepath.Join(filepath.Dir(configPath), tc.fileName)
			if err := os.WriteFile(filterPath, []byte(def), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(configPath)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if !cfg.FilterFileDiscovered() {
				t.Fatalf("FilterFileDiscovered = false, want true")
			}
			if cfg.FilterFile != filterPath {
				t.Fatalf("FilterFile = %q, want %q", cfg.FilterFile, filterPath)
			}
			if len(cfg.Filter.Include) != 1 || cfg.Filter.Include[0].Containing[0] != "analyst" {
				t.Fatalf("filter = %+v", cfg.Filter)
			}
		})
	}

	t.Run("no default file", func(t *testing.T) {
		cfg, err := Load(writeTemp(t, validConfig))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.FilterFileDiscovered() || cfg.FilterFile != "" {
			t.Fatalf("discovered=%v file=%q, want false and empty", cfg.FilterFileDiscovered(), cfg.FilterFile)
		}
	})

	t.Run("both defaults rejected", func(t *testing.T) {
		configPath := writeTemp(t, validConfig)
		dir := filepath.Dir(configPath)
		for _, name := range []string{"filter.yaml", "filter.yml"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(def), 0600); err != nil {
				t.Fatal(err)
			}
		}
		_, err := Load(configPath)
		if err == nil || !strings.Contains(err.Error(), "both") || !strings.Contains(err.Error(), "filter.yaml") || !strings.Contains(err.Error(), "filter.yml") {
			t.Fatalf("Load error = %v, want both-defaults error", err)
		}
	})

	t.Run("default directory rejected", func(t *testing.T) {
		configPath := writeTemp(t, validConfig)
		if err := os.Mkdir(filepath.Join(filepath.Dir(configPath), "filter.yaml"), 0700); err != nil {
			t.Fatal(err)
		}
		_, err := Load(configPath)
		if err == nil || !strings.Contains(err.Error(), "is a directory") {
			t.Fatalf("Load error = %v, want directory error", err)
		}
	})

	t.Run("inline filter suppresses default", func(t *testing.T) {
		configPath := writeTemp(t, strings.Replace(validConfig, `"sources": [`,
			`"filter": {"include":[{"field":"title","containing":["inline"]}]},"sources": [`, 1))
		filterPath := filepath.Join(filepath.Dir(configPath), "filter.yaml")
		if err := os.WriteFile(filterPath, []byte(def), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(configPath)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.FilterFileDiscovered() || cfg.FilterFile != "" ||
			len(cfg.Filter.Include) != 1 || cfg.Filter.Include[0].Containing[0] != "inline" {
			t.Fatalf("filter = %+v file=%q discovered=%v", cfg.Filter, cfg.FilterFile, cfg.FilterFileDiscovered())
		}
	})

	t.Run("explicit filter file suppresses default", func(t *testing.T) {
		configPath := writeTemp(t, validConfig)
		if err := os.WriteFile(filepath.Join(filepath.Dir(configPath), "filter.yaml"), []byte(def), 0600); err != nil {
			t.Fatal(err)
		}
		explicitPath := writeFilterDef(t, "filters.yaml", "include:\n  - { field: title, containing: [explicit] }\n")
		if err := os.WriteFile(configPath, []byte(configWithFilterFile(explicitPath)), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(configPath)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.FilterFileDiscovered() || cfg.FilterFile != explicitPath ||
			len(cfg.Filter.Include) != 1 || cfg.Filter.Include[0].Containing[0] != "explicit" {
			t.Fatalf("filter = %+v file=%q discovered=%v", cfg.Filter, cfg.FilterFile, cfg.FilterFileDiscovered())
		}
	})

	t.Run("invalid default errors naming path", func(t *testing.T) {
		configPath := writeTemp(t, validConfig)
		filterPath := filepath.Join(filepath.Dir(configPath), "filter.yaml")
		if err := os.WriteFile(filterPath, []byte("include:\n  - { field: title, containing: [\"\"] }\n"), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := Load(configPath)
		if err == nil || !strings.Contains(err.Error(), "filter_file") {
			t.Fatalf("Load error = %v, want filter_file error", err)
		}
	})
}

func TestLoadDefaultFilterFileEnvSuppressesDiscovery(t *testing.T) {
	def := "include:\n  - { field: title, containing: [analyst] }\n"
	configPath := writeTemp(t, validConfig)
	if err := os.WriteFile(filepath.Join(filepath.Dir(configPath), "filter.yaml"), []byte(def), 0600); err != nil {
		t.Fatal(err)
	}

	t.Run("inline env", func(t *testing.T) {
		t.Setenv("JOBS_COLLECTOR_FILTER", `{"exclude":[{"field":"title","containing":["manager"]}]}`)
		cfg, err := Load(configPath)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.FilterFileDiscovered() || cfg.FilterFile != "" ||
			len(cfg.Filter.Exclude) != 1 || cfg.Filter.Exclude[0].Containing[0] != "manager" {
			t.Fatalf("filter = %+v file=%q discovered=%v", cfg.Filter, cfg.FilterFile, cfg.FilterFileDiscovered())
		}
	})

	t.Run("file env", func(t *testing.T) {
		envPath := writeFilterDef(t, "filters.yaml", "include:\n  - { field: title, containing: [env] }\n")
		t.Setenv("JOBS_COLLECTOR_FILTER_FILE", envPath)
		cfg, err := Load(configPath)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.FilterFileDiscovered() || cfg.FilterFile != envPath ||
			len(cfg.Filter.Include) != 1 || cfg.Filter.Include[0].Containing[0] != "env" {
			t.Fatalf("filter = %+v file=%q discovered=%v", cfg.Filter, cfg.FilterFile, cfg.FilterFileDiscovered())
		}
	})
}

func TestLoadFilterFileEnv(t *testing.T) {
	def := "include:\n  - { field: title, containing: [analyst] }\n"

	t.Run("env file sets path and filter", func(t *testing.T) {
		path := writeFilterDef(t, "filters.yaml", def)
		t.Setenv("JOBS_COLLECTOR_FILTER_FILE", path)
		cfg, err := Load(writeTemp(t, validConfig))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.FilterFile != path || len(cfg.Filter.Include) != 1 ||
			cfg.Filter.Include[0].Containing[0] != "analyst" {
			t.Fatalf("filter = %+v filter_file = %q", cfg.Filter, cfg.FilterFile)
		}
	})

	t.Run("env file overrides config filter", func(t *testing.T) {
		path := writeFilterDef(t, "filters.yaml", def)
		t.Setenv("JOBS_COLLECTOR_FILTER_FILE", path)
		base := strings.Replace(validConfig, `"sources": [`,
			`"filter": {"include":[{"field":"title","containing":["base"]}]},"sources": [`, 1)
		cfg, err := Load(writeTemp(t, base))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.FilterFile != path || len(cfg.Filter.Include) != 1 ||
			cfg.Filter.Include[0].Containing[0] != "analyst" {
			t.Fatalf("filter = %+v filter_file = %q", cfg.Filter, cfg.FilterFile)
		}
	})

	t.Run("env inline overrides config filter file", func(t *testing.T) {
		path := writeFilterDef(t, "filters.yaml", def)
		t.Setenv("JOBS_COLLECTOR_FILTER", `{"exclude":[{"field":"title","containing":["manager"]}]}`)
		cfg, err := Load(writeTemp(t, configWithFilterFile(path)))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.FilterFile != "" || len(cfg.Filter.Include) != 0 ||
			len(cfg.Filter.Exclude) != 1 || cfg.Filter.Exclude[0].Containing[0] != "manager" {
			t.Fatalf("filter = %+v filter_file = %q", cfg.Filter, cfg.FilterFile)
		}
	})

	t.Run("both env vars rejected", func(t *testing.T) {
		t.Setenv("JOBS_COLLECTOR_FILTER", def)
		t.Setenv("JOBS_COLLECTOR_FILTER_FILE", writeFilterDef(t, "filters.yaml", def))
		_, err := Load(writeTemp(t, validConfig))
		if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
			t.Fatalf("Load error = %v, want mutually exclusive", err)
		}
	})

	t.Run("empty env path rejected", func(t *testing.T) {
		t.Setenv("JOBS_COLLECTOR_FILTER_FILE", "")
		_, err := Load(writeTemp(t, validConfig))
		if err == nil || !strings.Contains(err.Error(), "JOBS_COLLECTOR_FILTER_FILE must be a non-empty file path") {
			t.Fatalf("Load error = %v", err)
		}
	})

	t.Run("invalid env file names variable", func(t *testing.T) {
		t.Setenv("JOBS_COLLECTOR_FILTER_FILE", writeFilterDef(t, "bad.yaml", "include:\n  - field: title\n    containing: [\"\"]\n"))
		_, err := Load(writeTemp(t, validConfig))
		if err == nil || !strings.Contains(err.Error(), "JOBS_COLLECTOR_FILTER_FILE") {
			t.Fatalf("Load error = %v", err)
		}
	})
}
