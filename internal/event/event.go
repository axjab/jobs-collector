package event

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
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
	ID              string  `json:"id"`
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
