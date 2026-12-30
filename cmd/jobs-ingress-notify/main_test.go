package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunURLSendsRealisticNotification(t *testing.T) {
	var got struct {
		path   string
		title  string
		tags   string
		body   string
		click  string
		prio   string
		method string
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got.path = r.URL.Path
		got.method = r.Method
		got.title = r.Header.Get("Title")
		got.tags = r.Header.Get("Tags")
		got.click = r.Header.Get("Click")
		got.prio = r.Header.Get("Priority")
		got.body = string(body)
	}))
	defer srv.Close()

	var stdout, stderr bytes.Buffer
	code := run([]string{"--url", srv.URL + "/jobs-ingress-test"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit = %d, stderr=%s", code, stderr.String())
	}
	if got.method != http.MethodPost || got.path != "/jobs-ingress-test" {
		t.Fatalf("request = %s %s", got.method, got.path)
	}
	if got.title != "New job: Director, Transaction Services at RBC" {
		t.Fatalf("title = %q", got.title)
	}
	if got.tags != "briefcase" || got.prio != "3" ||
		got.click != "https://jobs.rbc.com/ca/en/job/R-0000195394/Director-Transaction-Services" {
		t.Fatalf("headers = prio=%q tags=%q click=%q", got.prio, got.tags, got.click)
	}
	for _, want := range []string{
		"Company: RBC",
		"Title: Director, Transaction Services",
		"Location: TORONTO, Ontario, Canada",
		"Posting ID: rbc:R-0000195394",
		"Detail: complete",
	} {
		if !strings.Contains(got.body, want) {
			t.Fatalf("body missing %q:\n%s", want, got.body)
		}
	}
	if !strings.Contains(stdout.String(), "sent event_emitted notification to "+srv.URL+"/jobs-ingress-test") {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestRunConfigUsesConfiguredNotificationURL(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
	}))
	defer srv.Close()
	dir := t.TempDir()
	cfg := map[string]any{
		"state_dir":               filepath.Join(dir, "state"),
		"inbox_dir":               filepath.Join(dir, "inbox"),
		"user_agent":              "Test/1.0",
		"fast_interval_seconds":   45,
		"full_interval_seconds":   3600,
		"request_timeout_seconds": 20,
		"max_retries":             0,
		"detail_min_interval_ms":  0,
		"backfill_emit":           false,
		"notifications":           []map[string]any{{"type": "ntfy", "url": srv.URL + "/configured-topic", "timeout_seconds": 2}},
		"sources":                 []map[string]any{{"id": "rbc", "type": "rbc", "options": map[string]any{}}},
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(configPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{configPath}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit = %d, stderr=%s", code, stderr.String())
	}
	if gotPath != "/configured-topic" {
		t.Fatalf("path = %q", gotPath)
	}
}

func TestRunSelectsAllNotificationTypes(t *testing.T) {
	cases := []struct {
		typ, kind, title, tags, prio string
		body                         []string
	}{
		{"event_emitted", "event_emitted", "New job: Director, Transaction Services at RBC", "briefcase", "3",
			[]string{"Company: RBC", "Detail: complete"}},
		{"posting", "event_emitted", "New job: Director, Transaction Services at RBC", "briefcase", "3",
			[]string{"Detail: complete"}},
		{"event_emitted-degraded", "event_emitted", "New job: Director, Transaction Services at RBC", "briefcase,warning", "3",
			[]string{"Detail: unavailable (fallback fields)"}},
		{"anomaly", "anomaly", "jobs-ingress anomaly [rbc]: count_mismatch", "warning", "4",
			[]string{"[rbc] unique sitemap reqIds (905) != widgets totalHits (973)", "kind=count_mismatch", "source=rbc", "sitemap_unique=905", "widgets_total=973"}},
		{"nats_unavailable", "nats_unavailable", "jobs-ingress NATS unavailable", "rotating_light", "4",
			[]string{"error=natsdeliver: connect: nats: no servers available for connection"}},
		{"nats_connected", "nats_connected", "jobs-ingress NATS connected", "information", "3",
			[]string{"source=rbc"}},
		{"outbox_full", "outbox_full", "jobs-ingress delivery outbox full", "warning", "4",
			[]string{"pending_bytes=67108864", "pending_events=1000"}},
		{"delivery_expired", "delivery_expired", "jobs-ingress delivery expired", "rotating_light", "4",
			[]string{"attempts=19", "error=delivery deadline exceeded", "event_id=06c407b1-248a-4b34-a01d-81f14f465e3f", "sink=nats"}},
		{"delivery_sink_mismatch", "delivery_sink_mismatch", "jobs-ingress delivery sink mismatch", "rotating_light", "4",
			[]string{"configured_sink=nats", "error=pending delivery sink does not match configured delivery mode", "sink=hook"}},
		{"event_file_missing", "event_file_missing", "jobs-ingress event payload unavailable", "rotating_light", "4",
			[]string{"error=daemon: pending event payload unavailable", "event_id=06c407b1-248a-4b34-a01d-81f14f465e3f", "sink=nats"}},
	}
	for _, tc := range cases {
		t.Run(tc.typ, func(t *testing.T) {
			var got struct {
				path, method, title, tags, prio, body string
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				got.path, got.method = r.URL.Path, r.Method
				got.title, got.tags = r.Header.Get("Title"), r.Header.Get("Tags")
				got.prio, got.body = r.Header.Get("Priority"), string(body)
			}))
			defer srv.Close()
			var stdout, stderr bytes.Buffer
			if code := run([]string{"--url", srv.URL + "/topic", "--type", tc.typ}, &stdout, &stderr); code != 0 {
				t.Fatalf("exit = %d, stderr=%s", code, stderr.String())
			}
			if got.method != http.MethodPost || got.path != "/topic" {
				t.Fatalf("request = %s %s", got.method, got.path)
			}
			if got.title != tc.title || got.tags != tc.tags || got.prio != tc.prio {
				t.Fatalf("headers title=%q tags=%q prio=%q, want title=%q tags=%q prio=%q",
					got.title, got.tags, got.prio, tc.title, tc.tags, tc.prio)
			}
			for _, want := range tc.body {
				if !strings.Contains(got.body, want) {
					t.Fatalf("body missing %q:\\n%s", want, got.body)
				}
			}
			if !strings.Contains(stdout.String(), "sent "+tc.kind+" notification to "+srv.URL+"/topic") {
				t.Fatalf("stdout = %q", stdout.String())
			}
		})
	}
}

func TestRunListsTypesAndRejectsUnknown(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--list"}, &stdout, &stderr); code != 0 {
		t.Fatalf("list exit = %d, stderr=%s", code, stderr.String())
	}
	for _, typ := range notificationTypes {
		if !strings.Contains(stdout.String(), typ+"\n") {
			t.Fatalf("list missing %q: %s", typ, stdout.String())
		}
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"--url", "http://127.0.0.1:1/topic", "--type", "nope"}, &stdout, &stderr); code != 2 {
		t.Fatalf("unknown type exit = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "unknown notification type") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestRunErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "denied", http.StatusForbidden)
	}))
	defer srv.Close()
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--url", srv.URL + "/topic"}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "HTTP 403") {
		t.Fatalf("stderr = %q", stderr.String())
	}
	if code := run([]string{"--config", filepath.Join(t.TempDir(), "missing.json")}, &stdout, &stderr); code != 1 {
		t.Fatalf("missing config exit = %d, want 1", code)
	}
	if code := run([]string{"--url", srv.URL, "extra"}, &stdout, &stderr); code != 2 {
		t.Fatalf("extra arg exit = %d, want 2", code)
	}
}

func TestSampleEventIsCompleteV3(t *testing.T) {
	e := sampleEvent(time.Date(2026, 12, 30, 17, 17, 7, 144000000, time.UTC))
	if e.Source != "rbc" || e.Posting.ID != "rbc:R-0000195394" || !e.Posting.DetailComplete ||
		e.DetectedAt != "2026-12-30T17:17:07.144Z" || len(e.Posting.Locations) != 1 ||
		e.Posting.CanonicalURL == nil || e.Posting.Extra == nil {
		t.Fatalf("sample event = %+v", e)
	}
}
