package filter

import (
	"strings"

	"jobscollector/internal/config"
	"jobscollector/internal/event"
)

type fieldKind uint8

const (
	fieldUnknown fieldKind = iota
	fieldTitle
	fieldCompany
	fieldDescription
	fieldLocation
	fieldWorkMode
)

type compiledCondition struct {
	kind   fieldKind
	tokens []string
	modes  []string
}

// Matcher evaluates the configured include list and optional exclude list
// against a canonical posting. A nil matcher, an omitted config, or an empty
// filter matches every posting. With no include conditions every posting is
// allowed unless an exclude condition matches.
type Matcher struct {
	matchAll bool
	include  []compiledCondition
	exclude  []compiledCondition
}

// New compiles cfg once. At least one include condition must match when
// include conditions are configured, and no exclude condition may match.
func New(cfg config.FilterConfig) *Matcher {
	if len(cfg.Include) == 0 && len(cfg.Exclude) == 0 {
		return &Matcher{matchAll: true}
	}
	return &Matcher{
		include: compileConditions(cfg.Include),
		exclude: compileConditions(cfg.Exclude),
	}
}

func compileConditions(conds []config.FilterCondition) []compiledCondition {
	out := make([]compiledCondition, 0, len(conds))
	for _, c := range conds {
		cc := compiledCondition{}
		switch c.Field {
		case config.FilterFieldTitle:
			cc.kind = fieldTitle
		case config.FilterFieldCompany:
			cc.kind = fieldCompany
		case config.FilterFieldDescription:
			cc.kind = fieldDescription
		case config.FilterFieldLocation:
			cc.kind = fieldLocation
		case config.FilterFieldWorkMode:
			cc.kind = fieldWorkMode
		}
		switch cc.kind {
		case fieldTitle, fieldCompany, fieldDescription, fieldLocation:
			cc.tokens = make([]string, len(c.ContainsAny))
			for i, tok := range c.ContainsAny {
				cc.tokens[i] = strings.ToLower(tok)
			}
		case fieldWorkMode:
			cc.modes = append([]string(nil), c.OneOf...)
		}
		out = append(out, cc)
	}
	return out
}

// Matches returns true when include conditions allow the posting (all postings
// are allowed when no include conditions exist) and no exclude condition
// matches. Denials win over allows.
func (m *Matcher) Matches(posting event.Posting) bool {
	if m == nil || m.matchAll {
		return true
	}
	if len(m.include) > 0 {
		allowed := false
		for i := range m.include {
			if m.include[i].matches(posting) {
				allowed = true
				break
			}
		}
		if !allowed {
			return false
		}
	}
	for i := range m.exclude {
		if m.exclude[i].matches(posting) {
			return false
		}
	}
	return true
}

func (c compiledCondition) matches(posting event.Posting) bool {
	switch c.kind {
	case fieldTitle:
		return textContains(posting.Title, c.tokens)
	case fieldCompany:
		return textContains(posting.Company, c.tokens)
	case fieldDescription:
		return textContains(posting.DescriptionText, c.tokens)
	case fieldLocation:
		for _, loc := range posting.Locations {
			if textContains(loc.Label, c.tokens) ||
				textContains(loc.City, c.tokens) ||
				textContains(loc.Region, c.tokens) ||
				textContains(loc.Country, c.tokens) {
				return true
			}
		}
		return false
	case fieldWorkMode:
		if posting.WorkMode == nil {
			return false
		}
		for _, mode := range c.modes {
			if *posting.WorkMode == mode {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func textContains(value *string, tokens []string) bool {
	if value == nil {
		return false
	}
	lower := strings.ToLower(*value)
	for _, tok := range tokens {
		if strings.Contains(lower, tok) {
			return true
		}
	}
	return false
}
