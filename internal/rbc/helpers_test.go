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
	if got := closesAt("2027-02-22"); got == nil || *got != "2027-02-22T00:00:00.000+0000" {
		t.Fatalf("closesAt date = %v", got)
	}
	if got := closesAt(""); got != nil {
		t.Fatalf("closesAt empty = %v, want nil", *got)
	}
	if got := closesAt("2026-12-29T00:00:00.000+0000"); got == nil || *got != "2026-12-29T00:00:00.000+0000" {
		t.Fatalf("closesAt timestamp = %v", got)
	}
	if got := closesAt("2026-12-29"); got == nil || *got != "2026-12-29T00:00:00.000+0000" {
		t.Fatalf("closesAt date2 = %v", got)
	}
	if got := closesAt("not-a-date"); got != nil {
		t.Fatalf("closesAt invalid = %v, want nil", *got)
	}
	if got := closesAt("2026-12-29T00:00:00"); got != nil {
		t.Fatalf("closesAt no tz = %v, want nil", *got)
	}
}

func TestIsRepost(t *testing.T) {
	if isRepost(nil) || isRepost([]string{}) || isRepost([]string{""}) {
		t.Fatal("empty track should not be repost")
	}
	if isRepost([]string{"2026-09-09T00:00:00.000Z"}) {
		t.Fatal("single date should not be repost")
	}
	if isRepost([]string{"2026-09-09T00:00:00.000Z", "2026-09-09T00:00:00.000Z"}) {
		t.Fatal("duplicate dates should not be repost")
	}
	if !isRepost([]string{"2026-09-09T00:00:00.000Z", "2026-11-24T00:00:00.000Z"}) {
		t.Fatal("two dates should be repost")
	}
	if !isRepost([]string{"2026-09-09", "2026-11-24", "2026-12-01"}) {
		t.Fatal("three dates should be repost")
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
