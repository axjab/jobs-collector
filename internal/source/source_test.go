package source

import "testing"

func TestPostingID(t *testing.T) {
	if got := PostingID("rbc", "R-0000035680"); got != "rbc:R-0000035680" {
		t.Fatalf("PostingID = %q, want %q", got, "rbc:R-0000035680")
	}
}

func TestSplitID(t *testing.T) {
	cases := []struct {
		id       string
		sourceID string
		external string
		ok       bool
	}{
		{"rbc:R-0000035680", "rbc", "R-0000035680", true},
		{"alpha:42", "alpha", "42", true},
		{"rbc:native:with:colons", "rbc", "native:with:colons", true},
		{"", "", "", false},
		{"nosplit", "", "", false},
		{":42", "", "", false},
		{"rbc:", "", "", false},
		{":", "", "", false},
	}
	for _, tc := range cases {
		src, ext, ok := SplitID(tc.id)
		if src != tc.sourceID || ext != tc.external || ok != tc.ok {
			t.Errorf("SplitID(%q) = (%q, %q, %v), want (%q, %q, %v)", tc.id, src, ext, ok, tc.sourceID, tc.external, tc.ok)
		}
	}
}
