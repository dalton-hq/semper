package secrets

import (
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Redacted replaces every secret in logs and errors.
const Redacted = "[redacted]"

// bearer matches an HTTP bearer credential in free text, registered or not.
var bearer = regexp.MustCompile(`(?i)\b(bearer)\s+[A-Za-z0-9\-._~+/]+=*`)

// Registry holds secret values that must never be written anywhere.
// It is safe for concurrent use.
type Registry struct {
	mu     sync.RWMutex
	values []string // longest first, so a secret that contains another is replaced whole
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{} }

// Default is the process-wide registry. Code that loads a credential
// registers it here, and the logger built in main redacts with it.
var Default = NewRegistry()

// Register adds values to the Default registry.
func Register(values ...string) { Default.Add(values...) }

// Add registers secret values. Empty values are ignored.
func (r *Registry) Add(values ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	next := append([]string(nil), r.values...)
	for _, v := range values {
		if v == "" || contains(next, v) {
			continue
		}
		next = append(next, v)
	}
	sort.SliceStable(next, func(i, j int) bool { return len(next[i]) > len(next[j]) })
	r.values = next
}

// Scrub replaces every registered value and every bearer credential in s.
func (r *Registry) Scrub(s string) string {
	r.mu.RLock()
	values := r.values
	r.mu.RUnlock()
	for _, v := range values {
		if strings.Contains(s, v) {
			s = strings.ReplaceAll(s, v, Redacted)
		}
	}
	return bearer.ReplaceAllString(s, "${1} "+Redacted)
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
