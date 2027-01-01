package state

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestOpenMissingFresh(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	st := s.State()
	if st.Version != 4 || st.Seen == nil || st.PendingDelivery == nil || st.Meta.Providers == nil {
		t.Fatalf("fresh state = %+v", st)
	}
	if len(st.Seen) != 0 || len(st.PendingDelivery) != 0 || len(st.Meta.Providers) != 0 {
		t.Fatalf("fresh state not empty: %+v", st)
	}
}

func TestLoadV2Migrates(t *testing.T) {
	dir := t.TempDir()
	body := `{"version":2,"seen":{"rbc:R-0000187978":{"first_seen_at":"2026-12-29T21:00:00.000Z","detected_at":"2026-12-29T21:00:00.000Z","discovery":"widgets","event_id":"eid","detail_done":true,"delivered":false,"last_seen_at":"2026-12-29T21:45:00.000Z"},"rbc:R-0000187024":{"first_seen_at":"2026-12-29T21:00:00.000Z","detected_at":"","discovery":"sitemap","event_id":"","detail_done":true,"delivered":true,"last_seen_at":"2026-12-29T21:00:00.000Z"}},"pending_summon":{"eid":{"posting_id":"rbc:R-0000187978","path":"p","sha256":"s","attempts":2,"next_try_at":"2026-12-29T21:02:00.000Z","event":"{}"}},"meta":{"providers":{"rbc":{"backfill_done":true,"last_fast_at":"f","last_full_at":"u"}}}}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(body), 0640); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open v2: %v", err)
	}
	defer s.Close()
	st := s.State()
	if st.Version != 4 || st.Seen == nil || st.PendingDelivery == nil || st.Meta.Providers == nil {
		t.Fatalf("migrated state = %+v", st)
	}
	seen := st.Seen["rbc:R-0000187978"]
	if seen.DeliveryStatus != StatusPending || !seen.DetailComplete || seen.EventID != "eid" {
		t.Fatalf("migrated seen = %+v", seen)
	}
	base := st.Seen["rbc:R-0000187024"]
	if base.DeliveryStatus != StatusDelivered || base.EventID != "" {
		t.Fatalf("migrated baseline = %+v", base)
	}
	p := st.PendingDelivery["eid"]
	if p.Sink != SinkSpool || p.PostingID != "rbc:R-0000187978" || p.Attempts != 2 || p.Event != "{}" {
		t.Fatalf("migrated pending = %+v", p)
	}
	if st.Meta.Providers["rbc"].LastFullAt != "u" {
		t.Fatalf("meta lost: %+v", st.Meta)
	}
}

func TestLoadV3Migrates(t *testing.T) {
	dir := t.TempDir()
	body := `{"version":3,"seen":{},"pending_delivery":{"eid":{"posting_id":"rbc:R-0000187978","path":"p","sha256":"s","sink":"hook","attempts":2,"next_try_at":"t","expires_at":"e","event":"{}"}},"meta":{"providers":{}}}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(body), 0640); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open v3: %v", err)
	}
	defer s.Close()
	st := s.State()
	if st.Version != 4 {
		t.Fatalf("version = %d, want 4", st.Version)
	}
	p := st.PendingDelivery["eid"]
	if p.Sink != SinkSpool || p.PostingID != "rbc:R-0000187978" || p.Path != "p" || p.Event != "{}" {
		t.Fatalf("migrated pending = %+v", p)
	}
}

func TestSaveReopenRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st := s.State()
	st.Seen["rbc:R-0000187978"] = SeenEntry{
		FirstSeenAt:    "2026-12-29T21:00:00.000Z",
		DetectedAt:     "2026-12-29T21:00:00.000Z",
		Discovery:      "widgets",
		EventID:        "5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43",
		DetailComplete: true,
		DeliveryStatus: StatusDelivered,
		LastSeenAt:     "2026-12-29T21:45:00.000Z",
	}
	st.Seen["rbc:R-0000187024"] = SeenEntry{
		FirstSeenAt:    "2026-12-29T21:00:00.000Z",
		Discovery:      "sitemap",
		DetailComplete: true,
		DeliveryStatus: StatusDelivered,
		LastSeenAt:     "2026-12-29T21:00:00.000Z",
	}
	st.Seen["rbc:R-0000187025"] = SeenEntry{
		FirstSeenAt:    "2026-12-29T21:05:00.000Z",
		Discovery:      "widgets",
		DetailComplete: true,
		DeliveryStatus: StatusFiltered,
		LastSeenAt:     "2026-12-29T21:05:00.000Z",
	}
	payload := `{"event_id":"5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43","posting":{"title":"<b>x</b>"}}` + "\n"
	st.PendingDelivery["5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43"] = PendingDelivery{
		PostingID: "rbc:R-0000187978",
		Path:      filepath.Join(dir, "spool", "5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43.json"),
		SHA256:    "abc123",
		Sink:      SinkNATS,
		Attempts:  2,
		NextTryAt: "2026-12-29T21:02:00.000Z",
		ExpiresAt: "2026-12-30T21:00:00.000Z",
		Event:     payload,
	}
	st.Meta.Providers["rbc"] = ProviderMeta{
		BackfillDone: true,
		LastFastAt:   "2026-12-29T21:45:00.000Z",
		LastFullAt:   "2026-12-29T21:00:00.000Z",
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	s.Close()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}

	s2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if !reflect.DeepEqual(s2.State(), st) {
		t.Fatalf("round trip mismatch:\n got: %+v\nwant: %+v", s2.State(), st)
	}
	if s2.State().PendingDelivery["5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43"].Event != payload {
		t.Fatal("pending event payload altered")
	}
}

func TestOpenAcceptsFilteredStatus(t *testing.T) {
	dir := t.TempDir()
	entry := `{"first_seen_at":"2026-12-30T17:17:07.144Z","detected_at":"","discovery":"sitemap","event_id":"","detail_complete":true,"delivery_status":"filtered","last_seen_at":"2026-12-30T17:17:07.144Z"}`
	body := `{"version":3,"seen":{"rbc:R-0000195394":` + entry + `},"pending_delivery":{},"meta":{"providers":{}}}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(body), 0640); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open filtered state: %v", err)
	}
	got := s.State().Seen["rbc:R-0000195394"]
	want := SeenEntry{
		FirstSeenAt:    "2026-12-30T17:17:07.144Z",
		DetectedAt:     "",
		Discovery:      "sitemap",
		EventID:        "",
		DetailComplete: true,
		DeliveryStatus: StatusFiltered,
		LastSeenAt:     "2026-12-30T17:17:07.144Z",
	}
	if got != want {
		t.Fatalf("filtered entry = %+v, want %+v", got, want)
	}
	if s.State().Version != 4 {
		t.Fatalf("filtered v3 state version = %d, want 4", s.State().Version)
	}
	if len(s.State().PendingDelivery) != 0 {
		t.Fatalf("pending deliveries = %+v, want none", s.State().PendingDelivery)
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	s.Close()
	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"rbc:R-0000195394":`+entry) {
		t.Fatalf("serialized key order changed: %s", data)
	}
}

func TestSaveReplacesExistingAtomically(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.State().Meta.Providers["rbc"] = ProviderMeta{LastFastAt: "2026-12-29T21:00:00.000Z"}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	s.State().Meta.Providers["rbc"] = ProviderMeta{LastFastAt: "2026-12-29T21:01:00.000Z"}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"last_fast_at":"2026-12-29T21:01:00.000Z"`) {
		t.Fatalf("state not replaced: %s", data)
	}
	if !strings.Contains(string(data), `"version":4`) || !strings.Contains(string(data), `"pending_delivery"`) {
		t.Fatalf("state not v4: %s", data)
	}
	info, err := os.Stat(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0640 {
		t.Fatalf("state mode = %o, want 640", info.Mode().Perm())
	}
}

func TestCorruptAndUnknownVersionRejected(t *testing.T) {
	v1Body := `{"version":1,"seen":{},"pending_summon":{},"meta":{}}`
	cases := []struct {
		name    string
		body    string
		wantSub string
	}{
		{"malformed", `{not json`, "parse state.json"},
		{"v1 rejected", v1Body, "unsupported state version 1"},
		{"unknown version", `{"version":5,"seen":{},"pending_delivery":{},"meta":{}}`, "unsupported state version 5"},
		{"unknown field v4", `{"version":4,"seen":{},"pending_delivery":{},"meta":{},"extra":1}`, "unknown field"},
		{"zero version", `{"seen":{},"pending_delivery":{},"meta":{}}`, "unsupported state version 0"},
		{"unknown field v3", `{"version":3,"seen":{},"pending_delivery":{},"meta":{},"extra":1}`, "unknown field"},
		{"unknown field v2", `{"version":2,"seen":{},"pending_summon":{},"meta":{},"extra":1}`, "unknown field"},
		{"bad v2 seen posting id", `{"version":2,"seen":{"nosplit":{"first_seen_at":"","detected_at":"","discovery":"","event_id":"","detail_done":false,"delivered":false,"last_seen_at":""}},"pending_summon":{},"meta":{}}`, `invalid posting id "nosplit"`},
		{"bad v2 pending posting id", `{"version":2,"seen":{},"pending_summon":{"eid":{"posting_id":"bad","path":"p","sha256":"s","attempts":0,"next_try_at":"t","event":"e"}},"meta":{}}`, `invalid posting id "bad"`},
		{"bad v3 status", `{"version":3,"seen":{"rbc:R-0000187978":{"first_seen_at":"","detected_at":"","discovery":"","event_id":"","detail_complete":false,"delivery_status":"weird","last_seen_at":""}},"pending_delivery":{},"meta":{}}`, `invalid delivery status "weird"`},
		{"bad v3 sink", `{"version":3,"seen":{},"pending_delivery":{"eid":{"posting_id":"rbc:R-0000187978","path":"p","sha256":"s","sink":"kafka","attempts":0,"next_try_at":"t","expires_at":"e","event":"e"}},"meta":{}}`, `invalid delivery sink "kafka"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, "state.json")
			if err := os.WriteFile(p, []byte(tc.body), 0640); err != nil {
				t.Fatal(err)
			}
			s, err := Open(dir)
			if err == nil {
				s.Close()
				t.Fatalf("expected error for %s", tc.name)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("error = %q, want substring %q", err, tc.wantSub)
			}
			got, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.body {
				t.Fatalf("state file modified on error: %q", got)
			}
		})
	}
}

func TestSingleInstanceLock(t *testing.T) {
	dir := t.TempDir()
	s1, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s2, err := Open(dir); err == nil {
		s2.Close()
		t.Fatal("second Open should fail while lock held")
	}
	s1.Close()
	s3, err := Open(dir)
	if err != nil {
		t.Fatalf("Open after Close: %v", err)
	}
	s3.Close()
}
