package rbc

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jobscollector/internal/source"
)

func providerSettings() source.HTTPSettings {
	return source.HTTPSettings{
		UserAgent:             "TestBrowser/1.0",
		RequestTimeoutSeconds: 5,
		MaxRetries:            0,
		DetailMinIntervalMS:   0,
	}
}

func TestNewProviderValidAndInvalidOptions(t *testing.T) {
	valid := `{"base_url":"https://jobs.rbc.com","slices":[{"name":"ottawa","selected_fields":{"city":["OTTAWA"]}},{"name":"kw","keywords":"analyst"}]}`
	p, err := NewProvider(json.RawMessage(valid), providerSettings())
	if err != nil {
		t.Fatalf("NewProvider valid: %v", err)
	}
	if p == nil {
		t.Fatal("nil provider")
	}

	cases := []struct {
		name    string
		options string
		wantSub string
	}{
		{"unknown field", `{"base_url":"https://jobs.rbc.com","mystery":1}`, "unknown field"},
		{"empty base_url", `{"base_url":"","slices":[]}`, "base_url"},
		{"trailing slash", `{"base_url":"https://jobs.rbc.com/","slices":[]}`, "trailing slash"},
		{"duplicate slice", `{"base_url":"https://jobs.rbc.com","slices":[{"name":"a","keywords":"x"},{"name":"a","keywords":"y"}]}`, "duplicate slice"},
		{"empty slice name", `{"base_url":"https://jobs.rbc.com","slices":[{"name":"","keywords":"x"}]}`, "name"},
		{"empty slice selector", `{"base_url":"https://jobs.rbc.com","slices":[{"name":"a","keywords":" "}]}`, "requires"},
		{"empty selected fields", `{"base_url":"https://jobs.rbc.com","slices":[{"name":"a","selected_fields":{"city":[]}}]}`, "requires"},
		{"malformed json", `{`, "options"},
		{"trailing data", `{"base_url":"https://jobs.rbc.com","slices":[]} {}`, "trailing"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewProvider(json.RawMessage(tc.options), providerSettings())
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("error = %q, want substring %q", err, tc.wantSub)
			}
		})
	}
}

func TestProviderEnrichRejectsMismatchedDetail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(detailHTML("R-0000999999", "Wrong Job")))
	}))
	defer srv.Close()
	p, err := NewProvider(json.RawMessage(`{"base_url":"`+srv.URL+`","slices":[]}`), providerSettings())
	if err != nil {
		t.Fatal(err)
	}
	item := source.Item{
		ID:         "rbc:R-0000195394",
		ExternalID: "R-0000195394",
		URL:        canonicalURL(srv.URL, "R-0000195394", "Director-Transaction-Services"),
	}
	if _, err := p.Enrich(context.Background(), item); err == nil {
		t.Fatal("expected mismatch error")
	}
}

func detailHTML(reqID, title string) string {
	job := map[string]any{
		"reqId":    reqID,
		"jobId":    reqID,
		"title":    title,
		"location": "TORONTO, Ontario, Canada",
	}
	ddo := map[string]any{"jobDetail": map[string]any{"status": 200, "data": map[string]any{"job": job}}}
	b, _ := json.Marshal(ddo)
	return `<html><script>var phApp = phApp || {}; phApp.ddo = ` + string(b) + `;</script></html>`
}
