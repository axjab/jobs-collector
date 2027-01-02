package workday

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"jobscollector/internal/event"
	"jobscollector/internal/htmltext"
	"jobscollector/internal/source"
)

var (
	deadlineRE = regexp.MustCompile(`(?i)application deadline:\s*(\d{2}/\d{2}/\d{4})`)
	hoursRE    = regexp.MustCompile(`(?im)^(?:weekly )?hours:?\s*(\d{1,2}(?:\.\d{1,2})?)$`)
)

type detail struct {
	Info struct {
		Title       string   `json:"title"`
		Description string   `json:"jobDescription"`
		Location    string   `json:"location"`
		Additional  []string `json:"additionalLocations"`
		StartDate   string   `json:"startDate"`
		EndDate     string   `json:"endDate"`
		TimeType    string   `json:"timeType"`
		ReqID       string   `json:"jobReqId"`
		PostingID   string   `json:"jobPostingId"`
		RemoteType  string   `json:"remoteType"`
		ExternalURL string   `json:"externalUrl"`
		CanApply    bool     `json:"canApply"`
		Country     struct {
			Descriptor string `json:"descriptor"`
		} `json:"country"`
	} `json:"jobPostingInfo"`
}

// job returns the record fields shared by enriched and fallback postings.
func (p *Provider) job(item source.Item, title string) event.Job {
	return event.Job{
		Source: event.Source{
			Provider:  "workday",
			Board:     p.tenant + "/" + p.name,
			PostingID: item.ExternalID,
			URL:       item.URL,
		},
		URL:     item.URL,
		Title:   title,
		Company: event.Company{Name: new(p.site.Company), Domain: event.Text(p.site.Domain)},
	}
}

// Posting builds the fallback record from listing data.
func (p *Provider) Posting(item source.Item) event.Job {
	j := p.job(item, item.Title)
	if item.Location != "" {
		j.Locations = []event.Location{location(item.Location, "")}
	}
	return j
}

// Enrich fetches the job's detail document.
func (p *Provider) Enrich(ctx context.Context, item source.Item) (event.Job, error) {
	checked, err := p.ItemFromURL(item.URL)
	if err != nil || checked.ExternalID != item.ExternalID {
		return event.Job{}, errors.New("workday: invalid detail URL")
	}
	data, err := p.client.Do(ctx, http.MethodGet, p.api+strings.TrimPrefix(checked.URL, p.site.BaseURL), nil, "application/json")
	if err != nil {
		return event.Job{}, err
	}
	var d detail
	if err := json.Unmarshal(data, &d); err != nil {
		return event.Job{}, fmt.Errorf("%w: job detail", errBadResponse)
	}
	info := d.Info
	if m := postingIDRE.FindStringSubmatch(info.PostingID); m == nil || m[1] != item.ExternalID {
		return event.Job{}, errors.New("workday: detail posting id mismatch")
	}
	title := strings.TrimSpace(info.Title)
	if title == "" {
		title = item.Title
	}
	j := p.job(item, title)
	if public, err := p.ItemFromURL(info.ExternalURL); err == nil && public.ExternalID == item.ExternalID {
		j.URL = public.URL
	}
	if info.CanApply {
		j.ApplyURL = new(j.URL + "/apply")
	}
	j.RequisitionID = event.Text(info.ReqID)
	if info.Location != "" {
		j.Locations = append(j.Locations, location(info.Location, info.Country.Descriptor))
	}
	for _, text := range info.Additional {
		if strings.TrimSpace(text) != "" {
			j.Locations = append(j.Locations, location(text, ""))
		}
	}
	j.WorkMode = workMode(info.RemoteType)
	switch strings.ToLower(info.TimeType) {
	case "full time":
		j.Employment.Schedule = new(event.ScheduleFullTime)
	case "part time":
		j.Employment.Schedule = new(event.SchedulePartTime)
	}
	j.Description = htmltext.Markdown(info.Description)
	j.PostedOn = event.Day(info.StartDate)
	j.ClosesOn = closesOn(info.EndDate, j.Description)
	if j.Description != nil {
		if m := hoursRE.FindStringSubmatch(*j.Description); m != nil {
			if hours, err := strconv.ParseFloat(m[1], 64); err == nil {
				j.Employment.HoursPerWeek = &event.Range{Min: new(hours), Max: new(hours)}
			}
		}
	}
	return j, nil
}

// closesOn returns the last day to apply: the stated deadline when the text has
// one, else the day before Workday takes the posting down (endDate).
func closesOn(endDate string, description *string) *string {
	if description != nil {
		if m := deadlineRE.FindStringSubmatch(*description); m != nil {
			if t, err := time.Parse("01/02/2006", m[1]); err == nil {
				return new(t.Format(time.DateOnly))
			}
		}
	}
	t, err := time.Parse(time.DateOnly, endDate)
	if err != nil {
		return nil
	}
	return new(t.AddDate(0, 0, -1).Format(time.DateOnly))
}

func workMode(remoteType string) *string {
	s := strings.ToLower(remoteType)
	switch {
	case strings.Contains(s, "hybrid"):
		return new(event.WorkModeHybrid)
	case strings.Contains(s, "remote"), strings.Contains(s, "telework"):
		return new(event.WorkModeRemote)
	case strings.Contains(s, "onsite"), strings.Contains(s, "on-site"):
		return new(event.WorkModeOnsite)
	}
	return nil
}

// location reads the shapes these tenants use: "City, ON", "City, Ontario",
// "City, BC, CAN", "Street, City, Quebec" and "City". Anything else keeps only
// its text.
func location(text, country string) event.Location {
	text = strings.TrimSpace(text)
	loc := event.Location{Text: text, Country: event.Country(country)}
	parts := strings.Split(text, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	if len(parts) == 3 {
		if code := event.Country(parts[2]); code != nil && len(parts[2]) == 3 {
			loc.Country, parts = code, parts[:2]
		}
	}
	last := len(parts) - 1
	region := event.Province(parts[last])
	if region == nil && last > 0 {
		region = event.Region(parts[last])
	}
	switch {
	case region != nil && last > 0:
		loc.Region = region
		loc.City = place(parts[last-1])
	case last == 0 && event.Country(text) == nil:
		loc.City = place(text)
	}
	return loc
}

// place rejects street addresses and remote labels as city names.
func place(s string) *string {
	if strings.IndexFunc(s, unicode.IsDigit) >= 0 || strings.Contains(strings.ToLower(s), "remote") {
		return nil
	}
	return event.Text(s)
}
