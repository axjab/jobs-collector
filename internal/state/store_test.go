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
	if st.Version != 2 || st.Seen == nil || st.PendingSummon == nil || st.Meta.Providers == nil {
		t.Fatalf("fresh state = %+v", st)
	}
	if len(st.Seen) != 0 || len(st.PendingSummon) != 0 || len(st.Meta.Providers) != 0 {
		t.Fatalf("fresh state not empty: %+v", st)
	}
}

func TestLoadV2InitializesMaps(t *testing.T) {
	dir := t.TempDir()
	body := `{"version":2,"seen":{},"pending_summon":{},"meta":{}}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(body), 0640); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	st := s.State()
	if st.Seen == nil || st.PendingSummon == nil || st.Meta.Providers == nil {
		t.Fatalf("loaded state maps not initialized: %+v", st)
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
		FirstSeenAt: "2026-12-29T21:00:00.000Z",
		DetectedAt:  "2026-12-29T21:00:00.000Z",
		Discovery:   "widgets",
		EventID:     "5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43",
		DetailDone:  true,
		Delivered:   true,
		LastSeenAt:  "2026-12-29T21:45:00.000Z",
	}
	st.Seen["rbc:R-0000187024"] = SeenEntry{
		FirstSeenAt: "2026-12-29T21:00:00.000Z",
		Discovery:   "sitemap",
		DetailDone:  true,
		Delivered:   true,
		LastSeenAt:  "2026-12-29T21:00:00.000Z",
	}
	payload := `{"event_id":"5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43","posting":{"title":"<b>x</b>"}}` + "\n"
	st.PendingSummon["5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43"] = PendingSummon{
		PostingID: "rbc:R-0000187978",
		Path:      filepath.Join(dir, "inbox", "5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43.json"),
		SHA256:    "abc123",
		Attempts:  2,
		NextTryAt: "2026-12-29T21:02:00.000Z",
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
	if s2.State().PendingSummon["5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43"].Event != payload {
		t.Fatal("pending event payload altered")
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
	if !strings.Contains(string(data), `"version":2`) {
		t.Fatalf("state version not 2: %s", data)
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
	v1Body := `{"version":1,"seen":{"R-0000187978":{"first_seen_at":"2026-12-29T21:00:00.000Z","detected_at":"2026-12-29T21:00:00.000Z","source":"widgets","event_id":"5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43","detail_done":true,"delivered":true,"last_seen_at":"2026-12-29T21:45:00.000Z"}},"pending_summon":{},"meta":{"backfill_done":true,"last_fast_at":"2026-12-29T21:45:00.000Z","last_full_at":"2026-12-29T21:00:00.000Z","last_widgets_total":970,"last_sitemap_unique":970}}`
	cases := []struct {
		name    string
		body    string
		wantSub string
	}{
		{"malformed", `{not json`, "parse state.json"},
		{"v1 rejected", v1Body, "unsupported state version 1"},
		{"unknown version", `{"version":3,"seen":{},"pending_summon":{},"meta":{}}`, "unsupported state version 3"},
		{"zero version", `{"seen":{},"pending_summon":{},"meta":{}}`, "unsupported state version 0"},
		{"unknown field", `{"version":2,"seen":{},"pending_summon":{},"meta":{},"extra":1}`, "unknown field"},
		{"bad seen posting id", `{"version":2,"seen":{"nosplit":{"first_seen_at":"","detected_at":"","discovery":"","event_id":"","detail_done":false,"delivered":false,"last_seen_at":""}},"pending_summon":{},"meta":{}}`, `invalid posting id "nosplit"`},
		{"bad pending posting id", `{"version":2,"seen":{},"pending_summon":{"eid":{"posting_id":"bad","path":"p","sha256":"s","attempts":0,"next_try_at":"t","event":"e"}},"meta":{}}`, `invalid posting id "bad"`},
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
				t.Fatalf("error = %q, want %q", err, tc.wantSub)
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
