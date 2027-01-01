package scotiabank

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"

	"jobscollector/internal/event"
	"jobscollector/internal/source"
)

// Options is the Scotiabank adapter configuration decoded from source options.
type Options struct {
	BaseURL string `json:"base_url"`
}

// Provider adapts the Scotiabank SuccessFactors endpoints to the
// source.Provider contract.
type Provider struct {
	client  *Client
	baseURL string
	base    *url.URL
}

// NewProvider strictly decodes Scotiabank options and validates them.
func NewProvider(rawOptions json.RawMessage, httpSettings source.HTTPSettings) (*Provider, error) {
	var opt Options
	dec := json.NewDecoder(bytes.NewReader(rawOptions))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&opt); err != nil {
		return nil, fmt.Errorf("options: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, errors.New("options: unexpected trailing data")
		}
		return nil, fmt.Errorf("options: %w", err)
	}
	if opt.BaseURL == "" {
		return nil, errors.New("base_url must be non-empty")
	}
	if strings.HasSuffix(opt.BaseURL, "/") {
		return nil, errors.New("base_url must not have a trailing slash")
	}
	u, err := url.Parse(opt.BaseURL)
	if err != nil {
		return nil, fmt.Errorf("base_url: %w", err)
	}
	if !u.IsAbs() || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("base_url must be an absolute http or https URL")
	}
	if u.Host == "" || u.Hostname() == "" {
		return nil, errors.New("base_url must include a host")
	}
	if u.User != nil {
		return nil, errors.New("base_url must not include user info")
	}
	if u.RawQuery != "" || u.ForceQuery {
		return nil, errors.New("base_url must not include a query")
	}
	if u.Fragment != "" {
		return nil, errors.New("base_url must not include a fragment")
	}
	if u.Opaque != "" {
		return nil, errors.New("base_url must not be opaque")
	}
	return &Provider{
		client:  NewClient(opt.BaseURL, httpSettings),
		baseURL: opt.BaseURL,
		base:    u,
	}, nil
}

// Fast discovers postings from the first page of SuccessFactors search results.
func (p *Provider) Fast(ctx context.Context) source.Result {
	res := source.Result{
		Discovery: "search",
		Stats:     map[string]any{"pages": 0, "jobs": 0, "invalid_items": 0},
	}
	body, err := p.client.Search(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return res
		}
		res.Anomalies = append(res.Anomalies, source.Anomaly{
			Kind:    "search_failed",
			Message: "Scotiabank search discovery failed",
			Fields:  map[string]any{"error": err.Error()},
		})
		return res
	}
	items, invalid, err := parseSearch(body, p.base)
	if err != nil {
		if ctx.Err() != nil {
			return res
		}
		res.Anomalies = append(res.Anomalies, source.Anomaly{
			Kind:    "search_failed",
			Message: "Scotiabank search discovery failed",
			Fields:  map[string]any{"error": err.Error()},
		})
		return res
	}
	items = sortDedupItems(items)
	res.Complete = true
	res.Items = items
	res.Stats["pages"] = 1
	res.Stats["jobs"] = len(items)
	res.Stats["invalid_items"] = invalid
	if invalid > 0 {
		res.Anomalies = append(res.Anomalies, source.Anomaly{
			Kind:    "invalid_item",
			Message: "Scotiabank search skipped invalid items",
			Fields:  map[string]any{"count": invalid},
		})
	}
	return res
}

// Full reconciles the complete inventory from the RSS postings feed.
func (p *Provider) Full(ctx context.Context) source.Result {
	res := source.Result{
		Discovery: "feed",
		Stats:     map[string]any{"jobs": 0, "invalid_items": 0},
	}
	items, invalid, err := p.client.Feed(ctx)
	sorted := sortDedupItems(items)
	res.Items = sorted
	res.Stats["jobs"] = len(sorted)
	res.Stats["invalid_items"] = invalid
	if err != nil {
		if ctx.Err() != nil {
			return res
		}
		res.Anomalies = append(res.Anomalies, source.Anomaly{
			Kind:    "feed_failed",
			Message: "Scotiabank RSS discovery failed",
			Fields:  map[string]any{"error": err.Error()},
		})
		return res
	}
	res.Complete = true
	if invalid > 0 {
		res.Anomalies = append(res.Anomalies, source.Anomaly{
			Kind:    "invalid_item",
			Message: "Scotiabank feed skipped invalid items",
			Fields:  map[string]any{"count": invalid},
		})
	}
	return res
}

// Posting builds the local fallback posting for an item without detail data.
func (p *Provider) Posting(item source.Item) event.Posting {
	var title *string
	if item.Title != "" {
		title = new(item.Title)
	}
	return event.Posting{
		ID:           item.ID,
		URL:          item.URL,
		CanonicalURL: new(item.URL),
		Company:      new("Scotiabank"),
		Title:        title,
		Locations:    parseLocations(item.Location),
		PostedAt:     event.NormalizeTimestamp(item.PostedAt),
		Extra:        map[string]any{},
	}
}

// ItemFromURL converts a direct Scotiabank posting URL into an Item without
// fetching the detail page or deriving listing metadata from the slug. The
// URL must be same-origin, query/fragment-free, end in a numeric posting ID,
// and be preserved byte-for-byte as supplied.
func (p *Provider) ItemFromURL(rawURL string) (source.Item, error) {
	externalID, absoluteURL, ok := canonicalJobURL(p.base, rawURL)
	if !ok || rawURL != absoluteURL {
		return source.Item{}, errors.New("scotiabank: invalid detail URL")
	}
	return source.Item{ExternalID: externalID, URL: absoluteURL}, nil
}

// Enrich fetches and parses the detail page for an item.
func (p *Provider) Enrich(ctx context.Context, item source.Item) (event.Posting, error) {
	externalID, absURL, ok := canonicalJobURL(p.base, item.URL)
	if !ok || item.URL != absURL {
		return event.Posting{}, errors.New("scotiabank: invalid detail URL")
	}
	if externalID != item.ExternalID {
		return event.Posting{}, errors.New("scotiabank: detail job id mismatch")
	}
	body, err := p.client.Detail(ctx, absURL)
	if err != nil {
		return event.Posting{}, err
	}
	d, err := parseDetail(body, p.base)
	if err != nil {
		return event.Posting{}, err
	}
	title := d.Title
	if title == "" {
		title = item.Title
	}
	var titlePtr *string
	if title != "" {
		titlePtr = new(title)
	}
	company := d.HiringOrganization
	if company == "" {
		company = "Scotiabank"
	}
	postedAt := event.NormalizeTimestamp(d.DatePosted)
	if postedAt == nil {
		postedAt = event.NormalizeTimestamp(item.PostedAt)
	}
	return event.Posting{
		ID:              item.ID,
		URL:             item.URL,
		CanonicalURL:    new(item.URL),
		ApplyURL:        d.ApplyURL,
		Company:         new(company),
		Title:           titlePtr,
		Locations:       detailLocations(item.Location, d),
		WorkMode:        nil,
		PostedAt:        postedAt,
		ClosesAt:        event.NormalizeTimestamp(d.ValidThrough),
		DescriptionText: d.DescriptionText,
		Extra:           map[string]any{},
		DetailComplete:  true,
	}, nil
}
