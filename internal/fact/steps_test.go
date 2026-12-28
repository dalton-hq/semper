package fact

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestStepTarget(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"a command", `{"command":"ls -la /srv"}`, "ls -la /srv"},
		{"a file path", `{"file_path":"/repo/README.md","content":"..."}`, "/repo/README.md"},
		{"a path", `{"path":"notes/today.md"}`, "notes/today.md"},
		{"a url", `{"url":"https://example.com/a"}`, "https://example.com/a"},
		{"a query", `{"query":"sqlite fts5 snippet"}`, "sqlite fts5 snippet"},
		{"a pattern", `{"pattern":"**/*.go"}`, "**/*.go"},
		{"the command wins over a path", `{"path":"/tmp","command":"make test"}`, "make test"},
		{"only the first line", `{"command":"cd /srv\nmake build"}`, "cd /srv"},
		{"cut to its length", `{"command":"` + strings.Repeat("a", 200) + `"}`, strings.Repeat("a", maxTarget-1) + "…"},
		{"control characters go", "{\"command\":\"echo \\u001b[31mred\"}", "echo red"},
		{"a credential is never shown", `{"command":"curl -H 'Authorization: Bearer abcdefghijklmnopqrstuvwxyz0123' https://x.dev"}`, ""},
		{"a token in a url is never shown", `{"url":"https://x.dev/?token=abc123"}`, ""},
		{"no known key", `{"x":1}`, ""},
		{"not an object", `"ls"`, ""},
		{"a string that holds JSON", `"{\"command\":\"pwd\"}"`, "pwd"},
		{"empty", ``, ""},
		{"a number for a known key", `{"command":3}`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := StepTarget(json.RawMessage(tt.input)); got != tt.want {
				t.Errorf("StepTarget(%s) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestTokensTotal(t *testing.T) {
	tok := Tokens{Input: 3571, Output: 727, CacheRead: 6656, CacheWrite: 10}
	if got := tok.Total(); got != 10964 {
		t.Errorf("Total() = %d, want 10964", got)
	}
	var none Tokens
	if !none.Zero() || tok.Zero() {
		t.Errorf("Zero() is wrong: none %v, tok %v", none.Zero(), tok.Zero())
	}
	sum := tok.Add(Tokens{Input: 1, Output: 2, CacheRead: 3, CacheWrite: 4})
	if sum != (Tokens{Input: 3572, Output: 729, CacheRead: 6659, CacheWrite: 14}) {
		t.Errorf("Add() = %+v", sum)
	}
}
