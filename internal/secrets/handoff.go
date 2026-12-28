package secrets

import (
	"maps"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// HandoffTTL is how long typed values wait to be taken. The call that needs
// them takes them within milliseconds; anything older is dropped.
const HandoffTTL = time.Minute

// Handoff carries values a person typed (a sign-in, a secret) from the API
// to the one provider call that needs them, in memory only, under that
// call's outbox nonce. Take hands them over once and forgets
// them. Nothing here is ever written, logged or printed: its String hides
// the values, and nobody else holds them. A restart loses them, so the call
// is not made and the person types them again. It is safe for concurrent use.
type Handoff struct {
	now func() time.Time

	mu sync.Mutex
	m  map[string]handoffEntry
}

type handoffEntry struct {
	at     time.Time
	values map[string]string
}

// NewHandoff returns an empty hand-off. now is the clock (time.Now).
func NewHandoff(now func() time.Time) *Handoff {
	if now == nil {
		now = time.Now
	}
	return &Handoff{now: now, m: map[string]handoffEntry{}}
}

// Put keeps a copy of values under key until Take, Drop or the TTL. Empty
// values are not kept.
func (h *Handoff) Put(key string, values map[string]string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	for k, e := range h.m {
		if now.Sub(e.at) > HandoffTTL {
			delete(h.m, k)
		}
	}
	if len(values) == 0 {
		return
	}
	h.m[key] = handoffEntry{at: now, values: maps.Clone(values)}
}

// Take returns the values under key and forgets them. false: there are none,
// or they waited longer than the TTL.
func (h *Handoff) Take(key string) (map[string]string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	e, ok := h.m[key]
	delete(h.m, key)
	if !ok || h.now().Sub(e.at) > HandoffTTL {
		return nil, false
	}
	return e.values, true
}

// Drop forgets the values under key, if any.
func (h *Handoff) Drop(key string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.m, key)
}

// Len is how many sets of values wait (tests).
func (h *Handoff) Len() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.m)
}

// String never shows a value.
func (h *Handoff) String() string { return "secrets.Handoff{" + Redacted + "}" }

// GoString never shows a value.
func (h *Handoff) GoString() string { return h.String() }

// minScrub is the shortest typed value ScrubTyped replaces. A shorter one
// cannot be told apart from ordinary text, so text that holds one is not
// shown at all.
const minScrub = 3

// ScrubTyped takes out of text every value a person typed. A value of 3
// characters or more is replaced with [redacted]; if a shorter one appears
// anywhere in text, fallback is returned instead. Use it on any text a
// provider sent back about a call that carried typed values.
func ScrubTyped(text, fallback string, values ...string) string {
	vs := append([]string(nil), values...)
	sort.SliceStable(vs, func(i, j int) bool { return len(vs[i]) > len(vs[j]) })
	for _, v := range vs {
		switch {
		case v == "":
		case utf8.RuneCountInString(v) < minScrub:
			if strings.Contains(text, v) {
				return fallback
			}
		default:
			text = strings.ReplaceAll(text, v, Redacted)
		}
	}
	return text
}
