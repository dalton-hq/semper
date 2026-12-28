package fact

import (
	"encoding/json"
	"strings"

	"github.com/dalton-hq/semper/internal/secrets"
)

// ToolStep is one tool step an entry shows (DECISIONS 215): a tool call, or how
// one ended. A run's steps fold into one line in its thread ("Worked 4 min,
// 12 steps") that opens to them as quiet rows. Never the tool's output.
type ToolStep struct {
	// Tool is the tool's name as the provider gives it, sanitized.
	Tool string `json:"tool"`
	// Target is what the call touched: its command, file, address or query,
	// one line, cut short. Empty when Semper cannot tell, and when it looks
	// like it holds a credential.
	Target string `json:"target,omitempty"`
	// CallID pairs a call with its result, as the provider names the call.
	CallID string `json:"call_id,omitempty"`
	// Result: this is how a call ended, not the call.
	Result bool `json:"result,omitempty"`
	// Failed: the call ended in an error.
	Failed bool `json:"failed,omitempty"`
}

// Tokens is what a provider reported a model used (DECISIONS 217). Zero
// fields are counts the provider did not give.
type Tokens struct {
	Input      int64 `json:"input,omitempty"`
	Output     int64 `json:"output,omitempty"`
	CacheRead  int64 `json:"cache_read,omitempty"`
	CacheWrite int64 `json:"cache_write,omitempty"`
}

// Total is every token counted: read, written to and read from the cache, and written.
func (t Tokens) Total() int64 { return t.Input + t.Output + t.CacheRead + t.CacheWrite }

// Zero reports that nothing was counted.
func (t Tokens) Zero() bool { return t == Tokens{} }

// Add sums two counts.
func (t Tokens) Add(o Tokens) Tokens {
	return Tokens{Input: t.Input + o.Input, Output: t.Output + o.Output, CacheRead: t.CacheRead + o.CacheRead, CacheWrite: t.CacheWrite + o.CacheWrite}
}

// maxTarget is the longest target kept, in characters.
const maxTarget = 120

// targetKeys are the input fields that say what a call touched, most telling
// first: what Claude's built-in tools and Hermes's tools name them.
var targetKeys = []string{"command", "cmd", "file_path", "path", "url", "query", "pattern", "q", "file", "filename", "repo", "name"}

// StepTarget is what a tool call touched, from its input: an object, or a
// string that holds one (OpenAI-style arguments). One line, sanitized, cut
// to maxTarget. Empty when no known field has text, and when the text looks
// like it holds a credential: Semper never shows one.
func StepTarget(input json.RawMessage) string {
	var m map[string]json.RawMessage
	if json.Unmarshal(input, &m) != nil {
		var s string
		if json.Unmarshal(input, &s) != nil || json.Unmarshal([]byte(s), &m) != nil {
			return ""
		}
	}
	for _, key := range targetKeys {
		var v string
		if json.Unmarshal(m[key], &v) != nil {
			continue
		}
		line := strings.TrimSpace(strings.SplitN(Sanitize(v), "\n", 2)[0])
		if line == "" {
			continue
		}
		if secrets.LooksLikeCredential(line, nil) {
			return ""
		}
		if r := []rune(line); len(r) > maxTarget {
			line = string(r[:maxTarget-1]) + "…"
		}
		return line
	}
	return ""
}
