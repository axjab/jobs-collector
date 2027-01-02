package workday

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jobscollector/internal/event"
	"jobscollector/internal/source"
)

func newProvider(t *testing.T, baseURL string) *Provider {
	t.Helper()
	p, err := NewProvider(
		json.RawMessage(`{"base_url":"`+baseURL+`","company":"TD","domain":"td.com"}`),
		source.HTTPSettings{UserAgent: "TestBrowser/1.0", RequestTimeoutSeconds: 5, MaxRetries: 2},
	)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// listingServer serves total postings. Like Workday it reports the total on the
// first page only, sets a cookie, and challenges requests that do not return it.
func listingServer(t *testing.T, total, failOffset int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := r.Cookie("session"); err != nil {
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "1", Path: "/"})
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		var body struct{ Limit, Offset int }
		if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&body) != nil || body.Limit > 20 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if body.Offset == failOffset {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		postings := []map[string]any{}
		for i := body.Offset; i < total && i < body.Offset+body.Limit; i++ {
			postings = append(postings, map[string]any{
				"title": "Role", "externalPath": fmt.Sprintf("/job/Toronto-ON/Role_R_%d", 1000+i), "locationsText": "2 Locations",
			})
		}
		reported := 0
		if body.Offset == 0 {
			reported = total
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"total": reported, "jobPostings": postings})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFullPagesThroughListing(t *testing.T) {
	srv := listingServer(t, 45, -1)
	res := newProvider(t, srv.URL+"/Careers").Full(context.Background())
	if !res.Complete || len(res.Items) != 45 || len(res.Anomalies) != 0 || res.Stats["pages"] != 3 {
		t.Fatalf("result = complete:%v items:%d stats:%v anomalies:%v", res.Complete, len(res.Items), res.Stats, res.Anomalies)
	}
	want := source.Item{ExternalID: "R_1000", URL: srv.URL + "/Careers/job/Toronto-ON/Role_R_1000", Title: "Role"}
	if res.Items[0] != want {
		t.Fatalf("item = %+v, want %+v", res.Items[0], want)
	}
}

func TestFullResumesAtFailedPage(t *testing.T) {
	srv := listingServer(t, 45, 20)
	p := newProvider(t, srv.URL+"/Careers")
	res := p.Full(context.Background())
	if res.Complete || len(res.Items) != 20 || len(res.Anomalies) != 1 || res.Anomalies[0].Kind != "listing_failed" {
		t.Fatalf("result = complete:%v items:%d anomalies:%v", res.Complete, len(res.Items), res.Anomalies)
	}

	healthy := listingServer(t, 45, -1)
	p.api = healthy.URL + "/wday/cxs/127/Careers"
	res = p.Full(context.Background())
	if !res.Complete || len(res.Items) != 25 || res.Items[0].ExternalID != "R_1020" || len(res.Anomalies) != 0 {
		t.Fatalf("resumed = complete:%v items:%d anomalies:%v", res.Complete, len(res.Items), res.Anomalies)
	}
	if res = p.Full(context.Background()); !res.Complete || len(res.Items) != 45 {
		t.Fatalf("next pass = complete:%v items:%d, want a fresh 45", res.Complete, len(res.Items))
	}
}

func TestFastReadsFirstPageOnly(t *testing.T) {
	srv := listingServer(t, 45, 20)
	res := newProvider(t, srv.URL+"/Careers").Fast(context.Background())
	if !res.Complete || len(res.Items) != 20 || len(res.Anomalies) != 0 {
		t.Fatalf("result = complete:%v items:%d anomalies:%v", res.Complete, len(res.Items), res.Anomalies)
	}
}

func TestItemFromURL(t *testing.T) {
	p := newProvider(t, "https://td.wd3.myworkdayjobs.com/TD_Bank_Careers")
	const base = "https://td.wd3.myworkdayjobs.com"
	for in, id := range map[string]string{
		base + "/TD_Bank_Careers/job/Toronto-Ontario/Analyst_R_1513765":          "R_1513765",
		base + "/en-US/TD_Bank_Careers/job/Toronto-Ontario/Analyst_R260008914-1": "R260008914-1",
		base + "/fr-CA/TD_Bank_Careers/job/x/XMLNAME-2028-Analyst_2625311-1":     "2625311-1",
	} {
		item, err := p.ItemFromURL(in)
		wantURL := strings.Replace(strings.Replace(in, "/en-US", "", 1), "/fr-CA", "", 1)
		if err != nil || item.ExternalID != id || item.URL != wantURL {
			t.Errorf("ItemFromURL(%q) = %+v, %v", in, item, err)
		}
	}
	for _, in := range []string{
		"https://bmo.wd3.myworkdayjobs.com/TD_Bank_Careers/job/x/Analyst_R_1",
		base + "/External/job/x/Analyst_R_1",
		base + "/TD_Bank_Careers/job/x/Analyst_R_1?source=x",
		base + "/TD_Bank_Careers/job/x/Analyst",
		base + "/TD_Bank_Careers",
	} {
		if item, err := p.ItemFromURL(in); err == nil {
			t.Errorf("ItemFromURL(%q) accepted: %+v", in, item)
		}
	}
}

func TestEnrich(t *testing.T) {
	const path = "/job/Toronto-ON-CAN/Analyst_R260008914-1"
	var base string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/wday/cxs/127/External"+path {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jobPostingInfo": map[string]any{
			"title": "Analyst", "jobPostingId": "Analyst_R260008914-1", "jobReqId": "R260008914",
			"jobDescription": "<p>Application Deadline:</p><p>02/28/2027</p><p>Hours: 37.5</p>",
			"location":       "Toronto, ON, CAN", "additionalLocations": []string{"7250 Mile End, Montreal, Quebec", "New York, NY"},
			"country": map[string]any{"descriptor": "Canada"}, "startDate": "2027-01-01", "endDate": "2027-03-01",
			"timeType": "Full time", "remoteType": "The work arrangement for the position is hybrid work",
			"canApply": true, "externalUrl": base + "/External" + path,
		}})
	}))
	defer srv.Close()
	base = srv.URL
	p := newProvider(t, srv.URL+"/External")
	j, err := p.Enrich(context.Background(), source.Item{ExternalID: "R260008914-1", URL: srv.URL + "/External" + path})
	if err != nil {
		t.Fatal(err)
	}
	if err := event.Seal(&j); err != nil {
		t.Fatal(err)
	}
	str := func(s *string) string {
		if s == nil {
			return "-"
		}
		return *s
	}
	got := fmt.Sprint(j.Source.Board, " ", j.Title, " ", str(j.RequisitionID), " ", str(j.ApplyURL), " ", str(j.PostedOn), " ",
		str(j.ClosesOn), " ", str(j.WorkMode), " ", str(j.Employment.Schedule), " ", *j.Employment.HoursPerWeek.Min)
	want := "127/External Analyst R260008914 " + srv.URL + "/External" + path + "/apply 2027-01-01 2027-02-28 hybrid full_time 37.5"
	if got != want {
		t.Fatalf("job:\n got %s\nwant %s", got, want)
	}
	var places []string
	for _, l := range j.Locations {
		places = append(places, str(l.City)+"/"+str(l.Region)+"/"+str(l.Country))
	}
	if strings.Join(places, " ") != "Toronto/ON/CA Montreal/QC/- New York/NY/-" {
		t.Fatalf("locations = %v", places)
	}

	if _, err := p.Enrich(context.Background(), source.Item{ExternalID: "R260008914-2", URL: srv.URL + "/External" + path}); err == nil {
		t.Fatal("expected posting id mismatch")
	}
}

func TestClosesOnWithoutStatedDeadline(t *testing.T) {
	if got := closesOn("2027-02-01", nil); got == nil || *got != "2027-01-31" {
		t.Fatalf("closesOn = %v", got)
	}
	if got := closesOn("", nil); got != nil {
		t.Fatalf("closesOn empty = %q", *got)
	}
}
