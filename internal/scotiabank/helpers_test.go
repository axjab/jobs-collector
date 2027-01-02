package scotiabank

import (
	"net/url"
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
	if loc.Text != "Toronto, ON, CA, M5H 1H1" ||
		loc.City == nil || *loc.City != "Toronto" ||
		loc.Region == nil || *loc.Region != "ON" ||
		loc.Country == nil || *loc.Country != "CA" {
		t.Fatalf("location = %+v", loc)
	}
	locs = parseLocations("  Ottawa, ON  ")
	if len(locs) != 1 || locs[0].Text != "Ottawa, ON" ||
		locs[0].City == nil || *locs[0].City != "Ottawa" ||
		locs[0].Region == nil || *locs[0].Region != "ON" ||
		locs[0].Country != nil {
		t.Fatalf("partial location = %+v", locs)
	}
	locs = parseLocations("Remote")
	if len(locs) != 1 || locs[0].Text != "Remote" || locs[0].City == nil || *locs[0].City != "Remote" ||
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
	if locs[0].Text != "Vancouver, BC, CA" ||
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
	if len(locs) != 1 || locs[0].Text != "Toronto" || locs[0].City == nil || *locs[0].City != "Toronto" {
		t.Fatalf("metadata-only location = %+v", locs)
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
