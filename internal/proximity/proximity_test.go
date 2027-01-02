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
	home := mustHome(t, 45.4112, -75.6981, "CA")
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
		{"toronto plus gatineau", job(loc("Toronto", "ON", "CA"), loc("Gatineau", "QC", "CA")), "", new(anyKM), true},
		{"across a provincial border", job(loc("Gatineau", "QC", "CA")), "", new(anyKM), true},
		{"putrajaya by wording", job(event.Location{Text: "Putrajaya, Wilayah Persekutuan Kuala Lumpur, Malaysia", City: new("Putrajaya")}), "", new(14633.0), false},
		{"amsterdam", job(loc("Amsterdam", "", "NL")), "", new(5631.4), false},
		{"us state picks the town", job(loc("Ogdensburg", "NY", "US")), "", new(81.4), true},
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
			remote, km := home.Assess(tc.job)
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
			if kept := km != nil && *km <= 100; kept != tc.kept {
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

func mustHome(t *testing.T, lat, lon float64, country string) *Home {
	t.Helper()
	h, err := NewHome(Settings{Lat: &lat, Lon: &lon, Country: country})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestAssessAbroad(t *testing.T) {
	boston := mustHome(t, 42.3584, -71.0598, "US")
	paris := mustHome(t, 48.8534, 2.3488, "FR")
	vermont := mustHome(t, 44.4653, -72.6846, "US")
	remoteIn := func(country string) event.Job {
		j := job(loc("Somewhere", "", country))
		j.Title = "Remote Analyst"
		return j
	}
	portland := event.Location{Text: "Portland, Maine, United States of America", City: new("Portland"), Country: new("US")}
	for name, tc := range map[string]struct {
		home *Home
		job  event.Job
		km   float64
	}{
		"nearby town":            {boston, job(loc("Cambridge", "MA", "US")), 4.8},
		"across a state line":    {boston, job(loc("Nashua", "NH", "US")), 57},
		"state by name":          {boston, job(portland), 160},
		"state code, no country": {boston, job(loc("Cambridge", "MA", "")), 4.8},
		"remote at home":         {boston, remoteIn("US"), 0},
		"another country":        {paris, job(loc("London", "", "GB")), 344},
		"same country":           {paris, job(loc("Versailles", "", "FR")), 17},
		"remote in France":       {paris, remoteIn("FR"), 0},
		"small town":             {vermont, job(loc("Bethel", "VT", "US")), 70},
		"across a border":        {boston, job(loc("Toronto", "ON", "CA")), 690},
	} {
		if _, km := tc.home.Assess(tc.job); km == nil || math.Abs(*km-tc.km) > max(1, tc.km*0.02) {
			t.Errorf("%s: distance_km = %v, want %v", name, value(km), tc.km)
		}
	}
}

func TestAssessWithoutHome(t *testing.T) {
	var home *Home
	j := job(loc("Ottawa", "ON", "CA"))
	j.Title = "Remote Analyst"
	if remote, km := home.Assess(j); remote == nil || km != nil {
		t.Fatalf("= %v, %v; want possible, nil", remote, value(km))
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

func TestNewHome(t *testing.T) {
	if h, err := NewHome(Settings{}); h != nil || err != nil {
		t.Fatalf("empty = %v, %v", h, err)
	}
	at := func(lat, lon float64, country string) Settings {
		return Settings{Lat: &lat, Lon: &lon, Country: country}
	}
	const missing = "home: lat, lon and country are required"
	const outOfRange = "home: lat must be between -90 and 90 and lon between -180 and 180"
	for name, tc := range map[string]struct {
		s    Settings
		want string
	}{
		"no country":   {at(1, 2, ""), missing},
		"no lat":       {Settings{Lon: new(1.0), Country: "CA"}, missing},
		"country only": {Settings{Country: "CA"}, missing},
		"lat range":    {at(91, 0, "CA"), outOfRange},
		"nan":          {at(math.NaN(), 0, "CA"), outOfRange},
		"country":      {at(1, 2, "UK"), `home: country "UK" is not an ISO 3166-1 alpha-2 code, such as CA or US`},
	} {
		if _, err := NewHome(tc.s); err == nil || err.Error() != tc.want {
			t.Errorf("%s: error = %v, want %s", name, err, tc.want)
		}
	}
}
