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

	"jobscollector/internal/proximity"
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

// PathsConfig selects the writable runtime paths: durable state (including
// the pending-delivery outbox) and the local event spool directory.
type PathsConfig struct {
	StateDir string `json:"state_dir"`
	SpoolDir string `json:"spool_dir"`
}

// PollingConfig controls source polling cadence.
type PollingConfig struct {
	FastIntervalSeconds int  `json:"fast_interval_seconds"`
	FullIntervalSeconds int  `json:"full_interval_seconds"`
	BackfillEmit        bool `json:"backfill_emit"`
}

// HTTPConfig controls outbound HTTP behavior shared by adapters.
type HTTPConfig struct {
	UserAgent             string `json:"user_agent"`
	RequestTimeoutSeconds int    `json:"request_timeout_seconds"`
	MaxRetries            int    `json:"max_retries"`
	DetailMinIntervalMS   int    `json:"detail_min_interval_ms"`
}

// OutboxConfig bounds pending_delivery records and payload bytes in state.json.
type OutboxConfig struct {
	MaxEvents int   `json:"max_events"`
	MaxBytes  int64 `json:"max_bytes"`
}

// HookConfig configures the optional delivery hook command.
type HookConfig struct {
	TimeoutSeconds int      `json:"timeout_seconds"`
	Cmd            []string `json:"cmd"`
}

// NATSConfig configures the optional NATS JetStream delivery sink.
type NATSConfig struct {
	URL                   string `json:"url"`
	Stream                string `json:"stream"`
	SubjectPrefix         string `json:"subject_prefix"`
	CredsFile             string `json:"creds_file"`
	PublishTimeoutSeconds int    `json:"publish_timeout_seconds"`
}

// DeliveryConfig controls event delivery, outbox limits, hook execution, and
// the optional NATS sink.
type DeliveryConfig struct {
	Mode                  string       `json:"mode"`
	MaxAgeSeconds         int          `json:"max_age_seconds"`
	EventRetentionSeconds int          `json:"event_retention_seconds"`
	Outbox                OutboxConfig `json:"outbox"`
	Hook                  HookConfig   `json:"hook"`
	NATS                  NATSConfig   `json:"nats"`
}

// NotificationsConfig configures best-effort notification channels and anomaly
// alerting.
type NotificationsConfig struct {
	AlertCmd               []string             `json:"alert_cmd"`
	AnomalyCooldownSeconds int                  `json:"anomaly_cooldown_seconds"`
	CountMismatch          bool                 `json:"count_mismatch"`
	Channels               []NotificationConfig `json:"channels"`
}

// HealthConfig configures the optional /health listener.
type HealthConfig struct {
	Addr string `json:"addr"`
}

// Config is the daemon configuration loaded from strict YAML or JSON. Unknown
// fields are rejected.
type Config struct {
	Paths                PathsConfig         `json:"paths"`
	Home                 proximity.Settings  `json:"home"`
	Polling              PollingConfig       `json:"polling"`
	HTTP                 HTTPConfig          `json:"http"`
	Delivery             DeliveryConfig      `json:"delivery"`
	Notifications        NotificationsConfig `json:"notifications"`
	Health               HealthConfig        `json:"health"`
	Filter               FilterConfig        `json:"filter"`
	FilterFile           string              `json:"filter_file"`
	Sources              []SourceConfig      `json:"sources"`
	filterFileLoaded     bool
	filterFileDiscovered bool
	configDir            string
}

// FilterFileDiscovered reports whether FilterFile was found automatically at
// the config directory's default filter.yaml/filter.yml location.
func (cfg Config) FilterFileDiscovered() bool {
	return cfg.filterFileDiscovered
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
	cfg.configDir = filepath.Dir(path)
	if err := applyEnvOverrides(&cfg); err != nil {
		return cfg, err
	}
	cfg.applyDefaults()
	if err := cfg.discoverFilterFile(); err != nil {
		return cfg, err
	}
	if err := cfg.hydrateFilterFile(); err != nil {
		return cfg, err
	}
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// discoverFilterFile looks for a default standalone filter next to the main
// config when no filter setting was supplied. It only runs at startup; later
// pickup of edits depends on the discovered path being hot-reloaded.
func (cfg *Config) discoverFilterFile() error {
	if cfg.FilterFile != "" || cfg.Filter.configured() || cfg.filterFileLoaded || cfg.configDir == "" {
		return nil
	}
	yamlPath := filepath.Join(cfg.configDir, "filter.yaml")
	ymlPath := filepath.Join(cfg.configDir, "filter.yml")
	yamlFound, err := defaultFilterFileExists(yamlPath)
	if err != nil {
		return err
	}
	ymlFound, err := defaultFilterFileExists(ymlPath)
	if err != nil {
		return err
	}
	switch {
	case yamlFound && ymlFound:
		return fmt.Errorf("config: both %s and %s exist in the config directory; remove one or set filter_file explicitly", yamlPath, ymlPath)
	case yamlFound:
		cfg.FilterFile = yamlPath
		cfg.filterFileDiscovered = true
	case ymlFound:
		cfg.FilterFile = ymlPath
		cfg.filterFileDiscovered = true
	}
	return nil
}

func defaultFilterFileExists(path string) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("config: discover default filter file %q: %w", path, err)
	}
	if info.IsDir() {
		return false, fmt.Errorf("config: default filter file %q is a directory", path)
	}
	return true, nil
}

// hydrateFilterFile loads a configured standalone filter file once so startup
// validates the same schema and conditions as an inline filter block.
func (cfg *Config) hydrateFilterFile() error {
	if cfg.FilterFile == "" {
		return nil
	}
	if strings.TrimSpace(cfg.FilterFile) == "" {
		return errors.New("config: filter_file must be a non-empty path")
	}
	if cfg.filterFileLoaded {
		return nil
	}
	if cfg.Filter.configured() {
		return errors.New("config: filter and filter_file are mutually exclusive")
	}
	loaded, err := LoadFilterFile(cfg.FilterFile)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	cfg.Filter = loaded
	cfg.filterFileLoaded = true
	return nil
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
	if cfg.Delivery.Mode == "" {
		cfg.Delivery.Mode = DefaultDeliveryMode
	}
	if cfg.Delivery.MaxAgeSeconds == 0 {
		cfg.Delivery.MaxAgeSeconds = DefaultDeliveryMaxAgeSeconds
	}
	if cfg.Delivery.Outbox.MaxEvents == 0 {
		cfg.Delivery.Outbox.MaxEvents = DefaultOutboxMaxEvents
	}
	if cfg.Delivery.Outbox.MaxBytes == 0 {
		cfg.Delivery.Outbox.MaxBytes = DefaultOutboxMaxBytes
	}
	if cfg.Delivery.EventRetentionSeconds == 0 {
		cfg.Delivery.EventRetentionSeconds = DefaultEventRetentionSeconds
	}
	if cfg.Delivery.Hook.TimeoutSeconds == 0 {
		cfg.Delivery.Hook.TimeoutSeconds = DefaultHookTimeoutSeconds
	}
	if cfg.Delivery.NATS.Stream == "" {
		cfg.Delivery.NATS.Stream = DefaultNatsStream
	}
	if cfg.Delivery.NATS.SubjectPrefix == "" {
		cfg.Delivery.NATS.SubjectPrefix = DefaultNatsSubjectPrefix
	}
	if cfg.Delivery.NATS.PublishTimeoutSeconds == 0 {
		cfg.Delivery.NATS.PublishTimeoutSeconds = DefaultNatsPublishTimeoutSecs
	}
	if cfg.Notifications.Channels == nil {
		cfg.Notifications.Channels = []NotificationConfig{{Type: "ntfy"}}
	}
	if cfg.Notifications.AnomalyCooldownSeconds == 0 {
		cfg.Notifications.AnomalyCooldownSeconds = DefaultNotifyAnomalyCooldown
	}
	for i := range cfg.Notifications.Channels {
		n := &cfg.Notifications.Channels[i]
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
	if cfg.Paths.StateDir == "" {
		return errors.New("config: paths.state_dir must be non-empty")
	}
	if cfg.Paths.SpoolDir == "" {
		return errors.New("config: paths.spool_dir must be non-empty")
	}
	if cfg.HTTP.UserAgent == "" {
		return errors.New("config: http.user_agent must be non-empty")
	}
	if cfg.Polling.FastIntervalSeconds < 1 {
		return errors.New("config: polling.fast_interval_seconds must be >= 1")
	}
	if cfg.Polling.FullIntervalSeconds < 60 {
		return errors.New("config: polling.full_interval_seconds must be >= 60")
	}
	if cfg.HTTP.RequestTimeoutSeconds < 1 {
		return errors.New("config: http.request_timeout_seconds must be >= 1")
	}
	if cfg.HTTP.MaxRetries < 0 {
		return errors.New("config: http.max_retries must be >= 0")
	}
	if cfg.HTTP.DetailMinIntervalMS < 0 {
		return errors.New("config: http.detail_min_interval_ms must be >= 0")
	}
	if cfg.Delivery.Mode != "spool" && cfg.Delivery.Mode != "nats" {
		return errors.New(`config: delivery.mode must be "spool" or "nats"`)
	}
	if cfg.Delivery.MaxAgeSeconds < 1 {
		return errors.New("config: delivery.max_age_seconds must be >= 1")
	}
	if cfg.Delivery.Outbox.MaxEvents < 1 {
		return errors.New("config: delivery.outbox.max_events must be >= 1")
	}
	if cfg.Delivery.Outbox.MaxBytes < 1 {
		return errors.New("config: delivery.outbox.max_bytes must be >= 1")
	}
	if cfg.Delivery.EventRetentionSeconds < 1 {
		return errors.New("config: delivery.event_retention_seconds must be >= 1")
	}
	if cfg.Delivery.Hook.TimeoutSeconds < 1 {
		return errors.New("config: delivery.hook.timeout_seconds must be >= 1")
	}
	if len(cfg.Delivery.Hook.Cmd) > 0 && cfg.Delivery.Hook.Cmd[0] == "" {
		return errors.New("config: delivery.hook.cmd argv[0] must be non-empty")
	}
	if len(cfg.Notifications.AlertCmd) > 0 && cfg.Notifications.AlertCmd[0] == "" {
		return errors.New("config: notifications.alert_cmd argv[0] must be non-empty")
	}
	if cfg.Delivery.NATS.SubjectPrefix == "" || !natsPrefixRE.MatchString(cfg.Delivery.NATS.SubjectPrefix) {
		return errors.New("config: delivery.nats.subject_prefix must be a dot-separated identifier prefix")
	}
	if cfg.Delivery.Mode == "nats" {
		if strings.TrimSpace(cfg.Delivery.NATS.URL) == "" {
			return errors.New("config: delivery.nats.url must be non-empty when delivery.mode is nats")
		}
		if err := validateNatsURLs(cfg.Delivery.NATS.URL); err != nil {
			return err
		}
		if strings.TrimSpace(cfg.Delivery.NATS.Stream) == "" {
			return errors.New("config: delivery.nats.stream must be non-empty")
		}
		if len(cfg.Delivery.Hook.Cmd) > 0 {
			return errors.New("config: delivery.hook.cmd must be empty when delivery.mode is nats")
		}
	}
	if cfg.Delivery.NATS.PublishTimeoutSeconds < 1 {
		return errors.New("config: delivery.nats.publish_timeout_seconds must be >= 1")
	}
	if cfg.Notifications.AnomalyCooldownSeconds < 1 {
		return errors.New("config: notifications.anomaly_cooldown_seconds must be >= 1")
	}
	for i, n := range cfg.Notifications.Channels {
		if n.Type != "ntfy" {
			return fmt.Errorf("config: notifications.channels[%d].type %q is not supported", i, n.Type)
		}
		if n.TimeoutSeconds < 1 {
			return fmt.Errorf("config: notifications.channels[%d].timeout_seconds must be >= 1", i)
		}
		if err := validateNotificationURL(n.URL); err != nil {
			return fmt.Errorf("config: notifications.channels[%d].url: %w", i, err)
		}
	}
	if cfg.Health.Addr != "" {
		_, port, err := net.SplitHostPort(cfg.Health.Addr)
		if err != nil {
			return errors.New("config: health.addr must be a TCP host:port address")
		}
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return errors.New("config: health.addr must be a TCP host:port address")
		}
	}
	if cfg.FilterFile != "" && strings.TrimSpace(cfg.FilterFile) == "" {
		return errors.New("config: filter_file must be a non-empty path")
	}
	if cfg.FilterFile != "" && !cfg.filterFileLoaded && cfg.Filter.configured() {
		return errors.New("config: filter and filter_file are mutually exclusive")
	}
	if err := cfg.Filter.validate(); err != nil {
		return err
	}
	if _, err := proximity.NewHome(cfg.Home); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if cfg.Home == (proximity.Settings{}) && cfg.Filter.UsesDistance() {
		return errors.New(`config: filter field "distance" requires home`)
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
			return errors.New("config: delivery.nats.url contains an empty server URL")
		}
		u, err := url.Parse(server)
		if err != nil {
			return errors.New("config: delivery.nats.url is not a valid URL")
		}
		switch strings.ToLower(u.Scheme) {
		case "nats", "tls":
		default:
			return errors.New("config: delivery.nats.url must use nats:// or tls:// scheme")
		}
		if u.Hostname() == "" {
			return errors.New("config: delivery.nats.url must include a host")
		}
		if port := u.Port(); port != "" {
			n, err := strconv.ParseUint(port, 10, 16)
			if err != nil || n == 0 {
				return errors.New("config: delivery.nats.url contains an invalid port")
			}
		}
	}
	return nil
}
