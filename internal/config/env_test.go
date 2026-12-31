package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadEnvOverrides(t *testing.T) {
	nats := strings.Replace(validConfig, `"mode": "spool"`, `"mode": "nats"`, 1)
	nats = strings.Replace(nats, `"url": ""`, `"url": "nats://127.0.0.1:4222"`, 1)
	path := writeTemp(t, nats)
	env := map[string]string{
		"JOBS_COLLECTOR_PATHS_STATE_DIR":                        "/tmp/env-state",
		"JOBS_COLLECTOR_PATHS_INBOX_DIR":                        "/tmp/env-inbox",
		"JOBS_COLLECTOR_HTTP_USER_AGENT":                        "EnvAgent/2.0",
		"JOBS_COLLECTOR_POLLING_FAST_INTERVAL_SECONDS":          "11",
		"JOBS_COLLECTOR_POLLING_FULL_INTERVAL_SECONDS":          "121",
		"JOBS_COLLECTOR_HTTP_REQUEST_TIMEOUT_SECONDS":           "9",
		"JOBS_COLLECTOR_HTTP_MAX_RETRIES":                       "7",
		"JOBS_COLLECTOR_HTTP_DETAIL_MIN_INTERVAL_MS":            "250",
		"JOBS_COLLECTOR_POLLING_BACKFILL_EMIT":                  "true",
		"JOBS_COLLECTOR_DELIVERY_MODE":                          "spool",
		"JOBS_COLLECTOR_DELIVERY_MAX_AGE_SECONDS":               "3600",
		"JOBS_COLLECTOR_DELIVERY_OUTBOX_MAX_EVENTS":             "50",
		"JOBS_COLLECTOR_DELIVERY_OUTBOX_MAX_BYTES":              "12345",
		"JOBS_COLLECTOR_DELIVERY_EVENT_RETENTION_SECONDS":       "7200",
		"JOBS_COLLECTOR_DELIVERY_HOOK_TIMEOUT_SECONDS":          "15",
		"JOBS_COLLECTOR_DELIVERY_HOOK_CMD":                      `["/bin/true"]`,
		"JOBS_COLLECTOR_DELIVERY_NATS_URL":                      "nats://127.0.0.1:4222",
		"JOBS_COLLECTOR_DELIVERY_NATS_STREAM":                   "ENVJOBS",
		"JOBS_COLLECTOR_DELIVERY_NATS_SUBJECT_PREFIX":           "env.posting",
		"JOBS_COLLECTOR_DELIVERY_NATS_CREDS_FILE":               "/tmp/env.creds",
		"JOBS_COLLECTOR_DELIVERY_NATS_PUBLISH_TIMEOUT_SECONDS":  "17",
		"JOBS_COLLECTOR_NOTIFICATIONS_ALERT_CMD":                `["/bin/false","arg"]`,
		"JOBS_COLLECTOR_NOTIFICATIONS_ANOMALY_COOLDOWN_SECONDS": "240",
		"JOBS_COLLECTOR_NOTIFICATIONS_COUNT_MISMATCH":           "false",
		"JOBS_COLLECTOR_NOTIFICATIONS_CHANNELS":                 `[{"type":"ntfy","url":"http://127.0.0.1:9999/topic","timeout_seconds":7}]`,
		"JOBS_COLLECTOR_HEALTH_ADDR":                            "127.0.0.1:9090",
		"JOBS_COLLECTOR_SOURCES":                                `[{"id":"envsrc","type":"rbc","options":{"base_url":"https://example.test"}}]`,
	}
	for k, v := range env {
		t.Setenv(k, v)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load with env overrides: %v", err)
	}
	if cfg.Paths.StateDir != "/tmp/env-state" || cfg.Paths.InboxDir != "/tmp/env-inbox" ||
		cfg.HTTP.UserAgent != "EnvAgent/2.0" {
		t.Fatalf("string overrides not applied: %+v", cfg)
	}
	if cfg.Polling.FastIntervalSeconds != 11 || cfg.Polling.FullIntervalSeconds != 121 ||
		cfg.HTTP.RequestTimeoutSeconds != 9 || cfg.HTTP.MaxRetries != 7 ||
		cfg.HTTP.DetailMinIntervalMS != 250 {
		t.Fatalf("request overrides not applied: %+v", cfg)
	}
	if !cfg.Polling.BackfillEmit {
		t.Fatalf("bool override not applied: %+v", cfg)
	}
	if cfg.Delivery.Mode != "spool" || cfg.Delivery.MaxAgeSeconds != 3600 ||
		cfg.Delivery.Outbox.MaxEvents != 50 || cfg.Delivery.Outbox.MaxBytes != 12345 ||
		cfg.Delivery.EventRetentionSeconds != 7200 || cfg.Delivery.Hook.TimeoutSeconds != 15 {
		t.Fatalf("delivery overrides not applied: %+v", cfg.Delivery)
	}
	if len(cfg.Delivery.Hook.Cmd) != 1 || cfg.Delivery.Hook.Cmd[0] != "/bin/true" {
		t.Fatalf("hook.cmd override not applied: %+v", cfg.Delivery.Hook.Cmd)
	}
	if cfg.Delivery.NATS.URL != "nats://127.0.0.1:4222" || cfg.Delivery.NATS.Stream != "ENVJOBS" ||
		cfg.Delivery.NATS.SubjectPrefix != "env.posting" || cfg.Delivery.NATS.CredsFile != "/tmp/env.creds" ||
		cfg.Delivery.NATS.PublishTimeoutSeconds != 17 {
		t.Fatalf("nats overrides not applied: %+v", cfg.Delivery.NATS)
	}
	if len(cfg.Notifications.AlertCmd) != 2 || cfg.Notifications.AlertCmd[0] != "/bin/false" ||
		cfg.Notifications.AlertCmd[1] != "arg" {
		t.Fatalf("alert_cmd override not applied: %+v", cfg.Notifications.AlertCmd)
	}
	if cfg.Notifications.AnomalyCooldownSeconds != 240 || cfg.Notifications.CountMismatch {
		t.Fatalf("notification policy overrides not applied: %+v", cfg.Notifications)
	}
	if cfg.Health.Addr != "127.0.0.1:9090" {
		t.Fatalf("health.addr override not applied: %q", cfg.Health.Addr)
	}
	if len(cfg.Notifications.Channels) != 1 || cfg.Notifications.Channels[0].Type != "ntfy" ||
		cfg.Notifications.Channels[0].URL != "http://127.0.0.1:9999/topic" ||
		cfg.Notifications.Channels[0].TimeoutSeconds != 7 {
		t.Fatalf("notifications.channels override not applied: %+v", cfg.Notifications.Channels)
	}
	if len(cfg.Sources) != 1 || cfg.Sources[0].ID != "envsrc" || cfg.Sources[0].Type != "rbc" {
		t.Fatalf("sources override not applied: %+v", cfg.Sources)
	}
}

func TestLoadFilterEnvOverride(t *testing.T) {
	base := withFilter(`{"include":[{"field":"title","contains_any":["base"]}]}`)

	t.Run("direct yaml", func(t *testing.T) {
		t.Setenv("JOBS_COLLECTOR_FILTER", "include:\n  - field: title\n    contains_any: [analyst]\nexclude:\n  - field: title\n    contains_any: [manager]\n")
		t.Setenv("JOBS_COLLECTOR_PATHS_STATE_DIR", "/tmp/env-state")
		t.Setenv("JOBS_COLLECTOR_PATHS", "not-a-mapping")
		cfg, err := Load(writeTemp(t, base))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if len(cfg.Filter.Include) != 1 || cfg.Filter.Include[0].Field != FilterFieldTitle ||
			len(cfg.Filter.Include[0].ContainsAny) != 1 || cfg.Filter.Include[0].ContainsAny[0] != "analyst" {
			t.Fatalf("filter include = %+v", cfg.Filter.Include)
		}
		if len(cfg.Filter.Exclude) != 1 || cfg.Filter.Exclude[0].Field != FilterFieldTitle ||
			len(cfg.Filter.Exclude[0].ContainsAny) != 1 || cfg.Filter.Exclude[0].ContainsAny[0] != "manager" {
			t.Fatalf("filter exclude = %+v", cfg.Filter.Exclude)
		}
		if cfg.Paths.StateDir != "/tmp/env-state" || cfg.Paths.InboxDir != "/tmp/jobs-collector-inbox" {
			t.Fatalf("paths recursion broken: %+v", cfg.Paths)
		}
	})

	t.Run("direct json", func(t *testing.T) {
		t.Setenv("JOBS_COLLECTOR_FILTER", `{"include":[{"field":"work_mode","one_of":["hybrid"]}],"exclude":[{"field":"company","contains_any":["rbc"]}]}`)
		cfg, err := Load(writeTemp(t, base))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if len(cfg.Filter.Include) != 1 || cfg.Filter.Include[0].Field != FilterFieldWorkMode ||
			len(cfg.Filter.Include[0].OneOf) != 1 || cfg.Filter.Include[0].OneOf[0] != "hybrid" {
			t.Fatalf("filter include = %+v", cfg.Filter.Include)
		}
		if len(cfg.Filter.Exclude) != 1 || cfg.Filter.Exclude[0].Field != FilterFieldCompany ||
			len(cfg.Filter.Exclude[0].ContainsAny) != 1 || cfg.Filter.Exclude[0].ContainsAny[0] != "rbc" {
			t.Fatalf("filter exclude = %+v", cfg.Filter.Exclude)
		}
	})

	t.Run("file companion", func(t *testing.T) {
		t.Setenv("JOBS_COLLECTOR_FILTER_FILE", writeEnvFile(t,
			"include:\n  - field: location\n    contains_any: [ottawa]\nexclude:\n  - field: title\n    contains_any: [manager]\n"))
		cfg, err := Load(writeTemp(t, base))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if len(cfg.Filter.Include) != 1 || cfg.Filter.Include[0].Field != FilterFieldLocation ||
			len(cfg.Filter.Exclude) != 1 || cfg.Filter.Exclude[0].Field != FilterFieldTitle {
			t.Fatalf("filter = %+v", cfg.Filter)
		}
	})

	for _, tc := range []struct {
		name          string
		value         string
		explicitEmpty bool
		excludeLen    int
	}{
		{name: "empty mapping accepted", value: "{}", explicitEmpty: true},
		{name: "null accepted", value: "null", explicitEmpty: true},
		{name: "empty include accepted", value: "include: []\n", explicitEmpty: true},
		{name: "exclusion only accepted", value: "exclude:\n  - field: title\n    contains_any: [manager]\n", excludeLen: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("JOBS_COLLECTOR_FILTER", tc.value)
			cfg, err := Load(writeTemp(t, base))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.Filter.ExplicitlyEmpty() != tc.explicitEmpty {
				t.Fatalf("ExplicitlyEmpty = %v, want %v", cfg.Filter.ExplicitlyEmpty(), tc.explicitEmpty)
			}
			if len(cfg.Filter.Exclude) != tc.excludeLen {
				t.Fatalf("exclude = %+v, want len %d", cfg.Filter.Exclude, tc.excludeLen)
			}
		})
	}

	for _, tc := range []struct {
		name    string
		value   string
		wantSub string
	}{
		{name: "invalid condition names filter", value: "include:\n  - field: title\n    contains_any: [\"\"]\n", wantSub: "filter.include[0]"},
		{name: "wrong matcher names include path", value: "include:\n  - field: title\n    one_of: [remote]\n", wantSub: "filter.include[0]"},
		{name: "unknown key names variable", value: "include: []\nbogus: 1\n", wantSub: "JOBS_COLLECTOR_FILTER must be a YAML filter mapping"},
		{name: "malformed yaml names variable", value: "include: [", wantSub: "JOBS_COLLECTOR_FILTER must be a YAML filter mapping"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("JOBS_COLLECTOR_FILTER", tc.value)
			_, err := Load(writeTemp(t, base))
			if err == nil {
				t.Fatalf("Load succeeded, want error")
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("error = %q, want substring %q", err, tc.wantSub)
			}
		})
	}
}

func TestLoadEnvValuesParticipateInValidation(t *testing.T) {
	nats := strings.Replace(validConfig, `"mode": "spool"`, `"mode": "nats"`, 1)
	t.Setenv("JOBS_COLLECTOR_DELIVERY_NATS_URL", "nats://127.0.0.1:4222")
	cfg, err := Load(writeTemp(t, nats))
	if err != nil {
		t.Fatalf("Load with nats URL from env: %v", err)
	}
	if cfg.Delivery.Mode != "nats" || cfg.Delivery.NATS.URL != "nats://127.0.0.1:4222" {
		t.Fatalf("unexpected nats config: %+v", cfg.Delivery)
	}
}

func TestLoadEnvNotifications(t *testing.T) {
	t.Run("omitted uses default", func(t *testing.T) {
		cfg, err := Load(writeTemp(t, validConfig))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if len(cfg.Notifications.Channels) != 1 || cfg.Notifications.Channels[0].Type != "ntfy" ||
			cfg.Notifications.Channels[0].URL != DefaultNtfyURL ||
			cfg.Notifications.Channels[0].TimeoutSeconds != DefaultNotificationTimeoutSecs {
			t.Fatalf("default notifications = %+v", cfg.Notifications.Channels)
		}
	})
	t.Run("empty disables", func(t *testing.T) {
		t.Setenv("JOBS_COLLECTOR_NOTIFICATIONS_CHANNELS", "[]")
		cfg, err := Load(writeTemp(t, validConfig))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if len(cfg.Notifications.Channels) != 0 {
			t.Fatalf("notifications = %+v, want disabled", cfg.Notifications.Channels)
		}
	})
	t.Run("unknown field rejected", func(t *testing.T) {
		t.Setenv("JOBS_COLLECTOR_NOTIFICATIONS_CHANNELS", `[{"type":"ntfy","url":"https://ntfy.sh/topic","extra":1}]`)
		_, err := Load(writeTemp(t, validConfig))
		if err == nil || !strings.Contains(err.Error(), "JOBS_COLLECTOR_NOTIFICATIONS_CHANNELS") ||
			!strings.Contains(err.Error(), "unknown field") {
			t.Fatalf("error = %v, want notification unknown-field error", err)
		}
	})
}

func TestLoadEnvEmptyStringOverrides(t *testing.T) {
	t.Setenv("JOBS_COLLECTOR_HEALTH_ADDR", "")
	cfg, err := Load(writeTemp(t, validConfigWithHealth("127.0.0.1:8080")))
	if err != nil {
		t.Fatalf("Load with empty health.addr override: %v", err)
	}
	if cfg.Health.Addr != "" {
		t.Fatalf("Health.Addr = %q, want empty override", cfg.Health.Addr)
	}
}

func TestLoadEnvLeavesDefaultsAndUnsetFields(t *testing.T) {
	t.Setenv("JOBS_COLLECTOR_FAST_INTERVAL_SECONDS", "99")
	t.Setenv("JOBS_COLLECTOR_POLLING_FAST_INTERVAL_SECONDS", "12")
	t.Setenv("JOBS_COLLECTOR_UNRELATED_SETTING", "ignored")
	cfg, err := Load(writeTemp(t, validConfig))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Polling.FastIntervalSeconds != 12 {
		t.Fatalf("Polling.FastIntervalSeconds = %d, want 12", cfg.Polling.FastIntervalSeconds)
	}
	if cfg.Paths.StateDir != "/tmp/jobs-collector-state" || cfg.Paths.InboxDir != "/tmp/jobs-collector-inbox" {
		t.Fatalf("file values unexpectedly changed: %+v", cfg.Paths)
	}
	if cfg.Delivery.NATS.Stream != DefaultNatsStream || cfg.Delivery.Mode != "spool" {
		t.Fatalf("defaults unexpectedly changed: %+v", cfg.Delivery)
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
	t.Setenv("JOBS_COLLECTOR_DELIVERY_NATS_URL_FILE", writeEnvFile(t, "nats://user:pass@127.0.0.1:4222\r\n"))
	t.Setenv("JOBS_COLLECTOR_HEALTH_ADDR_FILE", writeEnvFile(t, "127.0.0.1:9191\n"))
	t.Setenv("JOBS_COLLECTOR_POLLING_FAST_INTERVAL_SECONDS_FILE", writeEnvFile(t, "33\n"))
	t.Setenv("JOBS_COLLECTOR_POLLING_BACKFILL_EMIT_FILE", writeEnvFile(t, "true\n"))
	t.Setenv("JOBS_COLLECTOR_NOTIFICATIONS_CHANNELS_FILE", writeEnvFile(t,
		`[{"type":"ntfy","url":"http://127.0.0.1:9998/secret","timeout_seconds":5}]`+"\n"))
	cfg, err := Load(writeTemp(t, validConfig))
	if err != nil {
		t.Fatalf("Load with *_FILE overrides: %v", err)
	}
	if cfg.Delivery.NATS.URL != "nats://user:pass@127.0.0.1:4222" {
		t.Fatalf("Delivery.NATS.URL = %q, want trimmed file value", cfg.Delivery.NATS.URL)
	}
	if cfg.Health.Addr != "127.0.0.1:9191" {
		t.Fatalf("Health.Addr = %q, want file value", cfg.Health.Addr)
	}
	if cfg.Polling.FastIntervalSeconds != 33 {
		t.Fatalf("Polling.FastIntervalSeconds = %d, want 33", cfg.Polling.FastIntervalSeconds)
	}
	if !cfg.Polling.BackfillEmit {
		t.Fatalf("Polling.BackfillEmit = %v, want true from file", cfg.Polling.BackfillEmit)
	}
	if len(cfg.Notifications.Channels) != 1 || cfg.Notifications.Channels[0].URL != "http://127.0.0.1:9998/secret" ||
		cfg.Notifications.Channels[0].TimeoutSeconds != 5 {
		t.Fatalf("notifications = %+v, want file override", cfg.Notifications.Channels)
	}
}

func TestLoadEnvFileEmptyOverrides(t *testing.T) {
	t.Setenv("JOBS_COLLECTOR_HEALTH_ADDR_FILE", writeEnvFile(t, "\n"))
	cfg, err := Load(writeTemp(t, validConfigWithHealth("127.0.0.1:8080")))
	if err != nil {
		t.Fatalf("Load with empty health.addr file: %v", err)
	}
	if cfg.Health.Addr != "" {
		t.Fatalf("Health.Addr = %q, want empty file override", cfg.Health.Addr)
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
		{name: "missing file", env: "JOBS_COLLECTOR_DELIVERY_NATS_URL_FILE", value: missing, wantErr: "JOBS_COLLECTOR_DELIVERY_NATS_URL_FILE"},
		{name: "empty path", env: "JOBS_COLLECTOR_DELIVERY_NATS_URL_FILE", value: "", wantErr: "must be a non-empty file path"},
		{name: "directory path", env: "JOBS_COLLECTOR_DELIVERY_NATS_URL_FILE", value: t.TempDir(), wantErr: "JOBS_COLLECTOR_DELIVERY_NATS_URL_FILE"},
		{name: "invalid value from file", env: "JOBS_COLLECTOR_POLLING_FAST_INTERVAL_SECONDS_FILE", value: writeEnvFile(t, "abc\n"), wantErr: "JOBS_COLLECTOR_POLLING_FAST_INTERVAL_SECONDS_FILE must be a base-10 integer"},
		{name: "conflicts with direct value", env: "JOBS_COLLECTOR_DELIVERY_NATS_URL_FILE", value: writeEnvFile(t, "nats://127.0.0.1:4222\n"),
			extraEnv: map[string]string{"JOBS_COLLECTOR_DELIVERY_NATS_URL": "nats://127.0.0.1:4222"},
			wantErr:  "JOBS_COLLECTOR_DELIVERY_NATS_URL and JOBS_COLLECTOR_DELIVERY_NATS_URL_FILE are mutually exclusive"},
	}
	for _, tc := range cases {
		assertLoadEnvError(t, tc)
	}
}

func TestLoadRejectsInvalidEnvOverrides(t *testing.T) {
	cases := []envErrorCase{
		{name: "int syntax", env: "JOBS_COLLECTOR_POLLING_FAST_INTERVAL_SECONDS", value: "abc", wantErr: "JOBS_COLLECTOR_POLLING_FAST_INTERVAL_SECONDS must be a base-10 integer"},
		{name: "int range", env: "JOBS_COLLECTOR_HTTP_MAX_RETRIES", value: "999999999999999999999999", wantErr: "JOBS_COLLECTOR_HTTP_MAX_RETRIES must be a base-10 integer"},
		{name: "int64 syntax", env: "JOBS_COLLECTOR_DELIVERY_OUTBOX_MAX_BYTES", value: "lots", wantErr: "JOBS_COLLECTOR_DELIVERY_OUTBOX_MAX_BYTES must be a base-10 integer"},
		{name: "bool syntax", env: "JOBS_COLLECTOR_POLLING_BACKFILL_EMIT", value: "maybe", wantErr: "JOBS_COLLECTOR_POLLING_BACKFILL_EMIT must be a boolean"},
		{name: "hook cmd not json", env: "JOBS_COLLECTOR_DELIVERY_HOOK_CMD", value: "[/bin/true]", wantErr: "JOBS_COLLECTOR_DELIVERY_HOOK_CMD must be a JSON array of strings"},
		{name: "hook cmd wrong element", env: "JOBS_COLLECTOR_DELIVERY_HOOK_CMD", value: `[1]`, wantErr: "JOBS_COLLECTOR_DELIVERY_HOOK_CMD must be a JSON array of strings"},
		{name: "alert cmd trailing data", env: "JOBS_COLLECTOR_NOTIFICATIONS_ALERT_CMD", value: `["/bin/true"] []`, wantErr: "unexpected trailing data"},
		{name: "sources not array", env: "JOBS_COLLECTOR_SOURCES", value: `{"id":"rbc"}`, wantErr: "JOBS_COLLECTOR_SOURCES must be a JSON array"},
		{name: "sources unknown field", env: "JOBS_COLLECTOR_SOURCES", value: `[{"id":"rbc","type":"rbc","options":{},"extra":1}]`, wantErr: "JOBS_COLLECTOR_SOURCES must be a JSON array"},
		{name: "sources invalid after override", env: "JOBS_COLLECTOR_SOURCES", value: `[]`, wantErr: "sources must contain at least one source"},
		{name: "notifications not array", env: "JOBS_COLLECTOR_NOTIFICATIONS_CHANNELS", value: `{"type":"ntfy"}`, wantErr: "JOBS_COLLECTOR_NOTIFICATIONS_CHANNELS must be a JSON array"},
		{name: "health addr invalid after override", env: "JOBS_COLLECTOR_HEALTH_ADDR", value: "not-an-address", wantErr: "health.addr must be a TCP host:port address"},
		{name: "fast interval zero after override", env: "JOBS_COLLECTOR_POLLING_FAST_INTERVAL_SECONDS", value: "0", wantErr: "polling.fast_interval_seconds must be >= 1"},
		{name: "delivery mode nats without url", env: "JOBS_COLLECTOR_DELIVERY_MODE", value: "nats", wantErr: "delivery.nats.url must be non-empty"},
	}
	for _, tc := range cases {
		assertLoadEnvError(t, tc)
	}
}
