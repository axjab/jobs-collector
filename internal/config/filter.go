package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"jobscollector/internal/event"
)

const (
	FilterFieldTitle       = "title"
	FilterFieldCompany     = "company"
	FilterFieldDescription = "description_text"
	FilterFieldLocation    = "location"
	FilterFieldWorkMode    = "work_mode"
	FilterFieldDistance    = "distance"
)

// FilterConfig selects which canonical postings become events. Both lists are
// optional: an empty or omitted include list allows every posting, an empty or
// omitted exclude list excludes nothing, and exclusions win over includes.
type FilterConfig struct {
	Include  []FilterCondition `json:"include"`
	Exclude  []FilterCondition `json:"exclude,omitempty"`
	explicit bool
}

// FilterCondition is one allow or exclusion predicate. Text fields use
// containing; work_mode uses one_of; distance uses within, in kilometres.
type FilterCondition struct {
	Field      string   `json:"field"`
	Containing []string `json:"containing,omitempty"`
	OneOf      []string `json:"one_of,omitempty"`
	Within     *int     `json:"within,omitempty"`
}

// UsesDistance reports whether any condition needs a distance from home.
func (f FilterConfig) UsesDistance() bool {
	isDistance := func(c FilterCondition) bool { return c.Field == FilterFieldDistance }
	return slices.ContainsFunc(f.Include, isDistance) || slices.ContainsFunc(f.Exclude, isDistance)
}

// UnmarshalJSON records that a filter block was explicitly supplied, including
// null and empty objects, so startup can warn about an empty filter.
func (f *FilterConfig) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		*f = FilterConfig{explicit: true}
		return nil
	}
	type plain FilterConfig
	var p plain
	if err := decodeStrictJSON(bytes.NewReader(data), &p); err != nil {
		return fmt.Errorf("filter: %w", err)
	}
	*f = FilterConfig(p)
	f.explicit = true
	return nil
}

// ExplicitlyEmpty reports whether a filter block was supplied without any
// include or exclude conditions. An omitted filter returns false.
func (f FilterConfig) ExplicitlyEmpty() bool {
	return f.explicit && len(f.Include) == 0 && len(f.Exclude) == 0
}

func (f FilterConfig) configured() bool {
	return f.explicit || len(f.Include) > 0 || len(f.Exclude) > 0
}

// LoadFilterFile reads and strictly validates a standalone filter mapping.
// Files ending in .json decode as strict JSON; all other paths decode as strict
// YAML (which also accepts JSON). The schema and validation are identical to
// the inline filter block.
func LoadFilterFile(path string) (FilterConfig, error) {
	var cfg FilterConfig
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("filter_file: %w", err)
	}
	if filepath.Ext(path) == ".json" {
		err = decodeStrictJSON(bytes.NewReader(data), &cfg)
	} else {
		err = decodeStrictYAML(data, &cfg)
	}
	if err != nil {
		return cfg, fmt.Errorf("filter_file: %w", err)
	}
	if err := cfg.validate(); err != nil {
		return cfg, fmt.Errorf("filter_file: %w", err)
	}
	return cfg, nil
}

func (f FilterConfig) validate() error {
	if err := validateFilterConditions(f.Include, "config: filter.include"); err != nil {
		return err
	}
	if err := validateFilterConditions(f.Exclude, "config: filter.exclude"); err != nil {
		return err
	}
	return nil
}

func validateFilterConditions(conds []FilterCondition, path string) error {
	for i, c := range conds {
		if err := validateFilterCondition(c, fmt.Sprintf("%s[%d]", path, i)); err != nil {
			return err
		}
	}
	return nil
}

func validateFilterCondition(c FilterCondition, path string) error {
	switch c.Field {
	case FilterFieldTitle, FilterFieldCompany, FilterFieldDescription, FilterFieldLocation:
		if c.Within != nil {
			return fmt.Errorf("%s: field %q does not support within", path, c.Field)
		}
		if c.Containing == nil && c.OneOf == nil {
			return fmt.Errorf("%s: must specify containing", path)
		}
		if c.Containing != nil && c.OneOf != nil {
			return fmt.Errorf("%s: must specify only one of containing or one_of", path)
		}
		if c.Containing == nil {
			return fmt.Errorf("%s: field %q requires containing", path, c.Field)
		}
		if len(c.Containing) == 0 {
			return fmt.Errorf("%s.containing must be non-empty", path)
		}
		for j, tok := range c.Containing {
			if strings.TrimSpace(tok) == "" {
				return fmt.Errorf("%s.containing[%d] must be a non-empty string", path, j)
			}
		}
	case FilterFieldDistance:
		if c.Within == nil || *c.Within < 1 || c.Containing != nil || c.OneOf != nil {
			return fmt.Errorf("%s: field %q requires only within, a whole number of kilometres >= 1", path, c.Field)
		}
	case FilterFieldWorkMode:
		if c.Within != nil {
			return fmt.Errorf("%s: field %q does not support within", path, c.Field)
		}
		if c.Containing == nil && c.OneOf == nil {
			return fmt.Errorf("%s: must specify one_of", path)
		}
		if c.Containing != nil && c.OneOf != nil {
			return fmt.Errorf("%s: must specify only one of containing or one_of", path)
		}
		if c.OneOf == nil {
			return fmt.Errorf("%s: field %q requires one_of", path, c.Field)
		}
		if len(c.OneOf) == 0 {
			return fmt.Errorf("%s.one_of must be non-empty", path)
		}
		for j, mode := range c.OneOf {
			switch mode {
			case event.WorkModeOnsite, event.WorkModeHybrid, event.WorkModeRemote:
			default:
				return fmt.Errorf("%s.one_of[%d] is not a supported work_mode", path, j)
			}
		}
	default:
		return fmt.Errorf("%s: field %q is not supported", path, c.Field)
	}
	return nil
}
