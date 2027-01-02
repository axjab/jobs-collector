package rbc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strings"

	"jobscollector/internal/event"
	"jobscollector/internal/htmltext"
	"jobscollector/internal/source"
)

const maxWidgetsPages = 20

// Slice is a configured widgets priority slice.
type Slice struct {
	Name           string              `json:"name"`
	Keywords       string              `json:"keywords"`
	SelectedFields map[string][]string `json:"selected_fields"`
}

// Options is the RBC adapter configuration decoded from source options.
type Options struct {
	BaseURL string  `json:"base_url"`
	Slices  []Slice `json:"slices"`
}

// Provider adapts the RBC Phenom endpoints to the source.Provider contract.
type Provider struct {
	client  *Client
	baseURL string
	slices  []Slice
}

// NewProvider strictly decodes RBC options and validates them.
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
	names := make(map[string]struct{}, len(opt.Slices))
	for i, sl := range opt.Slices {
		if strings.TrimSpace(sl.Name) == "" {
			return nil, fmt.Errorf("slices[%d].name must be non-empty", i)
		}
		if _, dup := names[sl.Name]; dup {
			return nil, fmt.Errorf("duplicate slice name %q", sl.Name)
		}
		names[sl.Name] = struct{}{}
		hasKeywords := strings.TrimSpace(sl.Keywords) != ""
		hasFields := false
		for k, vals := range sl.SelectedFields {
			if strings.TrimSpace(k) != "" && len(vals) > 0 {
				hasFields = true
				break
			}
		}
		if !hasKeywords && !hasFields {
			return nil, fmt.Errorf("slice %q requires non-empty keywords or selected_fields", sl.Name)
		}
	}
	return &Provider{
		client:  NewClient(opt.BaseURL, httpSettings),
		baseURL: opt.BaseURL,
		slices:  opt.Slices,
	}, nil
}

func (p *Provider) validBaseURL(raw string) bool {
	base, err := url.Parse(p.baseURL)
	if err != nil {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if !u.IsAbs() || !strings.EqualFold(u.Scheme, base.Scheme) || !strings.EqualFold(u.Host, base.Host) {
		return false
	}
	return true
}

// Fast discovers postings from the configured widgets slices.
func (p *Provider) Fast(ctx context.Context) source.Result {
	res := source.Result{
		Discovery: "widgets",
		Stats:     map[string]any{"slices": len(p.slices), "pages": 0},
	}
	discovered := make(map[string]source.Item)
	pagesTotal := 0
	for _, sl := range p.slices {
		if ctx.Err() != nil {
			break
		}
		pages, items, anomalies := p.fastSlice(ctx, sl)
		pagesTotal += pages
		res.Anomalies = append(res.Anomalies, anomalies...)
		for _, item := range items {
			if _, exists := discovered[item.ExternalID]; !exists {
				discovered[item.ExternalID] = item
			}
		}
		if ctx.Err() != nil {
			break
		}
	}
	res.Stats["pages"] = pagesTotal
	ids := make([]string, 0, len(discovered))
	for id := range discovered {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	res.Items = make([]source.Item, 0, len(ids))
	for _, id := range ids {
		res.Items = append(res.Items, discovered[id])
	}
	return res
}

func (p *Provider) fastSlice(ctx context.Context, sl Slice) (int, []source.Item, []source.Anomaly) {
	pages := 0
	from := 0
	var items []source.Item
	var anomalies []source.Anomaly
	seen := make(map[string]struct{})
	for {
		if ctx.Err() != nil {
			return pages, items, anomalies
		}
		if pages >= maxWidgetsPages {
			anomalies = append(anomalies, source.Anomaly{
				Kind:    "widgets_page_cap",
				Message: fmt.Sprintf("widgets slice %s hit page cap (%d pages)", sl.Name, maxWidgetsPages),
				Fields:  map[string]any{"slice": sl.Name, "pages": maxWidgetsPages},
			})
			return pages, items, anomalies
		}
		totalHits, jobs, err := p.client.WidgetsPage(ctx, WidgetsQuery{
			Keywords:       sl.Keywords,
			SelectedFields: sl.SelectedFields,
			From:           from,
			Size:           100,
		})
		if err != nil {
			if ctx.Err() != nil {
				return pages, items, anomalies
			}
			if errors.Is(err, ErrBadResponse) {
				anomalies = append(anomalies, source.Anomaly{
					Kind:    "widgets_bad_response",
					Message: fmt.Sprintf("widgets slice %s returned invalid response", sl.Name),
					Fields:  map[string]any{"slice": sl.Name},
				})
			} else {
				anomalies = append(anomalies, source.Anomaly{
					Kind:    "widgets_failed",
					Message: fmt.Sprintf("widgets request failed for slice %s", sl.Name),
					Fields:  map[string]any{"slice": sl.Name},
				})
			}
			return pages, items, anomalies
		}
		pages++
		for _, j := range jobs {
			if _, exists := seen[j.ReqID]; exists {
				continue
			}
			seen[j.ReqID] = struct{}{}
			slug := "job"
			if j.Title != "" {
				slug = slugify(j.Title)
			}
			items = append(items, source.Item{
				ExternalID: j.ReqID,
				URL:        canonicalURL(p.baseURL, j.ReqID, slug),
				Title:      j.Title,
				Location:   j.Location,
				PostedAt:   j.PostedAt,
			})
		}
		advance := len(jobs)
		if from+advance >= totalHits {
			return pages, items, anomalies
		}
		if advance == 0 {
			anomalies = append(anomalies, source.Anomaly{
				Kind:    "widgets_page_cap",
				Message: fmt.Sprintf("widgets slice %s returned empty page before totalHits", sl.Name),
				Fields:  map[string]any{"slice": sl.Name, "pages": pages},
			})
			return pages, items, anomalies
		}
		from += advance
	}
}

// Full discovers the complete inventory from the sitemaps and probes totalHits.
func (p *Provider) Full(ctx context.Context) source.Result {
	res := source.Result{
		Discovery: "sitemap",
		Complete:  true,
		Stats:     map[string]any{"sitemap_unique": 0, "widgets_total": 0},
	}
	sitemapURLs, err := p.client.SitemapIndex(ctx)
	if err != nil {
		res.Complete = false
		if ctx.Err() != nil {
			return res
		}
		res.Anomalies = append(res.Anomalies, source.Anomaly{
			Kind:    "sitemap_index_invalid",
			Message: "sitemap index invalid or unreachable",
		})
		return res
	}

	uniqueSlugs := make(map[string]string)
	for _, smURL := range sitemapURLs {
		if ctx.Err() != nil {
			res.Complete = false
			return res
		}
		if !p.validBaseURL(smURL) {
			res.Complete = false
			res.Anomalies = append(res.Anomalies, source.Anomaly{
				Kind:    "sitemap_fetch_failed",
				Message: "sitemap fetch failed: invalid sitemap URL",
			})
			continue
		}
		locs, err := p.client.SitemapLocs(ctx, smURL)
		if err != nil {
			if ctx.Err() != nil {
				res.Complete = false
				return res
			}
			res.Complete = false
			res.Anomalies = append(res.Anomalies, source.Anomaly{
				Kind:    "sitemap_fetch_failed",
				Message: fmt.Sprintf("sitemap fetch failed: %s", smURL),
				Fields:  map[string]any{"sitemap": smURL},
			})
			continue
		}
		for _, loc := range locs {
			reqID, slug, ok := ReqIDFromJobURL(p.baseURL, loc)
			if !ok {
				continue
			}
			if _, exists := uniqueSlugs[reqID]; !exists {
				uniqueSlugs[reqID] = slug
			}
		}
	}
	if ctx.Err() != nil {
		res.Complete = false
		return res
	}

	totalHits := 0
	th, err := p.client.TotalHits(ctx)
	if err != nil {
		if ctx.Err() != nil {
			res.Complete = false
			return res
		}
		res.Anomalies = append(res.Anomalies, source.Anomaly{
			Kind:    "widgets_failed",
			Message: "widgets totalHits probe failed",
		})
	} else {
		totalHits = th
		if totalHits != len(uniqueSlugs) {
			res.Anomalies = append(res.Anomalies, source.Anomaly{
				Kind:    "count_mismatch",
				Message: fmt.Sprintf("unique sitemap reqIds (%d) != widgets totalHits (%d)", len(uniqueSlugs), totalHits),
				Fields: map[string]any{
					"sitemap_unique": len(uniqueSlugs),
					"widgets_total":  totalHits,
				},
			})
		}
	}
	res.Stats["sitemap_unique"] = len(uniqueSlugs)
	res.Stats["widgets_total"] = totalHits

	reqIDs := make([]string, 0, len(uniqueSlugs))
	for id := range uniqueSlugs {
		reqIDs = append(reqIDs, id)
	}
	sort.Strings(reqIDs)
	res.Items = make([]source.Item, 0, len(reqIDs))
	for _, id := range reqIDs {
		slug := uniqueSlugs[id]
		res.Items = append(res.Items, source.Item{
			ExternalID: id,
			URL:        canonicalURL(p.baseURL, id, slug),
			Title:      strings.ReplaceAll(slug, "-", " "),
		})
	}
	return res
}

func itemSlug(rawURL string) string {
	if rawURL == "" {
		return "job"
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "job"
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) > 0 && parts[len(parts)-1] != "" {
		return parts[len(parts)-1]
	}
	return "job"
}

// Posting builds the local fallback record for an item without detail data.
func (p *Provider) Posting(item source.Item) event.Job {
	j := p.job(item, canonicalURL(p.baseURL, item.ExternalID, itemSlug(item.URL)), item.Title)
	j.Locations = parseLocations(item.Location)
	j.PostedOn = event.Day(item.PostedAt)
	return j
}

// job returns the record fields shared by enriched and fallback postings. RBC
// uses one number as both posting id and requisition id.
func (p *Provider) job(item source.Item, fetched, title string) event.Job {
	board := p.baseURL
	if u, err := url.Parse(p.baseURL); err == nil {
		board = u.Host
	}
	return event.Job{
		Source: event.Source{
			Provider:  "phenom",
			Board:     board,
			PostingID: item.ExternalID,
			URL:       fetched,
		},
		RequisitionID: new(item.ExternalID),
		URL:           fetched,
		Title:         title,
		Company:       event.Company{Name: new("RBC"), Domain: new("rbc.com")},
	}
}

// pageCanonical returns the page's rel=canonical when it is on the configured
// host and names the same requisition, without query or fragment.
func (p *Provider) pageCanonical(href, reqID string) (string, bool) {
	if id, _, ok := ReqIDFromJobURL(p.baseURL, href); !ok || id != reqID {
		return "", false
	}
	u, err := url.Parse(strings.TrimSpace(href))
	if err != nil || u.User != nil {
		return "", false
	}
	u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = "", false, "", ""
	return u.String(), true
}

// ItemFromURL converts a direct RBC posting URL, in either the reqId or the
// page's canonical form, into an Item without fetching. The Item carries the
// address Enrich fetches.
func (p *Provider) ItemFromURL(rawURL string) (source.Item, error) {
	reqID, slug, ok := ReqIDFromJobURL(p.baseURL, rawURL)
	u, err := url.Parse(rawURL)
	if !ok || err != nil || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		strings.Count(strings.Trim(u.Path, "/"), "/") != 4 { // ca/en/job/<id>/<slug>
		return source.Item{}, errors.New("rbc: invalid detail URL")
	}
	return source.Item{ExternalID: reqID, URL: canonicalURL(p.baseURL, reqID, url.PathEscape(slug))}, nil
}

// Enrich fetches and parses the detail page for an item.
func (p *Provider) Enrich(ctx context.Context, item source.Item) (event.Job, error) {
	slug := itemSlug(item.URL)
	dj, err := p.client.Detail(ctx, item.ExternalID, slug)
	if err != nil {
		return event.Job{}, err
	}
	if dj.ReqID != item.ExternalID {
		return event.Job{}, errors.New("rbc: detail reqId mismatch")
	}
	title := dj.Title
	if title == "" {
		title = item.Title
	}
	postedAt := dj.PostedAt
	if postedAt == "" {
		postedAt = item.PostedAt
	}
	j := p.job(item, canonicalURL(p.baseURL, item.ExternalID, slug), title)
	if href, ok := p.pageCanonical(dj.CanonicalURL, item.ExternalID); ok {
		j.URL = href
	} else if dj.Title != "" {
		j.URL = canonicalURL(p.baseURL, item.ExternalID, slugify(dj.Title))
	}
	if u, err := url.Parse(dj.ApplyURL); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
		j.ApplyURL = new(dj.ApplyURL)
	}
	j.Locations = detailLocations(dj.Locations)
	if len(j.Locations) == 0 {
		location := dj.Location
		if location == "" {
			location = item.Location
		}
		j.Locations = parseLocations(location)
	}
	j.Employment = employment(dj)
	j.PostedOn = event.Day(postedAt)
	j.Description = htmltext.Markdown(dj.Description)
	if j.Description != nil {
		j.ClosesOn = closesOn(dj.PostingEndDate, *j.Description)
	} else {
		j.ClosesOn = event.Day(dj.PostingEndDate)
	}
	return j, nil
}
