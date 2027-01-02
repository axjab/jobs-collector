package scotiabank

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("../../testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestParseSearchFixture(t *testing.T) {
	base := mustURL(t, "https://jobs.scotiabank.com")
	items, invalid, err := parseSearch(fixture(t, "scotiabank_search.html"), base)
	if err != nil {
		t.Fatal(err)
	}
	if invalid != 0 {
		t.Fatalf("invalid = %d", invalid)
	}
	if len(items) != 2 {
		t.Fatalf("items = %+v", items)
	}
	if items[0].ExternalID != "123456789" ||
		items[0].URL != "https://jobs.scotiabank.com/job/Example-Job/123456789/" ||
		items[0].Title != "Example Job" ||
		items[0].Location != "Toronto, ON, CA, M5H 1H1" ||
		items[0].PostedAt != "Dec 30, 2026" {
		t.Fatalf("item[0] = %+v", items[0])
	}
	if items[1].ExternalID != "987654321" ||
		items[1].Title != "Second & Job" ||
		items[1].Location != "Ottawa, ON, CA" ||
		items[1].PostedAt != "Dec 28, 2026" {
		t.Fatalf("item[1] = %+v", items[1])
	}
}

func TestParseSearchTableRequirementsAndInvalidRows(t *testing.T) {
	base := mustURL(t, "https://jobs.scotiabank.com")
	noTable := `<html><body><h1>Access denied</h1></body></html>`
	if _, _, err := parseSearch([]byte(noTable), base); !errors.Is(err, ErrBadResponse) {
		t.Fatalf("missing table error = %v", err)
	}
	empty := `<table id="searchresults"><tbody></tbody></table>`
	items, invalid, err := parseSearch([]byte(empty), base)
	if err != nil || len(items) != 0 || invalid != 0 {
		t.Fatalf("empty table = items=%v invalid=%d err=%v", items, invalid, err)
	}
	body := `<table id="searchresults"><tbody>
<tr>
  <td class="colTitle"><a class="jobTitle-link" href="/job/Bad/not-numeric/">Bad ID</a></td>
  <td class="colDate hidden-phone"><span class="jobDate">Dec 30, 2026</span></td>
  <td class="colLocation hidden-phone"><span class="jobLocation">Toronto, ON, CA</span></td>
</tr>
<tr>
  <td class="colTitle"><a class="jobTitle-link" href="https://example.com/job/Other/123/">Cross Host</a></td>
</tr>
<tr>
  <td class="colTitle"><a class="jobTitle-link" href="/job/Missing-Date/222222222">No Date</a></td>
  <td class="colDate hidden-phone"><span class="jobDistance">15 km</span></td>
  <td class="colLocation hidden-phone"><span class="jobLocation">Ottawa, ON, CA</span></td>
</tr>
<tr>
  <td class="colTitle"><a class="jobTitle-link" href="/job/Valid/111111111/">Valid</a></td>
  <td class="colDate hidden-phone"><span class="jobDate">Dec 29, 2026</span></td>
  <td class="colLocation hidden-phone"><span class="jobLocation">Montreal, QC, CA</span></td>
</tr>
</tbody></table>`
	items, invalid, err = parseSearch([]byte(body), base)
	if err != nil {
		t.Fatal(err)
	}
	if invalid != 2 {
		t.Fatalf("invalid = %d, want 2", invalid)
	}
	if len(items) != 2 {
		t.Fatalf("items = %+v", items)
	}
	if items[0].ExternalID != "222222222" || items[0].PostedAt != "" || items[0].Location != "Ottawa, ON, CA" {
		t.Fatalf("item[0] = %+v", items[0])
	}
	if items[1].ExternalID != "111111111" || items[1].Title != "Valid" {
		t.Fatalf("item[1] = %+v", items[1])
	}
}

func TestParseFeedFixture(t *testing.T) {
	base := mustURL(t, "https://jobs.scotiabank.com")
	items, invalid, err := parseFeed(bytes.NewReader(fixture(t, "scotiabank_feed.xml")), base)
	if err != nil {
		t.Fatal(err)
	}
	if invalid != 0 {
		t.Fatalf("invalid = %d", invalid)
	}
	if len(items) != 2 {
		t.Fatalf("items = %+v", items)
	}
	if items[0].ExternalID != "123456789" ||
		items[0].URL != "https://jobs.scotiabank.com/job/Example-Job/123456789/" ||
		items[0].Title != "Example Job" ||
		items[0].Location != "Toronto, ON, CA, M5H 1H1" ||
		items[0].PostedAt != "" {
		t.Fatalf("item[0] = %+v", items[0])
	}
	if items[1].ExternalID != "987654321" || items[1].Location != "Ottawa, ON, CA" {
		t.Fatalf("item[1] = %+v", items[1])
	}
}

func TestParseFeedVariants(t *testing.T) {
	base := mustURL(t, "https://jobs.scotiabank.com")
	valid := func(extra string) string {
		return `<?xml version="1.0"?><rss version="2.0" xmlns:g="http://base.google.com/ns/1.0"><channel>` + extra + `</channel></rss>`
	}
	item := func(link, guid, gid, location string) string {
		s := `<item><title>T</title><link>` + link + `</link>`
		if guid != "" {
			s += `<guid>` + guid + `</guid>`
		}
		if gid != "" {
			s += `<g:id>` + gid + `</g:id>`
		}
		if location != "" {
			s += `<g:location>` + location + `</g:location>`
		}
		return s + `<description>skip me</description></item>`
	}
	cases := []struct {
		name    string
		body    string
		items   int
		invalid int
		wantErr bool
	}{
		{"plain location accepted", valid(item("https://jobs.scotiabank.com/job/A/123/", "", "", "") + `<item><link>https://jobs.scotiabank.com/job/B/456/</link><location>Ottawa, ON, CA</location></item>`), 2, 0, false},
		{"guid mismatch invalid", valid(item("https://jobs.scotiabank.com/job/A/123/", "999", "", "") + item("https://jobs.scotiabank.com/job/B/456/", "", "", "")), 1, 1, false},
		{"gid mismatch invalid", valid(item("https://jobs.scotiabank.com/job/A/123/", "", "999", "") + item("https://jobs.scotiabank.com/job/B/456/", "", "", "")), 1, 1, false},
		{"missing link invalid", valid(item("", "", "", "") + item("https://jobs.scotiabank.com/job/B/456/", "", "", "")), 1, 1, false},
		{"non numeric invalid", valid(item("https://jobs.scotiabank.com/job/A/abc/", "", "", "")), 0, 1, false},
		{"cross host invalid", valid(item("https://example.com/job/A/123/", "", "", "")), 0, 1, false},
		{"tracking query invalid", valid(item("https://jobs.scotiabank.com/job/A/123/?utm=1", "", "", "")), 0, 1, false},
		{"no job feed", valid(""), 0, 0, false},
		{"missing channel", `<rss version="2.0"></rss>`, 0, 0, true},
		{"wrong root", `<sitemapindex><sitemap><loc>https://jobs.scotiabank.com/x.xml</loc></sitemap></sitemapindex>`, 0, 0, true},
		{"malformed xml", valid(item("https://jobs.scotiabank.com/job/A/123/", "", "", "")) + `<item><link>https://jobs.scotiabank.com/job/B/456/`, 0, 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			items, invalid, err := parseFeed(strings.NewReader(tc.body), base)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got items=%+v invalid=%d", items, invalid)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(items) != tc.items || invalid != tc.invalid {
				t.Fatalf("items=%d invalid=%d, want items=%d invalid=%d", len(items), invalid, tc.items, tc.invalid)
			}
			if tc.name == "plain location accepted" && (items[1].Location != "Ottawa, ON, CA" || items[1].PostedAt != "") {
				t.Fatalf("plain location item = %+v", items[1])
			}
		})
	}
}

func TestParseDetailFixture(t *testing.T) {
	base := mustURL(t, "https://jobs.scotiabank.com")
	d, err := parseDetail(fixture(t, "scotiabank_detail.html"), base)
	if err != nil {
		t.Fatal(err)
	}
	if d.Title != "Example Job" {
		t.Fatalf("title = %q", d.Title)
	}
	if d.Description == nil || *d.Description != "Example & Description" {
		t.Fatalf("description = %q, want %q", ptrString(d.Description), "Example & Description")
	}
	if strings.Contains(*d.Description, "TESTDATA") || strings.Contains(*d.Description, "<") {
		t.Fatalf("description retained markup/data: %q", *d.Description)
	}
	if d.AddressLocality != "Toronto" || d.AddressRegion != "ON" || d.AddressCountry != "CA" {
		t.Fatalf("address meta = %+v", d)
	}
	if d.DatePosted != "Thu Dec 03 02:00:00 UTC 2026" || d.HiringOrganization != "Scotiabank" {
		t.Fatalf("job meta = %+v", d)
	}
	if d.ValidThrough != "" {
		t.Fatalf("validThrough = %q, want empty", d.ValidThrough)
	}
}

func TestParseDetailLiveMarkupRegressions(t *testing.T) {
	base := mustURL(t, "https://jobs.scotiabank.com")
	body := `<!DOCTYPE html><html><head>
<title>Customer Experience Associate - (37.5 hours / week) - Southgate Shopping Centre Job Details | Scotiabank</title>
<link rel="canonical" href="https://jobs.scotiabank.com/job/Ottawa-Customer-Experience-Associate-%2837_5-hours-week%29-Southgate-Shopping-Centre-ON-K1V8R9/609148417/" />
<meta property="og:title" content="Customer Experience Associate - (37.5 hours / week) - Southgate Shopping Centre" />
</head><body>
<h1>
<span class="joblayouttoken-label">Title: 
</span>
<span xml:lang="en-US" lang="en-US" itemprop="title" data-careersite-propertyid="title">Customer Experience Associate - (37.5 hours / week) - Southgate Shopping Centre
</span>
</h1>
<span itemprop="description"><p>Requisition ID: 282762<br>Join a purpose driven winning team.</p></span>
<a xml:lang="en-US" class="btn btn-primary apply dialogApplyBtn " href="/talentcommunity/apply/609148417/?locale=en_US">Apply now</a>
<script>
j2w.init({
  "ssoCompanyId"   : 'scotiabank',
  "ssoUrl"         : 'https://career17.sapsf.com'
});
j2w.Apply.init({
  applyWithLinkedIn2Config : {"enabled":false,"internalId":"282762-en_US","email":""}
});
</script>
</body></html>`
	d, err := parseDetail([]byte(body), base)
	if err != nil {
		t.Fatal(err)
	}
	if d.Title != "Customer Experience Associate - (37.5 hours / week) - Southgate Shopping Centre" {
		t.Fatalf("title = %q", d.Title)
	}
	wantCanonical := "https://jobs.scotiabank.com/job/Ottawa-Customer-Experience-Associate-%2837_5-hours-week%29-Southgate-Shopping-Centre-ON-K1V8R9/609148417/"
	if d.CanonicalURL == nil || *d.CanonicalURL != wantCanonical {
		t.Fatalf("canonical = %v, want %q", d.CanonicalURL, wantCanonical)
	}
	if d.RequisitionID != "282762" {
		t.Fatalf("requisition = %q", d.RequisitionID)
	}
	wantATS := "https://career17.sapsf.com/careers?company=scotiabank&career_ns=job_application&career_job_req_id=282762"
	if d.ATSURL == nil || *d.ATSURL != wantATS {
		t.Fatalf("ats = %v, want %q", d.ATSURL, wantATS)
	}
}

func TestParseDetailTitleLabelAndATSFallbacks(t *testing.T) {
	base := mustURL(t, "https://jobs.scotiabank.com")
	cases := []struct {
		name      string
		body      string
		wantTitle string
		wantReq   string
	}{
		{
			name:      "label span without itemprop",
			body:      `<h1><span class="joblayouttoken-label">Title: </span>Branch Manager</h1><span itemprop="description">Text</span>`,
			wantTitle: "Branch Manager",
		},
		{
			name:      "inline title prefix stripped",
			body:      `<h1>Title: Branch Manager</h1><span itemprop="description">Text</span>`,
			wantTitle: "Branch Manager",
		},
		{
			name:      "requisition from script internalId without sso config",
			body:      `<h1>Branch Manager</h1><span itemprop="description">Text</span><script>applyWithLinkedIn2Config: {"internalId":"282762-en_US"}</script>`,
			wantTitle: "Branch Manager",
			wantReq:   "282762",
		},
		{
			name:      "untrusted sso host rejected",
			body:      `<h1>Branch Manager</h1><span itemprop="description">Requisition ID: 282762</span><script>ssoCompanyId: 'scotiabank', ssoUrl: 'https://evil.example.com'</script>`,
			wantTitle: "Branch Manager",
			wantReq:   "282762",
		},
		{
			name:      "cross-host canonical rejected",
			body:      `<h1>Branch Manager</h1><span itemprop="description">Text</span><link rel="canonical" href="https://example.com/job/X/123/">`,
			wantTitle: "Branch Manager",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, err := parseDetail([]byte(tc.body), base)
			if err != nil {
				t.Fatal(err)
			}
			if d.Title != tc.wantTitle {
				t.Fatalf("title = %q, want %q", d.Title, tc.wantTitle)
			}
			if d.RequisitionID != tc.wantReq {
				t.Fatalf("requisition = %q, want %q", d.RequisitionID, tc.wantReq)
			}
			if tc.name == "untrusted sso host rejected" && d.ATSURL != nil {
				t.Fatalf("ats = %q, want nil", *d.ATSURL)
			}
			if tc.name == "cross-host canonical rejected" && d.CanonicalURL != nil {
				t.Fatalf("canonical = %q, want nil", *d.CanonicalURL)
			}
		})
	}
}

func TestParseDetailMarkersAndFallbacks(t *testing.T) {
	base := mustURL(t, "https://jobs.scotiabank.com")
	cases := []struct {
		name    string
		body    string
		wantErr bool
	}{
		{"missing h1", `<span itemprop="description">Text</span>`, true},
		{"missing description", `<h1>Title</h1><span>Text</span>`, true},
		{"meta description is not span", `<h1>Title</h1><meta itemprop="description" content="Text">`, true},
		{"empty description allowed", `<h1>Title</h1><span itemprop="description"></span>`, false},
		{"empty h1 allowed", `<h1>  </h1><span itemprop="description">Text</span>`, false},
		{"unclosed description", `<h1>Title</h1><span itemprop="description">Text`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, err := parseDetail([]byte(tc.body), base)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", d)
				}
				if strings.Contains(err.Error(), "Text") || strings.Contains(err.Error(), "jobs.scotiabank.com") {
					t.Fatalf("error leaked data: %q", err.Error())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "empty description allowed" && d.Description != nil {
				t.Fatalf("description = %q, want nil", *d.Description)
			}
			if tc.name == "empty h1 allowed" && d.Title != "" {
				t.Fatalf("title = %q, want empty", d.Title)
			}
		})
	}

	body := `<h1>Example &amp; <b>Job</b></h1>
<div><span itemprop="description">Outer <span class="jobdescription">Inner</span></span><p>Outside</p></div>
<style>.x{color:red}</style><script>alert(1)</script>
<meta itemprop="hiringOrganization" content="Scotiabank">
<meta itemprop="validThrough" content="2027-02-22">
<a class="button dialogApplyBtn" href="https://example.com/apply">Apply</a>`
	d, err := parseDetail([]byte(body), base)
	if err != nil {
		t.Fatal(err)
	}
	if d.Title != "Example & Job" {
		t.Fatalf("title = %q", d.Title)
	}
	if d.Description == nil || *d.Description != "Outer Inner" {
		t.Fatalf("description = %q, want %q", ptrString(d.Description), "Outer Inner")
	}
	if d.ValidThrough != "2027-02-22" {
		t.Fatalf("validThrough = %q", d.ValidThrough)
	}
}
