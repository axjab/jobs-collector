// Package workday adapts a Workday careers site through the JSON endpoints its
// own search page calls.
package workday

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"jobscollector/internal/fetch"
	"jobscollector/internal/source"
)

const (
	pageSize = 20 // the endpoint rejects larger pages
	// resultCap is where Workday stops paging a search.
	resultCap = 2000
)

var (
	// postingIDRE matches the id ending a job path: the requisition number,
	// plus "-N" when the requisition is posted more than once.
	postingIDRE    = regexp.MustCompile(`_((?:R_)?[A-Za-z]{0,4}-?\d+(?:-\d+)?)$`)
	manyPlacesRE   = regexp.MustCompile(`^\d+ Locations$`)
	localeSegment  = regexp.MustCompile(`^/[a-z]{2}-[A-Z]{2}(/|$)`)
	errBadResponse = errors.New("workday: bad response")
)

// Provider reads one tenant site, such as
// https://td.wd3.myworkdayjobs.com/TD_Bank_Careers.
type Provider struct {
	client *fetch.Client
	site   source.Site
	base   *url.URL
	tenant string
	name   string // site name, the base URL path
	api    string

	// An interrupted full pass resumes at next, keeping what it already listed.
	next, total int
	listed      map[string]bool
}

// NewProvider decodes and validates the site options.
func NewProvider(raw json.RawMessage, settings source.HTTPSettings) (*Provider, error) {
	site, u, err := source.DecodeSite(raw)
	if err != nil {
		return nil, err
	}
	name := strings.TrimPrefix(u.Path, "/")
	if name == "" || strings.Contains(name, "/") {
		return nil, errors.New("base_url must be https://<tenant host>/<site>")
	}
	tenant, _, _ := strings.Cut(u.Hostname(), ".")
	return &Provider{
		client: fetch.New(settings),
		site:   site,
		base:   u,
		tenant: tenant,
		name:   name,
		api:    u.Scheme + "://" + u.Host + "/wday/cxs/" + tenant + "/" + name,
	}, nil
}

type listing struct {
	Total    int `json:"total"`
	Postings []struct {
		Title         string `json:"title"`
		ExternalPath  string `json:"externalPath"`
		LocationsText string `json:"locationsText"`
	} `json:"jobPostings"`
}

// page fetches one page of the newest-first search. Only the first page
// reports the total.
func (p *Provider) page(ctx context.Context, offset int) (listing, []source.Item, int, error) {
	var out listing
	body, err := json.Marshal(map[string]any{"appliedFacets": map[string]any{}, "limit": pageSize, "offset": offset, "searchText": ""})
	if err != nil {
		return out, nil, 0, err
	}
	data, err := p.client.Do(ctx, http.MethodPost, p.api+"/jobs", body, "application/json")
	if err != nil {
		return out, nil, 0, err
	}
	if err := json.Unmarshal(data, &out); err != nil || out.Postings == nil {
		return out, nil, 0, fmt.Errorf("%w: job listing", errBadResponse)
	}
	items := make([]source.Item, 0, len(out.Postings))
	invalid := 0
	for _, posting := range out.Postings {
		m := postingIDRE.FindStringSubmatch(posting.ExternalPath)
		if m == nil || !strings.HasPrefix(posting.ExternalPath, "/job/") {
			invalid++
			continue
		}
		location := posting.LocationsText
		if manyPlacesRE.MatchString(location) {
			location = ""
		}
		items = append(items, source.Item{
			ExternalID: m[1],
			URL:        p.site.BaseURL + posting.ExternalPath,
			Title:      strings.TrimSpace(posting.Title),
			Location:   location,
		})
	}
	return out, items, invalid, nil
}

// Fast reads the newest page of the search.
func (p *Provider) Fast(ctx context.Context) source.Result {
	res := source.Result{Discovery: "search", Stats: map[string]any{"pages": 0, "jobs": 0, "invalid_items": 0}}
	_, items, invalid, err := p.page(ctx, 0)
	if err != nil {
		if ctx.Err() == nil {
			res.Anomalies = append(res.Anomalies, failure("search_failed", "Workday search failed", err))
		}
		return res
	}
	res.Items, res.Complete = items, true
	res.Stats["pages"], res.Stats["jobs"], res.Stats["invalid_items"] = 1, len(items), invalid
	res.Anomalies = invalidItems(res.Anomalies, invalid)
	return res
}

// Full pages through the whole search. After a failed page it returns what it
// read, incomplete, and the next call continues from that page.
func (p *Provider) Full(ctx context.Context) source.Result {
	res := source.Result{Discovery: "listing", Stats: map[string]any{}}
	if p.next == 0 {
		p.listed, p.total = map[string]bool{}, 0
	}
	pages, invalid := 0, 0
	for {
		out, items, skipped, err := p.page(ctx, p.next)
		if err != nil {
			if ctx.Err() == nil {
				res.Anomalies = append(res.Anomalies, failure("listing_failed", "Workday listing failed", err))
			}
			break
		}
		if p.next == 0 {
			p.total = out.Total
		}
		pages++
		invalid += skipped
		for _, item := range items {
			if !p.listed[item.ExternalID] {
				p.listed[item.ExternalID] = true
				res.Items = append(res.Items, item)
			}
		}
		p.next += pageSize
		if len(out.Postings) == 0 || p.next >= min(p.total, resultCap) {
			res.Complete = true
			break
		}
	}
	res.Stats["pages"], res.Stats["jobs"], res.Stats["total"], res.Stats["invalid_items"] = pages, len(p.listed), p.total, invalid
	res.Anomalies = invalidItems(res.Anomalies, invalid)
	if !res.Complete {
		return res
	}
	p.next = 0
	if len(p.listed)+invalid < p.total {
		res.Anomalies = append(res.Anomalies, source.Anomaly{
			Kind:    "count_mismatch",
			Message: fmt.Sprintf("unique listed postings (%d) < search total (%d)", len(p.listed), p.total),
			Fields:  map[string]any{"listed": len(p.listed), "total": p.total},
		})
	}
	if p.total >= resultCap {
		res.Anomalies = append(res.Anomalies, source.Anomaly{
			Kind:    "result_cap",
			Message: fmt.Sprintf("Workday search is capped at %d results", resultCap),
			Fields:  map[string]any{"total": p.total},
		})
	}
	return res
}

func failure(kind, message string, err error) source.Anomaly {
	return source.Anomaly{Kind: kind, Message: message, Fields: map[string]any{"error": err.Error()}}
}

func invalidItems(anomalies []source.Anomaly, count int) []source.Anomaly {
	if count == 0 {
		return anomalies
	}
	return append(anomalies, source.Anomaly{
		Kind:    "invalid_item",
		Message: "Workday listing skipped invalid items",
		Fields:  map[string]any{"count": count},
	})
}

// ItemFromURL converts a public job URL, with or without a locale segment.
func (p *Provider) ItemFromURL(rawURL string) (source.Item, error) {
	invalid := errors.New("workday: invalid detail URL")
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != p.base.Scheme || !strings.EqualFold(u.Host, p.base.Host) ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return source.Item{}, invalid
	}
	path := localeSegment.ReplaceAllString(u.EscapedPath(), "/")
	path, ok := strings.CutPrefix(path, "/"+p.name)
	if !ok || !strings.HasPrefix(path, "/job/") {
		return source.Item{}, invalid
	}
	m := postingIDRE.FindStringSubmatch(path)
	if m == nil {
		return source.Item{}, invalid
	}
	return source.Item{ExternalID: m[1], URL: p.site.BaseURL + path}, nil
}
