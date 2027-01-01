package source

import (
	"context"
	"strings"

	"jobscollector/internal/event"
)

// PostingID builds the canonical source-qualified posting identity.
func PostingID(sourceID, externalID string) string {
	return sourceID + ":" + externalID
}

// SplitID splits a source-qualified posting ID once at the first colon and
// rejects empty components.
func SplitID(id string) (sourceID, externalID string, ok bool) {
	idx := strings.IndexByte(id, ':')
	if idx <= 0 || idx == len(id)-1 {
		return "", "", false
	}
	return id[:idx], id[idx+1:], true
}

// HTTPSettings carries the global HTTP tuning passed to adapters.
type HTTPSettings struct {
	UserAgent             string
	RequestTimeoutSeconds int
	MaxRetries            int
	DetailMinIntervalMS   int
}

// Item is one posting discovered by a provider. ID is assigned by the daemon
// after discovery; ExternalID is the provider-native identifier.
type Item struct {
	ID         string
	ExternalID string
	URL        string
	Title      string
	Location   string
	PostedAt   string
}

// Anomaly is a provider-reported warning with scalar log context only.
type Anomaly struct {
	Kind    string
	Message string
	Fields  map[string]any
}

// Result is the outcome of one provider discovery pass.
type Result struct {
	Items     []Item
	Complete  bool
	Discovery string
	Stats     map[string]any
	Anomalies []Anomaly
}

// Provider is the adapter contract implemented by each job source.
type Provider interface {
	Fast(context.Context) Result
	Full(context.Context) Result
	Posting(Item) event.Posting
	Enrich(context.Context, Item) (event.Posting, error)
}

// URLItemProvider is an optional adapter capability that converts one direct
// posting URL into an Item without performing discovery or fetching detail.
type URLItemProvider interface {
	ItemFromURL(rawURL string) (Item, error)
}
