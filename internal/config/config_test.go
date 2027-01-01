package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validSource = `{"id": "rbc", "type": "rbc", "options": {"base_url": "https://jobs.rbc.com", "slices": [{"name": "ottawa-gatineau", "selected_fields": {"city": ["OTTAWA", "GATINEAU"]}}, {"name": "keywords-example", "keywords": "analyst"}]}}`

const validConfig = `{
  "paths": {
    "state_dir": "/tmp/jobs-collector-state",
    "spool_dir": "/tmp/jobs-collector-spool"
  },
  "polling": {
    "fast_interval_seconds": 45,
    "full_interval_seconds": 3600,
    "backfill_emit": false
  },
  "http": {
    "user_agent": "TestAgent/1.0",
    "request_timeout_seconds": 20,
    "max_retries": 3,
    "detail_min_interval_ms": 1000
  },
  "delivery": {
    "mode": "spool",
    "max_age_seconds": 86400,
    "event_retention_seconds": 604800,
    "outbox": {
      "max_events": 1000,
      "max_bytes": 67108864
    },
    "hook": {
      "timeout_seconds": 60,
      "cmd": []
    },
    "nats": {
      "url": "",
      "stream": "JOBS",
      "subject_prefix": "jobs.posting",
      "creds_file": "",
      "publish_timeout_seconds": 5
    }
  },
  "notifications": {
    "alert_cmd": [],
    "anomaly_cooldown_seconds": 120,
    "count_mismatch": true
  },
  "sources": [
    ` + validSource + `
  ]
}`

func validConfigWithHealth(addr string) string {
	return strings.Replace(validConfig, `"sources": [`,
		`"health": {
    "addr": "`+addr+`"
  },
  "sources": [`, 1)
}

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
	if cfg.Paths.StateDir != "/tmp/jobs-collector-state" || cfg.Polling.FastIntervalSeconds != 45 ||
		len(cfg.Sources) != 1 || cfg.Sources[0].ID != "rbc" || cfg.Sources[0].Type != "rbc" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if !strings.Contains(string(cfg.Sources[0].Options), `"ottawa-gatineau"`) {
		t.Fatalf("source options altered: %s", cfg.Sources[0].Options)
	}
	if cfg.Health.Addr != "" {
		t.Fatalf("omitted health.addr = %q, want empty", cfg.Health.Addr)
	}
	if cfg.Notifications.AnomalyCooldownSeconds != 120 || !cfg.Notifications.CountMismatch {
		t.Fatalf("unexpected notification policy: cooldown=%d count_mismatch=%v",
			cfg.Notifications.AnomalyCooldownSeconds, cfg.Notifications.CountMismatch)
	}
	if cfg.Delivery.Mode != "spool" || cfg.Delivery.MaxAgeSeconds != 86400 ||
		cfg.Delivery.Outbox.MaxEvents != 1000 || cfg.Delivery.Outbox.MaxBytes != 67108864 ||
		cfg.Delivery.EventRetentionSeconds != 604800 ||
		cfg.Delivery.Hook.TimeoutSeconds != 60 || len(cfg.Delivery.Hook.Cmd) != 0 {
		t.Fatalf("unexpected delivery config: %+v", cfg)
	}
	for _, addr := range []string{"127.0.0.1:8080", "[::1]:0"} {
		t.Run("health.addr "+addr, func(t *testing.T) {
			c, err := Load(writeTemp(t, validConfigWithHealth(addr)))
			if err != nil {
				t.Fatalf("Load health.addr %q: %v", addr, err)
			}
			if c.Health.Addr != addr {
				t.Fatalf("Health.Addr = %q, want %q", c.Health.Addr, addr)
			}
		})
	}
}

func TestLoadDefaults(t *testing.T) {
	minimal := `{
  "paths": {"state_dir": "/tmp/s", "spool_dir": "/tmp/i"},
  "polling": {"fast_interval_seconds": 45, "full_interval_seconds": 3600, "backfill_emit": false},
  "http": {"user_agent": "Test/1.0", "request_timeout_seconds": 20, "max_retries": 0, "detail_min_interval_ms": 0},
  "sources": [` + validSource + `]
}`
	cfg, err := Load(writeTemp(t, minimal))
	if err != nil {
		t.Fatalf("Load minimal: %v", err)
	}
	if cfg.Delivery.Mode != DefaultDeliveryMode || cfg.Delivery.MaxAgeSeconds != DefaultDeliveryMaxAgeSeconds ||
		cfg.Delivery.Outbox.MaxEvents != DefaultOutboxMaxEvents || cfg.Delivery.Outbox.MaxBytes != DefaultOutboxMaxBytes ||
		cfg.Delivery.EventRetentionSeconds != DefaultEventRetentionSeconds ||
		cfg.Delivery.Hook.TimeoutSeconds != DefaultHookTimeoutSeconds ||
		cfg.Delivery.NATS.Stream != DefaultNatsStream ||
		cfg.Delivery.NATS.SubjectPrefix != DefaultNatsSubjectPrefix ||
		cfg.Delivery.NATS.PublishTimeoutSeconds != DefaultNatsPublishTimeoutSecs {
		t.Fatalf("defaults not applied: %+v", cfg)
	}
	if cfg.Notifications.AnomalyCooldownSeconds != DefaultNotifyAnomalyCooldown || cfg.Notifications.CountMismatch {
		t.Fatalf("notification policy defaults not applied: %+v", cfg)
	}
	if len(cfg.Notifications.Channels) != 1 || cfg.Notifications.Channels[0].Type != "ntfy" ||
		cfg.Notifications.Channels[0].URL != DefaultNtfyURL ||
		cfg.Notifications.Channels[0].TimeoutSeconds != DefaultNotificationTimeoutSecs {
		t.Fatalf("notification defaults not applied: %+v", cfg.Notifications.Channels)
	}
}

func withFilter(raw string) string {
	return strings.Replace(validConfig, `"sources": [`, `"filter": `+raw+`,"sources": [`, 1)
}

func TestLoadFilter(t *testing.T) {
	cfg, err := Load(writeTemp(t, withFilter(`{"include":[{"field":"title","containing":["ANALYST"]}],"exclude":[{"field":"work_mode","one_of":["remote"]}]}`)))
	if err != nil {
		t.Fatalf("Load filter: %v", err)
	}
	if len(cfg.Filter.Include) != 1 || cfg.Filter.Include[0].Field != FilterFieldTitle ||
		len(cfg.Filter.Include[0].Containing) != 1 || cfg.Filter.Include[0].Containing[0] != "ANALYST" {
		t.Fatalf("filter include = %+v", cfg.Filter.Include)
	}
	if len(cfg.Filter.Exclude) != 1 || cfg.Filter.Exclude[0].Field != FilterFieldWorkMode ||
		len(cfg.Filter.Exclude[0].OneOf) != 1 || cfg.Filter.Exclude[0].OneOf[0] != "remote" {
		t.Fatalf("filter exclude = %+v", cfg.Filter.Exclude)
	}
	if cfg.Filter.ExplicitlyEmpty() {
		t.Fatal("non-empty filter reported explicitly empty")
	}

	for name, tc := range map[string]struct {
		raw           string
		explicitEmpty bool
	}{
		"omitted exclusions":        {`{"include":[{"field":"title","containing":["analyst"]}]}`, false},
		"null exclusions":           {`{"include":[{"field":"title","containing":["analyst"]}],"exclude":null}`, false},
		"empty exclusions":          {`{"include":[{"field":"title","containing":["analyst"]}],"exclude":[]}`, false},
		"whitespace token mid":      {`{"include":[{"field":"title","containing":[" analyst "]}]}`, false},
		"exclude only":              {`{"exclude":[{"field":"title","containing":["manager"]}]}`, false},
		"empty object":              {`{}`, true},
		"null filter":               {`null`, true},
		"empty include and exclude": {`{"include":[],"exclude":[]}`, true},
		"null include":              {`{"include":null}`, true},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Load(writeTemp(t, withFilter(tc.raw)))
			if err != nil {
				t.Fatalf("Load %s: %v", name, err)
			}
			if got.Filter.ExplicitlyEmpty() != tc.explicitEmpty {
				t.Fatalf("ExplicitlyEmpty = %v, want %v", got.Filter.ExplicitlyEmpty(), tc.explicitEmpty)
			}
		})
	}
	cfg, err = Load(writeTemp(t, validConfig))
	if err != nil {
		t.Fatalf("Load omitted filter: %v", err)
	}
	if cfg.Filter.Include != nil || cfg.Filter.Exclude != nil || cfg.Filter.ExplicitlyEmpty() {
		t.Fatalf("omitted filter = %+v", cfg.Filter)
	}
}

func TestLoadRejectsInvalidFilter(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"wrong filter type", `[]`},
		{"unknown filter key", `{"include":[{"field":"title","containing":["analyst"]}],"bogus":1}`},
		{"unknown field", `{"include":[{"field":"bogus","containing":["x"]}]}`},
		{"unknown field in exclusion", `{"include":[{"field":"title","containing":["x"]}],"exclude":[{"field":"bogus","containing":["y"]}]}`},
		{"unknown condition key", `{"include":[{"field":"title","containing":["x"],"bogus":1}]}`},
		{"unknown exclusion condition key", `{"include":[{"field":"title","containing":["x"]}],"exclude":[{"field":"title","containing":["y"],"bogus":1}]}`},
		{"both matchers", `{"include":[{"field":"title","containing":["x"],"one_of":["remote"]}]}`},
		{"no matcher", `{"include":[{"field":"title"}]}`},
		{"text field with one_of", `{"include":[{"field":"title","one_of":["remote"]}]}`},
		{"work mode with containing", `{"include":[{"field":"work_mode","containing":["remote"]}]}`},
		{"empty token list", `{"include":[{"field":"title","containing":[]}]}`},
		{"empty token", `{"include":[{"field":"title","containing":[""]}]}`},
		{"whitespace token", `{"include":[{"field":"title","containing":["   \t"]}]}`},
		{"unknown work mode", `{"include":[{"field":"work_mode","one_of":["bogus"]}]}`},
		{"uppercase work mode", `{"include":[{"field":"work_mode","one_of":["REMOTE"]}]}`},
		{"exclusion wrong matcher", `{"include":[{"field":"title","containing":["x"]}],"exclude":[{"field":"title","one_of":["remote"]}]}`},
		{"exclusion work mode wrong matcher", `{"include":[{"field":"title","containing":["x"]}],"exclude":[{"field":"work_mode","containing":["remote"]}]}`},
		{"exclusion unknown work mode", `{"include":[{"field":"title","containing":["x"]}],"exclude":[{"field":"work_mode","one_of":["bogus"]}]}`},
		{"exclusion uppercase work mode", `{"include":[{"field":"title","containing":["x"]}],"exclude":[{"field":"work_mode","one_of":["REMOTE"]}]}`},
		{"exclusion empty token", `{"include":[{"field":"title","containing":["x"]}],"exclude":[{"field":"title","containing":[""]}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTemp(t, withFilter(tc.raw)))
			if err == nil {
				t.Fatalf("Load succeeded, want error for %s", tc.name)
			}
			if !strings.Contains(err.Error(), "filter") {
				t.Fatalf("error = %q, want it to contain filter", err)
			}
		})
	}
}

func TestLoadNotifications(t *testing.T) {
	with := strings.Replace(validConfig, `"count_mismatch": true`,
		`"count_mismatch": true,`+"\n    "+`"channels": [{"type":"ntfy","url":"http://127.0.0.1:9999/topic","timeout_seconds":7}]`, 1)
	cfg, err := Load(writeTemp(t, with))
	if err != nil {
		t.Fatalf("Load notifications: %v", err)
	}
	if len(cfg.Notifications.Channels) != 1 || cfg.Notifications.Channels[0].URL != "http://127.0.0.1:9999/topic" ||
		cfg.Notifications.Channels[0].TimeoutSeconds != 7 {
		t.Fatalf("notifications = %+v", cfg.Notifications.Channels)
	}
	disabled := strings.Replace(validConfig, `"count_mismatch": true`,
		`"count_mismatch": true,`+"\n    "+`"channels": []`, 1)
	cfg, err = Load(writeTemp(t, disabled))
	if err != nil {
		t.Fatalf("Load notifications []: %v", err)
	}
	if len(cfg.Notifications.Channels) != 0 {
		t.Fatalf("disabled notifications = %+v", cfg.Notifications.Channels)
	}
}

func TestLoadNatsValid(t *testing.T) {
	cfg, err := Load(writeTemp(t, strings.Replace(validConfig, `"mode": "spool"`, `"mode": "nats"`, 1)))
	if err == nil {
		t.Fatalf("expected missing nats URL error, got %+v", cfg)
	}
	nats := strings.Replace(validConfig, `"mode": "spool"`, `"mode": "nats"`, 1)
	nats = strings.Replace(nats, `"url": ""`, `"url": "nats://127.0.0.1:4222"`, 1)
	cfg, err = Load(writeTemp(t, nats))
	if err != nil {
		t.Fatalf("Load nats: %v", err)
	}
	if cfg.Delivery.Mode != "nats" || cfg.Delivery.NATS.URL != "nats://127.0.0.1:4222" {
		t.Fatalf("unexpected nats config: %+v", cfg)
	}
}

func TestLoadRejectsUnknownField(t *testing.T) {
	cases := []struct {
		name    string
		edit    func(string) string
		wantErr string
	}{
		{
			name: "generic top-level field",
			edit: func(s string) string {
				return strings.Replace(s, `"sources": [`, `"mystery": 1,`+"\n  "+`"sources": [`, 1)
			},
			wantErr: "unknown field",
		},
		{
			name: "legacy flat top-level field",
			edit: func(s string) string {
				return strings.Replace(s, `"sources": [`, `"state_dir": "/legacy",`+"\n  "+`"sources": [`, 1)
			},
			wantErr: `unknown field "state_dir"`,
		},
		{
			name: "legacy inbox_dir field",
			edit: func(s string) string {
				return strings.Replace(s, `"spool_dir"`, `"inbox_dir"`, 1)
			},
			wantErr: `unknown field "inbox_dir"`,
		},
		{
			name: "unknown delivery.nats field",
			edit: func(s string) string {
				return strings.Replace(s, `"publish_timeout_seconds": 5`, `"publish_timeout_seconds": 5, "bogus": 1`, 1)
			},
			wantErr: "unknown field",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTemp(t, tc.edit(validConfig)))
			if err == nil {
				t.Fatalf("expected unknown field error for %s", tc.name)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %q, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestLoadRejectsInvalid(t *testing.T) {
	cases := []struct {
		name string
		edit func(string) string
	}{
		{"missing state_dir", func(s string) string {
			return strings.Replace(s, `"state_dir": "/tmp/jobs-collector-state",`, `"state_dir": "",`, 1)
		}},
		{"fast interval zero", func(s string) string {
			return strings.Replace(s, `"fast_interval_seconds": 45`, `"fast_interval_seconds": 0`, 1)
		}},
		{"full interval too low", func(s string) string {
			return strings.Replace(s, `"full_interval_seconds": 3600`, `"full_interval_seconds": 59`, 1)
		}},
		{"negative retries", func(s string) string { return strings.Replace(s, `"max_retries": 3`, `"max_retries": -1`, 1) }},
		{"invalid delivery mode", func(s string) string {
			return strings.Replace(s, `"mode": "spool"`, `"mode": "kafka"`, 1)
		}},
		{"negative max age", func(s string) string {
			return strings.Replace(s, `"max_age_seconds": 86400`, `"max_age_seconds": -1`, 1)
		}},
		{"negative outbox events", func(s string) string {
			return strings.Replace(s, `"max_events": 1000`, `"max_events": -1`, 1)
		}},
		{"negative outbox bytes", func(s string) string {
			return strings.Replace(s, `"max_bytes": 67108864`, `"max_bytes": -1`, 1)
		}},
		{"negative retention", func(s string) string {
			return strings.Replace(s, `"event_retention_seconds": 604800`, `"event_retention_seconds": -1`, 1)
		}},
		{"negative hook timeout", func(s string) string {
			return strings.Replace(s, `"timeout_seconds": 60`, `"timeout_seconds": -1`, 1)
		}},
		{"negative anomaly cooldown", func(s string) string {
			return strings.Replace(s, `"anomaly_cooldown_seconds": 120`, `"anomaly_cooldown_seconds": -1`, 1)
		}},
		{"empty hook argv0", func(s string) string {
			return strings.Replace(s, `"cmd": []`, `"cmd": [""]`, 1)
		}},
		{"empty alert argv0", func(s string) string {
			return strings.Replace(s, `"alert_cmd": []`, `"alert_cmd": [""]`, 1)
		}},
		{"nats missing url", func(s string) string {
			return strings.Replace(s, `"mode": "spool"`, `"mode": "nats"`, 1)
		}},
		{"nats bad prefix", func(s string) string {
			s = strings.Replace(s, `"mode": "spool"`, `"mode": "nats"`, 1)
			s = strings.Replace(s, `"url": ""`, `"url": "nats://127.0.0.1:4222"`, 1)
			return strings.Replace(s, `"subject_prefix": "jobs.posting"`, `"subject_prefix": "jobs.>"`, 1)
		}},
		{"nats http scheme", func(s string) string {
			s = strings.Replace(s, `"mode": "spool"`, `"mode": "nats"`, 1)
			return strings.Replace(s, `"url": ""`, `"url": "http://localhost:4222"`, 1)
		}},
		{"nats missing host", func(s string) string {
			s = strings.Replace(s, `"mode": "spool"`, `"mode": "nats"`, 1)
			return strings.Replace(s, `"url": ""`, `"url": "nats://"`, 1)
		}},
		{"nats empty server", func(s string) string {
			s = strings.Replace(s, `"mode": "spool"`, `"mode": "nats"`, 1)
			return strings.Replace(s, `"url": ""`, `"url": "nats://127.0.0.1:4222,"`, 1)
		}},
		{"nats hook configured", func(s string) string {
			s = strings.Replace(s, `"mode": "spool"`, `"mode": "nats"`, 1)
			s = strings.Replace(s, `"url": ""`, `"url": "nats://127.0.0.1:4222"`, 1)
			return strings.Replace(s, `"cmd": []`, `"cmd": ["/bin/true"]`, 1)
		}},
		{"negative nats timeout", func(s string) string {
			return strings.Replace(s, `"publish_timeout_seconds": 5`, `"publish_timeout_seconds": -1`, 1)
		}},
		{"unknown notification type", func(s string) string {
			return strings.Replace(s, `"alert_cmd": [],`, `"alert_cmd": [],`+"\n    "+`"channels": [{"type":"email","url":"https://example.test"}],`, 1)
		}},
		{"invalid notification url", func(s string) string {
			return strings.Replace(s, `"alert_cmd": [],`, `"alert_cmd": [],`+"\n    "+`"channels": [{"type":"ntfy","url":"ftp://example.test/topic"}],`, 1)
		}},
		{"negative notification timeout", func(s string) string {
			return strings.Replace(s, `"alert_cmd": [],`, `"alert_cmd": [],`+"\n    "+`"channels": [{"type":"ntfy","url":"https://ntfy.sh/topic","timeout_seconds":-1}],`, 1)
		}},
		{"no sources", func(s string) string {
			return strings.Replace(s, validSource, "", 1)
		}},
		{"missing source id", func(s string) string {
			return strings.Replace(s, `"id": "rbc"`, `"id": ""`, 1)
		}},
		{"bad source id uppercase", func(s string) string {
			return strings.Replace(s, `"id": "rbc"`, `"id": "RBC"`, 1)
		}},
		{"bad source id space", func(s string) string {
			return strings.Replace(s, `"id": "rbc"`, `"id": "bad id"`, 1)
		}},
		{"duplicate source id", func(s string) string {
			return strings.Replace(s, validSource, validSource+",\n    "+validSource, 1)
		}},
		{"empty source type", func(s string) string {
			return strings.Replace(s, `"type": "rbc"`, `"type": ""`, 1)
		}},
		{"options missing", func(s string) string {
			return strings.Replace(s, `, "options": {"base_url": "https://jobs.rbc.com", "slices": [{"name": "ottawa-gatineau", "selected_fields": {"city": ["OTTAWA", "GATINEAU"]}}, {"name": "keywords-example", "keywords": "analyst"}]}`, "", 1)
		}},
		{"options null", func(s string) string {
			return strings.Replace(s, validSource, `{"id": "rbc", "type": "rbc", "options": null}`, 1)
		}},
		{"options array", func(s string) string {
			return strings.Replace(s, validSource, `{"id": "rbc", "type": "rbc", "options": []}`, 1)
		}},
		{"options string", func(s string) string {
			return strings.Replace(s, validSource, `{"id": "rbc", "type": "rbc", "options": "rbc"}`, 1)
		}},
		{"health.addr with scheme", func(s string) string {
			return strings.Replace(s, `"sources": [`, `"health": {"addr": "http://127.0.0.1:8080"},`+"\n  "+`"sources": [`, 1)
		}},
		{"health.addr missing port", func(s string) string {
			return strings.Replace(s, `"sources": [`, `"health": {"addr": "127.0.0.1"},`+"\n  "+`"sources": [`, 1)
		}},
		{"health.addr port out of range", func(s string) string {
			return strings.Replace(s, `"sources": [`, `"health": {"addr": "localhost:70000"},`+"\n  "+`"sources": [`, 1)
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
