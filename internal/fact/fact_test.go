package fact

import (
	"encoding/json"
	"testing"
	"time"
)

func TestSanitize(t *testing.T) {
	tests := []struct{ in, want string }{
		{"\x1b[31mred\x1b[0m", "red"},
		{"\x1b]0;title\x07after", "after"},
		{"tab\tand\nnewline", "tab\tand\nnewline"},
		{"bell\x07 and nul\x00 and \u0085", "bell and nul and "},
	}
	for _, tt := range tests {
		if got := Sanitize(tt.in); got != tt.want {
			t.Errorf("Sanitize(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// TestUnknownKeepsTheEntry: a provider Semper has no normalizer for still gets
// its entries recorded, as "other", never dropped.
func TestUnknownKeepsTheEntry(t *testing.T) {
	seen := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	f := Unknown.Entry(json.RawMessage(`{"id":"e1","text":"hi"}`), seen)
	if f.Kind != KindUnknown || f.Role != RoleOther || f.EntryID != "e1" || !f.At.Equal(seen) || f.AtSource != AtSeen {
		t.Errorf("fact = %+v, want unknown, other, e1, seen at %v", f, seen)
	}
	if Unknown.Version != 0 {
		t.Errorf("unknown version = %d, want 0", Unknown.Version)
	}
}

// TestAskJSONIsStable: asks are stored as JSON on message rows. Fields added
// for a later provider must not show up on an ask that does not use them, so
// older rows and golden files keep their bytes.
func TestAskJSONIsStable(t *testing.T) {
	b, err := json.Marshal(Ask{Kind: AskChoice, Open: true, Title: "Pick"})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"kind":"choice","open":true,"resolvable":false,"title":"Pick"}`; string(b) != want {
		t.Errorf("ask = %s, want %s", b, want)
	}
}

func TestHardDeadline(t *testing.T) {
	at := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	if (&Ask{Kind: AskPermission}).HardDeadline() {
		t.Error("an ask without expires_at has no hard deadline")
	}
	if !(&Ask{Kind: AskPermission, ExpiresAt: &at}).HardDeadline() {
		t.Error("an ask with expires_at fails closed at that time")
	}
}
