package event

import (
	"regexp"
	"strings"
	"testing"
)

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
	canonical := "https://jobs.rbc.com/ca/en/job/R-0000187978/Investment-Advisor"
	e := Event{
		EventID:    "5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43",
		DetectedAt: "2026-12-29T21:05:00.123Z",
		Source:     "rbc",
		Posting: Posting{
			ID:           "rbc:R-0000187978",
			URL:          canonical,
			CanonicalURL: new(canonical),
			ApplyURL:     nil,
			Company:      new("RBC"),
			Title:        new("Investment Advisor"),
			Locations: []Location{{
				Label:   new("TORONTO, Ontario, Canada"),
				City:    new("Toronto"),
				Region:  new("Ontario"),
				Country: new("Canada"),
			}},
			WorkMode:        nil,
			PostedAt:        new("2026-09-15T00:00:00Z"),
			ClosesAt:        nil,
			DescriptionText: new("<b> & text"),
			Extra:           map[string]any{},
			DetailComplete:  true,
		},
	}
	got, err := Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"event_id":"5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43","detected_at":"2026-12-29T21:05:00.123Z","source":"rbc","posting":{"id":"rbc:R-0000187978","url":"https://jobs.rbc.com/ca/en/job/R-0000187978/Investment-Advisor","canonical_url":"https://jobs.rbc.com/ca/en/job/R-0000187978/Investment-Advisor","apply_url":null,"company":"RBC","title":"Investment Advisor","locations":[{"label":"TORONTO, Ontario, Canada","city":"Toronto","region":"Ontario","country":"Canada"}],"work_mode":null,"posted_at":"2026-09-15T00:00:00Z","closes_at":null,"description_text":"<b> & text","extra":{},"detail_complete":true}}` + "\n"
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

func TestMarshalNormalizesEmptyCollections(t *testing.T) {
	got, err := Marshal(Event{
		EventID: "id", DetectedAt: "2026-12-30T00:00:00.000Z", Source: "src",
		Posting: Posting{ID: "src:1", URL: "https://example.test/1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)
	if !strings.Contains(s, `"locations":[]`) || !strings.Contains(s, `"extra":{}`) {
		t.Fatalf("empty collections not normalized: %s", s)
	}
}

func TestMarshalRejectsInvalidWorkMode(t *testing.T) {
	e := Event{EventID: "id", DetectedAt: "2026-12-30T00:00:00.000Z", Source: "src",
		Posting: Posting{ID: "src:1", URL: "https://example.test/1", WorkMode: new("travel")}}
	if _, err := Marshal(e); err == nil {
		t.Fatal("expected invalid work_mode error")
	}
}

func TestNormalizeTimestamp(t *testing.T) {
	cases := []struct {
		in   string
		want *string
	}{
		{"", nil},
		{"   ", nil},
		{"2026-12-01T00:00:00.000+0000", new("2026-12-01T00:00:00Z")},
		{"2026-12-01T00:00:00.000+0200", new("2026-11-30T22:00:00Z")},
		{"2026-12-01T00:00:00Z", new("2026-12-01T00:00:00Z")},
		{"2026-12-01T12:34:56.789Z", new("2026-12-01T12:34:56.789Z")},
		{"2026-12-01", new("2026-12-01T00:00:00Z")},
		{"Dec 30, 2026", new("2026-12-30T00:00:00Z")},
		{"Thu Dec 03 02:00:00 UTC 2026", new("2026-12-03T02:00:00Z")},
		{"not-a-date", nil},
		{"2026-12-01T00:00:00", nil},
		{"Dec 99, 2026", nil},
	}
	for _, tc := range cases {
		got := NormalizeTimestamp(tc.in)
		if tc.want == nil {
			if got != nil {
				t.Errorf("NormalizeTimestamp(%q) = %q, want nil", tc.in, *got)
			}
			continue
		}
		if got == nil || *got != *tc.want {
			t.Errorf("NormalizeTimestamp(%q) = %v, want %q", tc.in, got, *tc.want)
		}
	}
}
