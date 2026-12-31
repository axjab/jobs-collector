package config

import (
	"bytes"
	"errors"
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

// FilterConfig selects which canonical postings become events. Omitting the
// filter matches every posting; configuring it requires a non-empty positive
// allowlist and optionally adds a deny list. Exclusions win over allows.
type FilterConfig struct {
	AnyOf        []FilterCondition `json:"any_of"`
	ExcludeAnyOf []FilterCondition `json:"exclude_any_of,omitempty"`
	set          bool
}

// FilterCondition is one allow or exclusion predicate. Text fields use
// contains_any; work_mode uses one_of.
type FilterCondition struct {
	Field       string   `json:"field"`
	ContainsAny []string `json:"contains_any,omitempty"`
	OneOf       []string `json:"one_of,omitempty"`
}

// UnmarshalJSON distinguishes an omitted filter from an explicitly supplied
// null or empty object so validation can reject the latter.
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

func (f FilterConfig) validate() error {
	if !f.set && f.AnyOf == nil && f.ExcludeAnyOf == nil {
		return nil
	}
	if len(f.AnyOf) == 0 {
		return errors.New("config: filter: any_of must contain at least one condition")
	}
	if err := validateFilterConditions(f.AnyOf, "config: filter.any_of"); err != nil {
		return err
	}
	if err := validateFilterConditions(f.ExcludeAnyOf, "config: filter.exclude_any_of"); err != nil {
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
