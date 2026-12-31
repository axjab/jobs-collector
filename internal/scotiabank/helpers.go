package scotiabank

import (
	"html"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"jobscollector/internal/event"
	"jobscollector/internal/source"
)

func canonicalJobURL(base *url.URL, rawLink string) (externalID, absoluteURL string, ok bool) {
	if base == nil || base.Scheme == "" || base.Host == "" {
		return "", "", false
	}
	raw := strings.TrimSpace(rawLink)
	if raw == "" {
		return "", "", false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", false
	}
	if u.User != nil || u.Opaque != "" {
		return "", "", false
	}
	resolved := base.ResolveReference(u)
	if resolved.Scheme == "" || resolved.Host == "" {
		return "", "", false
	}
	if !strings.EqualFold(resolved.Scheme, base.Scheme) || !strings.EqualFold(resolved.Host, base.Host) {
		return "", "", false
	}
	if resolved.User != nil || resolved.RawQuery != "" || resolved.ForceQuery || resolved.Fragment != "" {
		return "", "", false
	}
	if resolved.Path == "" || !strings.HasPrefix(resolved.Path, "/") {
		return "", "", false
	}
	trimmed := strings.TrimSuffix(resolved.Path, "/")
	idx := strings.LastIndex(trimmed, "/")
	if idx < 0 {
		return "", "", false
	}
	id := trimmed[idx+1:]
	if !isNumericID(id) {
		return "", "", false
	}
	return id, base.Scheme + "://" + base.Host + resolved.EscapedPath(), true
}

func isNumericID(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func resolveApplyURL(base *url.URL, raw string) *string {
	if base == nil || base.Host == "" {
		return nil
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil
	}
	if u.Opaque != "" {
		return nil
	}
	resolved := base.ResolveReference(u)
	if resolved.Scheme == "" || resolved.Host == "" {
		return nil
	}
	scheme := strings.ToLower(resolved.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil
	}
	if !strings.EqualFold(resolved.Host, base.Host) {
		return nil
	}
	if resolved.User != nil {
		return nil
	}
	out := resolved.String()
	return &out
}

// parseLocations converts a Scotiabank display location into structured
// locations. The full trimmed label is retained; the first three comma
// separated parts populate city, region, and country when present. Source
// abbreviations and codes are preserved without normalization.
func parseLocations(label string) []event.Location {
	out := []event.Location{}
	label = strings.TrimSpace(label)
	if label == "" {
		return out
	}
	loc := event.Location{Label: new(label)}
	parts := strings.Split(label, ",")
	if len(parts) >= 1 {
		if s := strings.TrimSpace(parts[0]); s != "" {
			loc.City = new(s)
		}
	}
	if len(parts) >= 2 {
		if s := strings.TrimSpace(parts[1]); s != "" {
			loc.Region = new(s)
		}
	}
	if len(parts) >= 3 {
		if s := strings.TrimSpace(parts[2]); s != "" {
			loc.Country = new(s)
		}
	}
	out = append(out, loc)
	return out
}

func detailLocations(listingLabel string, d detailData) []event.Location {
	listing := parseLocations(listingLabel)
	locality := strings.TrimSpace(d.AddressLocality)
	region := strings.TrimSpace(d.AddressRegion)
	country := strings.TrimSpace(d.AddressCountry)
	if locality == "" && region == "" && country == "" {
		return listing
	}
	loc := event.Location{}
	if len(listing) > 0 {
		loc.Label = listing[0].Label
	}
	if locality != "" {
		loc.City = new(locality)
	}
	if region != "" {
		loc.Region = new(region)
	}
	if country != "" {
		loc.Country = new(country)
	}
	return []event.Location{loc}
}

func sortDedupItems(items []source.Item) []source.Item {
	seen := make(map[string]struct{}, len(items))
	out := make([]source.Item, 0, len(items))
	for _, item := range items {
		if item.ExternalID == "" {
			continue
		}
		if _, dup := seen[item.ExternalID]; dup {
			continue
		}
		seen[item.ExternalID] = struct{}{}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ExternalID < out[j].ExternalID })
	return out
}

var (
	scriptStyleRE = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script\s*>`)
	styleRE       = regexp.MustCompile(`(?is)<style\b[^>]*>.*?</style\s*>`)
	brRE          = regexp.MustCompile(`(?i)<br\s*/?>`)
	blockCloseRE  = regexp.MustCompile(`(?i)</(?:p|div|li|h[1-6]|tr)\s*>`)
	tagRE         = regexp.MustCompile(`(?s)<[^>]*>`)
	hspaceRE      = regexp.MustCompile(`[ \t]+`)
)

// plainText converts detail HTML to normalized plain text. Returns nil when
// the result is empty.
func plainText(raw string) *string {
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

// cleanText strips tags and entities and collapses all whitespace to single
// spaces, returning a single-line heading/title value.
func cleanText(raw string) string {
	s := scriptStyleRE.ReplaceAllString(raw, "")
	s = styleRE.ReplaceAllString(s, "")
	s = brRE.ReplaceAllString(s, " ")
	s = blockCloseRE.ReplaceAllString(s, " ")
	s = tagRE.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "\u00a0", " ")
	return strings.Join(strings.Fields(s), " ")
}
