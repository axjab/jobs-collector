package event

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const (
	WorkModeOnsite = "onsite"
	WorkModeHybrid = "hybrid"
	WorkModeRemote = "remote"
)

// Event is the exact JSON contract delivered to the spool directory and NATS.
type Event struct {
	EventID    string  `json:"event_id"`
	DetectedAt string  `json:"detected_at"`
	Source     string  `json:"source"`
	Posting    Posting `json:"posting"`
}

// Posting holds the canonical posting identity and enriched fields. Required
// keys are always present; unknown scalar values are JSON null.
type Posting struct {
	ID              string         `json:"id"`
	URL             string         `json:"url"`
	CanonicalURL    *string        `json:"canonical_url"`
	ApplyURL        *string        `json:"apply_url"`
	Company         *string        `json:"company"`
	Title           *string        `json:"title"`
	Locations       []Location     `json:"locations"`
	WorkMode        *string        `json:"work_mode"`
	PostedAt        *string        `json:"posted_at"`
	ClosesAt        *string        `json:"closes_at"`
	DescriptionText *string        `json:"description_text"`
	Extra           map[string]any `json:"extra"`
	DetailComplete  bool           `json:"detail_complete"`
}

// Location is one structured posting location. Subfields are null when the
// provider does not reliably expose them.
type Location struct {
	Label   *string `json:"label"`
	City    *string `json:"city"`
	Region  *string `json:"region"`
	Country *string `json:"country"`
}

// Marshal encodes e as compact single-line JSON without HTML escaping, ending
// with exactly one newline. It normalizes empty collections to [] and {}.
func Marshal(e Event) ([]byte, error) {
	if e.Posting.Locations == nil {
		e.Posting.Locations = []Location{}
	}
	if e.Posting.Extra == nil {
		e.Posting.Extra = map[string]any{}
	}
	if e.Posting.WorkMode != nil {
		switch *e.Posting.WorkMode {
		case WorkModeOnsite, WorkModeHybrid, WorkModeRemote:
		default:
			return nil, fmt.Errorf("event: invalid work_mode %q", *e.Posting.WorkMode)
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(e); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

var timestampLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02T15:04:05.000-0700",
	"2006-01-02T15:04:05-0700",
	"2006-01-02",
	"Jan 2, 2006",
	"Mon Jan 02 15:04:05 MST 2006",
}

// NormalizeTimestamp parses a provider timestamp and returns it in RFC 3339
// UTC form (Z), preserving fractional seconds only when present. Missing or
// invalid values return nil; no fabricated dates are produced.
func NormalizeTimestamp(raw string) *string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	for _, layout := range timestampLayouts {
		t, err := time.Parse(layout, s)
		if err != nil {
			continue
		}
		return new(t.UTC().Format(time.RFC3339Nano))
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
