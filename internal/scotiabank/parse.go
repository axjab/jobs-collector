package scotiabank

import (
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net/url"
	"regexp"
	"strings"

	"jobscollector/internal/htmltext"
	"jobscollector/internal/source"
)

var (
	tableTagRE    = regexp.MustCompile(`(?is)</?table\b[^>]*>`)
	trRE          = regexp.MustCompile(`(?is)<tr\b[^>]*>(.*?)</tr\s*>`)
	anchorRE      = regexp.MustCompile(`(?is)<a\b([^>]*)>(.*?)</a\s*>`)
	tdRE          = regexp.MustCompile(`(?is)<td\b([^>]*)>(.*?)</td\s*>`)
	spanRE        = regexp.MustCompile(`(?is)<span\b([^>]*)>(.*?)</span\s*>`)
	spanTagRE     = regexp.MustCompile(`(?is)</?span\b[^>]*>`)
	metaTagRE     = regexp.MustCompile(`(?is)<meta\b([^>]*)>`)
	linkTagRE     = regexp.MustCompile(`(?is)<link\b([^>]*)>`)
	h1RE          = regexp.MustCompile(`(?is)<h1\b[^>]*>(.*?)</h1\s*>`)
	attrRE        = regexp.MustCompile("(?s)([A-Za-z_:][-A-Za-z0-9_:.]*)\\s*=\\s*(?:\"([^\"]*)\"|'([^']*)'|([^\\s\"'=<>`]+))")
	titlePrefixRE = regexp.MustCompile(`(?i)^title:\s*`)
	ssoURLRE      = regexp.MustCompile(`(?i)\b['"]?ssoUrl['"]?\s*:\s*['"]([^'"]+)['"]`)
	ssoCompanyRE  = regexp.MustCompile(`(?i)\b['"]?ssoCompanyId['"]?\s*:\s*['"]([^'"]+)['"]`)
	internalIDRE  = regexp.MustCompile(`(?i)\b['"]?internalId['"]?\s*:\s*['"](\d+)(?:-[^'"]*)?['"]`)
	requisitionRE = regexp.MustCompile(`(?i)\bRequisition ID:\s*(\d{1,20})\b`)
	atsCompanyRE  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
)

func parseAttrs(raw string) map[string]string {
	out := map[string]string{}
	for _, m := range attrRE.FindAllStringSubmatch(raw, -1) {
		name := strings.ToLower(m[1])
		if _, exists := out[name]; exists {
			continue
		}
		val := m[2]
		if val == "" {
			val = m[3]
		}
		if val == "" {
			val = m[4]
		}
		out[name] = html.UnescapeString(val)
	}
	return out
}

func hasClass(attrs map[string]string, want string) bool {
	for _, token := range strings.Fields(attrs["class"]) {
		if token == want {
			return true
		}
	}
	return false
}

func hasAllClasses(attrs map[string]string, wants []string) bool {
	for _, want := range wants {
		if !hasClass(attrs, want) {
			return false
		}
	}
	return true
}

func extractSearchTable(body string) (string, bool) {
	matches := tableTagRE.FindAllStringIndex(body, -1)
	for i, loc := range matches {
		token := body[loc[0]:loc[1]]
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(token)), "</") {
			continue
		}
		if len(token) < len("<table>") || !strings.HasSuffix(token, ">") {
			continue
		}
		attrs := parseAttrs(token[len("<table") : len(token)-1])
		if !strings.EqualFold(strings.TrimSpace(attrs["id"]), "searchresults") {
			continue
		}
		depth := 1
		start := loc[1]
		if strings.HasSuffix(strings.TrimSpace(token), "/>") {
			return "", true
		}
		for j := i + 1; j < len(matches); j++ {
			t := body[matches[j][0]:matches[j][1]]
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(t)), "</") {
				depth--
				if depth == 0 {
					return body[start:matches[j][0]], true
				}
				continue
			}
			if !strings.HasSuffix(strings.TrimSpace(t), "/>") {
				depth++
			}
		}
		return "", false
	}
	return "", false
}

func parseSearch(body []byte, base *url.URL) ([]source.Item, int, error) {
	table, ok := extractSearchTable(string(body))
	if !ok {
		return nil, 0, fmt.Errorf("%w: search results table missing", ErrBadResponse)
	}
	items := []source.Item{}
	invalid := 0
	for _, rowMatch := range trRE.FindAllStringSubmatch(table, -1) {
		row := rowMatch[1]
		attrs, titleHTML, ok := firstTitleLink(row)
		if !ok {
			continue
		}
		externalID, absURL, ok := canonicalJobURL(base, attrs["href"])
		if !ok {
			invalid++
			continue
		}
		items = append(items, source.Item{
			ExternalID: externalID,
			URL:        absURL,
			Title:      cleanText(titleHTML),
			Location:   cellSpanText(row, []string{"colLocation", "hidden-phone"}, "jobLocation"),
			PostedAt:   cellSpanText(row, []string{"colDate", "hidden-phone"}, "jobDate"),
		})
	}
	return items, invalid, nil
}

func firstTitleLink(row string) (map[string]string, string, bool) {
	for _, m := range anchorRE.FindAllStringSubmatch(row, -1) {
		attrs := parseAttrs(m[1])
		if hasClass(attrs, "jobTitle-link") {
			return attrs, m[2], true
		}
	}
	return nil, "", false
}

func cellSpanText(row string, cellClasses []string, spanClass string) string {
	for _, td := range tdRE.FindAllStringSubmatch(row, -1) {
		attrs := parseAttrs(td[1])
		if !hasAllClasses(attrs, cellClasses) {
			continue
		}
		for _, sp := range spanRE.FindAllStringSubmatch(td[2], -1) {
			if hasClass(parseAttrs(sp[1]), spanClass) {
				return cleanText(sp[2])
			}
		}
		return ""
	}
	return ""
}

func parseFeed(r io.Reader, base *url.URL) ([]source.Item, int, error) {
	dec := xml.NewDecoder(r)
	items := []source.Item{}
	invalid := 0
	var stack []string
	rootSeen := false
	sawChannel := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			if !rootSeen {
				return items, invalid, fmt.Errorf("%w: feed rss root missing", ErrBadResponse)
			}
			if !sawChannel {
				return items, invalid, fmt.Errorf("%w: feed channel missing", ErrBadResponse)
			}
			return items, invalid, nil
		}
		if err != nil {
			return items, invalid, fmt.Errorf("%w: feed xml: %v", ErrBadResponse, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := t.Name.Local
			if len(stack) == 0 {
				if rootSeen {
					return items, invalid, fmt.Errorf("%w: feed multiple root elements", ErrBadResponse)
				}
				if local != "rss" {
					return items, invalid, fmt.Errorf("%w: feed root is not rss", ErrBadResponse)
				}
				rootSeen = true
				stack = append(stack, local)
				continue
			}
			parent := stack[len(stack)-1]
			if parent == "rss" && local == "channel" {
				sawChannel = true
				stack = append(stack, local)
				continue
			}
			if parent == "channel" && local == "item" {
				item, valid, itemErr := parseFeedItem(dec, t, base)
				if itemErr != nil {
					return items, invalid, itemErr
				}
				if valid {
					items = append(items, item)
				} else {
					invalid++
				}
				continue
			}
			if err := dec.Skip(); err != nil {
				return items, invalid, fmt.Errorf("%w: feed xml: %v", ErrBadResponse, err)
			}
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
}

func parseFeedItem(dec *xml.Decoder, start xml.StartElement, base *url.URL) (source.Item, bool, error) {
	var link, title, location, pubDate, guid, googleID string
	for {
		tok, err := dec.Token()
		if err != nil {
			return source.Item{}, false, fmt.Errorf("%w: feed item: %v", ErrBadResponse, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "link", "title", "location", "pubDate", "guid", "id":
				text, readErr := readSimpleElement(dec, t)
				if readErr != nil {
					return source.Item{}, false, readErr
				}
				switch t.Name.Local {
				case "link":
					link = text
				case "title":
					title = text
				case "location":
					if location == "" {
						location = text
					}
				case "pubDate":
					pubDate = text
				case "guid":
					guid = text
				case "id":
					googleID = text
				}
			default:
				if err := dec.Skip(); err != nil {
					return source.Item{}, false, fmt.Errorf("%w: feed item xml: %v", ErrBadResponse, err)
				}
			}
		case xml.EndElement:
			if t.Name.Local != "item" {
				continue
			}
			externalID, absURL, ok := canonicalJobURL(base, link)
			if !ok {
				return source.Item{}, false, nil
			}
			if guid != "" && guid != externalID {
				return source.Item{}, false, nil
			}
			if googleID != "" && googleID != externalID {
				return source.Item{}, false, nil
			}
			return source.Item{
				ExternalID: externalID,
				URL:        absURL,
				Title:      strings.TrimSpace(title),
				Location:   strings.TrimSpace(location),
				PostedAt:   strings.TrimSpace(pubDate),
			}, true, nil
		}
	}
}

func readSimpleElement(dec *xml.Decoder, start xml.StartElement) (string, error) {
	var text string
	if err := dec.DecodeElement(&text, &start); err != nil {
		return "", fmt.Errorf("%w: feed field %s: %v", ErrBadResponse, start.Name.Local, err)
	}
	return strings.TrimSpace(text), nil
}

type detailData struct {
	Title              string
	Description        *string
	AddressLocality    string
	AddressRegion      string
	AddressCountry     string
	PostalCode         string
	DatePosted         string
	HiringOrganization string
	ValidThrough       string
	CanonicalURL       *string
	RequisitionID      string
	ATSURL             *string
}

func parseDetail(body []byte, base *url.URL) (detailData, error) {
	s := string(body)
	h1 := h1RE.FindStringSubmatch(s)
	if h1 == nil {
		return detailData{}, fmt.Errorf("%w: detail h1 missing", ErrBadResponse)
	}
	desc, err := extractDescription(s)
	if err != nil {
		return detailData{}, err
	}
	meta := parseMetaItemprops(s)
	reqID := extractRequisitionID(s, desc)
	return detailData{
		Title:              extractDetailTitle(h1[1]),
		Description:        desc,
		AddressLocality:    meta["addresslocality"],
		AddressRegion:      meta["addressregion"],
		AddressCountry:     meta["addresscountry"],
		PostalCode:         meta["postalcode"],
		DatePosted:         meta["dateposted"],
		HiringOrganization: meta["hiringorganization"],
		ValidThrough:       meta["validthrough"],
		CanonicalURL:       extractCanonicalURL(s, base),
		RequisitionID:      reqID,
		ATSURL:             buildATSURL(s, reqID),
	}, nil
}

// extractDetailTitle prefers the explicit itemprop="title" node inside the
// detail heading, drops site layout label spans ("Title:"), and strips a
// leading label if the markup did not expose it as a separate element.
func extractDetailTitle(inner string) string {
	for _, m := range spanRE.FindAllStringSubmatch(inner, -1) {
		attrs := parseAttrs(m[1])
		if !strings.EqualFold(strings.TrimSpace(attrs["itemprop"]), "title") {
			continue
		}
		if title := cleanDetailTitle(m[2]); title != "" {
			return title
		}
	}
	stripped := spanRE.ReplaceAllStringFunc(inner, func(tag string) string {
		m := spanRE.FindStringSubmatch(tag)
		if m != nil && hasClass(parseAttrs(m[1]), "joblayouttoken-label") {
			return ""
		}
		return tag
	})
	return cleanDetailTitle(stripped)
}

func cleanDetailTitle(raw string) string {
	title := cleanText(raw)
	if loc := titlePrefixRE.FindStringIndex(title); loc != nil && loc[0] == 0 {
		title = strings.TrimSpace(title[loc[1]:])
	}
	return title
}

func extractCanonicalURL(body string, base *url.URL) *string {
	for _, m := range linkTagRE.FindAllStringSubmatch(body, -1) {
		attrs := parseAttrs(m[1])
		if !hasRelToken(attrs["rel"], "canonical") {
			continue
		}
		if _, absURL, ok := canonicalJobURL(base, attrs["href"]); ok {
			return new(absURL)
		}
	}
	return nil
}

func hasRelToken(raw, want string) bool {
	for _, token := range strings.Fields(strings.ToLower(raw)) {
		if token == want {
			return true
		}
	}
	return false
}

func extractRequisitionID(body string, desc *string) string {
	if desc != nil {
		if m := requisitionRE.FindStringSubmatch(*desc); m != nil {
			return m[1]
		}
	}
	if m := internalIDRE.FindStringSubmatch(body); m != nil {
		return m[1]
	}
	return ""
}

func buildATSURL(body, reqID string) *string {
	if reqID == "" {
		return nil
	}
	ssoMatch := ssoURLRE.FindStringSubmatch(body)
	companyMatch := ssoCompanyRE.FindStringSubmatch(body)
	if ssoMatch == nil || companyMatch == nil {
		return nil
	}
	rawSSO := strings.TrimSpace(html.UnescapeString(ssoMatch[1]))
	company := strings.TrimSpace(companyMatch[1])
	if !atsCompanyRE.MatchString(company) {
		return nil
	}
	u, err := url.Parse(rawSSO)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Opaque != "" ||
		u.Host == "" || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil
	}
	host := strings.ToLower(u.Hostname())
	if !(strings.HasSuffix(host, ".sapsf.com") ||
		strings.HasSuffix(host, ".sapsf.eu") ||
		strings.HasSuffix(host, ".successfactors.com") ||
		strings.HasSuffix(host, ".successfactors.eu")) {
		return nil
	}
	origin := strings.TrimRight(u.Scheme+"://"+u.Host+u.EscapedPath(), "/")
	ats := origin + "/careers?company=" + url.QueryEscape(company) +
		"&career_ns=job_application&career_job_req_id=" + url.QueryEscape(reqID)
	return &ats
}

func parseMetaItemprops(body string) map[string]string {
	out := map[string]string{}
	for _, m := range metaTagRE.FindAllStringSubmatch(body, -1) {
		attrs := parseAttrs(m[1])
		prop := strings.ToLower(strings.TrimSpace(attrs["itemprop"]))
		if prop == "" {
			continue
		}
		val := strings.TrimSpace(attrs["content"])
		if val == "" {
			continue
		}
		if _, exists := out[prop]; !exists {
			out[prop] = val
		}
	}
	return out
}

func extractDescription(body string) (*string, error) {
	matches := spanTagRE.FindAllStringIndex(body, -1)
	for i, loc := range matches {
		token := body[loc[0]:loc[1]]
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(token)), "</") {
			continue
		}
		if len(token) < len("<span>") || !strings.HasSuffix(token, ">") {
			continue
		}
		attrs := parseAttrs(token[len("<span") : len(token)-1])
		if !strings.EqualFold(strings.TrimSpace(attrs["itemprop"]), "description") {
			continue
		}
		if strings.HasSuffix(strings.TrimSpace(token), "/>") {
			return nil, nil
		}
		depth := 1
		restStart := loc[1]
		for _, inner := range matches[i+1:] {
			innerToken := body[inner[0]:inner[1]]
			trimmed := strings.TrimSpace(innerToken)
			if strings.HasPrefix(strings.ToLower(trimmed), "</") {
				depth--
				if depth == 0 {
					region := body[restStart:inner[0]]
					return htmltext.Markdown(region), nil
				}
				continue
			}
			if !strings.HasSuffix(trimmed, "/>") {
				depth++
			}
		}
		return nil, fmt.Errorf("%w: detail description span unclosed", ErrBadResponse)
	}
	return nil, fmt.Errorf("%w: detail description missing", ErrBadResponse)
}
