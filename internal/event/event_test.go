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
	posted := "2026-09-15T00:00:00.000+0000"
	desc := "<b> & text"
	e := Event{
		EventID:    "5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43",
		DetectedAt: "2026-12-29T21:05:00.123Z",
		Source:     "rbc",
		Posting: Posting{
			ID:              "rbc:R-0000187978",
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
	want := `{"event_id":"5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43","detected_at":"2026-12-29T21:05:00.123Z","source":"rbc","posting":{"id":"rbc:R-0000187978","url":"https://jobs.rbc.com/ca/en/job/R-0000187978/Investment-Advisor","company":"RBC","title":"Investment Advisor","location":"NORTH VANCOUVER, British Columbia, Canada","posted_at":"2026-09-15T00:00:00.000+0000","closes_at":null,"description_text":"<b> & text","is_repost":false}}` + "\n"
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
