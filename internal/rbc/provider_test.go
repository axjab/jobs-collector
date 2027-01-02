package rbc

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jobscollector/internal/source"
)

func providerSettings() source.HTTPSettings {
	return source.HTTPSettings{
		UserAgent:             "TestBrowser/1.0",
		RequestTimeoutSeconds: 5,
		MaxRetries:            0,
		DetailMinIntervalMS:   0,
	}
}

func TestNewProviderValidAndInvalidOptions(t *testing.T) {
	valid := `{"base_url":"https://jobs.rbc.com","slices":[{"name":"ottawa","selected_fields":{"city":["OTTAWA"]}},{"name":"kw","keywords":"analyst"}]}`
	p, err := NewProvider(json.RawMessage(valid), providerSettings())
	if err != nil {
		t.Fatalf("NewProvider valid: %v", err)
	}
	if p == nil {
		t.Fatal("nil provider")
	}

	cases := []struct {
		name    string
		options string
		wantSub string
	}{
		{"unknown field", `{"base_url":"https://jobs.rbc.com","mystery":1}`, "unknown field"},
		{"empty base_url", `{"base_url":"","slices":[]}`, "base_url"},
		{"trailing slash", `{"base_url":"https://jobs.rbc.com/","slices":[]}`, "trailing slash"},
		{"duplicate slice", `{"base_url":"https://jobs.rbc.com","slices":[{"name":"a","keywords":"x"},{"name":"a","keywords":"y"}]}`, "duplicate slice"},
		{"empty slice name", `{"base_url":"https://jobs.rbc.com","slices":[{"name":"","keywords":"x"}]}`, "name"},
		{"empty slice selector", `{"base_url":"https://jobs.rbc.com","slices":[{"name":"a","keywords":" "}]}`, "requires"},
		{"empty selected fields", `{"base_url":"https://jobs.rbc.com","slices":[{"name":"a","selected_fields":{"city":[]}}]}`, "requires"},
		{"malformed json", `{`, "options"},
		{"trailing data", `{"base_url":"https://jobs.rbc.com","slices":[]} {}`, "trailing"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewProvider(json.RawMessage(tc.options), providerSettings())
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("error = %q, want substring %q", err, tc.wantSub)
			}
		})
	}
}

func TestProviderEnrichRejectsMismatchedDetail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(detailHTML("R-0000999999", "Wrong Job")))
	}))
	defer srv.Close()
	p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`","slices":[]}`), providerSettings())
	if err != nil {
		t.Fatal(err)
	}
	item := source.Item{
		ID:         "rbc:R-0000195394",
		ExternalID: "R-0000195394",
		URL:        canonicalURL(srv.URL, "R-0000195394", "Director-Transaction-Services"),
	}
	if _, err := p.Enrich(context.Background(), item); err == nil {
		t.Fatal("expected mismatch error")
	}
}

func detailHTML(reqID, title string) string {
	job := map[string]any{
		"reqId":    reqID,
		"jobId":    reqID,
		"title":    title,
		"location": "TORONTO, Ontario, Canada",
	}
	ddo := map[string]any{"jobDetail": map[string]any{"status": 200, "data": map[string]any{"job": job}}}
	b, _ := json.Marshal(ddo)
	return `<html><script>var phApp = phApp || {}; phApp.ddo = ` + string(b) + `;</script></html>`
}

func TestItemFromURL(t *testing.T) {
	p, err := NewProvider(json.RawMessage(`{"base_url":"https://jobs.rbc.com"}`), providerSettings())
	if err != nil {
		t.Fatal(err)
	}
	const want = "https://jobs.rbc.com/ca/en/job/R-0000193305/Analyst"
	for _, in := range []string{
		want,
		want + "/",
		"https://jobs.rbc.com/ca/en/job/RBCAA0088R0000193305EXTERNALENCA/Analyst",
	} {
		item, err := p.ItemFromURL(in)
		if err != nil || item.ExternalID != "R-0000193305" || item.URL != want {
			t.Errorf("ItemFromURL(%q) = %+v, %v", in, item, err)
		}
	}
	for _, in := range []string{
		"https://jobs.scotiabank.com/ca/en/job/R-0000193305/Analyst",
		"http://jobs.rbc.com/ca/en/job/R-0000193305/Analyst",
		"https://user@jobs.rbc.com/ca/en/job/R-0000193305/Analyst",
		want + "?utm=x",
		want + "#apply",
		want + "/extra",
		"https://jobs.rbc.com/ca/en/job/R-0000193305",
		"https://jobs.rbc.com/ca/en/job/nope/Analyst",
		"R-0000193305",
	} {
		if item, err := p.ItemFromURL(in); err == nil {
			t.Errorf("ItemFromURL(%q) accepted: %+v", in, item)
		}
	}
}

func TestEnrichMapsStructuredDetail(t *testing.T) {
	const reqID = "R-0000188041"
	var base string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		job := map[string]any{
			"reqId": reqID, "title": "Student Analyst",
			"type": "Full time", "jobType": "Student/Coop", "workerSubType": "Student/Coop (Fixed Term)",
			"workerTypeDes": "Employee", "workHours": "37.5",
			"applyUrl":                    "https://rbc.wd3.myworkdayjobs.com/job/x_R-0000188041/apply",
			"postedDate":                  "2026-09-18T00:00:00.000+0000",
			"postingEndDate":              "2027-01-26",
			"description":                 "<p>Applications will be accepted until 11:59 PM on the day prior to the application deadline date above</p>",
			"multi_location":              []map[string]any{{"location": "TORONTO, Ontario, Canada", "address": "600 QUEENS PLATE DR", "city": "TORONTO", "postalCode": "M9W 0A4", "country": "Canada"}},
			"standardised_multi_location": []map[string]any{{"standardisedStateCode": "ON"}},
		}
		ddo, _ := json.Marshal(map[string]any{"jobDetail": map[string]any{"data": map[string]any{"job": job}}})
		_, _ = w.Write([]byte(`<html><head><link rel="canonical" href="` + base + `/ca/en/job/RBCAA0088R0000188041EXTERNALENCA/Student-Analyst?utm=x"></head><script>phApp.ddo = ` + string(ddo) + `;</script></html>`))
	}))
	defer srv.Close()
	base = srv.URL
	p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`"}`), providerSettings())
	if err != nil {
		t.Fatal(err)
	}
	j, err := p.Enrich(context.Background(), source.Item{ExternalID: reqID, URL: canonicalURL(srv.URL, reqID, "Student-Analyst")})
	if err != nil {
		t.Fatal(err)
	}
	if want := srv.URL + "/ca/en/job/RBCAA0088R0000188041EXTERNALENCA/Student-Analyst"; j.URL != want {
		t.Fatalf("url = %q, want %q", j.URL, want)
	}
	if j.Source.URL != canonicalURL(srv.URL, reqID, "Student-Analyst") || ptrString(j.RequisitionID) != reqID {
		t.Fatalf("source/requisition = %+v %v", j.Source, j.RequisitionID)
	}
	if ptrString(j.ApplyURL) != "https://rbc.wd3.myworkdayjobs.com/job/x_R-0000188041/apply" {
		t.Fatalf("apply_url = %v", j.ApplyURL)
	}
	e := j.Employment
	if ptrString(e.Schedule) != "full_time" || ptrString(e.Term) != "fixed_term" || ptrString(e.Relationship) != "intern" ||
		e.HoursPerWeek == nil || *e.HoursPerWeek.Min != 37.5 {
		t.Fatalf("employment = %+v", e)
	}
	if ptrString(j.PostedOn) != "2026-09-18" || ptrString(j.ClosesOn) != "2027-01-25" {
		t.Fatalf("dates = %s %s", ptrString(j.PostedOn), ptrString(j.ClosesOn))
	}
	if len(j.Locations) != 1 || ptrString(j.Locations[0].City) != "Toronto" || ptrString(j.Locations[0].Region) != "ON" ||
		ptrString(j.Locations[0].Country) != "CA" || ptrString(j.Locations[0].PostalCode) != "M9W 0A4" {
		t.Fatalf("locations = %+v", j.Locations)
	}
}
