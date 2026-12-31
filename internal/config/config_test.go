package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validSource = `{"id": "rbc", "type": "rbc", "options": {"base_url": "https://jobs.rbc.com", "slices": [{"name": "ottawa-gatineau", "selected_fields": {"city": ["OTTAWA", "GATINEAU"]}}, {"name": "keywords-example", "keywords": "analyst"}]}}`

const validConfig = `{
  "state_dir": "/tmp/jobs-collector-state",
  "inbox_dir": "/tmp/jobs-collector-inbox",
  "user_agent": "TestAgent/1.0",
  "fast_interval_seconds": 45,
  "full_interval_seconds": 3600,
  "request_timeout_seconds": 20,
  "max_retries": 3,
  "detail_min_interval_ms": 1000,
  "backfill_emit": false,
  "delivery_mode": "spool",
  "delivery_max_age_seconds": 86400,
  "outbox_max_events": 1000,
  "outbox_max_bytes": 67108864,
  "event_retention_seconds": 604800,
  "hook_timeout_seconds": 60,
  "hook_cmd": [],
  "nats_url": "",
  "nats_stream": "JOBS",
  "nats_subject_prefix": "jobs.posting",
  "nats_creds_file": "",
  "nats_publish_timeout_seconds": 5,
  "alert_cmd": [],
  "notify_anomaly_cooldown_seconds": 120,
  "notify_count_mismatch": true,
  "sources": [
    ` + validSource + `
  ]
}`

func validConfigWithHealth(addr string) string {
	return strings.Replace(validConfig, `"alert_cmd": [],`,
		`"alert_cmd": [],`+"\n  "+`"health_addr": "`+addr+`",`, 1)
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
	if cfg.StateDir != "/tmp/jobs-collector-state" || cfg.FastIntervalSeconds != 45 ||
		len(cfg.Sources) != 1 || cfg.Sources[0].ID != "rbc" || cfg.Sources[0].Type != "rbc" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if !strings.Contains(string(cfg.Sources[0].Options), `"ottawa-gatineau"`) {
		t.Fatalf("source options altered: %s", cfg.Sources[0].Options)
	}
	if cfg.HealthAddr != "" {
		t.Fatalf("omitted health_addr = %q, want empty", cfg.HealthAddr)
	}
	if cfg.NotifyAnomalyCooldownSeconds != 120 || !cfg.NotifyCountMismatch {
		t.Fatalf("unexpected notification policy: cooldown=%d count_mismatch=%v",
			cfg.NotifyAnomalyCooldownSeconds, cfg.NotifyCountMismatch)
	}
	if cfg.DeliveryMode != "spool" || cfg.DeliveryMaxAgeSeconds != 86400 ||
		cfg.OutboxMaxEvents != 1000 || cfg.OutboxMaxBytes != 67108864 ||
		cfg.EventRetentionSeconds != 604800 || cfg.HookTimeoutSeconds != 60 ||
		len(cfg.HookCmd) != 0 {
		t.Fatalf("unexpected delivery config: %+v", cfg)
	}
	for _, addr := range []string{"127.0.0.1:8080", "[::1]:0"} {
		t.Run("health_addr "+addr, func(t *testing.T) {
			c, err := Load(writeTemp(t, validConfigWithHealth(addr)))
			if err != nil {
				t.Fatalf("Load health_addr %q: %v", addr, err)
			}
			if c.HealthAddr != addr {
				t.Fatalf("HealthAddr = %q, want %q", c.HealthAddr, addr)
			}
		})
	}
}

func TestLoadDefaults(t *testing.T) {
	minimal := `{
  "state_dir": "/tmp/s",
  "inbox_dir": "/tmp/i",
  "user_agent": "Test/1.0",
  "fast_interval_seconds": 45,
  "full_interval_seconds": 3600,
  "request_timeout_seconds": 20,
  "max_retries": 0,
  "detail_min_interval_ms": 0,
  "backfill_emit": false,
  "sources": [` + validSource + `]
}`
	cfg, err := Load(writeTemp(t, minimal))
	if err != nil {
		t.Fatalf("Load minimal: %v", err)
	}
	if cfg.DeliveryMode != DefaultDeliveryMode || cfg.DeliveryMaxAgeSeconds != DefaultDeliveryMaxAgeSeconds ||
		cfg.OutboxMaxEvents != DefaultOutboxMaxEvents || cfg.OutboxMaxBytes != DefaultOutboxMaxBytes ||
		cfg.EventRetentionSeconds != DefaultEventRetentionSeconds || cfg.HookTimeoutSeconds != DefaultHookTimeoutSeconds ||
		cfg.NatsStream != DefaultNatsStream || cfg.NatsSubjectPrefix != DefaultNatsSubjectPrefix ||
		cfg.NatsPublishTimeoutSeconds != DefaultNatsPublishTimeoutSecs {
		t.Fatalf("defaults not applied: %+v", cfg)
	}
	if cfg.NotifyAnomalyCooldownSeconds != DefaultNotifyAnomalyCooldown || cfg.NotifyCountMismatch {
		t.Fatalf("notification policy defaults not applied: %+v", cfg)
	}
	if len(cfg.Notifications) != 1 || cfg.Notifications[0].Type != "ntfy" ||
		cfg.Notifications[0].URL != DefaultNtfyURL ||
		cfg.Notifications[0].TimeoutSeconds != DefaultNotificationTimeoutSecs {
		t.Fatalf("notification defaults not applied: %+v", cfg.Notifications)
	}
}

func TestLoadNotifications(t *testing.T) {
	with := strings.Replace(validConfig, `"alert_cmd": [],`,
		`"alert_cmd": [],`+"\n  "+`"notifications": [{"type":"ntfy","url":"http://127.0.0.1:9999/topic","timeout_seconds":7}],`, 1)
	cfg, err := Load(writeTemp(t, with))
	if err != nil {
		t.Fatalf("Load notifications: %v", err)
	}
	if len(cfg.Notifications) != 1 || cfg.Notifications[0].URL != "http://127.0.0.1:9999/topic" ||
		cfg.Notifications[0].TimeoutSeconds != 7 {
		t.Fatalf("notifications = %+v", cfg.Notifications)
	}
	disabled := strings.Replace(validConfig, `"alert_cmd": [],`, `"alert_cmd": [],`+"\n  "+`"notifications": [],`, 1)
	cfg, err = Load(writeTemp(t, disabled))
	if err != nil {
		t.Fatalf("Load notifications []: %v", err)
	}
	if len(cfg.Notifications) != 0 {
		t.Fatalf("disabled notifications = %+v", cfg.Notifications)
	}
}

func TestLoadNatsValid(t *testing.T) {
	cfg, err := Load(writeTemp(t, strings.Replace(validConfig, `"delivery_mode": "spool"`, `"delivery_mode": "nats"`, 1)+""))
	if err == nil {
		t.Fatalf("expected missing nats_url error, got %+v", cfg)
	}
	nats := strings.Replace(validConfig, `"delivery_mode": "spool"`, `"delivery_mode": "nats"`, 1)
	nats = strings.Replace(nats, `"nats_url": ""`, `"nats_url": "nats://127.0.0.1:4222"`, 1)
	cfg, err = Load(writeTemp(t, nats))
	if err != nil {
		t.Fatalf("Load nats: %v", err)
	}
	if cfg.DeliveryMode != "nats" || cfg.NatsURL != "nats://127.0.0.1:4222" {
		t.Fatalf("unexpected nats config: %+v", cfg)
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
			return strings.Replace(s, `"delivery_mode": "spool"`, `"delivery_mode": "kafka"`, 1)
		}},
		{"negative max age", func(s string) string {
			return strings.Replace(s, `"delivery_max_age_seconds": 86400`, `"delivery_max_age_seconds": -1`, 1)
		}},
		{"negative outbox events", func(s string) string {
			return strings.Replace(s, `"outbox_max_events": 1000`, `"outbox_max_events": -1`, 1)
		}},
		{"negative outbox bytes", func(s string) string {
			return strings.Replace(s, `"outbox_max_bytes": 67108864`, `"outbox_max_bytes": -1`, 1)
		}},
		{"negative retention", func(s string) string {
			return strings.Replace(s, `"event_retention_seconds": 604800`, `"event_retention_seconds": -1`, 1)
		}},
		{"negative hook timeout", func(s string) string {
			return strings.Replace(s, `"hook_timeout_seconds": 60`, `"hook_timeout_seconds": -1`, 1)
		}},
		{"negative anomaly cooldown", func(s string) string {
			return strings.Replace(s, `"notify_anomaly_cooldown_seconds": 120`, `"notify_anomaly_cooldown_seconds": -1`, 1)
		}},
		{"empty hook argv0", func(s string) string {
			return strings.Replace(s, `"hook_cmd": []`, `"hook_cmd": [""]`, 1)
		}},
		{"empty alert argv0", func(s string) string {
			return strings.Replace(s, `"alert_cmd": []`, `"alert_cmd": [""]`, 1)
		}},
		{"nats missing url", func(s string) string {
			return strings.Replace(s, `"delivery_mode": "spool"`, `"delivery_mode": "nats"`, 1)
		}},
		{"nats bad prefix", func(s string) string {
			s = strings.Replace(s, `"delivery_mode": "spool"`, `"delivery_mode": "nats"`, 1)
			s = strings.Replace(s, `"nats_url": ""`, `"nats_url": "nats://127.0.0.1:4222"`, 1)
			return strings.Replace(s, `"nats_subject_prefix": "jobs.posting"`, `"nats_subject_prefix": "jobs.>"`, 1)
		}},
		{"nats http scheme", func(s string) string {
			s = strings.Replace(s, `"delivery_mode": "spool"`, `"delivery_mode": "nats"`, 1)
			return strings.Replace(s, `"nats_url": ""`, `"nats_url": "http://localhost:4222"`, 1)
		}},
		{"nats missing host", func(s string) string {
			s = strings.Replace(s, `"delivery_mode": "spool"`, `"delivery_mode": "nats"`, 1)
			return strings.Replace(s, `"nats_url": ""`, `"nats_url": "nats://"`, 1)
		}},
		{"nats empty server", func(s string) string {
			s = strings.Replace(s, `"delivery_mode": "spool"`, `"delivery_mode": "nats"`, 1)
			return strings.Replace(s, `"nats_url": ""`, `"nats_url": "nats://127.0.0.1:4222,"`, 1)
		}},
		{"nats hook configured", func(s string) string {
			s = strings.Replace(s, `"delivery_mode": "spool"`, `"delivery_mode": "nats"`, 1)
			s = strings.Replace(s, `"nats_url": ""`, `"nats_url": "nats://127.0.0.1:4222"`, 1)
			return strings.Replace(s, `"hook_cmd": []`, `"hook_cmd": ["/bin/true"]`, 1)
		}},
		{"negative nats timeout", func(s string) string {
			return strings.Replace(s, `"nats_publish_timeout_seconds": 5`, `"nats_publish_timeout_seconds": -1`, 1)
		}},
		{"unknown notification type", func(s string) string {
			return strings.Replace(s, `"alert_cmd": [],`, `"alert_cmd": [],`+"\n  "+`"notifications": [{"type":"email","url":"https://example.test"}],`, 1)
		}},
		{"invalid notification url", func(s string) string {
			return strings.Replace(s, `"alert_cmd": [],`, `"alert_cmd": [],`+"\n  "+`"notifications": [{"type":"ntfy","url":"ftp://example.test/topic"}],`, 1)
		}},
		{"negative notification timeout", func(s string) string {
			return strings.Replace(s, `"alert_cmd": [],`, `"alert_cmd": [],`+"\n  "+`"notifications": [{"type":"ntfy","url":"https://ntfy.sh/topic","timeout_seconds":-1}],`, 1)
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
		{"health_addr with scheme", func(s string) string {
			return strings.Replace(s, `"alert_cmd": [],`, `"alert_cmd": [],`+"\n  "+`"health_addr": "http://127.0.0.1:8080",`, 1)
		}},
		{"health_addr missing port", func(s string) string {
			return strings.Replace(s, `"alert_cmd": [],`, `"alert_cmd": [],`+"\n  "+`"health_addr": "127.0.0.1",`, 1)
		}},
		{"health_addr port out of range", func(s string) string {
			return strings.Replace(s, `"alert_cmd": [],`, `"alert_cmd": [],`+"\n  "+`"health_addr": "localhost:70000",`, 1)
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
