package source

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
)

// Site is the adapter configuration for one employer's careers site.
type Site struct {
	BaseURL string `json:"base_url"`
	Company string `json:"company"`
	Domain  string `json:"domain"`
}

// DecodeSite strictly decodes Site options and returns the parsed base URL.
func DecodeSite(raw json.RawMessage) (Site, *url.URL, error) {
	var site Site
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&site); err != nil {
		return site, nil, fmt.Errorf("options: %w", err)
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return site, nil, errors.New("options: unexpected trailing data")
	}
	if strings.TrimSpace(site.Company) == "" {
		return site, nil, errors.New("company must be non-empty")
	}
	u, err := url.Parse(site.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Opaque != "" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.HasSuffix(u.Path, "/") {
		return site, nil, errors.New("base_url must be an http or https URL without user info, query, fragment or trailing slash")
	}
	return site, u, nil
}
