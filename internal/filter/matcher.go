package filter

import (
	"strconv"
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
	fieldDistance
)

type compiledCondition struct {
	kind    fieldKind
	field   string
	matcher string
	tokens  []string
	modes   []string
	within  float64
}

// ConditionResult is one evaluated filter condition. It carries only the
// configured index, field, matcher name, and boolean outcome, never tokens.
// A distance condition adds the comparison it made in Detail.
type ConditionResult struct {
	Index   int    `json:"index"`
	Field   string `json:"field"`
	Matcher string `json:"matcher"`
	Matched bool   `json:"matched"`
	Detail  string `json:"detail,omitempty"`
}

// Distance is a posting's distance from home. Only a local posting, one remote
// in Canada or located in the home province, can match a distance condition.
type Distance struct {
	KM      *float64 // nil when unknown
	Local   bool
	Outside string // why a posting is not local, such as "outside ON and not remote in Canada"
}

// Explanation is the wire-safe result of evaluating every configured include
// and exclude condition against a posting.
type Explanation struct {
	Allowed bool              `json:"allowed"`
	Reason  string            `json:"reason"`
	Include []ConditionResult `json:"include"`
	Exclude []ConditionResult `json:"exclude"`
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
		cc := compiledCondition{field: c.Field}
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
		case config.FilterFieldDistance:
			cc.kind = fieldDistance
		}
		switch cc.kind {
		case fieldTitle, fieldCompany, fieldDescription, fieldLocation:
			cc.matcher = "containing"
			cc.tokens = make([]string, len(c.Containing))
			for i, tok := range c.Containing {
				cc.tokens[i] = strings.ToLower(tok)
			}
		case fieldWorkMode:
			cc.matcher = "one_of"
			cc.modes = append([]string(nil), c.OneOf...)
		case fieldDistance:
			cc.matcher = "within"
			cc.within = float64(*c.Within)
		}
		out = append(out, cc)
	}
	return out
}

// Matches returns true when include conditions allow the posting (all postings
// are allowed when no include conditions exist) and no exclude condition
// matches. Denials win over allows.
func (m *Matcher) Matches(posting event.Job, d Distance) bool {
	if m == nil || m.matchAll {
		return true
	}
	if len(m.include) > 0 {
		allowed := false
		for i := range m.include {
			if m.include[i].matches(posting, d) {
				allowed = true
				break
			}
		}
		if !allowed {
			return false
		}
	}
	for i := range m.exclude {
		if m.exclude[i].matches(posting, d) {
			return false
		}
	}
	return true
}

// Explain evaluates every configured include and exclude condition without
// short-circuiting and returns a token-free explanation of the decision.
func (m *Matcher) Explain(posting event.Job, d Distance) Explanation {
	exp := Explanation{
		Include: make([]ConditionResult, 0),
		Exclude: make([]ConditionResult, 0),
	}
	if m == nil || m.matchAll {
		exp.Allowed = true
		exp.Reason = "allowed"
		return exp
	}
	includeOK := len(m.include) == 0
	for i := range m.include {
		res := m.include[i].result(i, posting, d)
		exp.Include = append(exp.Include, res)
		if res.Matched {
			includeOK = true
		}
	}
	excluded := false
	for i := range m.exclude {
		res := m.exclude[i].result(i, posting, d)
		exp.Exclude = append(exp.Exclude, res)
		if res.Matched {
			excluded = true
		}
	}
	switch {
	case !includeOK:
		exp.Reason = "no_include_match"
	case excluded:
		exp.Reason = "excluded"
	default:
		exp.Allowed = true
		exp.Reason = "allowed"
	}
	return exp
}

func (c compiledCondition) result(index int, posting event.Job, d Distance) ConditionResult {
	res := ConditionResult{
		Index:   index,
		Field:   c.field,
		Matcher: c.matcher,
		Matched: c.matches(posting, d),
	}
	if c.kind == fieldDistance {
		res.Detail = c.compare(d)
	}
	return res
}

// compare words a distance condition's outcome, such as "600 < 14633 km".
func (c compiledCondition) compare(d Distance) string {
	if d.KM == nil {
		return "distance unknown"
	}
	op := " >= "
	if c.within < *d.KM {
		op = " < "
	}
	s := formatKM(c.within) + op + formatKM(*d.KM) + " km"
	if !d.Local {
		s += "; " + d.Outside
	}
	return s
}

func formatKM(km float64) string {
	return strconv.FormatFloat(km, 'f', -1, 64)
}

func (c compiledCondition) matches(posting event.Job, d Distance) bool {
	switch c.kind {
	case fieldTitle:
		return textContains(&posting.Title, c.tokens)
	case fieldCompany:
		return textContains(posting.Company.Name, c.tokens)
	case fieldDescription:
		return textContains(posting.Description, c.tokens)
	case fieldLocation:
		for _, loc := range posting.Locations {
			if textContains(&loc.Text, c.tokens) ||
				textContains(loc.Address, c.tokens) ||
				textContains(loc.City, c.tokens) ||
				textContains(loc.Region, c.tokens) ||
				textContains(loc.PostalCode, c.tokens) ||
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
	case fieldDistance:
		return d.Local && d.KM != nil && *d.KM <= c.within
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
