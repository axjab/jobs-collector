package rbc

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

var reqIDRE = regexp.MustCompile(`R-?(\d{10})`)

// NormalizeReqID converts any RBC identifier containing R followed by 10
// digits into canonical "R-" + 10 digits form.
func NormalizeReqID(s string) (string, bool) {
	m := reqIDRE.FindStringSubmatch(s)
	if len(m) != 2 {
		return "", false
	}
	return "R-" + m[1], true
}

// ReqIDFromJobURL extracts the canonical reqId and slug from a job detail URL
// on the same scheme/host as baseURL.
func ReqIDFromJobURL(baseURL, loc string) (reqID, slug string, ok bool) {
	base, err := url.Parse(baseURL)
	if err != nil || base.Scheme == "" || base.Host == "" {
		return "", "", false
	}
	u, err := url.Parse(strings.TrimSpace(loc))
	if err != nil || !u.IsAbs() {
		return "", "", false
	}
	if !strings.EqualFold(u.Scheme, base.Scheme) || !strings.EqualFold(u.Host, base.Host) {
		return "", "", false
	}
	const prefix = "/ca/en/job/"
	if !strings.HasPrefix(u.Path, prefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(u.Path, prefix)
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	req, ok := NormalizeReqID(parts[0])
	if !ok {
		return "", "", false
	}
	return req, parts[1], true
}

// DetailJob is the parsed job object from a detail page.
type DetailJob struct {
	ReqID           string
	Title           string
	Location        string
	PostedAt        string
	PostingEndDate  string
	PostedDateTrack []string
	Description     string
}

// ExtractDetail finds the first JSON value after `phApp.ddo =` in a detail
// page and returns `.jobDetail.data.job` fields.
func ExtractDetail(body []byte) (DetailJob, error) {
	const marker = "phApp.ddo"
	idx := bytes.Index(body, []byte(marker))
	if idx < 0 {
		return DetailJob{}, errors.New("detail: phApp.ddo not found")
	}
	after := body[idx+len(marker):]
	eq := bytes.IndexByte(after, '=')
	if eq < 0 {
		return DetailJob{}, errors.New("detail: missing '=' after phApp.ddo")
	}
	rest := after[eq+1:]

	var ddo struct {
		JobDetail struct {
			Data struct {
				Job json.RawMessage `json:"job"`
			} `json:"data"`
		} `json:"jobDetail"`
	}
	dec := json.NewDecoder(bytes.NewReader(rest))
	if err := dec.Decode(&ddo); err != nil {
		return DetailJob{}, fmt.Errorf("detail: parse phApp.ddo: %w", err)
	}
	raw := bytes.TrimSpace(ddo.JobDetail.Data.Job)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return DetailJob{}, errors.New("detail: jobDetail.data.job missing")
	}
	var job struct {
		ReqID            string   `json:"reqId"`
		JobID            string   `json:"jobId"`
		Title            string   `json:"title"`
		Location         string   `json:"location"`
		CityStateCountry string   `json:"cityStateCountry"`
		PostedDate       string   `json:"postedDate"`
		PostingEndDate   string   `json:"postingEndDate"`
		PostedDateTrack  []string `json:"postedDateTrack"`
		Description      string   `json:"description"`
	}
	if err := json.Unmarshal(raw, &job); err != nil {
		return DetailJob{}, fmt.Errorf("detail: parse job: %w", err)
	}
	reqID := job.ReqID
	if norm, ok := NormalizeReqID(reqID); ok {
		reqID = norm
	}
	if reqID == "" {
		reqID = job.JobID
		if norm, ok := NormalizeReqID(reqID); ok {
			reqID = norm
		}
	}
	loc := job.Location
	if loc == "" {
		loc = job.CityStateCountry
	}
	return DetailJob{
		ReqID:           reqID,
		Title:           job.Title,
		Location:        loc,
		PostedAt:        job.PostedDate,
		PostingEndDate:  job.PostingEndDate,
		PostedDateTrack: job.PostedDateTrack,
		Description:     job.Description,
	}, nil
}
