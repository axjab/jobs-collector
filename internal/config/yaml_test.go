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
state_dir: /tmp/jobs-collector-state
inbox_dir: /tmp/jobs-collector-inbox
user_agent: "TestAgent/1.0"
fast_interval_seconds: 45
full_interval_seconds: 3600
request_timeout_seconds: 20
max_retries: 3
detail_min_interval_ms: 1000
backfill_emit: false
delivery_mode: spool
delivery_max_age_seconds: 86400
outbox_max_events: 1000
outbox_max_bytes: 67108864
event_retention_seconds: 604800
hook_timeout_seconds: 60
hook_cmd: []
nats_url: ""
nats_stream: JOBS
nats_subject_prefix: jobs.posting
nats_creds_file: ""
nats_publish_timeout_seconds: 5
alert_cmd: []
notify_anomaly_cooldown_seconds: 120
notify_count_mismatch: true
notifications:
  - type: ntfy
    url: "http://127.0.0.1:9999/topic"
    timeout_seconds: 7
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
			if cfg.StateDir != "/tmp/jobs-collector-state" || cfg.InboxDir != "/tmp/jobs-collector-inbox" ||
				cfg.UserAgent != "TestAgent/1.0" || cfg.FastIntervalSeconds != 45 ||
				cfg.FullIntervalSeconds != 3600 || cfg.RequestTimeoutSeconds != 20 ||
				cfg.MaxRetries != 3 || cfg.DetailMinIntervalMS != 1000 || cfg.BackfillEmit ||
				cfg.DeliveryMode != "spool" || cfg.DeliveryMaxAgeSeconds != 86400 ||
				cfg.OutboxMaxEvents != 1000 || cfg.OutboxMaxBytes != 67108864 ||
				cfg.EventRetentionSeconds != 604800 || cfg.HookTimeoutSeconds != 60 ||
				cfg.NatsStream != "JOBS" || cfg.NatsSubjectPrefix != "jobs.posting" ||
				cfg.NatsPublishTimeoutSeconds != 5 || cfg.NotifyAnomalyCooldownSeconds != 120 ||
				!cfg.NotifyCountMismatch {
				t.Fatalf("unexpected config: %+v", cfg)
			}
			if len(cfg.Notifications) != 1 || cfg.Notifications[0].Type != "ntfy" ||
				cfg.Notifications[0].URL != "http://127.0.0.1:9999/topic" ||
				cfg.Notifications[0].TimeoutSeconds != 7 {
				t.Fatalf("notifications = %+v", cfg.Notifications)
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

func TestLoadYAMLEnvOverrides(t *testing.T) {
	t.Setenv(envPrefix+"FAST_INTERVAL_SECONDS", "12")
	t.Setenv(envPrefix+"NOTIFICATIONS", "[]")
	cfg, err := Load(writeTempYAML(t, ".yaml", validYAMLConfig))
	if err != nil {
		t.Fatalf("Load with env overrides: %v", err)
	}
	if cfg.FastIntervalSeconds != 12 {
		t.Fatalf("fast_interval_seconds = %d, want 12", cfg.FastIntervalSeconds)
	}
	if len(cfg.Notifications) != 0 {
		t.Fatalf("notifications = %+v, want disabled", cfg.Notifications)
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
			"state_dir: [unclosed\n",
			"",
		},
		{
			"wrong scalar type",
			strings.Replace(validYAMLConfig, "fast_interval_seconds: 45", "fast_interval_seconds: soon", 1),
			"",
		},
		{
			"unknown top-level field",
			strings.Replace(validYAMLConfig, "max_retries: 3", "max_retries: 3\nmystery: 1", 1),
			"unknown field",
		},
		{
			"unknown notification field",
			strings.Replace(validYAMLConfig, "    timeout_seconds: 7", "    timeout_seconds: 7\n    bogus: true", 1),
			"unknown field",
		},
		{
			"unknown source field",
			strings.Replace(validYAMLConfig, "    type: rbc", "    type: rbc\n    enabled: true", 1),
			"unknown field",
		},
		{
			"duplicate mapping key",
			strings.Replace(validYAMLConfig, "max_retries: 3", "max_retries: 3\nmax_retries: 4", 1),
			"",
		},
		{
			"second document",
			validYAMLConfig + "\n---\nstate_dir: /other\n",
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
