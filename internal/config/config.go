package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var sourceIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
var natsPrefixRE = regexp.MustCompile(`^[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+)*$`)

const (
	DefaultDeliveryMode            = "spool"
	DefaultDeliveryMaxAgeSeconds   = 86400
	DefaultOutboxMaxEvents         = 1000
	DefaultOutboxMaxBytes          = int64(64 * 1024 * 1024)
	DefaultEventRetentionSeconds   = 604800
	DefaultHookTimeoutSeconds      = 60
	DefaultNatsStream              = "JOBS"
	DefaultNatsSubjectPrefix       = "jobs.posting"
	DefaultNatsPublishTimeoutSecs  = 5
	DefaultNtfySlug                = "jobs-alert"
	DefaultNtfyURL                 = "https://ntfy.sh/" + DefaultNtfySlug
	DefaultNotificationTimeoutSecs = 10
	DefaultNotifyAnomalyCooldown   = 3600
)

// NotificationConfig selects one notification channel. Only type "ntfy" is
// implemented in this iteration; url defaults to the public default ntfy topic.
type NotificationConfig struct {
	Type           string `json:"type"`
	URL            string `json:"url"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

// SourceConfig selects one configured source adapter instance.
type SourceConfig struct {
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	Options json.RawMessage `json:"options"`
}

// Config is the daemon configuration loaded from strict YAML or JSON. Unknown
// fields are rejected.
type Config struct {
	StateDir                     string               `json:"state_dir"`
	InboxDir                     string               `json:"inbox_dir"`
	UserAgent                    string               `json:"user_agent"`
	FastIntervalSeconds          int                  `json:"fast_interval_seconds"`
	FullIntervalSeconds          int                  `json:"full_interval_seconds"`
	RequestTimeoutSeconds        int                  `json:"request_timeout_seconds"`
	MaxRetries                   int                  `json:"max_retries"`
	DetailMinIntervalMS          int                  `json:"detail_min_interval_ms"`
	BackfillEmit                 bool                 `json:"backfill_emit"`
	DeliveryMode                 string               `json:"delivery_mode"`
	DeliveryMaxAgeSeconds        int                  `json:"delivery_max_age_seconds"`
	OutboxMaxEvents              int                  `json:"outbox_max_events"`
	OutboxMaxBytes               int64                `json:"outbox_max_bytes"`
	EventRetentionSeconds        int                  `json:"event_retention_seconds"`
	HookTimeoutSeconds           int                  `json:"hook_timeout_seconds"`
	HookCmd                      []string             `json:"hook_cmd"`
	NatsURL                      string               `json:"nats_url"`
	NatsStream                   string               `json:"nats_stream"`
	NatsSubjectPrefix            string               `json:"nats_subject_prefix"`
	NatsCredsFile                string               `json:"nats_creds_file"`
	NatsPublishTimeoutSeconds    int                  `json:"nats_publish_timeout_seconds"`
	AlertCmd                     []string             `json:"alert_cmd"`
	HealthAddr                   string               `json:"health_addr"`
	Notifications                []NotificationConfig `json:"notifications"`
	NotifyAnomalyCooldownSeconds int                  `json:"notify_anomaly_cooldown_seconds"`
	NotifyCountMismatch          bool                 `json:"notify_count_mismatch"`
	Sources                      []SourceConfig       `json:"sources"`
}

// Load reads a strict YAML or JSON config file, applies JOBS_COLLECTOR_*
// environment overrides, applies defaults, and validates the resulting config.
// The file format is selected by case-sensitive lowercase extension: .yaml and
// .yml decode as YAML, .json decodes as JSON, and any other extension
// (including uppercase) is rejected.
func Load(path string) (Config, error) {
	var cfg Config
	ext := filepath.Ext(path)
	var decodeErr error
	switch ext {
	case ".json":
	case ".yaml", ".yml":
	default:
		return cfg, fmt.Errorf("config: unsupported config file extension %q (want .json, .yaml, or .yml)", ext)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	if ext == ".json" {
		decodeErr = decodeStrictJSON(bytes.NewReader(data), &cfg)
	} else {
		decodeErr = decodeStrictYAML(data, &cfg)
	}
	if decodeErr != nil {
		return cfg, fmt.Errorf("config: %w", decodeErr)
	}
	if err := applyEnvOverrides(&cfg); err != nil {
		return cfg, err
	}
	cfg.applyDefaults()
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func decodeStrictJSON(r io.Reader, out any) error {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("unexpected trailing data")
		}
		return err
	}
	return nil
}

func (cfg *Config) applyDefaults() {
	if cfg.DeliveryMode == "" {
		cfg.DeliveryMode = DefaultDeliveryMode
	}
	if cfg.DeliveryMaxAgeSeconds == 0 {
		cfg.DeliveryMaxAgeSeconds = DefaultDeliveryMaxAgeSeconds
	}
	if cfg.OutboxMaxEvents == 0 {
		cfg.OutboxMaxEvents = DefaultOutboxMaxEvents
	}
	if cfg.OutboxMaxBytes == 0 {
		cfg.OutboxMaxBytes = DefaultOutboxMaxBytes
	}
	if cfg.EventRetentionSeconds == 0 {
		cfg.EventRetentionSeconds = DefaultEventRetentionSeconds
	}
	if cfg.HookTimeoutSeconds == 0 {
		cfg.HookTimeoutSeconds = DefaultHookTimeoutSeconds
	}
	if cfg.NatsStream == "" {
		cfg.NatsStream = DefaultNatsStream
	}
	if cfg.NatsSubjectPrefix == "" {
		cfg.NatsSubjectPrefix = DefaultNatsSubjectPrefix
	}
	if cfg.NatsPublishTimeoutSeconds == 0 {
		cfg.NatsPublishTimeoutSeconds = DefaultNatsPublishTimeoutSecs
	}
	if cfg.Notifications == nil {
		cfg.Notifications = []NotificationConfig{{Type: "ntfy"}}
	}
	if cfg.NotifyAnomalyCooldownSeconds == 0 {
		cfg.NotifyAnomalyCooldownSeconds = DefaultNotifyAnomalyCooldown
	}
	for i := range cfg.Notifications {
		n := &cfg.Notifications[i]
		if n.Type == "" {
			n.Type = "ntfy"
		}
		if n.Type == "ntfy" && strings.TrimSpace(n.URL) == "" {
			n.URL = DefaultNtfyURL
		}
		if n.TimeoutSeconds == 0 {
			n.TimeoutSeconds = DefaultNotificationTimeoutSecs
		}
	}
}

// Validate checks all config constraints.
func (cfg Config) Validate() error {
	if cfg.StateDir == "" {
		return errors.New("config: state_dir must be non-empty")
	}
	if cfg.InboxDir == "" {
		return errors.New("config: inbox_dir must be non-empty")
	}
	if cfg.UserAgent == "" {
		return errors.New("config: user_agent must be non-empty")
	}
	if cfg.FastIntervalSeconds < 1 {
		return errors.New("config: fast_interval_seconds must be >= 1")
	}
	if cfg.FullIntervalSeconds < 60 {
		return errors.New("config: full_interval_seconds must be >= 60")
	}
	if cfg.RequestTimeoutSeconds < 1 {
		return errors.New("config: request_timeout_seconds must be >= 1")
	}
	if cfg.MaxRetries < 0 {
		return errors.New("config: max_retries must be >= 0")
	}
	if cfg.DetailMinIntervalMS < 0 {
		return errors.New("config: detail_min_interval_ms must be >= 0")
	}
	if cfg.DeliveryMode != "spool" && cfg.DeliveryMode != "nats" {
		return errors.New(`config: delivery_mode must be "spool" or "nats"`)
	}
	if cfg.DeliveryMaxAgeSeconds < 1 {
		return errors.New("config: delivery_max_age_seconds must be >= 1")
	}
	if cfg.OutboxMaxEvents < 1 {
		return errors.New("config: outbox_max_events must be >= 1")
	}
	if cfg.OutboxMaxBytes < 1 {
		return errors.New("config: outbox_max_bytes must be >= 1")
	}
	if cfg.EventRetentionSeconds < 1 {
		return errors.New("config: event_retention_seconds must be >= 1")
	}
	if cfg.HookTimeoutSeconds < 1 {
		return errors.New("config: hook_timeout_seconds must be >= 1")
	}
	if len(cfg.HookCmd) > 0 && cfg.HookCmd[0] == "" {
		return errors.New("config: hook_cmd argv[0] must be non-empty")
	}
	if len(cfg.AlertCmd) > 0 && cfg.AlertCmd[0] == "" {
		return errors.New("config: alert_cmd argv[0] must be non-empty")
	}
	if cfg.NatsSubjectPrefix == "" || !natsPrefixRE.MatchString(cfg.NatsSubjectPrefix) {
		return errors.New("config: nats_subject_prefix must be a dot-separated identifier prefix")
	}
	if cfg.DeliveryMode == "nats" {
		if strings.TrimSpace(cfg.NatsURL) == "" {
			return errors.New("config: nats_url must be non-empty when delivery_mode is nats")
		}
		if err := validateNatsURLs(cfg.NatsURL); err != nil {
			return err
		}
		if strings.TrimSpace(cfg.NatsStream) == "" {
			return errors.New("config: nats_stream must be non-empty")
		}
		if len(cfg.HookCmd) > 0 {
			return errors.New("config: hook_cmd must be empty when delivery_mode is nats")
		}
	}
	if cfg.NatsPublishTimeoutSeconds < 1 {
		return errors.New("config: nats_publish_timeout_seconds must be >= 1")
	}
	if cfg.NotifyAnomalyCooldownSeconds < 1 {
		return errors.New("config: notify_anomaly_cooldown_seconds must be >= 1")
	}
	for i, n := range cfg.Notifications {
		if n.Type != "ntfy" {
			return fmt.Errorf("config: notifications[%d].type %q is not supported", i, n.Type)
		}
		if n.TimeoutSeconds < 1 {
			return fmt.Errorf("config: notifications[%d].timeout_seconds must be >= 1", i)
		}
		if err := validateNotificationURL(n.URL); err != nil {
			return fmt.Errorf("config: notifications[%d].url: %w", i, err)
		}
	}
	if cfg.HealthAddr != "" {
		_, port, err := net.SplitHostPort(cfg.HealthAddr)
		if err != nil {
			return errors.New("config: health_addr must be a TCP host:port address")
		}
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return errors.New("config: health_addr must be a TCP host:port address")
		}
	}
	if len(cfg.Sources) == 0 {
		return errors.New("config: sources must contain at least one source")
	}
	ids := make(map[string]struct{}, len(cfg.Sources))
	for i, sc := range cfg.Sources {
		if !sourceIDRE.MatchString(sc.ID) {
			return fmt.Errorf("config: sources[%d].id must match ^[a-z0-9][a-z0-9_-]*$", i)
		}
		if _, dup := ids[sc.ID]; dup {
			return fmt.Errorf("config: duplicate source id %q", sc.ID)
		}
		ids[sc.ID] = struct{}{}
		if strings.TrimSpace(sc.Type) == "" {
			return fmt.Errorf("config: sources[%d].type must be non-empty", i)
		}
		raw := bytes.TrimSpace(sc.Options)
		if len(raw) == 0 {
			return fmt.Errorf("config: sources[%d].options must be a non-null JSON object", i)
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
			return fmt.Errorf("config: sources[%d].options must be a non-null JSON object", i)
		}
	}
	return nil
}

func validateNotificationURL(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return errors.New("must be non-empty")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("is not a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("must use http:// or https://")
	}
	if u.Hostname() == "" {
		return errors.New("must include a host")
	}
	return nil
}

func validateNatsURLs(raw string) error {
	for _, part := range strings.Split(raw, ",") {
		server := strings.TrimSpace(part)
		if server == "" {
			return errors.New("config: nats_url contains an empty server URL")
		}
		u, err := url.Parse(server)
		if err != nil {
			return errors.New("config: nats_url is not a valid URL")
		}
		switch strings.ToLower(u.Scheme) {
		case "nats", "tls":
		default:
			return errors.New("config: nats_url must use nats:// or tls:// scheme")
		}
		if u.Hostname() == "" {
			return errors.New("config: nats_url must include a host")
		}
		if port := u.Port(); port != "" {
			n, err := strconv.ParseUint(port, 10, 16)
			if err != nil || n == 0 {
				return errors.New("config: nats_url contains an invalid port")
			}
		}
	}
	return nil
}
