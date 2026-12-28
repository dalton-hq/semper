package secrets

import (
	"fmt"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHandoffGivesValuesOnceAndForgetsThem(t *testing.T) {
	now := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	h := NewHandoff(func() time.Time { return now })
	typed := map[string]string{"email": "owner@example.com", "password": "correct horse"}
	h.Put("n1", typed)
	typed["password"] = "changed after Put" // the hand-off keeps its own copy
	got, ok := h.Take("n1")
	if !ok || got["password"] != "correct horse" || got["email"] != "owner@example.com" {
		t.Fatalf("Take = %v %v", got, ok)
	}
	if again, ok := h.Take("n1"); ok || again != nil {
		t.Errorf("a second Take = %v %v, want nothing", again, ok)
	}
	if h.Len() != 0 {
		t.Errorf("Len = %d after Take", h.Len())
	}
}

func TestHandoffDropsOldAndUnwantedValues(t *testing.T) {
	now := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	h := NewHandoff(func() time.Time { return now })
	h.Put("old", map[string]string{"secret": "a"})
	h.Put("dropped", map[string]string{"secret": "b"})
	h.Drop("dropped")
	if _, ok := h.Take("dropped"); ok {
		t.Error("Drop kept the values")
	}
	now = now.Add(HandoffTTL + time.Second)
	if _, ok := h.Take("old"); ok {
		t.Error("values older than the TTL were handed over")
	}
	h.Put("new", map[string]string{"secret": "c"}) // sweeps the old ones
	if h.Len() != 1 {
		t.Errorf("Len = %d, want only the new values", h.Len())
	}
	h.Put("empty", nil)
	if _, ok := h.Take("empty"); ok {
		t.Error("nothing to hand over is not an entry")
	}
}

func TestHandoffIsSafeForConcurrentUse(t *testing.T) {
	h := NewHandoff(time.Now)
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			k := strings.Repeat("k", i+1)
			h.Put(k, map[string]string{"v": k})
			if got, ok := h.Take(k); !ok || !maps.Equal(got, map[string]string{"v": k}) {
				t.Errorf("Take(%s) = %v %v", k, got, ok)
			}
		}()
	}
	wg.Wait()
}

func TestSecurityHandoffNeverPrintsItsValues(t *testing.T) {
	h := NewHandoff(time.Now)
	h.Put("n1", map[string]string{"password": "hunter2-very-secret"})
	for _, s := range []string{fmtV(h), fmtPlusV(h)} {
		if strings.Contains(s, "hunter2") {
			t.Errorf("the hand-off prints a value: %s", s)
		}
	}
}

func TestScrubTyped(t *testing.T) {
	tests := []struct {
		name, text, fallback string
		values               []string
		want                 string
	}{
		{"a long value is replaced", "wrong password correct-horse for owner@example.com", "Refused.", []string{"correct-horse", "owner@example.com"},
			"wrong password [redacted] for [redacted]"},
		{"nothing typed is in it", "the site is down", "Refused.", []string{"correct-horse"}, "the site is down"},
		{"a short value anywhere drops the text", "bad pin 42 here", "Refused.", []string{"42"}, "Refused."},
		{"a short value not in it keeps the text", "bad pin here", "Refused.", []string{"42"}, "bad pin here"},
		{"empty values are ignored", "fine", "Refused.", []string{""}, "fine"},
		{"the longest value goes first", "abcdef and abc", "Refused.", []string{"abc", "abcdef"}, "[redacted] and [redacted]"},
	}
	for _, tt := range tests {
		if got := ScrubTyped(tt.text, tt.fallback, tt.values...); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}

func fmtV(h *Handoff) string     { return fmt.Sprintf("%v %s", h, h) }
func fmtPlusV(h *Handoff) string { return fmt.Sprintf("%+v %#v", h, h) }
