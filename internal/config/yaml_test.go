package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validYAMLOptions = `      base_url: "https://jobs.rbc.com"
      slices:
        - name: ottawa-gatineau
          selected_fields:
            city: [OTTAWA, GATINEAU]
        - name: keywords-example
          keywords: analyst`

// validYAMLConfig mirrors validConfig with comments, block collections and one
// flow sequence.
var validYAMLConfig = `# Test configuration in YAML.
paths:
  state_dir: /tmp/jobs-collector-state
  inbox_dir: /tmp/jobs-collector-inbox
polling:
  fast_interval_seconds: 45
  full_interval_seconds: 3600
  backfill_emit: false
http:
  user_agent: "TestAgent/1.0"
  request_timeout_seconds: 20
  max_retries: 3
  detail_min_interval_ms: 1000
delivery:
  mode: spool
  max_age_seconds: 86400
  event_retention_seconds: 604800
  outbox:
    max_events: 1000
    max_bytes: 67108864
  hook:
    timeout_seconds: 60
    cmd: []
  nats:
    url: ""
    stream: JOBS
    subject_prefix: jobs.posting
    creds_file: ""
    publish_timeout_seconds: 5
notifications:
  alert_cmd: []
  anomaly_cooldown_seconds: 120
  count_mismatch: true
  channels:
    - type: ntfy
      url: "http://127.0.0.1:9999/topic"
      timeout_seconds: 7
health:
  addr: ""
sources:
  - id: rbc
    type: rbc
    options:
` + validYAMLOptions + "\n"

func writeTempYAML(t *testing.T, extension, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config"+extension)
	if err := os.WriteFile(p, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadYAMLValid(t *testing.T) {
	for _, ext := range []string{".yaml", ".yml"} {
		t.Run(ext, func(t *testing.T) {
			cfg, err := Load(writeTempYAML(t, ext, validYAMLConfig))
			if err != nil {
				t.Fatalf("Load %s: %v", ext, err)
			}
			if cfg.Paths.StateDir != "/tmp/jobs-collector-state" || cfg.Paths.InboxDir != "/tmp/jobs-collector-inbox" ||
				cfg.HTTP.UserAgent != "TestAgent/1.0" || cfg.Polling.FastIntervalSeconds != 45 ||
				cfg.Polling.FullIntervalSeconds != 3600 || cfg.HTTP.RequestTimeoutSeconds != 20 ||
				cfg.HTTP.MaxRetries != 3 || cfg.HTTP.DetailMinIntervalMS != 1000 || cfg.Polling.BackfillEmit ||
				cfg.Delivery.Mode != "spool" || cfg.Delivery.MaxAgeSeconds != 86400 ||
				cfg.Delivery.Outbox.MaxEvents != 1000 || cfg.Delivery.Outbox.MaxBytes != 67108864 ||
				cfg.Delivery.EventRetentionSeconds != 604800 || cfg.Delivery.Hook.TimeoutSeconds != 60 ||
				cfg.Delivery.NATS.Stream != "JOBS" || cfg.Delivery.NATS.SubjectPrefix != "jobs.posting" ||
				cfg.Delivery.NATS.PublishTimeoutSeconds != 5 ||
				cfg.Notifications.AnomalyCooldownSeconds != 120 || !cfg.Notifications.CountMismatch {
				t.Fatalf("unexpected config: %+v", cfg)
			}
			if len(cfg.Notifications.Channels) != 1 || cfg.Notifications.Channels[0].Type != "ntfy" ||
				cfg.Notifications.Channels[0].URL != "http://127.0.0.1:9999/topic" ||
				cfg.Notifications.Channels[0].TimeoutSeconds != 7 {
				t.Fatalf("notifications = %+v", cfg.Notifications.Channels)
			}
			if len(cfg.Sources) != 1 || cfg.Sources[0].ID != "rbc" || cfg.Sources[0].Type != "rbc" {
				t.Fatalf("sources = %+v", cfg.Sources)
			}
			var opts struct {
				BaseURL string `json:"base_url"`
				Slices  []struct {
					Name           string `json:"name"`
					Keywords       string `json:"keywords"`
					SelectedFields struct {
						City []string `json:"city"`
					} `json:"selected_fields"`
				} `json:"slices"`
			}
			if err := json.Unmarshal(cfg.Sources[0].Options, &opts); err != nil {
				t.Fatalf("decode source options: %v", err)
			}
			if opts.BaseURL != "https://jobs.rbc.com" || len(opts.Slices) != 2 ||
				opts.Slices[0].Name != "ottawa-gatineau" ||
				opts.Slices[1].Name != "keywords-example" ||
				opts.Slices[1].Keywords != "analyst" {
				t.Fatalf("source options = %+v", opts)
			}
			cities := opts.Slices[0].SelectedFields.City
			if len(cities) != 2 || cities[0] != "OTTAWA" || cities[1] != "GATINEAU" {
				t.Fatalf("slices[0].selected_fields.city = %+v", cities)
			}
		})
	}
}

func TestLoadFilterYAML(t *testing.T) {
	content := strings.Replace(validYAMLConfig, "sources:\n",
		`filter:
  include:
    - field: location
      contains_any: [ottawa, gatineau]
    - field: work_mode
      one_of: [remote]
  exclude:
    - field: title
      contains_any: [manager]
sources:
`, 1)
	cfg, err := Load(writeTempYAML(t, ".yaml", content))
	if err != nil {
		t.Fatalf("Load YAML filter: %v", err)
	}
	if len(cfg.Filter.Include) != 2 ||
		cfg.Filter.Include[0].Field != FilterFieldLocation ||
		len(cfg.Filter.Include[0].ContainsAny) != 2 ||
		cfg.Filter.Include[1].Field != FilterFieldWorkMode ||
		len(cfg.Filter.Include[1].OneOf) != 1 || cfg.Filter.Include[1].OneOf[0] != "remote" {
		t.Fatalf("filter include = %+v", cfg.Filter.Include)
	}
	if len(cfg.Filter.Exclude) != 1 ||
		cfg.Filter.Exclude[0].Field != FilterFieldTitle ||
		len(cfg.Filter.Exclude[0].ContainsAny) != 1 ||
		cfg.Filter.Exclude[0].ContainsAny[0] != "manager" {
		t.Fatalf("filter exclude = %+v", cfg.Filter.Exclude)
	}

	nullEx := strings.Replace(validYAMLConfig, "sources:\n",
		`filter:
  include:
    - field: title
      contains_any: [analyst]
  exclude: null
sources:
`, 1)
	if _, err := Load(writeTempYAML(t, ".yaml", nullEx)); err != nil {
		t.Fatalf("Load YAML null exclusions: %v", err)
	}

	empty := strings.Replace(validYAMLConfig, "sources:\n", "filter: {}\nsources:\n", 1)
	emptyCfg, err := Load(writeTempYAML(t, ".yaml", empty))
	if err != nil {
		t.Fatalf("Load YAML empty filter: %v", err)
	}
	if !emptyCfg.Filter.ExplicitlyEmpty() {
		t.Fatalf("empty YAML filter reported not explicitly empty: %+v", emptyCfg.Filter)
	}

	excludeOnly := strings.Replace(validYAMLConfig, "sources:\n",
		`filter:
  exclude:
    - field: title
      contains_any: [manager]
sources:
`, 1)
	excludeCfg, err := Load(writeTempYAML(t, ".yaml", excludeOnly))
	if err != nil {
		t.Fatalf("Load YAML exclude-only filter: %v", err)
	}
	if len(excludeCfg.Filter.Include) != 0 || len(excludeCfg.Filter.Exclude) != 1 {
		t.Fatalf("exclude-only filter = %+v", excludeCfg.Filter)
	}
}

func TestYAMLFilterRejectsDuplicateKeys(t *testing.T) {
	content := strings.Replace(validYAMLConfig, "sources:\n",
		`filter:
  include:
    - field: title
      contains_any: [analyst]
      field: company
sources:
`, 1)
	_, err := Load(writeTempYAML(t, ".yaml", content))
	if err == nil {
		t.Fatal("expected duplicate-key error")
	}
}

func TestLoadYAMLEnvOverrides(t *testing.T) {
	t.Setenv(envPrefix+"POLLING_FAST_INTERVAL_SECONDS", "12")
	t.Setenv(envPrefix+"NOTIFICATIONS_CHANNELS", "[]")
	cfg, err := Load(writeTempYAML(t, ".yaml", validYAMLConfig))
	if err != nil {
		t.Fatalf("Load with env overrides: %v", err)
	}
	if cfg.Polling.FastIntervalSeconds != 12 {
		t.Fatalf("polling.fast_interval_seconds = %d, want 12", cfg.Polling.FastIntervalSeconds)
	}
	if len(cfg.Notifications.Channels) != 0 {
		t.Fatalf("notifications.channels = %+v, want disabled", cfg.Notifications.Channels)
	}
}

func TestLoadYAMLRejectsInvalid(t *testing.T) {
	withOptions := func(opt string) string {
		return strings.Replace(validYAMLConfig, "    options:\n"+validYAMLOptions, "    options: "+opt, 1)
	}
	cases := []struct {
		name    string
		content string
		wantErr string
	}{
		{
			"malformed syntax",
			"paths: [unclosed\n",
			"",
		},
		{
			"wrong scalar type",
			strings.Replace(validYAMLConfig, "fast_interval_seconds: 45", "fast_interval_seconds: soon", 1),
			"",
		},
		{
			"unknown top-level field",
			strings.Replace(validYAMLConfig, "sources:\n", "mystery: 1\nsources:\n", 1),
			"unknown field",
		},
		{
			"unknown notification field",
			strings.Replace(validYAMLConfig, "      timeout_seconds: 7", "      timeout_seconds: 7\n      bogus: true", 1),
			"unknown field",
		},
		{
			"unknown source field",
			strings.Replace(validYAMLConfig, "    type: rbc", "    type: rbc\n    enabled: true", 1),
			"unknown field",
		},
		{
			"duplicate mapping key",
			strings.Replace(validYAMLConfig, "max_retries: 3", "max_retries: 3\n  max_retries: 4", 1),
			"",
		},
		{
			"second document",
			validYAMLConfig + "\n---\npaths:\n  state_dir: /other\n",
			"",
		},
		{
			"nested non-string mapping key",
			strings.Replace(validYAMLConfig, "          keywords: analyst", "          keywords:\n            1: bad", 1),
			"",
		},
		{
			"options null",
			withOptions("null"),
			"sources[0].options must be a non-null JSON object",
		},
		{
			"options array",
			withOptions("[]"),
			"sources[0].options must be a non-null JSON object",
		},
		{
			"options scalar",
			withOptions("scalar"),
			"sources[0].options must be a non-null JSON object",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTempYAML(t, ".yaml", tc.content))
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if tc.wantErr != "" && !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %q, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestLoadRejectsUnsupportedExtension(t *testing.T) {
	cases := []struct {
		filename string
		wantErr  string
	}{
		{"config.toml", `config: unsupported config file extension ".toml" (want .json, .yaml, or .yml)`},
		{"config", `config: unsupported config file extension "" (want .json, .yaml, or .yml)`},
		{"config.YAML", `config: unsupported config file extension ".YAML" (want .json, .yaml, or .yml)`},
	}
	for _, tc := range cases {
		t.Run(tc.filename, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), tc.filename)
			if err := os.WriteFile(p, []byte(""), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(p); err == nil || err.Error() != tc.wantErr {
				t.Fatalf("Load %s error = %v, want %q", tc.filename, err, tc.wantErr)
			}
		})
	}
}
