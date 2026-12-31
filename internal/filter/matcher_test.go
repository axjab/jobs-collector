package filter

import (
	"testing"

	"jobscollector/internal/config"
	"jobscollector/internal/event"
)

func title(s string) event.Posting {
	return event.Posting{Title: new(s)}
}

func cond(field, token string) config.FilterCondition {
	return config.FilterCondition{Field: field, Containing: []string{token}}
}

func TestMatches(t *testing.T) {
	tests := []struct {
		name    string
		filter  config.FilterConfig
		posting event.Posting
		want    bool
	}{
		{
			name:    "omitted filter matches every posting",
			filter:  config.FilterConfig{},
			posting: event.Posting{},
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
			posting: event.Posting{Company: new("RBC")},
			want:    true,
		},
		{
			name: "description field",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldDescription, "analyst")},
			},
			posting: event.Posting{DescriptionText: new("Looking for an Analyst")},
			want:    true,
		},
		{
			name: "location label",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldLocation, "ottawa")},
			},
			posting: event.Posting{Locations: []event.Location{{Label: new("OTTAWA, Ontario, Canada")}}},
			want:    true,
		},
		{
			name: "location city",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldLocation, "toronto")},
			},
			posting: event.Posting{Locations: []event.Location{{City: new("Toronto")}}},
			want:    true,
		},
		{
			name: "location region",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldLocation, "ontario")},
			},
			posting: event.Posting{Locations: []event.Location{{Region: new("Ontario")}}},
			want:    true,
		},
		{
			name: "location country",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldLocation, "canada")},
			},
			posting: event.Posting{Locations: []event.Location{{Country: new("Canada")}}},
			want:    true,
		},
		{
			name: "location inspects every location",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldLocation, "gatineau")},
			},
			posting: event.Posting{Locations: []event.Location{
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
			posting: event.Posting{Locations: []event.Location{{}}},
			want:    false,
		},
		{
			name: "nil locations never match",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldLocation, "ottawa")},
			},
			posting: event.Posting{},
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
			posting: event.Posting{Locations: []event.Location{{City: new("Ottawa")}}},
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
			posting: event.Posting{},
			want:    false,
		},
		{
			name: "nil description never matches",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldDescription, "analyst")},
			},
			posting: event.Posting{},
			want:    false,
		},
		{
			name: "nil company never matches",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldCompany, "rbc")},
			},
			posting: event.Posting{},
			want:    false,
		},
		{
			name: "work mode exact match",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{{Field: config.FilterFieldWorkMode, OneOf: []string{"hybrid"}}},
			},
			posting: event.Posting{WorkMode: new("hybrid")},
			want:    true,
		},
		{
			name: "work mode exact enum only",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{{Field: config.FilterFieldWorkMode, OneOf: []string{"onsite", "remote"}}},
			},
			posting: event.Posting{WorkMode: new("hybrid")},
			want:    false,
		},
		{
			name: "work mode allow nil never matches",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{{Field: config.FilterFieldWorkMode, OneOf: []string{"remote"}}},
			},
			posting: event.Posting{},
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
			posting: event.Posting{Title: new("Analyst"), WorkMode: new("remote")},
			want:    false,
		},
		{
			name: "work mode not inferred from description for allow",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{{Field: config.FilterFieldWorkMode, OneOf: []string{"remote"}}},
			},
			posting: event.Posting{DescriptionText: new("This role is remote")},
			want:    false,
		},
		{
			name: "work mode not inferred from description for exclusion",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{cond(config.FilterFieldTitle, "analyst")},
				Exclude: []config.FilterCondition{{Field: config.FilterFieldWorkMode, OneOf: []string{"remote"}}},
			},
			posting: event.Posting{Title: new("Analyst"), DescriptionText: new("This role is remote")},
			want:    true,
		},
		{
			name: "work mode not inferred from location",
			filter: config.FilterConfig{
				Include: []config.FilterCondition{{Field: config.FilterFieldWorkMode, OneOf: []string{"onsite"}}},
			},
			posting: event.Posting{Locations: []event.Location{{City: new("Onsite")}}},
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
			got := New(tc.filter).Matches(tc.posting)
			if got != tc.want {
				t.Fatalf("Matches() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMatchesNilReceiver(t *testing.T) {
	var m *Matcher
	if !m.Matches(event.Posting{}) {
		t.Fatal("nil matcher must match every posting")
	}
}
