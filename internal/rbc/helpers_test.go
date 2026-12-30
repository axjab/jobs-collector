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

func TestClosesAt(t *testing.T) {
	if got := closesAt("2027-02-22"); got == nil || *got != "2027-02-22T00:00:00Z" {
		t.Fatalf("closesAt date = %v", got)
	}
	if got := closesAt(""); got != nil {
		t.Fatalf("closesAt empty = %v, want nil", *got)
	}
	if got := closesAt("2026-12-29T00:00:00.000+0000"); got == nil || *got != "2026-12-29T00:00:00Z" {
		t.Fatalf("closesAt timestamp = %v", got)
	}
	if got := closesAt("2026-12-29"); got == nil || *got != "2026-12-29T00:00:00Z" {
		t.Fatalf("closesAt date2 = %v", got)
	}
	if got := closesAt("not-a-date"); got != nil {
		t.Fatalf("closesAt invalid = %v, want nil", *got)
	}
	if got := closesAt("2026-12-29T00:00:00"); got != nil {
		t.Fatalf("closesAt no tz = %v, want nil", *got)
	}
}

func TestParseLocations(t *testing.T) {
	locs := parseLocations("TORONTO, Ontario, Canada; OTTAWA, Ontario, Canada")
	if len(locs) != 2 {
		t.Fatalf("locations = %+v", locs)
	}
	if locs[0].Label == nil || *locs[0].Label != "TORONTO, Ontario, Canada" ||
		locs[0].City == nil || *locs[0].City != "Toronto" ||
		locs[0].Region == nil || *locs[0].Region != "Ontario" ||
		locs[0].Country == nil || *locs[0].Country != "Canada" {
		t.Fatalf("location[0] = %+v", locs[0])
	}
	if locs[1].City == nil || *locs[1].City != "Ottawa" {
		t.Fatalf("location[1] = %+v", locs[1])
	}
	if got := parseLocations(""); len(got) != 0 || got == nil {
		t.Fatalf("empty locations = %#v, want non-nil empty", got)
	}
	got := parseLocations("Remote")
	if len(got) != 1 || got[0].Label == nil || *got[0].Label != "Remote" ||
		got[0].City != nil || got[0].Region != nil || got[0].Country != nil {
		t.Fatalf("single-part location = %+v", got)
	}
}

func TestDescriptionText(t *testing.T) {
	raw := `<div><p>Job Description</p><p>Line&nbsp;one<br/>Line &amp; two</p></div>`
	got := descriptionText(raw)
	if got == nil || *got != "Job Description\nLine one\nLine & two" {
		t.Fatalf("descriptionText = %v", got)
	}

	raw = `<style>.x{color:red}</style><SCRIPT type="text/javascript">alert(1)</SCRIPT><div>A</div>`
	got = descriptionText(raw)
	if got == nil || *got != "A" {
		t.Fatalf("descriptionText script/style = %v", got)
	}

	raw = "<div><p>  Line\t  with   spaces  </p><br /><h2>Head</h2><ul><li>One</li><li>Two</li></ul></div>"
	got = descriptionText(raw)
	want := "Line with spaces\nHead\nOne\nTwo"
	if got == nil || *got != want {
		t.Fatalf("descriptionText normalization = %q, want %q", ptrString(got), want)
	}

	if got := descriptionText("<div>  <script>x</script> </div>"); got != nil {
		t.Fatalf("descriptionText empty = %q, want nil", *got)
	}
	if got := descriptionText(""); got != nil {
		t.Fatalf("descriptionText empty string = %v, want nil", got)
	}
}

func ptrString(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}
