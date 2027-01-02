package avature

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"jobscollector/internal/event"
	"jobscollector/internal/htmltext"
	"jobscollector/internal/source"
)

var (
	articleRE   = regexp.MustCompile(`(?is)<article class="(article article--details[^"]*)"[^>]*>(.*?)</article>`)
	fieldRE     = regexp.MustCompile(`(?is)class="article__content__view__field__label"[^>]*>(.*?)</div>\s*<div class="article__content__view__field__value"[^>]*>(.*?)</div>`)
	boldRE      = regexp.MustCompile(`(?is)<strong>\s*(Location\(s\)):\s*</strong>(.*?)</div>`)
	ogTitleRE   = regexp.MustCompile(`(?i)<meta property="og:title" content="([^"]*)"`)
	canonicalRE = regexp.MustCompile(`(?i)<link rel="canonical" href="([^"]*)"`)
	applyRE     = regexp.MustCompile(`(?i)href="([^"]*/Login\?[^"]*)"`)
	mapRE       = regexp.MustCompile(`(?i)maps\.google\.com/maps\?q=([^&"]*)`)
	hiddenRE    = regexp.MustCompile(`(?is)<p class="visibility--hidden--visually"[^>]*>.*?</p>`)
)

// job returns the record fields shared by enriched and fallback postings.
func (p *Provider) job(item source.Item, title string) event.Job {
	return event.Job{
		Source: event.Source{
			Provider:  "avature",
			Board:     p.base.Host + "/" + p.portal,
			PostingID: item.ExternalID,
			URL:       item.URL,
		},
		URL:     item.URL,
		Title:   title,
		Company: event.Company{Name: new(p.site.Company), Domain: event.Text(p.site.Domain)},
	}
}

// Posting builds the fallback record from the listing's "City, Province".
func (p *Provider) Posting(item source.Item) event.Job {
	j := p.job(item, item.Title)
	if item.Location != "" {
		city, province, _ := strings.Cut(item.Location, ",")
		j.Locations = []event.Location{{
			Text:   item.Location,
			City:   event.Text(city),
			Region: event.Province(province),
		}}
	}
	return j
}

// Enrich fetches and parses the job page.
func (p *Provider) Enrich(ctx context.Context, item source.Item) (event.Job, error) {
	checked, err := p.ItemFromURL(item.URL)
	if err != nil || checked.ExternalID != item.ExternalID {
		return event.Job{}, errors.New("avature: invalid detail URL")
	}
	data, err := p.client.Do(ctx, http.MethodGet, checked.URL, nil, accept)
	if err != nil {
		return event.Job{}, err
	}
	body := string(data)

	fields := map[string]string{}
	var description strings.Builder
	var places string
	for _, article := range articleRE.FindAllStringSubmatch(body, -1) {
		class, content := article[1], article[2]
		labelled := fieldRE.FindAllStringSubmatch(content, -1)
		for _, f := range labelled {
			fields[htmltext.Line(f[1])] = htmltext.Line(f[2])
		}
		if m := boldRE.FindStringSubmatch(content); m != nil {
			places = htmltext.Line(m[2])
			continue
		}
		if len(labelled) > 0 {
			continue // the metadata table
		}
		content = hiddenRE.ReplaceAllString(content, "")
		if strings.Contains(class, "tf_basicRequirements") {
			content = strings.ReplaceAll(content, "</span>", "</span><br>")
		}
		description.WriteString(content)
	}
	// A missing posting redirects to an error page without these fields.
	if fields["Job number"] != item.ExternalID {
		return event.Job{}, fmt.Errorf("%w: job number missing or mismatched", errBadResponse)
	}

	title := item.Title
	if m := ogTitleRE.FindStringSubmatch(body); m != nil && htmltext.Line(m[1]) != "" {
		title = htmltext.Line(m[1])
	}
	j := p.job(item, title)
	if m := canonicalRE.FindStringSubmatch(body); m != nil {
		if canonical, err := p.ItemFromURL(html.UnescapeString(m[1])); err == nil && canonical.ExternalID == item.ExternalID {
			j.URL = canonical.URL
		}
	}
	if m := applyRE.FindStringSubmatch(body); m != nil {
		raw := html.UnescapeString(m[1])
		if u, err := url.Parse(raw); err == nil && u.Scheme == p.base.Scheme && strings.EqualFold(u.Host, p.base.Host) &&
			u.Query().Get("jobId") == item.ExternalID {
			j.ApplyURL = new(raw)
		}
	}
	j.RequisitionID = new(item.ExternalID)
	j.Locations = locations(places, body)
	j.WorkMode = workMode(fields["Attendance"])
	j.Employment = employment(fields)
	j.PostedOn = event.Day(fields["Posting date"])
	j.Description = htmltext.Markdown(description.String())
	return j, nil
}

// locations combines the page's location wording with the "Country, Province,
// CITY" query of its map, which describes one place.
func locations(text, body string) []event.Location {
	var country, province, city string
	if m := mapRE.FindStringSubmatch(body); m != nil {
		parts := strings.Split(html.UnescapeString(m[1]), ",")
		if len(parts) == 3 {
			country, province, city = strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), strings.TrimSpace(parts[2])
		}
	}
	if text == "" {
		text = strings.Trim(strings.Join([]string{city, province, country}, ", "), ", ")
	}
	if text == "" {
		return nil
	}
	loc := event.Location{Text: text, Region: event.Province(province), Country: event.Country(country)}
	// The location wording is the better spelling of the city when it names one.
	if strings.EqualFold(text, city) || !strings.Contains(text, ",") {
		loc.City = event.Text(text)
	}
	return []event.Location{loc}
}

func workMode(attendance string) *string {
	switch strings.ToLower(attendance) {
	case "hybrid":
		return new(event.WorkModeHybrid)
	case "on-site":
		return new(event.WorkModeOnsite)
	case "remote":
		return new(event.WorkModeRemote)
	}
	return nil
}

func employment(fields map[string]string) event.Employment {
	var e event.Employment
	switch strings.ToLower(fields["Full Time / Part Time?"]) {
	case "full-time":
		e.Schedule = new(event.ScheduleFullTime)
	case "part-time":
		e.Schedule = new(event.SchedulePartTime)
	}
	switch contract := strings.ToLower(fields["Type of Contract"]); {
	case contract == "permanent":
		e.Term = new(event.TermPermanent)
	case strings.Contains(contract, "temporary"), strings.Contains(contract, "contract"), strings.Contains(contract, "term"):
		e.Term = new(event.TermFixed)
	case strings.Contains(contract, "intern"):
		e.Relationship = new(event.RelationshipIntern)
	}
	return e
}
