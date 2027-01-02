package rbc

import (
	"strings"
	"testing"
)

func TestSlugify(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"Client Advisor", "Client-Advisor"},
		{"Analyst, Institutional Client Credit Management", "Analyst-Institutional-Client-Credit-Management"},
		{"", "job"},
		{"---", "job"},
		{strings.Repeat("a", 90), strings.Repeat("a", 80)},
		{strings.Repeat("a", 79) + " bbb", strings.Repeat("a", 79)},
		{"  Data Scientist / AI  ", "Data-Scientist-AI"},
	}
	for _, tc := range cases {
		if got := slugify(tc.in); got != tc.want {
			t.Errorf("slugify(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCanonicalURL(t *testing.T) {
	got := canonicalURL("https://jobs.rbc.com", "R-0000196102", "Client-Advisor")
	want := "https://jobs.rbc.com/ca/en/job/R-0000196102/Client-Advisor"
	if got != want {
		t.Fatalf("canonicalURL = %q, want %q", got, want)
	}
}

func TestClosesOn(t *testing.T) {
	const cutoff = "Applications will be accepted until 11:59 PM on the day prior to the application deadline date above"
	cases := []struct{ date, description, want string }{
		{"2027-02-22", "", "2027-02-22"},
		{"2027-01-26", cutoff, "2027-01-25"},
		{"2027-03-01T00:00:00.000+0000", cutoff, "2027-02-28"},
		{"", cutoff, "<nil>"},
		{"not-a-date", "", "<nil>"},
	}
	for _, tc := range cases {
		if got := ptrString(closesOn(tc.date, tc.description)); got != tc.want {
			t.Errorf("closesOn(%q) = %q, want %q", tc.date, got, tc.want)
		}
	}
}

func TestParseLocations(t *testing.T) {
	locs := parseLocations("TORONTO, Ontario, Canada; OTTAWA, Ontario, Canada")
	if len(locs) != 2 {
		t.Fatalf("locations = %+v", locs)
	}
	if locs[0].Text != "TORONTO, Ontario, Canada" ||
		locs[0].City == nil || *locs[0].City != "Toronto" ||
		locs[0].Region != nil ||
		locs[0].Country == nil || *locs[0].Country != "CA" {
		t.Fatalf("location[0] = %+v", locs[0])
	}
	if locs[1].City == nil || *locs[1].City != "Ottawa" {
		t.Fatalf("location[1] = %+v", locs[1])
	}
	if got := parseLocations(""); len(got) != 0 || got == nil {
		t.Fatalf("empty locations = %#v, want non-nil empty", got)
	}
	got := parseLocations("Remote")
	if len(got) != 1 || got[0].Text != "Remote" ||
		got[0].City != nil || got[0].Region != nil || got[0].Country != nil {
		t.Fatalf("single-part location = %+v", got)
	}
}

func ptrString(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}
