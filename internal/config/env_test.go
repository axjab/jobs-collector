package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadEnvOverrides(t *testing.T) {
	path := writeTemp(t, validConfig)
	env := map[string]string{
		"JOBS_INGRESS_STATE_DIR":                    "/tmp/env-state",
		"JOBS_INGRESS_INBOX_DIR":                    "/tmp/env-inbox",
		"JOBS_INGRESS_USER_AGENT":                   "EnvAgent/2.0",
		"JOBS_INGRESS_FAST_INTERVAL_SECONDS":        "11",
		"JOBS_INGRESS_FULL_INTERVAL_SECONDS":        "121",
		"JOBS_INGRESS_REQUEST_TIMEOUT_SECONDS":      "9",
		"JOBS_INGRESS_MAX_RETRIES":                  "7",
		"JOBS_INGRESS_DETAIL_MIN_INTERVAL_MS":       "250",
		"JOBS_INGRESS_BACKFILL_EMIT":                "true",
		"JOBS_INGRESS_DELIVERY_MODE":                "nats",
		"JOBS_INGRESS_DELIVERY_MAX_AGE_SECONDS":     "3600",
		"JOBS_INGRESS_OUTBOX_MAX_EVENTS":            "50",
		"JOBS_INGRESS_OUTBOX_MAX_BYTES":             "12345",
		"JOBS_INGRESS_EVENT_RETENTION_SECONDS":      "7200",
		"JOBS_INGRESS_HOOK_TIMEOUT_SECONDS":         "15",
		"JOBS_INGRESS_HOOK_CMD":                     "[]",
		"JOBS_INGRESS_NATS_URL":                     "nats://127.0.0.1:4222",
		"JOBS_INGRESS_NATS_STREAM":                  "ENVJOBS",
		"JOBS_INGRESS_NATS_SUBJECT_PREFIX":          "env.posting",
		"JOBS_INGRESS_NATS_CREDS_FILE":              "/tmp/env.creds",
		"JOBS_INGRESS_NATS_PUBLISH_TIMEOUT_SECONDS": "17",
		"JOBS_INGRESS_ALERT_CMD":                    `["/bin/false","arg"]`,
		"JOBS_INGRESS_HEALTH_ADDR":                  "127.0.0.1:9090",
		"JOBS_INGRESS_SOURCES":                      `[{"id":"envsrc","type":"rbc","options":{"base_url":"https://example.test"}}]`,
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
	if cfg.DeliveryMode != "nats" || cfg.DeliveryMaxAgeSeconds != 3600 ||
		cfg.OutboxMaxEvents != 50 || cfg.OutboxMaxBytes != 12345 ||
		cfg.EventRetentionSeconds != 7200 || cfg.HookTimeoutSeconds != 15 {
		t.Fatalf("delivery overrides not applied: %+v", cfg)
	}
	if len(cfg.HookCmd) != 0 {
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
	if len(cfg.Sources) != 1 || cfg.Sources[0].ID != "envsrc" || cfg.Sources[0].Type != "rbc" {
		t.Fatalf("sources override not applied: %+v", cfg.Sources)
	}
}

func TestLoadEnvValuesParticipateInValidation(t *testing.T) {
	nats := strings.Replace(validConfig, `"delivery_mode": "spool"`, `"delivery_mode": "nats"`, 1)
	t.Setenv("JOBS_INGRESS_NATS_URL", "nats://127.0.0.1:4222")
	cfg, err := Load(writeTemp(t, nats))
	if err != nil {
		t.Fatalf("Load with nats_url from env: %v", err)
	}
	if cfg.DeliveryMode != "nats" || cfg.NatsURL != "nats://127.0.0.1:4222" {
		t.Fatalf("unexpected nats config: %+v", cfg)
	}
}

func TestLoadEnvEmptyStringOverrides(t *testing.T) {
	withHealth := strings.Replace(validConfig, `"alert_cmd": [],`,
		`"alert_cmd": [],`+"\n  "+`"health_addr": "127.0.0.1:8080",`, 1)
	t.Setenv("JOBS_INGRESS_HEALTH_ADDR", "")
	cfg, err := Load(writeTemp(t, withHealth))
	if err != nil {
		t.Fatalf("Load with empty health_addr override: %v", err)
	}
	if cfg.HealthAddr != "" {
		t.Fatalf("HealthAddr = %q, want empty override", cfg.HealthAddr)
	}
}

func TestLoadEnvLeavesDefaultsAndUnsetFields(t *testing.T) {
	t.Setenv("JOBS_INGRESS_FAST_INTERVAL_SECONDS", "12")
	t.Setenv("JOBS_INGRESS_UNRELATED_SETTING", "ignored")
	cfg, err := Load(writeTemp(t, validConfig))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.FastIntervalSeconds != 12 {
		t.Fatalf("FastIntervalSeconds = %d, want 12", cfg.FastIntervalSeconds)
	}
	if cfg.StateDir != "/tmp/jobs-ingress-state" || cfg.InboxDir != "/tmp/jobs-ingress-inbox" {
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
	t.Setenv("JOBS_INGRESS_DELIVERY_MODE", "nats")
	t.Setenv("JOBS_INGRESS_NATS_URL_FILE", writeEnvFile(t, "nats://user:pass@127.0.0.1:4222\r\n"))
	t.Setenv("JOBS_INGRESS_HEALTH_ADDR_FILE", writeEnvFile(t, "127.0.0.1:9191\n"))
	t.Setenv("JOBS_INGRESS_FAST_INTERVAL_SECONDS_FILE", writeEnvFile(t, "33\n"))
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
}

func TestLoadEnvFileEmptyOverrides(t *testing.T) {
	withHealth := strings.Replace(validConfig, `"alert_cmd": [],`,
		`"alert_cmd": [],`+"\n  "+`"health_addr": "127.0.0.1:8080",`, 1)
	t.Setenv("JOBS_INGRESS_HEALTH_ADDR_FILE", writeEnvFile(t, "\n"))
	cfg, err := Load(writeTemp(t, withHealth))
	if err != nil {
		t.Fatalf("Load with empty health_addr file: %v", err)
	}
	if cfg.HealthAddr != "" {
		t.Fatalf("HealthAddr = %q, want empty file override", cfg.HealthAddr)
	}
}

func TestLoadEnvFileErrors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing-secret")
	cases := []struct {
		name    string
		env     string
		value   string
		wantErr string
	}{
		{"missing file", "JOBS_INGRESS_NATS_URL_FILE", missing, "JOBS_INGRESS_NATS_URL_FILE"},
		{"empty path", "JOBS_INGRESS_NATS_URL_FILE", "", "must be a non-empty file path"},
		{"directory path", "JOBS_INGRESS_NATS_URL_FILE", t.TempDir(), "JOBS_INGRESS_NATS_URL_FILE"},
		{"invalid value from file", "JOBS_INGRESS_FAST_INTERVAL_SECONDS_FILE", writeEnvFile(t, "abc\n"), "JOBS_INGRESS_FAST_INTERVAL_SECONDS_FILE must be a base-10 integer"},
		{"conflicts with direct value", "JOBS_INGRESS_NATS_URL_FILE", writeEnvFile(t, "nats://127.0.0.1:4222\n"), "JOBS_INGRESS_NATS_URL and JOBS_INGRESS_NATS_URL_FILE are mutually exclusive"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "conflicts with direct value" {
				t.Setenv("JOBS_INGRESS_NATS_URL", "nats://127.0.0.1:4222")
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
}

func TestLoadRejectsInvalidEnvOverrides(t *testing.T) {
	cases := []struct {
		name    string
		env     string
		value   string
		wantErr string
	}{
		{"int syntax", "JOBS_INGRESS_FAST_INTERVAL_SECONDS", "abc", "JOBS_INGRESS_FAST_INTERVAL_SECONDS must be a base-10 integer"},
		{"int range", "JOBS_INGRESS_MAX_RETRIES", "999999999999999999999999", "JOBS_INGRESS_MAX_RETRIES must be a base-10 integer"},
		{"int64 syntax", "JOBS_INGRESS_OUTBOX_MAX_BYTES", "lots", "JOBS_INGRESS_OUTBOX_MAX_BYTES must be a base-10 integer"},
		{"bool syntax", "JOBS_INGRESS_BACKFILL_EMIT", "maybe", "JOBS_INGRESS_BACKFILL_EMIT must be a boolean"},
		{"hook cmd not json", "JOBS_INGRESS_HOOK_CMD", "[/bin/true]", "JOBS_INGRESS_HOOK_CMD must be a JSON array of strings"},
		{"hook cmd wrong element", "JOBS_INGRESS_HOOK_CMD", `[1]`, "JOBS_INGRESS_HOOK_CMD must be a JSON array of strings"},
		{"alert cmd trailing data", "JOBS_INGRESS_ALERT_CMD", `["/bin/true"] []`, "JOBS_INGRESS_ALERT_CMD must contain a single JSON value"},
		{"sources not array", "JOBS_INGRESS_SOURCES", `{"id":"rbc"}`, "JOBS_INGRESS_SOURCES must be a JSON array"},
		{"sources unknown field", "JOBS_INGRESS_SOURCES", `[{"id":"rbc","type":"rbc","options":{},"extra":1}]`, "JOBS_INGRESS_SOURCES must be a JSON array"},
		{"sources invalid after override", "JOBS_INGRESS_SOURCES", `[]`, "sources must contain at least one source"},
		{"health addr invalid after override", "JOBS_INGRESS_HEALTH_ADDR", "not-an-address", "health_addr must be a TCP host:port address"},
		{"fast interval zero after override", "JOBS_INGRESS_FAST_INTERVAL_SECONDS", "0", "fast_interval_seconds must be >= 1"},
		{"delivery mode nats without url", "JOBS_INGRESS_DELIVERY_MODE", "nats", "nats_url must be non-empty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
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
}
