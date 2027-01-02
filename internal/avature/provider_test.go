package avature

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"jobscollector/internal/source"
)

func newProvider(t *testing.T, baseURL string) *Provider {
	t.Helper()
	p, err := NewProvider(
		json.RawMessage(`{"base_url":"`+baseURL+`","company":"National Bank","domain":"nbc.ca"}`),
		source.HTTPSettings{UserAgent: "TestBrowser/1.0", RequestTimeoutSeconds: 5},
	)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func searchServer(t *testing.T, total int) *httptest.Server {
	t.Helper()
	var base string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		offset, _ := strconv.Atoi(r.URL.Query().Get("jobOffset"))
		fmt.Fprintf(w, `<div aria-label="%d result(s)"></div><table><tr><th>Title</th></tr>`, total)
		for i := offset; i < total && i < offset+20; i++ {
			fmt.Fprintf(w, `<tr><th><a class="link" data-map="job-detail-link" href="%s/en_CA/careers/JobDetail/Role/%d" title="x">
  Role &amp; %d </a></th><td> Montreal, Quebec </td><td>Hybrid</td></tr>`, base, 100+i, i)
		}
		fmt.Fprint(w, `</table>`)
	}))
	t.Cleanup(srv.Close)
	base = srv.URL
	return srv
}

func TestFullPagesThroughSearch(t *testing.T) {
	srv := searchServer(t, 45)
	res := newProvider(t, srv.URL+"/en_CA/careers").Full(context.Background())
	if !res.Complete || len(res.Items) != 45 || len(res.Anomalies) != 0 || res.Stats["pages"] != 3 {
		t.Fatalf("result = complete:%v items:%d stats:%v anomalies:%v", res.Complete, len(res.Items), res.Stats, res.Anomalies)
	}
	want := source.Item{ExternalID: "100", URL: srv.URL + "/en_CA/careers/JobDetail/Role/100", Title: "Role & 0", Location: "Montreal, Quebec"}
	if res.Items[0] != want {
		t.Fatalf("item = %+v, want %+v", res.Items[0], want)
	}
}

func TestSearchRejectsUnrelatedPage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `<html><h1>Maintenance</h1></html>`)
	}))
	defer srv.Close()
	res := newProvider(t, srv.URL+"/en_CA/careers").Full(context.Background())
	if res.Complete || len(res.Anomalies) != 1 || res.Anomalies[0].Kind != "listing_failed" {
		t.Fatalf("result = %+v", res)
	}
}

func TestItemFromURL(t *testing.T) {
	p := newProvider(t, "https://emplois.bnc.ca/en_CA/careers")
	const want = "https://emplois.bnc.ca/en_CA/careers/JobDetail/A3V80-ADJOINT/37669"
	for _, in := range []string{
		want,
		"https://emplois.bnc.ca/fr_CA/careers/JobDetail/A3V80-ADJOINT/37669",
		"https://emplois.bnc.ca/careers/JobDetail/A3V80-ADJOINT/37669/",
	} {
		item, err := p.ItemFromURL(in)
		if err != nil || item.ExternalID != "37669" || item.URL != want {
			t.Errorf("ItemFromURL(%q) = %+v, %v", in, item, err)
		}
	}
	for _, in := range []string{
		"https://jobs.nbc.ca/careers/JobDetail/A/1",
		"https://emplois.bnc.ca/en_CA/events/JobDetail/A/1",
		"https://emplois.bnc.ca/en_CA/careers/JobDetail/A/abc",
		want + "?x=1",
		"https://emplois.bnc.ca/en_CA/careers",
	} {
		if item, err := p.ItemFromURL(in); err == nil {
			t.Errorf("ItemFromURL(%q) accepted: %+v", in, item)
		}
	}
	if _, err := NewProvider(json.RawMessage(`{"base_url":"https://emplois.bnc.ca/fr_CA/careers","company":"NBC"}`), source.HTTPSettings{}); err == nil {
		t.Error("French base_url accepted; job pages are parsed by English labels")
	}
}

func field(label, value string) string {
	return `<div class="article__content__view__field"><div class="article__content__view__field__label">` + label +
		`</div><div class="article__content__view__field__value">` + value + `</div></div>`
}

func jobPage(base string) string {
	return `<html><head><meta property="og:title" content="Associate &amp; Advisor" />
<link rel="canonical" href="` + base + `/en_CA/careers/JobDetail/A3V80-ADJOINT/37669" /></head><body>
<article class="article article--details regular-fields">` + field("Attendance", "On-Site") + field("Job number", "37669") +
		field("Type of Contract", "Permanent") + field("Full Time / Part Time?", "Full-Time") + field("Posting date", "31-Dec-2026") + `</article>
<article class="article article--details article--separator-not"><div><strong>Location(s):</strong> Richmond Hill</div></article>
<article class="article article--details table-fields-label--hidden"><div><p>About the role</p><ul><li>Advise</li></ul></div></article>
<article class="article article--details tf_basicRequirements"><h3>Skills</h3><p class="visibility--hidden--visually">Press space</p>
<span>Teamwork</span> <span>Analysis</span></article>
<a class="button" href="` + base + `/en_CA/careers/Login?fromDetail=1&amp;jobId=37669">Apply</a>
<iframe src="https://maps.google.com/maps?q=Canada, Ontario, RICHMOND HILL&t=&z=13"></iframe></body></html>`
}

func TestEnrich(t *testing.T) {
	var base string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/37669") {
			fmt.Fprint(w, `<html><h1>Error</h1></html>`)
			return
		}
		fmt.Fprint(w, jobPage(base))
	}))
	defer srv.Close()
	base = srv.URL
	p := newProvider(t, srv.URL+"/en_CA/careers")
	url := srv.URL + "/en_CA/careers/JobDetail/wrong-slug/37669"
	j, err := p.Enrich(context.Background(), source.Item{ExternalID: "37669", URL: url, Title: "Listing title"})
	if err != nil {
		t.Fatal(err)
	}
	if j.Title != "Associate & Advisor" || j.URL != srv.URL+"/en_CA/careers/JobDetail/A3V80-ADJOINT/37669" || j.Source.URL != url {
		t.Fatalf("identity = %q %q %q", j.Title, j.URL, j.Source.URL)
	}
	if j.ApplyURL == nil || *j.ApplyURL != srv.URL+"/en_CA/careers/Login?fromDetail=1&jobId=37669" {
		t.Fatalf("apply_url = %v", j.ApplyURL)
	}
	if *j.WorkMode != "onsite" || *j.Employment.Schedule != "full_time" || *j.Employment.Term != "permanent" || *j.PostedOn != "2026-12-31" {
		t.Fatalf("terms = %v %+v %v", *j.WorkMode, j.Employment, *j.PostedOn)
	}
	l := j.Locations[0]
	if len(j.Locations) != 1 || l.Text != "Richmond Hill" || *l.City != "Richmond Hill" || *l.Region != "ON" || *l.Country != "CA" {
		t.Fatalf("location = %+v", l)
	}
	want := "About the role\n\n- Advise\n\n### Skills\n\nTeamwork\nAnalysis"
	if *j.Description != want {
		t.Fatalf("description = %q, want %q", *j.Description, want)
	}
	if _, err := p.Enrich(context.Background(), source.Item{ExternalID: "1", URL: srv.URL + "/en_CA/careers/JobDetail/x/1"}); err == nil {
		t.Fatal("expected error for a missing posting")
	}
}
