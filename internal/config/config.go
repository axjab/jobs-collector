package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// Slice is a configured widgets priority slice.
type Slice struct {
	Name           string              `json:"name"`
	Keywords       string              `json:"keywords"`
	SelectedFields map[string][]string `json:"selected_fields"`
}

// Config is the daemon configuration loaded from JSON. Unknown fields are
// rejected.
type Config struct {
	StateDir              string   `json:"state_dir"`
	InboxDir              string   `json:"inbox_dir"`
	BaseURL               string   `json:"base_url"`
	UserAgent             string   `json:"user_agent"`
	FastIntervalSeconds   int      `json:"fast_interval_seconds"`
	FullIntervalSeconds   int      `json:"full_interval_seconds"`
	RequestTimeoutSeconds int      `json:"request_timeout_seconds"`
	MaxRetries            int      `json:"max_retries"`
	DetailMinIntervalMS   int      `json:"detail_min_interval_ms"`
	BackfillEmit          bool     `json:"backfill_emit"`
	DetailRetryBatch      int      `json:"detail_retry_batch"`
	SummonTimeoutSeconds  int      `json:"summon_timeout_seconds"`
	SummonCmd             []string `json:"summon_cmd"`
	AlertCmd              []string `json:"alert_cmd"`
	Slices                []Slice  `json:"slices"`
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
	if cfg.BaseURL == "" {
		return errors.New("config: base_url must be non-empty")
	}
	if strings.HasSuffix(cfg.BaseURL, "/") {
		return errors.New("config: base_url must not have a trailing slash")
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
	names := make(map[string]struct{}, len(cfg.Slices))
	for i, sl := range cfg.Slices {
		if strings.TrimSpace(sl.Name) == "" {
			return fmt.Errorf("config: slices[%d].name must be non-empty", i)
		}
		if _, dup := names[sl.Name]; dup {
			return fmt.Errorf("config: duplicate slice name %q", sl.Name)
		}
		names[sl.Name] = struct{}{}
		hasKeywords := strings.TrimSpace(sl.Keywords) != ""
		hasFields := false
		for k, vals := range sl.SelectedFields {
			if strings.TrimSpace(k) != "" && len(vals) > 0 {
				hasFields = true
				break
			}
		}
		if !hasKeywords && !hasFields {
			return fmt.Errorf("config: slice %q requires non-empty keywords or selected_fields", sl.Name)
		}
	}
	return nil
}
