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

func sampleJob() Job {
	return Job{
		Source:      Source{Provider: "phenom", Board: "jobs.rbc.com", PostingID: "R-1", URL: "https://jobs.rbc.com/a"},
		URL:         "https://jobs.rbc.com/a",
		Title:       "Analyst <\u2028> \\u2029",
		Company:     Company{Name: new("RBC")},
		Employment:  Employment{HoursPerWeek: &Range{Min: new(37.5), Max: new(40.0)}},
		Description: new("<b> & text"),
		Status:      StatusOpen,
		ObservedAt:  "2026-12-30T00:00:00.000Z",
	}
}

func TestSealAndMarshal(t *testing.T) {
	j := sampleJob()
	if err := Seal(&j); err != nil {
		t.Fatal(err)
	}
	got, err := Marshal(Event{EventID: "e1", Job: j})
	if err != nil {
		t.Fatal(err)
	}
	// content_hash was computed independently with the rfc8785 Python package.
	want := `{"event_id":"e1","job":{"schema_version":1,"id":"phenom:jobs.rbc.com:R-1","source":{"provider":"phenom","board":"jobs.rbc.com","posting_id":"R-1","url":"https://jobs.rbc.com/a"},"requisition_id":null,"url":"https://jobs.rbc.com/a","apply_url":null,"title":"Analyst <\u2028> \\u2029","company":{"name":"RBC","domain":null},"agency":null,"department":null,"locations":[],"work_mode":null,"eligible_countries":[],"employment":{"schedule":null,"term":null,"relationship":null,"hours_per_week":{"min":37.5,"max":40},"term_months":null},"pay":[],"posted_on":null,"closes_on":null,"language":null,"description":"<b> & text","description_complete":false,"status":"open","observed_at":"2026-12-30T00:00:00.000Z","content_hash":"HASH","extra":{}},"remote":null,"distance_km":null}` + "\n"
	want = strings.Replace(want, "HASH", j.ContentHash, 1)
	if string(got) != want {
		t.Fatalf("Marshal mismatch:\n got: %s\nwant: %s", got, want)
	}
	const independent = "sha256:443c61e9dbe9c85ec8ff8abba982a70e5fab513dc7149854b0cdf27d797cf210"
	if j.ContentHash != independent {
		t.Fatalf("content_hash = %s, want %s", j.ContentHash, independent)
	}
}

func TestContentHashIgnoresObservation(t *testing.T) {
	base := sampleJob()
	if err := Seal(&base); err != nil {
		t.Fatal(err)
	}
	refetch := sampleJob()
	refetch.ObservedAt = "2027-01-02T00:00:00.000Z"
	refetch.Source.URL = "https://jobs.rbc.com/a?from=search"
	refetch.Extra = map[string]any{"k": "v"}
	if err := Seal(&refetch); err != nil {
		t.Fatal(err)
	}
	if refetch.ContentHash != base.ContentHash {
		t.Fatalf("refetch changed hash: %s != %s", refetch.ContentHash, base.ContentHash)
	}
	edited := sampleJob()
	edited.Description = new("changed")
	if err := Seal(&edited); err != nil {
		t.Fatal(err)
	}
	if edited.ContentHash == base.ContentHash {
		t.Fatal("edit kept the same hash")
	}
}

func TestSealEscapesIDPartsAndRejectsIncomplete(t *testing.T) {
	j := sampleJob()
	j.Source.Board = "127.0.0.1:8080"
	j.Source.PostingID = "a 50%"
	if err := Seal(&j); err != nil {
		t.Fatal(err)
	}
	if j.ID != "phenom:127.0.0.1%3A8080:a%2050%25" {
		t.Fatalf("id = %q", j.ID)
	}
	for name, mutate := range map[string]func(*Job){
		"no title":     func(j *Job) { j.Title = "" },
		"no url":       func(j *Job) { j.URL = "" },
		"no provider":  func(j *Job) { j.Source.Provider = "" },
		"bad workmode": func(j *Job) { j.WorkMode = new("travel") },
	} {
		j := sampleJob()
		mutate(&j)
		if err := Seal(&j); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestDayRegionCountry(t *testing.T) {
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	for in, want := range map[string]string{
		"":                             "",
		"2026-12-01T23:30:00.000-0500": "2026-12-01",
		"2026-12-01":                   "2026-12-01",
		"Dec 30, 2026":                 "2026-12-30",
		"Fri Dec 18 00:00:00 UTC 2026": "2026-12-18",
		"not-a-date":                   "",
		"Dec 99, 2026":                 "",
	} {
		if got := str(Day(in)); got != want {
			t.Errorf("Day(%q) = %q, want %q", in, got, want)
		}
	}
	if str(Region(" ON ")) != "ON" || Region("Ontario") != nil {
		t.Error("Region must keep only subdivision codes")
	}
	if str(Country("Canada")) != "CA" || str(Country("PE")) != "PE" || Country("Atlantis") != nil {
		t.Error("Country must yield alpha-2 codes or nil")
	}
}
