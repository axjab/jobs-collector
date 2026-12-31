package config

import (
	"bytes"
	"fmt"
	"strings"

	"jobscollector/internal/event"
)

const (
	FilterFieldTitle       = "title"
	FilterFieldCompany     = "company"
	FilterFieldDescription = "description_text"
	FilterFieldLocation    = "location"
	FilterFieldWorkMode    = "work_mode"
)

// FilterConfig selects which canonical postings become events. Both lists are
// optional: an empty or omitted include list allows every posting, an empty or
// omitted exclude list excludes nothing, and exclusions win over includes.
type FilterConfig struct {
	Include []FilterCondition `json:"include"`
	Exclude []FilterCondition `json:"exclude,omitempty"`
	set     bool
}

// FilterCondition is one allow or exclusion predicate. Text fields use
// contains_any; work_mode uses one_of.
type FilterCondition struct {
	Field       string   `json:"field"`
	ContainsAny []string `json:"contains_any,omitempty"`
	OneOf       []string `json:"one_of,omitempty"`
}

// UnmarshalJSON records that a filter block was explicitly supplied, including
// null and empty objects, so startup can warn about an empty filter.
func (f *FilterConfig) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		*f = FilterConfig{set: true}
		return nil
	}
	type plain FilterConfig
	var p plain
	if err := decodeStrictJSON(bytes.NewReader(data), &p); err != nil {
		return fmt.Errorf("filter: %w", err)
	}
	*f = FilterConfig(p)
	f.set = true
	return nil
}

// ExplicitlyEmpty reports whether a filter block was supplied without any
// include or exclude conditions. An omitted filter returns false.
func (f FilterConfig) ExplicitlyEmpty() bool {
	return f.set && len(f.Include) == 0 && len(f.Exclude) == 0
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
		if c.ContainsAny == nil && c.OneOf == nil {
			return fmt.Errorf("%s: must specify contains_any", path)
		}
		if c.ContainsAny != nil && c.OneOf != nil {
			return fmt.Errorf("%s: must specify only one of contains_any or one_of", path)
		}
		if c.ContainsAny == nil {
			return fmt.Errorf("%s: field %q requires contains_any", path, c.Field)
		}
		if len(c.ContainsAny) == 0 {
			return fmt.Errorf("%s.contains_any must be non-empty", path)
		}
		for j, tok := range c.ContainsAny {
			if strings.TrimSpace(tok) == "" {
				return fmt.Errorf("%s.contains_any[%d] must be a non-empty string", path, j)
			}
		}
	case FilterFieldWorkMode:
		if c.ContainsAny == nil && c.OneOf == nil {
			return fmt.Errorf("%s: must specify one_of", path)
		}
		if c.ContainsAny != nil && c.OneOf != nil {
			return fmt.Errorf("%s: must specify only one of contains_any or one_of", path)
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
				return fmt.Errorf("%s.one_of[%d] %q is not a supported work_mode", path, j, mode)
			}
		}
	default:
		return fmt.Errorf("%s: field %q is not supported", path, c.Field)
	}
	return nil
}
