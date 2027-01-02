package proximity

import (
	"math"
	"testing"

	"jobscollector/internal/event"
)

func loc(city, region, country string) event.Location {
	l := event.Location{Text: city, City: event.Text(city), Region: event.Text(region), Country: event.Text(country)}
	if region != "" {
		l.Text = city + ", " + region
	}
	return l
}

func job(locs ...event.Location) event.Job {
	return event.Job{Title: "Analyst", Locations: locs}
}

func TestAssess(t *testing.T) {
	home, err := ParseHome("Ottawa, ON")
	if err != nil {
		t.Fatal(err)
	}
	on := func(city string) event.Job { return job(loc(city, "ON", "CA")) }
	with := func(j event.Job, mode, description string) event.Job {
		j.WorkMode, j.Description = event.Text(mode), event.Text(description)
		return j
	}
	vankleek := loc("Vankleel Hill", "ON", "CA")
	vankleek.PostalCode = new("K0B1R0")
	tower := event.Location{Text: "Putrajaya, Malaysia", City: new("Putrajaya"), Address: new("IOI CITY TOWER ONE")}

	// anyKM marks a distance that only has to be present.
	const anyKM = -1.0
	tests := []struct {
		name   string
		job    event.Job
		remote string
		km     *float64
		kept   bool // matches a 100 km distance filter
	}{
		{"ottawa", on("Ottawa"), "", new(0.0), true},
		{"casselman", on("Casselman"), "", new(49.2), true},
		{"cornwall", on("Cornwall"), "", new(87.7), true},
		{"brockville", on("Brockville"), "", new(91.2), true},
		{"manotick", on("Manotick"), "", new(anyKM), true},
		{"misspelled, postal code", job(vankleek), "", new(74.8), true},
		{"kingston", on("Kingston"), "", new(145.2), false},
		{"toronto plus gatineau", job(loc("Toronto", "ON", "CA"), loc("Gatineau", "QC", "CA")), "", new(351.5), false},
		{"gatineau, outside the province", job(loc("Gatineau", "QC", "CA")), "", new(anyKM), false},
		{"putrajaya by wording", job(event.Location{Text: "Putrajaya, Wilayah Persekutuan Kuala Lumpur, Malaysia", City: new("Putrajaya")}), "", new(14633.0), false},
		{"amsterdam", job(loc("Amsterdam", "", "NL")), "", new(5631.4), false},
		{"us state picks the town", job(loc("Ogdensburg", "NY", "US")), "", new(81.4), false},
		{"alias of a large city", job(loc("Bangalore", "", "IN")), "", new(12990.2), false},
		{"unknown town", job(loc("Nowhereville", "", "US")), "", nil, false},
		{"no country", job(event.Location{Text: "2 Locations"}), "", nil, false},
		{"bare extra city", job(loc("Montréal", "", "CA"), loc("Ottawa", "", "")), "", new(0.0), true},
		{"remote vancouver", with(job(loc("Vancouver", "BC", "CA")), "remote", ""), "confirmed", new(0.0), true},
		{"occasional remote", with(job(loc("Halifax", "NS", "CA")), "", "occasional remote work"), "possible", new(0.0), true},
		{"hybrid wfh", with(on("Toronto"), "hybrid", "WFH two days"), "possible", new(0.0), true},
		{"us plus cornwall", job(loc("New York", "NY", "US"), loc("Cornwall", "ON", "")), "", new(87.7), true},
		{"remote us", with(job(loc("New York", "NY", "US")), "remote", ""), "confirmed", new(anyKM), false},
		{"remote malaysia", with(job(tower), "", "remote"), "possible", new(anyKM), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			remote, km, local := home.Assess(tc.job)
			got := ""
			if remote != nil {
				got = *remote
			}
			if got != tc.remote {
				t.Errorf("remote = %q, want %q", got, tc.remote)
			}
			switch {
			case (km == nil) != (tc.km == nil):
				t.Errorf("distance_km = %v, want %v", value(km), value(tc.km))
			case km != nil && *tc.km != anyKM && math.Abs(*km-*tc.km) > 0.3:
				t.Errorf("distance_km = %v, want %v", *km, *tc.km)
			}
			if kept := local && *km <= 100; kept != tc.kept {
				t.Errorf("kept = %v, want %v (distance_km %v)", kept, tc.kept, value(km))
			}
		})
	}
}

func value(km *float64) any {
	if km == nil {
		return nil
	}
	return *km
}

func TestAssessWithoutHome(t *testing.T) {
	var home *Home
	if remote, km, _ := home.Assess(job(loc("Ottawa", "ON", "CA"))); remote != nil || km != nil {
		t.Fatalf("on-site = %v, %v; want nil, nil", remote, value(km))
	}
	remoteJob := job(loc("Ottawa", "ON", "CA"))
	remoteJob.Title = "Remote Analyst"
	if remote, km, local := home.Assess(remoteJob); remote == nil || km == nil || *km != 0 || !local {
		t.Fatalf("remote = %v, %v; want possible, 0", remote, value(km))
	}
}

func TestRemoteWording(t *testing.T) {
	for text, want := range map[string]bool{
		"Working from home": true, "work-from-home": true, "Télétravail possible": true,
		"TÉLÉTRAVAIL": true, "travail à distance": true, "teleworking": true,
		"tele-commute": true, "Remotely": true, "premotel": false, "homework from school": false,
	} {
		got := remoteness(event.Job{Title: text}) != nil
		if got != want {
			t.Errorf("%q: remote = %v, want %v", text, got, want)
		}
	}
}

func TestParseHome(t *testing.T) {
	if h, err := ParseHome(""); h != nil || err != nil {
		t.Fatalf("empty = %v, %v", h, err)
	}
	if h, err := ParseHome("Ottawa, ON"); h == nil || err != nil {
		t.Fatalf("Ottawa, ON = %v, %v", h, err)
	}
	for _, s := range []string{"Ottawa", "Atlantis, ON", "Ottawa, on"} {
		_, err := ParseHome(s)
		want := `home "` + s + `" is not a known Canadian place; use "City, PROVINCE", such as "Ottawa, ON"`
		if err == nil || err.Error() != want {
			t.Errorf("ParseHome(%q) error = %v, want %s", s, err, want)
		}
	}
}
