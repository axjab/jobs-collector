package event

import (
	"regexp"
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
		if got := Slugify(tc.in); got != tc.want {
			t.Errorf("Slugify(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCanonicalURL(t *testing.T) {
	got := CanonicalURL("https://jobs.rbc.com", "R-0000196102", "Client-Advisor")
	want := "https://jobs.rbc.com/ca/en/job/R-0000196102/Client-Advisor"
	if got != want {
		t.Fatalf("CanonicalURL = %q, want %q", got, want)
	}
}

func TestClosesAt(t *testing.T) {
	if got := ClosesAt("2027-02-22"); got == nil || *got != "2027-02-22T00:00:00.000+0000" {
		t.Fatalf("ClosesAt date = %v", got)
	}
	if got := ClosesAt(""); got != nil {
		t.Fatalf("ClosesAt empty = %v, want nil", *got)
	}
	if got := ClosesAt("2026-12-29T00:00:00.000+0000"); got == nil || *got != "2026-12-29T00:00:00.000+0000" {
		t.Fatalf("ClosesAt timestamp = %v", got)
	}
	if got := ClosesAt("2026-12-29"); got == nil || *got != "2026-12-29T00:00:00.000+0000" {
		t.Fatalf("ClosesAt date2 = %v", got)
	}
	if got := ClosesAt("not-a-date"); got != nil {
		t.Fatalf("ClosesAt invalid = %v, want nil", *got)
	}
	if got := ClosesAt("2026-12-29T00:00:00"); got != nil {
		t.Fatalf("ClosesAt no tz = %v, want nil", *got)
	}
}

func TestIsRepost(t *testing.T) {
	if IsRepost(nil) || IsRepost([]string{}) || IsRepost([]string{""}) {
		t.Fatal("empty track should not be repost")
	}
	if IsRepost([]string{"2026-09-09T00:00:00.000Z"}) {
		t.Fatal("single date should not be repost")
	}
	if IsRepost([]string{"2026-09-09T00:00:00.000Z", "2026-09-09T00:00:00.000Z"}) {
		t.Fatal("duplicate dates should not be repost")
	}
	if !IsRepost([]string{"2026-09-09T00:00:00.000Z", "2026-11-24T00:00:00.000Z"}) {
		t.Fatal("two dates should be repost")
	}
	if !IsRepost([]string{"2026-09-09", "2026-11-24", "2026-12-01"}) {
		t.Fatal("three dates should be repost")
	}
}

func TestDescriptionText(t *testing.T) {
	raw := `<div><p>Job Description</p><p>Line&nbsp;one<br/>Line &amp; two</p></div>`
	got := DescriptionText(raw)
	if got == nil || *got != "Job Description\nLine one\nLine & two" {
		t.Fatalf("DescriptionText = %v", got)
	}

	raw = `<style>.x{color:red}</style><SCRIPT type="text/javascript">alert(1)</SCRIPT><div>A</div>`
	got = DescriptionText(raw)
	if got == nil || *got != "A" {
		t.Fatalf("DescriptionText script/style = %v", got)
	}

	raw = "<div><p>  Line\t  with   spaces  </p><br /><h2>Head</h2><ul><li>One</li><li>Two</li></ul></div>"
	got = DescriptionText(raw)
	want := "Line with spaces\nHead\nOne\nTwo"
	if got == nil || *got != want {
		t.Fatalf("DescriptionText normalization = %q, want %q", ptrString(got), want)
	}

	if got := DescriptionText("<div>  <script>x</script> </div>"); got != nil {
		t.Fatalf("DescriptionText empty = %q, want nil", *got)
	}
	if got := DescriptionText(""); got != nil {
		t.Fatalf("DescriptionText empty string = %v, want nil", got)
	}
}

func ptrString(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

func TestNewUUIDv4(t *testing.T) {
	re := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	a, err := NewUUIDv4()
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewUUIDv4()
	if err != nil {
		t.Fatal(err)
	}
	if !re.MatchString(a) || !re.MatchString(b) {
		t.Fatalf("bad uuid: %q %q", a, b)
	}
	if a == b {
		t.Fatal("uuid calls returned same value")
	}
}

func TestMarshalGolden(t *testing.T) {
	posted := "2026-09-15T00:00:00.000+0000"
	desc := "<b> & text"
	e := Event{
		EventID:    "5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43",
		DetectedAt: "2026-12-29T21:05:00.123Z",
		Source:     "rbc-phenom-daemon",
		Posting: Posting{
			ReqID:           "R-0000187978",
			URL:             "https://jobs.rbc.com/ca/en/job/R-0000187978/Investment-Advisor",
			Company:         "RBC",
			Title:           "Investment Advisor",
			Location:        "NORTH VANCOUVER, British Columbia, Canada",
			PostedAt:        &posted,
			ClosesAt:        nil,
			DescriptionText: &desc,
			IsRepost:        false,
		},
	}
	got, err := Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"event_id":"5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43","detected_at":"2026-12-29T21:05:00.123Z","source":"rbc-phenom-daemon","posting":{"req_id":"R-0000187978","url":"https://jobs.rbc.com/ca/en/job/R-0000187978/Investment-Advisor","company":"RBC","title":"Investment Advisor","location":"NORTH VANCOUVER, British Columbia, Canada","posted_at":"2026-09-15T00:00:00.000+0000","closes_at":null,"description_text":"<b> & text","is_repost":false}}` + "\n"
	if string(got) != want {
		t.Fatalf("Marshal mismatch:\n got: %s\nwant: %s", got, want)
	}
	if strings.Count(string(got), "\n") != 1 || !strings.HasSuffix(string(got), "\n") {
		t.Fatalf("Marshal must be single line with one trailing newline: %q", got)
	}
	if strings.Contains(string(got), `\u003c`) {
		t.Fatal("Marshal must not HTML-escape")
	}
}
