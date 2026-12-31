package scotiabank

import (
	"net/url"
	"strings"
	"testing"

	"jobscollector/internal/event"
	"jobscollector/internal/source"
)

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func ptrString(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

func TestCanonicalJobURL(t *testing.T) {
	base := mustURL(t, "https://jobs.scotiabank.com")
	accepts := []struct {
		in  string
		id  string
		url string
	}{
		{"/job/Example-Job/123456789/", "123456789", "https://jobs.scotiabank.com/job/Example-Job/123456789/"},
		{"/job/Example-Job/607749517", "607749517", "https://jobs.scotiabank.com/job/Example-Job/607749517"},
		{"https://jobs.scotiabank.com/job/Example-Job/123456789/", "123456789", "https://jobs.scotiabank.com/job/Example-Job/123456789/"},
		{"/job/Example%20Job/123456789/", "123456789", "https://jobs.scotiabank.com/job/Example%20Job/123456789/"},
	}
	for _, tc := range accepts {
		id, gotURL, ok := canonicalJobURL(base, tc.in)
		if !ok || id != tc.id || gotURL != tc.url {
			t.Errorf("canonicalJobURL(%q) = %q %q %v, want %q %q true", tc.in, id, gotURL, ok, tc.id, tc.url)
		}
	}
	rejects := []string{
		"",
		"not a url",
		"https://example.com/job/Example-Job/123456789/",
		"http://jobs.scotiabank.com/job/Example-Job/123456789/",
		"ftp://jobs.scotiabank.com/job/Example-Job/123456789/",
		"https://user@jobs.scotiabank.com/job/Example-Job/123456789/",
		"/job/Example-Job/not-numeric/",
		"/job/Example-Job/123456789/?tracking=1",
		"/job/Example-Job/123456789/#fragment",
		"/job/Example-Job/",
		"/job/Example-Job/123456789/extra",
		"javascript:alert(1)",
	}
	for _, in := range rejects {
		if id, got, ok := canonicalJobURL(base, in); ok {
			t.Errorf("canonicalJobURL(%q) accepted -> %q %q", in, id, got)
		}
	}
}

func TestResolveApplyURL(t *testing.T) {
	base := mustURL(t, "https://jobs.scotiabank.com")
	if got := resolveApplyURL(base, "/apply/123?source=web"); got == nil || *got != "https://jobs.scotiabank.com/apply/123?source=web" {
		t.Fatalf("relative apply = %v", got)
	}
	if got := resolveApplyURL(base, "https://jobs.scotiabank.com/apply/123"); got == nil || *got != "https://jobs.scotiabank.com/apply/123" {
		t.Fatalf("absolute apply = %v", got)
	}
	for _, raw := range []string{
		"",
		"https://example.com/apply/123",
		"//example.com/apply/123",
		"mailto:jobs@example.com",
		"javascript:alert(1)",
		"https://user@jobs.scotiabank.com/apply/123",
	} {
		if got := resolveApplyURL(base, raw); got != nil {
			t.Errorf("resolveApplyURL(%q) = %q, want nil", raw, *got)
		}
	}
}

func TestParseLocations(t *testing.T) {
	empty := parseLocations("")
	if empty == nil || len(empty) != 0 {
		t.Fatalf("empty locations = %#v, want non-nil empty", empty)
	}
	locs := parseLocations("Toronto, ON, CA, M5H 1H1")
	if len(locs) != 1 {
		t.Fatalf("locations = %+v", locs)
	}
	loc := locs[0]
	if loc.Label == nil || *loc.Label != "Toronto, ON, CA, M5H 1H1" ||
		loc.City == nil || *loc.City != "Toronto" ||
		loc.Region == nil || *loc.Region != "ON" ||
		loc.Country == nil || *loc.Country != "CA" {
		t.Fatalf("location = %+v", loc)
	}
	locs = parseLocations("  Ottawa, ON  ")
	if len(locs) != 1 || *locs[0].Label != "Ottawa, ON" ||
		locs[0].City == nil || *locs[0].City != "Ottawa" ||
		locs[0].Region == nil || *locs[0].Region != "ON" ||
		locs[0].Country != nil {
		t.Fatalf("partial location = %+v", locs)
	}
	locs = parseLocations("Remote")
	if len(locs) != 1 || *locs[0].Label != "Remote" || locs[0].City == nil || *locs[0].City != "Remote" ||
		locs[0].Region != nil || locs[0].Country != nil {
		t.Fatalf("single-part location = %+v", locs)
	}
}

func TestDetailLocations(t *testing.T) {
	d := detailData{AddressLocality: "Vancouver", AddressRegion: "BC", AddressCountry: "CA"}
	locs := detailLocations("Toronto, ON, CA, M5H 1H1", d)
	if len(locs) != 1 {
		t.Fatalf("locations = %+v", locs)
	}
	if locs[0].Label == nil || *locs[0].Label != "Toronto, ON, CA, M5H 1H1" ||
		locs[0].City == nil || *locs[0].City != "Vancouver" ||
		locs[0].Region == nil || *locs[0].Region != "BC" ||
		locs[0].Country == nil || *locs[0].Country != "CA" {
		t.Fatalf("metadata location = %+v", locs[0])
	}
	locs = detailLocations("Toronto, ON, CA", detailData{AddressLocality: "Vancouver"})
	if locs[0].City == nil || *locs[0].City != "Vancouver" || locs[0].Region != nil || locs[0].Country != nil {
		t.Fatalf("partial metadata location = %+v", locs[0])
	}
	locs = detailLocations("Toronto, ON, CA", detailData{})
	if locs[0].City == nil || *locs[0].City != "Toronto" || locs[0].Region == nil || *locs[0].Region != "ON" || locs[0].Country == nil || *locs[0].Country != "CA" {
		t.Fatalf("listing fallback location = %+v", locs[0])
	}
	locs = detailLocations("", detailData{AddressLocality: "Toronto"})
	if len(locs) != 1 || locs[0].Label != nil || locs[0].City == nil || *locs[0].City != "Toronto" {
		t.Fatalf("metadata-only location = %+v", locs)
	}
}

func TestPlainText(t *testing.T) {
	raw := `<div><p>Example &amp; Description</p><span class="jobdescription">Nested <b>text</b></span><img src="data:image/png;base64,TESTDATA"></div>`
	got := plainText(raw)
	want := "Example & Description\nNested text"
	if got == nil || *got != want {
		t.Fatalf("plainText = %q, want %q", ptrString(got), want)
	}
	if strings.Contains(ptrString(got), "TESTDATA") {
		t.Fatal("plainText retained image data")
	}

	raw = `<style>.x{color:red}</style><SCRIPT type="text/javascript">alert(1)</SCRIPT><div>A</div>`
	got = plainText(raw)
	if got == nil || *got != "A" {
		t.Fatalf("plainText script/style = %v", got)
	}

	raw = "<div><p>  Line\t  with   spaces  </p><br /><h2>Head</h2><ul><li>One</li><li>Two</li></ul></div>"
	got = plainText(raw)
	want = "Line with spaces\nHead\nOne\nTwo"
	if got == nil || *got != want {
		t.Fatalf("plainText normalization = %q, want %q", ptrString(got), want)
	}
	if got := plainText("<div> <script>x</script> </div>"); got != nil {
		t.Fatalf("plainText empty = %q, want nil", *got)
	}
	if got := plainText(""); got != nil {
		t.Fatal("plainText empty string should be nil")
	}
}

func TestSortDedupItems(t *testing.T) {
	items := []source.Item{
		{ExternalID: "987654321", Title: "second"},
		{ExternalID: "123456789", Title: "first"},
		{ExternalID: "123456789", Title: "duplicate"},
		{ExternalID: "", Title: "missing"},
		{ExternalID: "111111111", Title: "smallest"},
	}
	got := sortDedupItems(items)
	if len(got) != 3 {
		t.Fatalf("items = %+v", got)
	}
	if got[0].ExternalID != "111111111" || got[1].ExternalID != "123456789" || got[2].ExternalID != "987654321" {
		t.Fatalf("order = %+v", got)
	}
	if got[1].Title != "first" {
		t.Fatalf("dedup kept %q, want first", got[1].Title)
	}
}

func TestCleanText(t *testing.T) {
	if got := cleanText("  Example &amp; <b>Job</b>\n "); got != "Example & Job" {
		t.Fatalf("cleanText = %q", got)
	}
	if got := cleanText("<script>x</script><style>y</style>"); got != "" {
		t.Fatalf("cleanText scripts = %q", got)
	}
}

var _ = event.Location{}
