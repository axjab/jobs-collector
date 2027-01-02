package filter

import (
	"encoding/json"
	"strings"
	"testing"

	"jobscollector/internal/config"
	"jobscollector/internal/event"
)

func title(s string) event.Job {
	return event.Job{Title: s}
}

func cond(field, token string) config.FilterCondition {
	return config.FilterCondition{Field: field, Containing: []string{token}}
}

func TestMatches(t *testing.T) {
	tests := []struct {
		name    string
		filter  config.FilterConfig
		posting event.Job
		want    bool
	}{
		{
			name:    "omitted filter matches every posting",
			filter:  config.FilterConfig{},
			posting: event.Job{},
			want:    true,
		},
		{
			name: "omitted exclude preserves allow-only semantics",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldTitle, "analyst")},
			},
			posting: title("Senior Analyst"),
			want:    true,
		},
		{
			name: "allow miss without exclusion",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldTitle, "analyst")},
			},
			posting: title("Infrastructure Engineer"),
			want:    false,
		},
		{
			name: "case insensitive title",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldTitle, "director")},
			},
			posting: title("DIRECTOR, Transaction Services"),
			want:    true,
		},
		{
			name: "unicode lowercase title",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldTitle, "société")},
			},
			posting: title("SOCIÉTÉ ANALYSTE"),
			want:    true,
		},
		{
			name: "company field",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldCompany, "rbc")},
			},
			posting: event.Job{Company: event.Company{Name: new("RBC")}},
			want:    true,
		},
		{
			name: "description field",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldDescription, "analyst")},
			},
			posting: event.Job{Description: new("Looking for an Analyst")},
			want:    true,
		},
		{
			name: "location label",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldLocation, "ottawa")},
			},
			posting: event.Job{Locations: []event.Location{{Text: "OTTAWA, Ontario, Canada"}}},
			want:    true,
		},
		{
			name: "location city",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldLocation, "toronto")},
			},
			posting: event.Job{Locations: []event.Location{{City: new("Toronto")}}},
			want:    true,
		},
		{
			name: "location region",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldLocation, "ontario")},
			},
			posting: event.Job{Locations: []event.Location{{Region: new("Ontario")}}},
			want:    true,
		},
		{
			name: "location country",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldLocation, "canada")},
			},
			posting: event.Job{Locations: []event.Location{{Country: new("Canada")}}},
			want:    true,
		},
		{
			name: "location inspects every location",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldLocation, "gatineau")},
			},
			posting: event.Job{Locations: []event.Location{
				{City: new("Ottawa")},
				{Region: new("Gatineau")},
			}},
			want: true,
		},
		{
			name: "empty locations never match",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldLocation, "ottawa")},
			},
			posting: event.Job{Locations: []event.Location{{}}},
			want:    false,
		},
		{
			name: "nil locations never match",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldLocation, "ottawa")},
			},
			posting: event.Job{},
			want:    false,
		},
		{
			name: "or across include",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{
					cond(config.FilterFieldTitle, "analyst"),
					cond(config.FilterFieldLocation, "ottawa"),
				},
			},
			posting: event.Job{Locations: []event.Location{{City: new("Ottawa")}}},
			want:    true,
		},
		{
			name: "or within exclusions",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldTitle, "analyst")},
				Exclude: []config.FilterCondition{
					cond(config.FilterFieldTitle, "manager"),
					cond(config.FilterFieldTitle, "director"),
				},
			},
			posting: title("Director Analyst"),
			want:    false,
		},
		{
			name: "deny wins over allow",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldTitle, "analyst")},
				Exclude: []config.FilterCondition{cond(config.FilterFieldTitle, "manager")},
			},
			posting: title("Manager & Analyst"),
			want:    false,
		},
		{
			name: "regex metacharacters are literal",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{
					{Field: config.FilterFieldTitle, Containing: []string{"c++", "a.b"}},
				},
			},
			posting: title("Senior A.B Developer"),
			want:    true,
		},
		{
			name: "regex dot does not wildcard",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{
					{Field: config.FilterFieldTitle, Containing: []string{"a.b"}},
				},
			},
			posting: title("Senior aXb Developer"),
			want:    false,
		},
		{
			name: "nil title never matches",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldTitle, "analyst")},
			},
			posting: event.Job{},
			want:    false,
		},
		{
			name: "nil description never matches",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldDescription, "analyst")},
			},
			posting: event.Job{},
			want:    false,
		},
		{
			name: "nil company never matches",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldCompany, "rbc")},
			},
			posting: event.Job{},
			want:    false,
		},
		{
			name: "work mode exact match",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{{Field: config.FilterFieldWorkMode, OneOf: []string{"hybrid"}}},
			},
			posting: event.Job{WorkMode: new("hybrid")},
			want:    true,
		},
		{
			name: "work mode exact enum only",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{{Field: config.FilterFieldWorkMode, OneOf: []string{"onsite", "remote"}}},
			},
			posting: event.Job{WorkMode: new("hybrid")},
			want:    false,
		},
		{
			name: "work mode allow nil never matches",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{{Field: config.FilterFieldWorkMode, OneOf: []string{"remote"}}},
			},
			posting: event.Job{},
			want:    false,
		},
		{
			name: "nil work mode not excluded",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldTitle, "analyst")},
				Exclude: []config.FilterCondition{{Field: config.FilterFieldWorkMode, OneOf: []string{"remote"}}},
			},
			posting: title("Remote Analyst"),
			want:    true,
		},
		{
			name: "explicit remote exclusion",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldTitle, "analyst")},
				Exclude: []config.FilterCondition{{Field: config.FilterFieldWorkMode, OneOf: []string{"remote"}}},
			},
			posting: event.Job{Title: "Analyst", WorkMode: new("remote")},
			want:    false,
		},
		{
			name: "work mode not inferred from description for allow",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{{Field: config.FilterFieldWorkMode, OneOf: []string{"remote"}}},
			},
			posting: event.Job{Description: new("This role is remote")},
			want:    false,
		},
		{
			name: "work mode not inferred from description for exclusion",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldTitle, "analyst")},
				Exclude: []config.FilterCondition{{Field: config.FilterFieldWorkMode, OneOf: []string{"remote"}}},
			},
			posting: event.Job{Title: "Analyst", Description: new("This role is remote")},
			want:    true,
		},
		{
			name: "work mode not inferred from location",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{{Field: config.FilterFieldWorkMode, OneOf: []string{"onsite"}}},
			},
			posting: event.Job{Locations: []event.Location{{City: new("Onsite")}}},
			want:    false,
		},
		{
			name: "exclusion-only filter allows unmatched postings",
			filter: config.FilterConfig{
				Exclude: []config.FilterCondition{cond(config.FilterFieldTitle, "manager")},
			},
			posting: title("Analyst"),
			want:    true,
		},
		{
			name: "exclusion-only filter denies matching postings",
			filter: config.FilterConfig{
				Exclude: []config.FilterCondition{cond(config.FilterFieldTitle, "manager")},
			},
			posting: title("Senior Manager"),
			want:    false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := New(tc.filter)
			got := m.Matches(tc.posting, Distance{})
			if got != tc.want {
				t.Fatalf("Matches() = %v, want %v", got, tc.want)
			}
			if exp := m.Explain(tc.posting, Distance{}); exp.Allowed != got {
				t.Fatalf("Explain().Allowed = %v, want %v (explanation %+v)", exp.Allowed, got, exp)
			}
		})
	}
}

func TestMatchesNilReceiver(t *testing.T) {
	var m *Matcher
	if !m.Matches(event.Job{}, Distance{}) {
		t.Fatal("nil matcher must match every posting")
	}
	exp := m.Explain(event.Job{}, Distance{})
	if !exp.Allowed || exp.Reason != "allowed" ||
		exp.Include == nil || exp.Exclude == nil ||
		len(exp.Include) != 0 || len(exp.Exclude) != 0 {
		t.Fatalf("nil matcher explanation = %+v", exp)
	}
}

func checkConditions(t *testing.T, got, want []ConditionResult) {
	t.Helper()
	if got == nil {
		t.Fatalf("conditions = nil, want non-nil")
	}
	if len(got) != len(want) {
		t.Fatalf("conditions = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("condition[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestExplainConditions(t *testing.T) {
	t.Run("match all matcher", func(t *testing.T) {
		exp := New(config.FilterConfig{}).Explain(event.Job{}, Distance{})
		if !exp.Allowed || exp.Reason != "allowed" ||
			exp.Include == nil || exp.Exclude == nil ||
			len(exp.Include) != 0 || len(exp.Exclude) != 0 {
			t.Fatalf("explanation = %+v", exp)
		}
	})

	t.Run("allowed evaluates conditions after match", func(t *testing.T) {
		m := New(config.FilterConfig{
			Include: []config.FilterCondition{
				cond(config.FilterFieldTitle, "analyst"),
				{Field: config.FilterFieldWorkMode, OneOf: []string{"remote"}},
			},
			Exclude: []config.FilterCondition{cond(config.FilterFieldLocation, "toronto")},
		})
		exp := m.Explain(event.Job{
			Title:     "Analyst",
			Locations: []event.Location{{City: new("Ottawa")}},
		}, Distance{})
		if !exp.Allowed || exp.Reason != "allowed" {
			t.Fatalf("explanation = %+v", exp)
		}
		checkConditions(t, exp.Include, []ConditionResult{
			{Index: 0, Field: "title", Matcher: "containing", Matched: true},
			{Index: 1, Field: "work_mode", Matcher: "one_of", Matched: false},
		})
		checkConditions(t, exp.Exclude, []ConditionResult{
			{Index: 0, Field: "location", Matcher: "containing", Matched: false},
		})
	})

	t.Run("no include match evaluates all exclusions", func(t *testing.T) {
		m := New(config.FilterConfig{
			Include: []config.FilterCondition{
				cond(config.FilterFieldTitle, "analyst"),
				cond(config.FilterFieldCompany, "rbc"),
			},
			Exclude: []config.FilterCondition{
				cond(config.FilterFieldTitle, "engineer"),
				{Field: config.FilterFieldWorkMode, OneOf: []string{"remote"}},
			},
		})
		exp := m.Explain(event.Job{
			Title:   "Senior Engineer",
			Company: event.Company{Name: new("ACME")},
		}, Distance{})
		if exp.Allowed || exp.Reason != "no_include_match" {
			t.Fatalf("explanation = %+v", exp)
		}
		checkConditions(t, exp.Include, []ConditionResult{
			{Index: 0, Field: "title", Matcher: "containing", Matched: false},
			{Index: 1, Field: "company", Matcher: "containing", Matched: false},
		})
		checkConditions(t, exp.Exclude, []ConditionResult{
			{Index: 0, Field: "title", Matcher: "containing", Matched: true},
			{Index: 1, Field: "work_mode", Matcher: "one_of", Matched: false},
		})
	})

	t.Run("excluded evaluates all conditions", func(t *testing.T) {
		m := New(config.FilterConfig{
			Include: []config.FilterCondition{
				cond(config.FilterFieldTitle, "analyst"),
				cond(config.FilterFieldLocation, "ottawa"),
			},
			Exclude: []config.FilterCondition{
				cond(config.FilterFieldTitle, "manager"),
				{Field: config.FilterFieldWorkMode, OneOf: []string{"remote"}},
			},
		})
		exp := m.Explain(event.Job{
			Title:     "Manager Analyst",
			Locations: []event.Location{{City: new("Toronto")}},
		}, Distance{})
		if exp.Allowed || exp.Reason != "excluded" {
			t.Fatalf("explanation = %+v", exp)
		}
		checkConditions(t, exp.Include, []ConditionResult{
			{Index: 0, Field: "title", Matcher: "containing", Matched: true},
			{Index: 1, Field: "location", Matcher: "containing", Matched: false},
		})
		checkConditions(t, exp.Exclude, []ConditionResult{
			{Index: 0, Field: "title", Matcher: "containing", Matched: true},
			{Index: 1, Field: "work_mode", Matcher: "one_of", Matched: false},
		})
	})

	t.Run("exclusion only has non-nil empty include", func(t *testing.T) {
		m := New(config.FilterConfig{
			Exclude: []config.FilterCondition{cond(config.FilterFieldTitle, "manager")},
		})
		exp := m.Explain(title("Analyst"), Distance{})
		if !exp.Allowed || exp.Reason != "allowed" {
			t.Fatalf("explanation = %+v", exp)
		}
		checkConditions(t, exp.Include, []ConditionResult{})
		checkConditions(t, exp.Exclude, []ConditionResult{
			{Index: 0, Field: "title", Matcher: "containing", Matched: false},
		})
	})

	t.Run("description token and body are not marshaled", func(t *testing.T) {
		const (
			token = "secret-filter-token-9f3a"
			body  = "HIDDEN-DESCRIPTION-BODY-7c2e"
		)
		m := New(config.FilterConfig{
			Include: []config.FilterCondition{
				{Field: config.FilterFieldDescription, Containing: []string{token}},
				cond(config.FilterFieldTitle, "analyst"),
			},
		})
		exp := m.Explain(event.Job{
			Title:       "Analyst",
			Description: new(body + " " + token),
		}, Distance{})
		if !exp.Allowed || exp.Reason != "allowed" {
			t.Fatalf("explanation = %+v", exp)
		}
		checkConditions(t, exp.Include, []ConditionResult{
			{Index: 0, Field: "description_text", Matcher: "containing", Matched: true},
			{Index: 1, Field: "title", Matcher: "containing", Matched: true},
		})
		raw, err := json.Marshal(exp)
		if err != nil {
			t.Fatalf("marshal explanation: %v", err)
		}
		text := string(raw)
		for _, want := range []string{`"allowed":true`, `"reason":"allowed"`, `"field":"description_text"`, `"matcher":"containing"`, `"index":0`, `"matched":true`} {
			if !strings.Contains(text, want) {
				t.Fatalf("explanation JSON missing %s: %s", want, text)
			}
		}
		if strings.Contains(text, token) || strings.Contains(text, body) {
			t.Fatalf("explanation JSON leaked description token or body: %s", text)
		}
	})
}

func TestMatchesDistance(t *testing.T) {
	m := New(config.FilterConfig{
		Include: []config.FilterCondition{{Field: config.FilterFieldDistance, Within: new(600)}},
	})
	const outside = "outside ON and not remote in Canada"
	const away = "; " + outside
	for name, tc := range map[string]struct {
		d      Distance
		want   bool
		detail string
	}{
		"unknown":   {Distance{Local: true}, false, "distance unknown"},
		"zero":      {Distance{new(0.0), true, outside}, true, "600 >= 0 km"},
		"limit":     {Distance{new(600.0), true, outside}, true, "600 >= 600 km"},
		"beyond":    {Distance{new(600.1), true, outside}, false, "600 < 600.1 km"},
		"far away":  {Distance{new(14633.0), false, outside}, false, "600 < 14633 km" + away},
		"not local": {Distance{new(2.1), false, outside}, false, "600 >= 2.1 km" + away},
	} {
		if got := m.Matches(event.Job{}, tc.d); got != tc.want {
			t.Errorf("%s: Matches = %v, want %v", name, got, tc.want)
		}
		checkConditions(t, m.Explain(event.Job{}, tc.d).Include, []ConditionResult{
			{Index: 0, Field: "distance", Matcher: "within", Matched: tc.want, Detail: tc.detail},
		})
	}
}
