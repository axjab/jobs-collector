// Package event defines the delivered event envelope and the job record of
// docs/job.v1.schema.json.
package event

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// SchemaVersion is the major version of the job record.
const SchemaVersion = 1

const (
	WorkModeOnsite = "onsite"
	WorkModeHybrid = "hybrid"
	WorkModeRemote = "remote"

	ScheduleFullTime = "full_time"
	SchedulePartTime = "part_time"

	TermPermanent = "permanent"
	TermFixed     = "fixed_term"
	TermCasual    = "casual"

	RelationshipEmployee   = "employee"
	RelationshipContractor = "contractor"
	RelationshipIntern     = "intern"

	StatusOpen    = "open"
	StatusUnknown = "unknown"

	RemoteConfirmed = "confirmed"
	RemotePossible  = "possible"
)

// Event is the exact JSON contract delivered to the spool directory and NATS.
type Event struct {
	EventID    string   `json:"event_id"`
	Job        Job      `json:"job"`
	Remote     *string  `json:"remote"`      // "confirmed", "possible" or null
	DistanceKM *float64 `json:"distance_km"` // null when unknown or not applicable
}

// Job is one public posting as observed at one moment, holding only facts the
// source states. Every key is always present; null or [] means not stated.
type Job struct {
	SchemaVersion       int            `json:"schema_version"`
	ID                  string         `json:"id"`
	Source              Source         `json:"source"`
	RequisitionID       *string        `json:"requisition_id"`
	URL                 string         `json:"url"`
	ApplyURL            *string        `json:"apply_url"`
	Title               string         `json:"title"`
	Company             Company        `json:"company"`
	Agency              *string        `json:"agency"`
	Department          *string        `json:"department"`
	Locations           []Location     `json:"locations"`
	WorkMode            *string        `json:"work_mode"`
	EligibleCountries   []string       `json:"eligible_countries"`
	Employment          Employment     `json:"employment"`
	Pay                 []Pay          `json:"pay"`
	PostedOn            *string        `json:"posted_on"`
	ClosesOn            *string        `json:"closes_on"`
	Language            *string        `json:"language"`
	Description         *string        `json:"description"`
	DescriptionComplete bool           `json:"description_complete"`
	Status              string         `json:"status"`
	ObservedAt          string         `json:"observed_at"`
	ContentHash         string         `json:"content_hash"`
	Extra               map[string]any `json:"extra"`
}

// Source says where the record came from.
type Source struct {
	Provider  string `json:"provider"`
	Board     string `json:"board"`
	PostingID string `json:"posting_id"`
	URL       string `json:"url"`
}

// Company is the employer.
type Company struct {
	Name   *string `json:"name"`
	Domain *string `json:"domain"`
}

// Location is one place the source lists. Text keeps the source's wording.
type Location struct {
	Text       string  `json:"text"`
	Address    *string `json:"address"`
	City       *string `json:"city"`
	Region     *string `json:"region"`
	PostalCode *string `json:"postal_code"`
	Country    *string `json:"country"`
}

// Employment holds independent terms of the job.
type Employment struct {
	Schedule     *string  `json:"schedule"`
	Term         *string  `json:"term"`
	Relationship *string  `json:"relationship"`
	HoursPerWeek *Range   `json:"hours_per_week"`
	TermMonths   *float64 `json:"term_months"`
}

// Range is a numeric interval; an exact figure sets both bounds.
type Range struct {
	Min *float64 `json:"min"`
	Max *float64 `json:"max"`
}

// Pay is one stated pay range, exactly as posted.
type Pay struct {
	Min      *float64 `json:"min"`
	Max      *float64 `json:"max"`
	Currency *string  `json:"currency"`
	Period   *string  `json:"period"`
	Text     *string  `json:"text"`
}

// Seal completes a job record: it fixes the schema version, normalizes empty
// collections and derives id and content_hash. The caller must have set every
// other field; the record must not change afterwards.
func Seal(j *Job) error {
	if j.Source.Provider == "" || j.Source.Board == "" || j.Source.PostingID == "" {
		return errors.New("event: job source is incomplete")
	}
	if j.Title == "" || j.URL == "" {
		return errors.New("event: job title and url are required")
	}
	if j.WorkMode != nil {
		switch *j.WorkMode {
		case WorkModeOnsite, WorkModeHybrid, WorkModeRemote:
		default:
			return fmt.Errorf("event: invalid work_mode %q", *j.WorkMode)
		}
	}
	j.SchemaVersion = SchemaVersion
	j.ID = escapeIDPart(j.Source.Provider) + ":" + escapeIDPart(j.Source.Board) + ":" + escapeIDPart(j.Source.PostingID)
	normalize(j)
	hash, err := contentHash(*j)
	if err != nil {
		return err
	}
	j.ContentHash = hash
	return nil
}

func normalize(j *Job) {
	if j.Locations == nil {
		j.Locations = []Location{}
	}
	if j.EligibleCountries == nil {
		j.EligibleCountries = []string{}
	}
	if j.Pay == nil {
		j.Pay = []Pay{}
	}
	if j.Extra == nil {
		j.Extra = map[string]any{}
	}
}

// escapeIDPart percent-encodes '%', ':' and whitespace.
func escapeIDPart(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r != '%' && r != ':' && !unicode.IsSpace(r) {
			b.WriteRune(r)
			continue
		}
		var buf [utf8.UTFMax]byte
		for _, c := range buf[:utf8.EncodeRune(buf[:], r)] {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// contentHash is the SHA-256 of the RFC 8785 canonical JSON of the record
// without content_hash, observed_at, source.url and extra. encoding/json sorts
// map keys (all ASCII here) and formats numbers as RFC 8785 requires; only its
// U+2028/U+2029 escapes differ.
func contentHash(j Job) (string, error) {
	data, err := encode(j)
	if err != nil {
		return "", err
	}
	var record map[string]any
	if err := json.Unmarshal(data, &record); err != nil {
		return "", err
	}
	delete(record, "content_hash")
	delete(record, "observed_at")
	delete(record, "extra")
	if src, ok := record["source"].(map[string]any); ok {
		delete(src, "url")
	}
	canonical, err := encode(record)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(literalSeparators(bytes.TrimSuffix(canonical, []byte("\n"))))
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// literalSeparators rewrites the \u2028 and \u2029 escapes to raw characters,
// leaving escaped backslashes intact.
func literalSeparators(data []byte) []byte {
	if !bytes.Contains(data, []byte(`\u202`)) {
		return data
	}
	out := make([]byte, 0, len(data))
	for i := 0; i < len(data); i++ {
		if data[i] != '\\' || i+1 >= len(data) {
			out = append(out, data[i])
			continue
		}
		if i+5 < len(data) {
			switch string(data[i+1 : i+6]) {
			case "u2028":
				out = utf8.AppendRune(out, '\u2028')
				i += 5
				continue
			case "u2029":
				out = utf8.AppendRune(out, '\u2029')
				i += 5
				continue
			}
		}
		out = append(out, data[i], data[i+1])
		i++
	}
	return out
}

func encode(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Marshal encodes a sealed event as compact single-line JSON without HTML
// escaping, ending with exactly one newline.
func Marshal(e Event) ([]byte, error) {
	normalize(&e.Job)
	return encode(e)
}

var dayLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02T15:04:05.000-0700",
	"2006-01-02T15:04:05-0700",
	"2006-01-02",
	"Jan 2, 2006",
	"02-Jan-2006",
	"Mon Jan 02 15:04:05 MST 2006",
}

// Day returns the calendar day of a provider timestamp as YYYY-MM-DD, in the
// zone the source wrote it in. Missing or invalid values return nil.
func Day(raw string) *string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	for _, layout := range dayLayouts {
		t, err := time.Parse(layout, s)
		if err != nil {
			continue
		}
		return new(t.Format(time.DateOnly))
	}
	return nil
}

var (
	regionRE  = regexp.MustCompile(`^[A-Z0-9]{1,3}$`)
	countryRE = regexp.MustCompile(`^[A-Z]{2}$`)
)

// Region returns s when it is an ISO 3166-2 subdivision code without the
// country prefix, else nil.
func Region(s string) *string {
	if s = strings.TrimSpace(s); regionRE.MatchString(s) {
		return new(s)
	}
	return nil
}

var countryCodes = map[string]string{
	"australia": "AU", "barbados": "BB", "brazil": "BR", "canada": "CA",
	"cayman islands": "KY", "chile": "CL", "china": "CN", "colombia": "CO",
	"france": "FR", "germany": "DE", "guernsey": "GG", "hong kong": "HK",
	"india": "IN", "ireland": "IE", "italy": "IT", "japan": "JP",
	"jersey": "JE", "luxembourg": "LU", "mexico": "MX", "netherlands": "NL",
	"peru": "PE", "singapore": "SG", "spain": "ES", "switzerland": "CH",
	"trinidad and tobago": "TT", "united kingdom": "GB",
	"united states": "US", "united states of america": "US",
	"can": "CA", "usa": "US",
}

var provinceCodes = map[string]string{
	"alberta": "AB", "british columbia": "BC", "manitoba": "MB",
	"new brunswick": "NB", "newfoundland and labrador": "NL",
	"northwest territories": "NT", "nova scotia": "NS", "nunavut": "NU",
	"ontario": "ON", "prince edward island": "PE", "quebec": "QC",
	"québec": "QC", "saskatchewan": "SK", "yukon": "YT",
}

// Province returns the code of a Canadian province or territory name, else nil.
func Province(s string) *string {
	if code, ok := provinceCodes[strings.ToLower(strings.TrimSpace(s))]; ok {
		return new(code)
	}
	return nil
}

// Country returns the ISO 3166-1 alpha-2 code for a code or a known English
// country name, else nil.
func Country(s string) *string {
	s = strings.TrimSpace(s)
	if countryRE.MatchString(s) {
		return new(s)
	}
	if code, ok := countryCodes[strings.ToLower(s)]; ok {
		return new(code)
	}
	return nil
}

// Text returns the trimmed string, or nil when it is empty.
func Text(s string) *string {
	if s = strings.TrimSpace(s); s != "" {
		return new(s)
	}
	return nil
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
