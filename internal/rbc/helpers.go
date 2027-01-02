package rbc

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"jobscollector/internal/event"
)

var slugRunRE = regexp.MustCompile(`[^A-Za-z0-9]+`)

// slugify replaces each run of bytes outside [A-Za-z0-9] with "-", trims "-",
// truncates to 80 bytes, trims trailing "-", and falls back to "job".
func slugify(title string) string {
	s := slugRunRE.ReplaceAllString(title, "-")
	s = strings.Trim(s, "-")
	if len(s) > 80 {
		s = s[:80]
	}
	s = strings.TrimRight(s, "-")
	if s == "" {
		return "job"
	}
	return s
}

// canonicalURL builds the canonical RBC job URL.
func canonicalURL(baseURL, reqID, slug string) string {
	return baseURL + "/ca/en/job/" + reqID + "/" + slug
}

// closesOn returns the last day an application is accepted. RBC postings that
// stop at 11:59 PM the day before the listed deadline say so in the text.
func closesOn(postingEndDate, description string) *string {
	day := event.Day(postingEndDate)
	if day == nil || !strings.Contains(strings.ToLower(description), "11:59 pm on the day prior to the application deadline") {
		return day
	}
	t, err := time.Parse(time.DateOnly, *day)
	if err != nil {
		return day
	}
	return new(t.AddDate(0, 0, -1).Format(time.DateOnly))
}

// parseLocations converts RBC display locations into structured locations.
// Multiple source locations may be separated by semicolons or newlines. A
// three-part "City, Region, Country" display is parsed into subfields; other
// shapes retain the display label with null subfields.
func parseLocations(raw string) []event.Location {
	out := []event.Location{}
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ';' || r == '\n' || r == '\r'
	}) {
		label := strings.TrimSpace(part)
		if label == "" {
			continue
		}
		loc := event.Location{Text: label}
		pieces := strings.Split(label, ",")
		if len(pieces) == 3 {
			loc.City = event.Text(normalizeLocationPart(strings.TrimSpace(pieces[0])))
			loc.Region = event.Region(pieces[1])
			loc.Country = event.Country(pieces[2])
		}
		out = append(out, loc)
	}
	return out
}

func normalizeLocationPart(s string) string {
	if s == "" || s != strings.ToUpper(s) {
		return s
	}
	lower := strings.ToLower(s)
	var b strings.Builder
	capNext := true
	for _, r := range lower {
		if unicode.IsLetter(r) {
			if capNext {
				b.WriteRune(unicode.ToUpper(r))
				capNext = false
			} else {
				b.WriteRune(r)
			}
			continue
		}
		b.WriteRune(r)
		capNext = r == ' ' || r == '-' || r == '.'
	}
	return b.String()
}

// detailLocations maps the detail page's location list.
func detailLocations(list []DetailLocation) []event.Location {
	out := make([]event.Location, 0, len(list))
	for _, l := range list {
		text := strings.TrimSpace(l.Text)
		if text == "" {
			continue
		}
		out = append(out, event.Location{
			Text:       text,
			Address:    event.Text(l.Address),
			City:       event.Text(normalizeLocationPart(strings.TrimSpace(l.City))),
			Region:     event.Region(l.StateCode),
			PostalCode: event.Text(l.PostalCode),
			Country:    event.Country(l.Country),
		})
	}
	return out
}

// employment maps the terms RBC states as structured fields.
func employment(d DetailJob) event.Employment {
	var e event.Employment
	switch strings.ToLower(strings.TrimSpace(d.Type)) {
	case "full time":
		e.Schedule = new(event.ScheduleFullTime)
	case "part time":
		e.Schedule = new(event.SchedulePartTime)
	}
	kind := strings.ToLower(d.JobType + " " + d.WorkerSubType)
	switch {
	case strings.Contains(kind, "casual"):
		e.Term = new(event.TermCasual)
	case strings.Contains(kind, "fixed term"), strings.Contains(kind, "temporary"), strings.Contains(kind, "seasonal"):
		e.Term = new(event.TermFixed)
	case strings.Contains(kind, "regular"), strings.Contains(kind, "permanent"):
		e.Term = new(event.TermPermanent)
	}
	switch {
	case internRE.MatchString(kind):
		e.Relationship = new(event.RelationshipIntern)
	case strings.Contains(kind, "contractor"):
		e.Relationship = new(event.RelationshipContractor)
	case strings.EqualFold(strings.TrimSpace(d.WorkerType), "employee"):
		e.Relationship = new(event.RelationshipEmployee)
	}
	if hours, err := strconv.ParseFloat(strings.TrimSpace(d.WorkHours), 64); err == nil && hours > 0 {
		e.HoursPerWeek = &event.Range{Min: new(hours), Max: new(hours)}
	}
	return e
}

var internRE = regexp.MustCompile(`\b(intern|internship|co-?op|student)\b`)
