package scotiabank

import (
	"html"
	"net/url"
	"regexp"
	"sort"
	"strings"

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
)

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
