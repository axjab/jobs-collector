package rbc

import (
	"html"
	"regexp"
	"strings"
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

// closesAt normalizes RBC's postingEndDate to RFC 3339 UTC. Date-only values
// become midnight UTC; invalid or empty values yield nil.
func closesAt(postingEndDate string) *string {
	return event.NormalizeTimestamp(postingEndDate)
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
		loc := event.Location{Label: new(label)}
		pieces := strings.Split(label, ",")
		if len(pieces) == 3 {
			if city := normalizeLocationPart(strings.TrimSpace(pieces[0])); city != "" {
				loc.City = new(city)
			}
			if region := normalizeLocationPart(strings.TrimSpace(pieces[1])); region != "" {
				loc.Region = new(region)
			}
			if country := normalizeLocationPart(strings.TrimSpace(pieces[2])); country != "" {
				loc.Country = new(country)
			}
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

var (
	scriptStyleRE = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script\s*>`)
	styleRE       = regexp.MustCompile(`(?is)<style\b[^>]*>.*?</style\s*>`)
	brRE          = regexp.MustCompile(`(?i)<br\s*/?>`)
	blockCloseRE  = regexp.MustCompile(`(?i)</(?:p|div|li|h[1-6]|tr)\s*>`)
	tagRE         = regexp.MustCompile(`(?s)<[^>]*>`)
	hspaceRE      = regexp.MustCompile(`[ \t]+`)
)

// descriptionText converts detail HTML to normalized plain text. Returns nil
// when the result is empty.
func descriptionText(raw string) *string {
	s := scriptStyleRE.ReplaceAllString(raw, "")
	s = styleRE.ReplaceAllString(s, "")
	s = brRE.ReplaceAllString(s, "\n")
	s = blockCloseRE.ReplaceAllString(s, "\n")
	s = tagRE.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")

	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.ReplaceAll(line, "\u00a0", " ")
		line = hspaceRE.ReplaceAllString(line, " ")
		line = strings.Trim(line, " \t")
		if line != "" {
			out = append(out, line)
		}
	}
	result := strings.Join(out, "\n")
	if result == "" {
		return nil
	}
	return new(result)
}
