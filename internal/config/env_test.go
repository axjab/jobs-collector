package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadEnvOverrides(t *testing.T) {
	nats := strings.Replace(validConfig, `"delivery_mode": "spool"`, `"delivery_mode": "nats"`, 1)
	nats = strings.Replace(nats, `"nats_url": ""`, `"nats_url": "nats://127.0.0.1:4222"`, 1)
	path := writeTemp(t, nats)
	env := map[string]string{
		"JOBS_COLLECTOR_STATE_DIR":                    "/tmp/env-state",
		"JOBS_COLLECTOR_INBOX_DIR":                    "/tmp/env-inbox",
		"JOBS_COLLECTOR_USER_AGENT":                   "EnvAgent/2.0",
		"JOBS_COLLECTOR_FAST_INTERVAL_SECONDS":        "11",
		"JOBS_COLLECTOR_FULL_INTERVAL_SECONDS":        "121",
		"JOBS_COLLECTOR_REQUEST_TIMEOUT_SECONDS":      "9",
		"JOBS_COLLECTOR_MAX_RETRIES":                  "7",
		"JOBS_COLLECTOR_DETAIL_MIN_INTERVAL_MS":       "250",
		"JOBS_COLLECTOR_BACKFILL_EMIT":                "true",
		"JOBS_COLLECTOR_DELIVERY_MODE":                "spool",
		"JOBS_COLLECTOR_DELIVERY_MAX_AGE_SECONDS":     "3600",
		"JOBS_COLLECTOR_OUTBOX_MAX_EVENTS":            "50",
		"JOBS_COLLECTOR_OUTBOX_MAX_BYTES":             "12345",
		"JOBS_COLLECTOR_EVENT_RETENTION_SECONDS":      "7200",
		"JOBS_COLLECTOR_HOOK_TIMEOUT_SECONDS":         "15",
		"JOBS_COLLECTOR_HOOK_CMD":                     `["/bin/true"]`,
		"JOBS_COLLECTOR_NATS_URL":                     "nats://127.0.0.1:4222",
		"JOBS_COLLECTOR_NATS_STREAM":                  "ENVJOBS",
		"JOBS_COLLECTOR_NATS_SUBJECT_PREFIX":          "env.posting",
		"JOBS_COLLECTOR_NATS_CREDS_FILE":              "/tmp/env.creds",
		"JOBS_COLLECTOR_NATS_PUBLISH_TIMEOUT_SECONDS": "17",
		"JOBS_COLLECTOR_ALERT_CMD":                    `["/bin/false","arg"]`,
		"JOBS_COLLECTOR_HEALTH_ADDR":                  "127.0.0.1:9090",
		"JOBS_COLLECTOR_NOTIFICATIONS":                `[{"type":"ntfy","url":"http://127.0.0.1:9999/topic","timeout_seconds":7}]`,
		"JOBS_COLLECTOR_SOURCES":                      `[{"id":"envsrc","type":"rbc","options":{"base_url":"https://example.test"}}]`,
	}
	for k, v := range env {
		t.Setenv(k, v)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load with env overrides: %v", err)
	}
	if cfg.StateDir != "/tmp/env-state" || cfg.InboxDir != "/tmp/env-inbox" ||
		cfg.UserAgent != "EnvAgent/2.0" {
		t.Fatalf("string overrides not applied: %+v", cfg)
	}
	if cfg.FastIntervalSeconds != 11 || cfg.FullIntervalSeconds != 121 ||
		cfg.RequestTimeoutSeconds != 9 || cfg.MaxRetries != 7 ||
		cfg.DetailMinIntervalMS != 250 {
		t.Fatalf("request overrides not applied: %+v", cfg)
	}
	if !cfg.BackfillEmit {
		t.Fatalf("bool override not applied: %+v", cfg)
	}
	if cfg.DeliveryMode != "spool" || cfg.DeliveryMaxAgeSeconds != 3600 ||
		cfg.OutboxMaxEvents != 50 || cfg.OutboxMaxBytes != 12345 ||
		cfg.EventRetentionSeconds != 7200 || cfg.HookTimeoutSeconds != 15 {
		t.Fatalf("delivery overrides not applied: %+v", cfg)
	}
	if len(cfg.HookCmd) != 1 || cfg.HookCmd[0] != "/bin/true" {
		t.Fatalf("hook_cmd override not applied: %+v", cfg.HookCmd)
	}
	if cfg.NatsURL != "nats://127.0.0.1:4222" || cfg.NatsStream != "ENVJOBS" ||
		cfg.NatsSubjectPrefix != "env.posting" || cfg.NatsCredsFile != "/tmp/env.creds" ||
		cfg.NatsPublishTimeoutSeconds != 17 {
		t.Fatalf("nats overrides not applied: %+v", cfg)
	}
	if len(cfg.AlertCmd) != 2 || cfg.AlertCmd[0] != "/bin/false" || cfg.AlertCmd[1] != "arg" {
		t.Fatalf("alert_cmd override not applied: %+v", cfg.AlertCmd)
	}
	if cfg.HealthAddr != "127.0.0.1:9090" {
		t.Fatalf("health_addr override not applied: %q", cfg.HealthAddr)
	}
	if len(cfg.Notifications) != 1 || cfg.Notifications[0].Type != "ntfy" ||
		cfg.Notifications[0].URL != "http://127.0.0.1:9999/topic" ||
		cfg.Notifications[0].TimeoutSeconds != 7 {
		t.Fatalf("notifications override not applied: %+v", cfg.Notifications)
	}
	if len(cfg.Sources) != 1 || cfg.Sources[0].ID != "envsrc" || cfg.Sources[0].Type != "rbc" {
		t.Fatalf("sources override not applied: %+v", cfg.Sources)
	}
}

func TestLoadEnvValuesParticipateInValidation(t *testing.T) {
	nats := strings.Replace(validConfig, `"delivery_mode": "spool"`, `"delivery_mode": "nats"`, 1)
	t.Setenv("JOBS_COLLECTOR_NATS_URL", "nats://127.0.0.1:4222")
	cfg, err := Load(writeTemp(t, nats))
	if err != nil {
		t.Fatalf("Load with nats_url from env: %v", err)
	}
	if cfg.DeliveryMode != "nats" || cfg.NatsURL != "nats://127.0.0.1:4222" {
		t.Fatalf("unexpected nats config: %+v", cfg)
	}
}

func TestLoadEnvNotifications(t *testing.T) {
	t.Run("omitted uses default", func(t *testing.T) {
		cfg, err := Load(writeTemp(t, validConfig))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if len(cfg.Notifications) != 1 || cfg.Notifications[0].Type != "ntfy" ||
			cfg.Notifications[0].URL != DefaultNtfyURL ||
			cfg.Notifications[0].TimeoutSeconds != DefaultNotificationTimeoutSecs {
			t.Fatalf("default notifications = %+v", cfg.Notifications)
		}
	})
	t.Run("empty disables", func(t *testing.T) {
		t.Setenv("JOBS_COLLECTOR_NOTIFICATIONS", "[]")
		cfg, err := Load(writeTemp(t, validConfig))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if len(cfg.Notifications) != 0 {
			t.Fatalf("notifications = %+v, want disabled", cfg.Notifications)
		}
	})
	t.Run("unknown field rejected", func(t *testing.T) {
		t.Setenv("JOBS_COLLECTOR_NOTIFICATIONS", `[{"type":"ntfy","url":"https://ntfy.sh/topic","extra":1}]`)
		_, err := Load(writeTemp(t, validConfig))
		if err == nil || !strings.Contains(err.Error(), "JOBS_COLLECTOR_NOTIFICATIONS") ||
			!strings.Contains(err.Error(), "unknown field") {
			t.Fatalf("error = %v, want notification unknown-field error", err)
		}
	})
}

func TestLoadEnvEmptyStringOverrides(t *testing.T) {
	t.Setenv("JOBS_COLLECTOR_HEALTH_ADDR", "")
	cfg, err := Load(writeTemp(t, validConfigWithHealth("127.0.0.1:8080")))
	if err != nil {
		t.Fatalf("Load with empty health_addr override: %v", err)
	}
	if cfg.HealthAddr != "" {
		t.Fatalf("HealthAddr = %q, want empty override", cfg.HealthAddr)
	}
}

func TestLoadEnvLeavesDefaultsAndUnsetFields(t *testing.T) {
	t.Setenv("JOBS_COLLECTOR_FAST_INTERVAL_SECONDS", "12")
	t.Setenv("JOBS_COLLECTOR_UNRELATED_SETTING", "ignored")
	cfg, err := Load(writeTemp(t, validConfig))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.FastIntervalSeconds != 12 {
		t.Fatalf("FastIntervalSeconds = %d, want 12", cfg.FastIntervalSeconds)
	}
	if cfg.StateDir != "/tmp/jobs-collector-state" || cfg.InboxDir != "/tmp/jobs-collector-inbox" {
		t.Fatalf("file values unexpectedly changed: %+v", cfg)
	}
	if cfg.NatsStream != DefaultNatsStream || cfg.DeliveryMode != "spool" {
		t.Fatalf("defaults unexpectedly changed: %+v", cfg)
	}
}

func writeEnvFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(p, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadEnvFileOverrides(t *testing.T) {
	t.Setenv("JOBS_COLLECTOR_DELIVERY_MODE", "nats")
	t.Setenv("JOBS_COLLECTOR_NATS_URL_FILE", writeEnvFile(t, "nats://user:pass@127.0.0.1:4222\r\n"))
	t.Setenv("JOBS_COLLECTOR_HEALTH_ADDR_FILE", writeEnvFile(t, "127.0.0.1:9191\n"))
	t.Setenv("JOBS_COLLECTOR_FAST_INTERVAL_SECONDS_FILE", writeEnvFile(t, "33\n"))
	t.Setenv("JOBS_COLLECTOR_BACKFILL_EMIT_FILE", writeEnvFile(t, "true\n"))
	t.Setenv("JOBS_COLLECTOR_NOTIFICATIONS_FILE", writeEnvFile(t,
		`[{"type":"ntfy","url":"http://127.0.0.1:9998/secret","timeout_seconds":5}]`+"\n"))
	cfg, err := Load(writeTemp(t, validConfig))
	if err != nil {
		t.Fatalf("Load with *_FILE overrides: %v", err)
	}
	if cfg.NatsURL != "nats://user:pass@127.0.0.1:4222" {
		t.Fatalf("NatsURL = %q, want trimmed file value", cfg.NatsURL)
	}
	if cfg.HealthAddr != "127.0.0.1:9191" {
		t.Fatalf("HealthAddr = %q, want file value", cfg.HealthAddr)
	}
	if cfg.FastIntervalSeconds != 33 {
		t.Fatalf("FastIntervalSeconds = %d, want 33", cfg.FastIntervalSeconds)
	}
	if !cfg.BackfillEmit {
		t.Fatalf("BackfillEmit = %v, want true from file", cfg.BackfillEmit)
	}
	if len(cfg.Notifications) != 1 || cfg.Notifications[0].URL != "http://127.0.0.1:9998/secret" ||
		cfg.Notifications[0].TimeoutSeconds != 5 {
		t.Fatalf("notifications = %+v, want file override", cfg.Notifications)
	}
}

func TestLoadEnvFileEmptyOverrides(t *testing.T) {
	t.Setenv("JOBS_COLLECTOR_HEALTH_ADDR_FILE", writeEnvFile(t, "\n"))
	cfg, err := Load(writeTemp(t, validConfigWithHealth("127.0.0.1:8080")))
	if err != nil {
		t.Fatalf("Load with empty health_addr file: %v", err)
	}
	if cfg.HealthAddr != "" {
		t.Fatalf("HealthAddr = %q, want empty file override", cfg.HealthAddr)
	}
}

type envErrorCase struct {
	name     string
	env      string
	value    string
	extraEnv map[string]string
	wantErr  string
}

func assertLoadEnvError(t *testing.T, tc envErrorCase) {
	t.Helper()
	t.Run(tc.name, func(t *testing.T) {
		for k, v := range tc.extraEnv {
			t.Setenv(k, v)
		}
		t.Setenv(tc.env, tc.value)
		_, err := Load(writeTemp(t, validConfig))
		if err == nil {
			t.Fatalf("Load succeeded, want error containing %q", tc.wantErr)
		}
		if !strings.Contains(err.Error(), tc.wantErr) {
			t.Fatalf("error = %q, want substring %q", err, tc.wantErr)
		}
	})
}

func TestLoadEnvFileErrors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing-secret")
	cases := []envErrorCase{
		{name: "missing file", env: "JOBS_COLLECTOR_NATS_URL_FILE", value: missing, wantErr: "JOBS_COLLECTOR_NATS_URL_FILE"},
		{name: "empty path", env: "JOBS_COLLECTOR_NATS_URL_FILE", value: "", wantErr: "must be a non-empty file path"},
		{name: "directory path", env: "JOBS_COLLECTOR_NATS_URL_FILE", value: t.TempDir(), wantErr: "JOBS_COLLECTOR_NATS_URL_FILE"},
		{name: "invalid value from file", env: "JOBS_COLLECTOR_FAST_INTERVAL_SECONDS_FILE", value: writeEnvFile(t, "abc\n"), wantErr: "JOBS_COLLECTOR_FAST_INTERVAL_SECONDS_FILE must be a base-10 integer"},
		{name: "conflicts with direct value", env: "JOBS_COLLECTOR_NATS_URL_FILE", value: writeEnvFile(t, "nats://127.0.0.1:4222\n"),
			extraEnv: map[string]string{"JOBS_COLLECTOR_NATS_URL": "nats://127.0.0.1:4222"},
			wantErr:  "JOBS_COLLECTOR_NATS_URL and JOBS_COLLECTOR_NATS_URL_FILE are mutually exclusive"},
	}
	for _, tc := range cases {
		assertLoadEnvError(t, tc)
	}
}

func TestLoadRejectsInvalidEnvOverrides(t *testing.T) {
	cases := []envErrorCase{
		{name: "int syntax", env: "JOBS_COLLECTOR_FAST_INTERVAL_SECONDS", value: "abc", wantErr: "JOBS_COLLECTOR_FAST_INTERVAL_SECONDS must be a base-10 integer"},
		{name: "int range", env: "JOBS_COLLECTOR_MAX_RETRIES", value: "999999999999999999999999", wantErr: "JOBS_COLLECTOR_MAX_RETRIES must be a base-10 integer"},
		{name: "int64 syntax", env: "JOBS_COLLECTOR_OUTBOX_MAX_BYTES", value: "lots", wantErr: "JOBS_COLLECTOR_OUTBOX_MAX_BYTES must be a base-10 integer"},
		{name: "bool syntax", env: "JOBS_COLLECTOR_BACKFILL_EMIT", value: "maybe", wantErr: "JOBS_COLLECTOR_BACKFILL_EMIT must be a boolean"},
		{name: "hook cmd not json", env: "JOBS_COLLECTOR_HOOK_CMD", value: "[/bin/true]", wantErr: "JOBS_COLLECTOR_HOOK_CMD must be a JSON array of strings"},
		{name: "hook cmd wrong element", env: "JOBS_COLLECTOR_HOOK_CMD", value: `[1]`, wantErr: "JOBS_COLLECTOR_HOOK_CMD must be a JSON array of strings"},
		{name: "alert cmd trailing data", env: "JOBS_COLLECTOR_ALERT_CMD", value: `["/bin/true"] []`, wantErr: "unexpected trailing data"},
		{name: "sources not array", env: "JOBS_COLLECTOR_SOURCES", value: `{"id":"rbc"}`, wantErr: "JOBS_COLLECTOR_SOURCES must be a JSON array"},
		{name: "sources unknown field", env: "JOBS_COLLECTOR_SOURCES", value: `[{"id":"rbc","type":"rbc","options":{},"extra":1}]`, wantErr: "JOBS_COLLECTOR_SOURCES must be a JSON array"},
		{name: "sources invalid after override", env: "JOBS_COLLECTOR_SOURCES", value: `[]`, wantErr: "sources must contain at least one source"},
		{name: "notifications not array", env: "JOBS_COLLECTOR_NOTIFICATIONS", value: `{"type":"ntfy"}`, wantErr: "JOBS_COLLECTOR_NOTIFICATIONS must be a JSON array"},
		{name: "health addr invalid after override", env: "JOBS_COLLECTOR_HEALTH_ADDR", value: "not-an-address", wantErr: "health_addr must be a TCP host:port address"},
		{name: "fast interval zero after override", env: "JOBS_COLLECTOR_FAST_INTERVAL_SECONDS", value: "0", wantErr: "fast_interval_seconds must be >= 1"},
		{name: "delivery mode nats without url", env: "JOBS_COLLECTOR_DELIVERY_MODE", value: "nats", wantErr: "nats_url must be non-empty"},
	}
	for _, tc := range cases {
		assertLoadEnvError(t, tc)
	}
}
