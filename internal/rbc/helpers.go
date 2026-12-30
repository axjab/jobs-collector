package rbc

import (
	"html"
	"regexp"
	"strings"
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

var (
	dateOnlyRE = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	isoTSRE    = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})$`)
)

// closesAt normalizes postingEndDate: date-only values become midnight UTC in
// RBC's timestamp format, ISO timestamps with timezone are copied verbatim,
// anything else (including empty) yields nil.
func closesAt(postingEndDate string) *string {
	if postingEndDate == "" {
		return nil
	}
	if dateOnlyRE.MatchString(postingEndDate) {
		v := postingEndDate + "T00:00:00.000+0000"
		return &v
	}
	if isoTSRE.MatchString(postingEndDate) {
		v := postingEndDate
		return &v
	}
	return nil
}

// isRepost reports whether postedDateTrack contains more than one distinct
// non-empty entry.
func isRepost(track []string) bool {
	seen := make(map[string]struct{}, len(track))
	for _, entry := range track {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			// Skip empty strings.
			continue
		}
		seen[entry] = struct{}{}
		if len(seen) > 1 {
			return true
		}
	}
	return false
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
	return &result
}
