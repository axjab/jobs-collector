package registry

import (
	"encoding/json"
	"strings"
	"testing"

	"jobscollector/internal/config"
)

func baseConfig(sources ...config.SourceConfig) config.Config {
	return config.Config{
		Paths: config.PathsConfig{
			StateDir: "/tmp/jobs-collector-state",
			SpoolDir: "/tmp/jobs-collector-spool",
		},
		Polling: config.PollingConfig{
			FastIntervalSeconds: 45,
			FullIntervalSeconds: 3600,
		},
		HTTP: config.HTTPConfig{
			UserAgent:             "TestAgent/1.0",
			RequestTimeoutSeconds: 20,
			MaxRetries:            3,
			DetailMinIntervalMS:   1000,
		},
		Delivery: config.DeliveryConfig{
			Mode:                  config.DefaultDeliveryMode,
			MaxAgeSeconds:         config.DefaultDeliveryMaxAgeSeconds,
			EventRetentionSeconds: config.DefaultEventRetentionSeconds,
			Outbox: config.OutboxConfig{
				MaxEvents: config.DefaultOutboxMaxEvents,
				MaxBytes:  config.DefaultOutboxMaxBytes,
			},
			Hook: config.HookConfig{
				TimeoutSeconds: config.DefaultHookTimeoutSeconds,
			},
			NATS: config.NATSConfig{
				Stream:                config.DefaultNatsStream,
				SubjectPrefix:         config.DefaultNatsSubjectPrefix,
				PublishTimeoutSeconds: config.DefaultNatsPublishTimeoutSecs,
			},
		},
		Sources: sources,
	}
}

func rbcSource(t *testing.T, options string) config.SourceConfig {
	t.Helper()
	if !json.Valid([]byte(options)) {
		t.Fatalf("test options are invalid JSON: %s", options)
	}
	return config.SourceConfig{ID: "rbc", Type: "rbc", Options: json.RawMessage(options)}
}

func TestBuildValidRBC(t *testing.T) {
	src := rbcSource(t, `{"base_url":"https://jobs.rbc.com","slices":[{"name":"ottawa","selected_fields":{"city":["OTTAWA"]}}]}`)
	providers, err := Build(baseConfig(src))
	if err != nil {
		t.Fatalf("Build valid rbc source: %v", err)
	}
	if len(providers) != 1 {
		t.Fatalf("providers = %d, want 1", len(providers))
	}
	if p, ok := providers["rbc"]; !ok || p == nil {
		t.Fatalf("missing rbc provider: %v", providers)
	}
}

func scotiabankSource(t *testing.T, options string) config.SourceConfig {
	t.Helper()
	if !json.Valid([]byte(options)) {
		t.Fatalf("test options are invalid JSON: %s", options)
	}
	return config.SourceConfig{ID: "scotiabank", Type: "scotiabank", Options: json.RawMessage(options)}
}

func TestBuildValidScotiabank(t *testing.T) {
	src := scotiabankSource(t, `{"base_url":"https://jobs.scotiabank.com"}`)
	providers, err := Build(baseConfig(src))
	if err != nil {
		t.Fatalf("Build valid scotiabank source: %v", err)
	}
	if len(providers) != 1 {
		t.Fatalf("providers = %d, want 1", len(providers))
	}
	if p, ok := providers["scotiabank"]; !ok || p == nil {
		t.Fatalf("missing scotiabank provider: %v", providers)
	}
}

func TestBuildMalformedScotiabankOptions(t *testing.T) {
	cases := []struct {
		name    string
		options string
		wantSub string
	}{
		{"unknown field", `{"base_url":"https://jobs.scotiabank.com","mystery":1}`, "unknown field"},
		{"empty base_url", `{"base_url":""}`, "base_url"},
		{"trailing slash", `{"base_url":"https://jobs.scotiabank.com/"}`, "trailing slash"},
		{"trailing json", `{"base_url":"https://jobs.scotiabank.com"} {}`, "trailing"},
		{"non-absolute", `{"base_url":"jobs.scotiabank.com"}`, "absolute"},
		{"query", `{"base_url":"https://jobs.scotiabank.com?x=1"}`, "query"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := config.SourceConfig{ID: "scotiabank", Type: "scotiabank", Options: json.RawMessage(tc.options)}
			_, err := Build(baseConfig(src))
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if !strings.Contains(err.Error(), `source "scotiabank"`) || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("error = %q, want source prefix and %q", err, tc.wantSub)
			}
		})
	}
}

func TestBuildUnknownType(t *testing.T) {
	src := config.SourceConfig{ID: "bad", Type: "unknown", Options: json.RawMessage(`{}`)}
	_, err := Build(baseConfig(src))
	if err == nil {
		t.Fatal("expected unknown source type error")
	}
	want := `source "bad": unknown source type "unknown"`
	if err.Error() != want {
		t.Fatalf("error = %q, want %q", err.Error(), want)
	}
}

func TestBuildMalformedRBCOptions(t *testing.T) {
	cases := []struct {
		name    string
		options string
		wantSub string
	}{
		{"unknown field", `{"base_url":"https://jobs.rbc.com","mystery":1}`, "unknown field"},
		{"empty base_url", `{"base_url":"","slices":[]}`, "base_url"},
		{"trailing slash", `{"base_url":"https://jobs.rbc.com/","slices":[]}`, "trailing slash"},
		{"duplicate slice", `{"base_url":"https://jobs.rbc.com","slices":[{"name":"a","keywords":"x"},{"name":"a","keywords":"y"}]}`, "duplicate slice"},
		{"empty slice name", `{"base_url":"https://jobs.rbc.com","slices":[{"name":"","keywords":"x"}]}`, "name"},
		{"slice no selector", `{"base_url":"https://jobs.rbc.com","slices":[{"name":"a","keywords":""}]}`, "requires"},
		{"slice empty selected fields", `{"base_url":"https://jobs.rbc.com","slices":[{"name":"a","selected_fields":{"city":[]}}]}`, "requires"},
		{"trailing json", `{"base_url":"https://jobs.rbc.com","slices":[]} {}`, "trailing"},
		{"null options", `null`, "base_url"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := config.SourceConfig{ID: "rbc", Type: "rbc", Options: json.RawMessage(tc.options)}
			_, err := Build(baseConfig(src))
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if !strings.Contains(err.Error(), `source "rbc"`) || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("error = %q, want source prefix and %q", err, tc.wantSub)
			}
		})
	}
}
