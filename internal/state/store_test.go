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
	if st.Version != 1 || st.Seen == nil || st.PendingSummon == nil {
		t.Fatalf("fresh state = %+v", st)
	}
	if len(st.Seen) != 0 || len(st.PendingSummon) != 0 || st.Meta.BackfillDone {
		t.Fatalf("fresh state not empty: %+v", st)
	}
}

func TestSaveReopenRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st := s.State()
	st.Seen["R-0000187978"] = SeenEntry{
		FirstSeenAt: "2026-12-29T21:00:00.000Z",
		DetectedAt:  "2026-12-29T21:00:00.000Z",
		Source:      "widgets",
		EventID:     "5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43",
		DetailDone:  true,
		Delivered:   true,
		LastSeenAt:  "2026-12-29T21:45:00.000Z",
	}
	st.Seen["R-0000187024"] = SeenEntry{
		FirstSeenAt: "2026-12-29T21:00:00.000Z",
		Source:      "sitemap",
		DetailDone:  true,
		Delivered:   true,
		LastSeenAt:  "2026-12-29T21:00:00.000Z",
	}
	payload := `{"event_id":"5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43","posting":{"title":"<b>x</b>"}}` + "\n"
	st.PendingSummon["5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43"] = PendingSummon{
		ReqID:     "R-0000187978",
		Path:      filepath.Join(dir, "inbox", "5f0c8c2e-0b1d-4f3e-9c5a-2b7d1a6e8f43.json"),
		SHA256:    "abc123",
		Attempts:  2,
		NextTryAt: "2026-12-29T21:02:00.000Z",
		Event:     payload,
	}
	st.Meta = Meta{
		BackfillDone:      true,
		LastFastAt:        "2026-12-29T21:45:00.000Z",
		LastFullAt:        "2026-12-29T21:00:00.000Z",
		LastWidgetsTotal:  970,
		LastSitemapUnique: 970,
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
	s.State().Meta.LastWidgetsTotal = 1
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	s.State().Meta.LastWidgetsTotal = 2
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"last_widgets_total":2`) {
		t.Fatalf("state not replaced: %s", data)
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
	cases := []struct {
		name string
		body string
	}{
		{"malformed", `{not json`},
		{"unknown version", `{"version":2,"seen":{},"pending_summon":{},"meta":{}}`},
		{"zero version", `{"seen":{},"pending_summon":{},"meta":{}}`},
		{"unknown field", `{"version":1,"seen":{},"pending_summon":{},"meta":{},"extra":1}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, "state.json")
			if err := os.WriteFile(p, []byte(tc.body), 0640); err != nil {
				t.Fatal(err)
			}
			if s, err := Open(dir); err == nil {
				s.Close()
				t.Fatalf("expected error for %s", tc.name)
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
