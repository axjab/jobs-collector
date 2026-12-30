package event

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"html"
	"regexp"
	"strings"
)

const (
	SourceLiteral  = "rbc-phenom-daemon"
	CompanyLiteral = "RBC"
)

// Event is the exact JSON contract delivered to the spool inbox.
type Event struct {
	EventID    string  `json:"event_id"`
	DetectedAt string  `json:"detected_at"`
	Source     string  `json:"source"`
	Posting    Posting `json:"posting"`
}

// Posting holds the canonical posting identity and enriched fields.
type Posting struct {
	ReqID           string  `json:"req_id"`
	URL             string  `json:"url"`
	Company         string  `json:"company"`
	Title           string  `json:"title"`
	Location        string  `json:"location"`
	PostedAt        *string `json:"posted_at"`
	ClosesAt        *string `json:"closes_at"`
	DescriptionText *string `json:"description_text"`
	IsRepost        bool    `json:"is_repost"`
}

// Marshal encodes e as compact single-line JSON without HTML escaping, ending
// with exactly one newline.
func Marshal(e Event) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(e); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// NewUUIDv4 returns a lowercase RFC 4122 UUIDv4 from crypto/rand.
func NewUUIDv4() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	var out [36]byte
	hex.Encode(out[0:8], b[0:4])
	out[8] = '-'
	hex.Encode(out[9:13], b[4:6])
	out[13] = '-'
	hex.Encode(out[14:18], b[6:8])
	out[18] = '-'
	hex.Encode(out[19:23], b[8:10])
	out[23] = '-'
	hex.Encode(out[24:36], b[10:16])
	return string(out[:]), nil
}

var slugRunRE = regexp.MustCompile(`[^A-Za-z0-9]+`)

// Slugify replaces each run of bytes outside [A-Za-z0-9] with "-", trims "-",
// truncates to 80 bytes, trims trailing "-", and falls back to "job".
func Slugify(title string) string {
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

// CanonicalURL builds the canonical job URL.
func CanonicalURL(baseURL, reqID, slug string) string {
	return baseURL + "/ca/en/job/" + reqID + "/" + slug
}

var (
	dateOnlyRE = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	isoTSRE    = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})$`)
)

// ClosesAt normalizes postingEndDate: date-only values become midnight UTC in
// RBC's timestamp format, ISO timestamps with timezone are copied verbatim,
// anything else (including empty) yields nil.
func ClosesAt(postingEndDate string) *string {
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

// IsRepost reports whether postedDateTrack contains more than one distinct
// non-empty entry.
func IsRepost(track []string) bool {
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

// DescriptionText converts detail HTML to normalized plain text. Returns nil
// when the result is empty.
func DescriptionText(raw string) *string {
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
