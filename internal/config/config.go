package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
)

var sourceIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// SourceConfig selects one configured source adapter instance.
type SourceConfig struct {
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	Options json.RawMessage `json:"options"`
}

// Config is the daemon configuration loaded from JSON. Unknown fields are
// rejected.
type Config struct {
	StateDir              string         `json:"state_dir"`
	InboxDir              string         `json:"inbox_dir"`
	UserAgent             string         `json:"user_agent"`
	FastIntervalSeconds   int            `json:"fast_interval_seconds"`
	FullIntervalSeconds   int            `json:"full_interval_seconds"`
	RequestTimeoutSeconds int            `json:"request_timeout_seconds"`
	MaxRetries            int            `json:"max_retries"`
	DetailMinIntervalMS   int            `json:"detail_min_interval_ms"`
	BackfillEmit          bool           `json:"backfill_emit"`
	DetailRetryBatch      int            `json:"detail_retry_batch"`
	SummonTimeoutSeconds  int            `json:"summon_timeout_seconds"`
	SummonCmd             []string       `json:"summon_cmd"`
	AlertCmd              []string       `json:"alert_cmd"`
	HealthAddr            string         `json:"health_addr"`
	Sources               []SourceConfig `json:"sources"`
}

// Load reads and validates a JSON config file.
func Load(path string) (Config, error) {
	var cfg Config
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("config: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return cfg, errors.New("config: unexpected trailing data")
		}
		return cfg, fmt.Errorf("config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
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
	if cfg.DetailRetryBatch < 0 {
		return errors.New("config: detail_retry_batch must be >= 0")
	}
	if cfg.SummonTimeoutSeconds < 1 {
		return errors.New("config: summon_timeout_seconds must be >= 1")
	}
	if len(cfg.SummonCmd) == 0 || cfg.SummonCmd[0] == "" {
		return errors.New("config: summon_cmd must be a non-empty argv")
	}
	if len(cfg.AlertCmd) > 0 && cfg.AlertCmd[0] == "" {
		return errors.New("config: alert_cmd argv[0] must be non-empty")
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
