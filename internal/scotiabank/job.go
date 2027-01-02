package scotiabank

import (
	"regexp"
	"strconv"
	"strings"

	"jobscollector/internal/event"
	"jobscollector/internal/source"
)

const (
	providerName  = "successfactors"
	companyName   = "Scotiabank"
	companyDomain = "scotiabank.com"
)

var (
	hoursRE        = regexp.MustCompile(`(?i)\b(?:(\d{1,2}(?:\.\d{1,2})?)\s*(?:-|–|to)\s*)?(\d{1,2}(?:\.\d{1,2})?)\s*(?:hours?|hrs?\.?)\s*(?:/|per|a)\s*week\b`)
	locationLineRE = regexp.MustCompile(`(?im)^Location\(s\):[ \t]*(\S.*)$`)
)

// job returns the record fields shared by enriched and fallback postings.
func (p *Provider) job(item source.Item, url, title, company string) event.Job {
	return event.Job{
		Source: event.Source{
			Provider:  providerName,
			Board:     p.base.Host,
			PostingID: item.ExternalID,
			URL:       item.URL,
		},
		URL:        url,
		Title:      title,
		Company:    event.Company{Name: new(company), Domain: new(companyDomain)},
		Employment: event.Employment{HoursPerWeek: hoursPerWeek(title)},
	}
}

// hoursPerWeek reads the weekly hours a title states.
func hoursPerWeek(title string) *event.Range {
	m := hoursRE.FindStringSubmatch(title)
	if m == nil {
		return nil
	}
	high, err := strconv.ParseFloat(m[2], 64)
	if err != nil {
		return nil
	}
	low := high
	if m[1] != "" {
		if low, err = strconv.ParseFloat(m[1], 64); err != nil {
			return nil
		}
	}
	return &event.Range{Min: new(low), Max: new(high)}
}

// parseLocations converts a listing label of the form "City, Region, Country,
// Postal". The label is retained as the location text.
func parseLocations(label string) []event.Location {
	label = strings.TrimSpace(label)
	if label == "" {
		return []event.Location{}
	}
	var parts [4]string
	for i, part := range strings.SplitN(label, ",", len(parts)) {
		parts[i] = strings.TrimSpace(part)
	}
	return []event.Location{{
		Text:       label,
		City:       event.Text(parts[0]),
		Region:     event.Region(parts[1]),
		Country:    event.Country(parts[2]),
		PostalCode: event.Text(parts[3]),
	}}
}

// detailLocations prefers the detail page over the listing label so a posting
// produces the same record however it was discovered.
func detailLocations(listingLabel string, d detailData) []event.Location {
	locality := strings.TrimSpace(d.AddressLocality)
	region := strings.TrimSpace(d.AddressRegion)
	country := strings.TrimSpace(d.AddressCountry)
	postal := strings.TrimSpace(d.PostalCode)

	var text string
	if d.Description != nil {
		if m := locationLineRE.FindStringSubmatch(*d.Description); m != nil {
			text = strings.TrimSpace(m[1])
		}
	}
	if locality == "" && region == "" && country == "" && postal == "" {
		if text == "" {
			return parseLocations(listingLabel)
		}
		return []event.Location{{Text: text}}
	}
	if text == "" {
		parts := make([]string, 0, 4)
		for _, part := range []string{locality, region, country, postal} {
			if part != "" {
				parts = append(parts, part)
			}
		}
		text = strings.Join(parts, ", ")
	}
	return []event.Location{{
		Text:       text,
		City:       event.Text(locality),
		Region:     event.Region(region),
		Country:    event.Country(country),
		PostalCode: event.Text(postal),
	}}
}
