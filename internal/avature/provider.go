// Package avature adapts an Avature careers portal by reading its English
// search and job pages.
package avature

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"jobscollector/internal/fetch"
	"jobscollector/internal/htmltext"
	"jobscollector/internal/source"
)

const (
	pageSize = 20 // fixed by the portal
	maxPages = 100
	accept   = "text/html,application/xhtml+xml"
)

var (
	rowRE    = regexp.MustCompile(`(?is)<tr\b[^>]*>(.*?)</tr\s*>`)
	jobRE    = regexp.MustCompile(`(?is)<a\b[^>]*\bdata-map="job-detail-link"[^>]*\bhref="([^"]*)"[^>]*>(.*?)</a\s*>`)
	cellRE   = regexp.MustCompile(`(?is)<td\b[^>]*>(.*?)</td\s*>`)
	totalRE  = regexp.MustCompile(`(?i)aria-label="(\d+) results?(?:\(s\))?"`)
	jobPath  = regexp.MustCompile(`^(?:/[a-z]{2}_[A-Z]{2})?/([^/]+)/JobDetail/([^/]+)/(\d+)/?$`)
	basePath = regexp.MustCompile(`^/en_[A-Z]{2}/([^/]+)$`)

	errBadResponse = errors.New("avature: bad response")
)

// Provider reads one portal, such as https://emplois.bnc.ca/en_CA/careers.
type Provider struct {
	client *fetch.Client
	site   source.Site
	base   *url.URL
	portal string
}

// NewProvider decodes and validates the site options. Job pages are parsed by
// their English labels, so base_url must name an English locale.
func NewProvider(raw json.RawMessage, settings source.HTTPSettings) (*Provider, error) {
	site, u, err := source.DecodeSite(raw)
	if err != nil {
		return nil, err
	}
	m := basePath.FindStringSubmatch(u.Path)
	if m == nil {
		return nil, errors.New("base_url must be https://<host>/en_XX/<portal>")
	}
	return &Provider{client: fetch.New(settings), site: site, base: u, portal: m[1]}, nil
}

// ItemFromURL converts a job URL in any locale of the portal. The Item carries
// the address under the configured locale.
func (p *Provider) ItemFromURL(rawURL string) (source.Item, error) {
	u, err := url.Parse(rawURL)
	if err == nil && u.Scheme == p.base.Scheme && strings.EqualFold(u.Host, p.base.Host) &&
		u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" {
		if m := jobPath.FindStringSubmatch(u.EscapedPath()); m != nil && m[1] == p.portal {
			return source.Item{ExternalID: m[3], URL: p.site.BaseURL + "/JobDetail/" + m[2] + "/" + m[3]}, nil
		}
	}
	return source.Item{}, errors.New("avature: invalid detail URL")
}

// page reads one page of the newest-first search. total is -1 when absent.
func (p *Provider) page(ctx context.Context, offset int) (items []source.Item, total, invalid int, err error) {
	u := p.site.BaseURL + "/SearchJobs/?jobOffset=" + strconv.Itoa(offset)
	data, err := p.client.Do(ctx, http.MethodGet, u, nil, accept)
	if err != nil {
		return nil, -1, 0, err
	}
	body := string(data)
	total = -1
	if m := totalRE.FindStringSubmatch(body); m != nil {
		total, _ = strconv.Atoi(m[1])
	}
	for _, row := range rowRE.FindAllStringSubmatch(body, -1) {
		link := jobRE.FindStringSubmatch(row[1])
		if link == nil {
			continue
		}
		item, err := p.ItemFromURL(html.UnescapeString(link[1]))
		if err != nil {
			invalid++
			continue
		}
		item.Title = htmltext.Line(link[2])
		if cell := cellRE.FindStringSubmatch(row[1]); cell != nil {
			item.Location = htmltext.Line(cell[1])
		}
		items = append(items, item)
	}
	// A page without jobs or a result count is not a search page.
	if offset == 0 && total < 0 && len(items) == 0 {
		return nil, -1, invalid, fmt.Errorf("%w: search results missing", errBadResponse)
	}
	return items, total, invalid, nil
}

// Fast reads the newest page of the search.
func (p *Provider) Fast(ctx context.Context) source.Result {
	res := source.Result{Discovery: "search", Stats: map[string]any{"pages": 0, "jobs": 0, "invalid_items": 0}}
	items, _, invalid, err := p.page(ctx, 0)
	if err != nil {
		if ctx.Err() == nil {
			res.Anomalies = append(res.Anomalies, failure("search_failed", "Avature search failed", err))
		}
		return res
	}
	res.Items, res.Complete = items, true
	res.Stats["pages"], res.Stats["jobs"], res.Stats["invalid_items"] = 1, len(items), invalid
	res.Anomalies = invalidItems(res.Anomalies, invalid)
	return res
}

// Full pages through the search until a page adds nothing.
func (p *Provider) Full(ctx context.Context) source.Result {
	res := source.Result{Discovery: "listing", Stats: map[string]any{}}
	seen := map[string]bool{}
	total, pages, invalid := -1, 0, 0
	for page := range maxPages {
		items, count, skipped, err := p.page(ctx, page*pageSize)
		if err != nil {
			if ctx.Err() == nil {
				res.Anomalies = append(res.Anomalies, failure("listing_failed", "Avature listing failed", err))
			}
			break
		}
		if page == 0 {
			total = count
		}
		pages++
		invalid += skipped
		added := 0
		for _, item := range items {
			if !seen[item.ExternalID] {
				seen[item.ExternalID] = true
				res.Items = append(res.Items, item)
				added++
			}
		}
		if added == 0 || len(items)+skipped < pageSize {
			res.Complete = true
			break
		}
		if page == maxPages-1 {
			res.Anomalies = append(res.Anomalies, source.Anomaly{
				Kind:    "page_cap",
				Message: fmt.Sprintf("Avature listing hit the page cap (%d pages)", maxPages),
				Fields:  map[string]any{"pages": maxPages},
			})
		}
	}
	res.Stats["pages"], res.Stats["jobs"], res.Stats["total"], res.Stats["invalid_items"] = pages, len(res.Items), total, invalid
	res.Anomalies = invalidItems(res.Anomalies, invalid)
	if res.Complete && len(res.Items)+invalid < total {
		res.Anomalies = append(res.Anomalies, source.Anomaly{
			Kind:    "count_mismatch",
			Message: fmt.Sprintf("unique listed postings (%d) < search total (%d)", len(res.Items), total),
			Fields:  map[string]any{"listed": len(res.Items), "total": total},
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
		Message: "Avature listing skipped invalid items",
		Fields:  map[string]any{"count": count},
	})
}
