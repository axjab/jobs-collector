package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validConfig = `{
  "state_dir": "/tmp/rbc-state",
  "inbox_dir": "/tmp/rbc-inbox",
  "base_url": "https://jobs.rbc.com",
  "user_agent": "TestAgent/1.0",
  "fast_interval_seconds": 45,
  "full_interval_seconds": 3600,
  "request_timeout_seconds": 20,
  "max_retries": 3,
  "detail_min_interval_ms": 1000,
  "backfill_emit": false,
  "detail_retry_batch": 10,
  "summon_timeout_seconds": 60,
  "summon_cmd": ["/usr/local/bin/rbc-agent-summon"],
  "alert_cmd": [],
  "slices": [
    {"name": "ottawa-gatineau", "selected_fields": {"city": ["OTTAWA", "GATINEAU"]}},
    {"name": "keywords-example", "keywords": "analyst"}
  ]
}`

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	if err := os.WriteFile(p, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadValid(t *testing.T) {
	cfg, err := Load(writeTemp(t, validConfig))
	if err != nil {
		t.Fatalf("Load valid: %v", err)
	}
	if cfg.StateDir != "/tmp/rbc-state" || cfg.FastIntervalSeconds != 45 || len(cfg.Slices) != 2 {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if got := cfg.Slices[0].SelectedFields["city"]; len(got) != 2 || got[0] != "OTTAWA" || got[1] != "GATINEAU" {
		t.Fatalf("selected_fields altered: %#v", got)
	}
}

func TestLoadRejectsUnknownField(t *testing.T) {
	bad := strings.Replace(validConfig, `"backfill_emit": false,`, `"backfill_emit": false, "mystery": 1,`, 1)
	if _, err := Load(writeTemp(t, bad)); err == nil {
		t.Fatal("expected unknown field error")
	}
}

func TestLoadRejectsInvalid(t *testing.T) {
	cases := []struct {
		name string
		edit func(string) string
	}{
		{"missing state_dir", func(s string) string { return strings.Replace(s, `"state_dir": "/tmp/rbc-state",`, `"state_dir": "",`, 1) }},
		{"trailing slash base_url", func(s string) string { return strings.Replace(s, `"https://jobs.rbc.com"`, `"https://jobs.rbc.com/"`, 1) }},
		{"fast interval zero", func(s string) string { return strings.Replace(s, `"fast_interval_seconds": 45`, `"fast_interval_seconds": 0`, 1) }},
		{"full interval too low", func(s string) string { return strings.Replace(s, `"full_interval_seconds": 3600`, `"full_interval_seconds": 59`, 1) }},
		{"negative retries", func(s string) string { return strings.Replace(s, `"max_retries": 3`, `"max_retries": -1`, 1) }},
		{"empty summon_cmd", func(s string) string { return strings.Replace(s, `"summon_cmd": ["/usr/local/bin/rbc-agent-summon"]`, `"summon_cmd": []`, 1) }},
		{"summon timeout zero", func(s string) string { return strings.Replace(s, `"summon_timeout_seconds": 60`, `"summon_timeout_seconds": 0`, 1) }},
		{"duplicate slice name", func(s string) string {
			return strings.Replace(s, `"name": "keywords-example"`, `"name": "ottawa-gatineau"`, 1)
		}},
		{"empty slice name", func(s string) string {
			return strings.Replace(s, `"name": "keywords-example"`, `"name": ""`, 1)
		}},
		{"slice neither selector", func(s string) string {
			return strings.Replace(s, `{"name": "keywords-example", "keywords": "analyst"}`, `{"name": "keywords-example", "keywords": ""}`, 1)
		}},
		{"slice empty selected_fields values", func(s string) string {
			return strings.Replace(s, `{"name": "ottawa-gatineau", "selected_fields": {"city": ["OTTAWA", "GATINEAU"]}}`, `{"name": "ottawa-gatineau", "selected_fields": {"city": []}}`, 1)
		}},
		{"trailing json", func(s string) string { return s + ` {"x":1}` }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Load(writeTemp(t, tc.edit(validConfig))); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}
