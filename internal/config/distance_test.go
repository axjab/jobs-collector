package config

import (
	"strings"
	"testing"
)

func TestLoadDistanceFilter(t *testing.T) {
	withSettings := func(settings string) string {
		return strings.Replace(validYAMLConfig, "sources:\n", settings+"sources:\n", 1)
	}
	const distance = "filter:\n  include:\n    - { field: distance, within: 100 }\n"
	const ottawa = "home: { lat: 45.4112, lon: -75.6981, country: CA, region: ON }\n"
	const onlyWithin = `config: filter.include[0]: field "distance" requires only within, a whole number of kilometres >= 1`

	cfg, err := Load(writeTempYAML(t, ".yaml", withSettings(ottawa+distance)))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Filter.UsesDistance() || *cfg.Filter.Include[0].Within != 100 {
		t.Fatalf("filter = %+v", cfg.Filter)
	}

	condition := func(c string) string { return ottawa + "filter:\n  include:\n    - " + c + "\n" }
	for name, tc := range map[string]struct{ settings, want string }{
		"no within":           {condition("{ field: distance }"), onlyWithin},
		"zero within":         {condition("{ field: distance, within: 0 }"), onlyWithin},
		"containing":          {condition("{ field: distance, within: 1, containing: [a] }"), onlyWithin},
		"one_of":              {condition("{ field: distance, within: 1, one_of: [remote] }"), onlyWithin},
		"within on title":     {condition("{ field: title, containing: [a], within: 1 }"), `config: filter.include[0]: field "title" does not support within`},
		"within on work_mode": {condition("{ field: work_mode, one_of: [remote], within: 1 }"), `config: filter.include[0]: field "work_mode" does not support within`},
		"incomplete home":     {"home: { lat: 1, lon: 2 }\n", `config: home: lat, lon and country are required`},
		"unknown home key":    {"home: { city: Ottawa }\n", `config: json: unknown field "city"`},
		"distance, no home":   {distance, `config: filter field "distance" requires home`},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Load(writeTempYAML(t, ".yaml", withSettings(tc.settings)))
			if err == nil || err.Error() != tc.want {
				t.Fatalf("error = %v, want %s", err, tc.want)
			}
		})
	}

	t.Run("home from environment", func(t *testing.T) {
		t.Setenv("JOBS_COLLECTOR_HOME_LAT", "60.4")
		t.Setenv("JOBS_COLLECTOR_HOME_LON", "5.3")
		t.Setenv("JOBS_COLLECTOR_HOME_COUNTRY", "NO")
		cfg, err := Load(writeTempYAML(t, ".yaml", withSettings(distance)))
		if err != nil || cfg.Home.Country != "NO" || *cfg.Home.Lat != 60.4 {
			t.Fatalf("home = %+v, err = %v", cfg.Home, err)
		}
	})

	t.Run("unquoted NO is Norway, not false", func(t *testing.T) {
		cfg, err := Load(writeTempYAML(t, ".yaml", withSettings("home: { lat: 60.4, lon: 5.3, country: NO }\n")))
		if err != nil || cfg.Home.Country != "NO" {
			t.Fatalf("home = %+v, err = %v", cfg.Home, err)
		}
	})
}

func TestExampleFilterFile(t *testing.T) {
	f, err := LoadFilterFile("../../etc/filter.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !f.UsesDistance() || len(f.Include) != 1 || *f.Include[0].Within != 100 {
		t.Fatalf("filter = %+v", f)
	}
}
