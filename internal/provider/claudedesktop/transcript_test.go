package claudedesktop

import (
	"encoding/json"
	"strings"
	"testing"
)

func lines(ls ...string) []byte { return []byte(strings.Join(ls, "\n") + "\n") }

// TestReadTranscriptIsTolerant: unknown lines are kept as other, unreadable
// lines are kept without their content, Claude Code's own records are left
// out, and tool input, tool output and thinking are never copied.
func TestReadTranscriptIsTolerant(t *testing.T) {
	data := lines(
		`{"type":"session-owner","sessionId":"s1","accountUuid":"acct-secret","organizationUuid":"org-secret"}`,
		`{"type":"user","uuid":"u1","sessionId":"s1","timestamp":"2026-11-15T07:00:00.000Z","message":{"role":"user","content":"Review yesterday's commits."}}`,
		`{"type":"assistant","uuid":"a1","sessionId":"s1","timestamp":"2026-11-15T07:00:05.000Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"secret thoughts","signature":"sig"},{"type":"text","text":"Looking now."},{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"cat .env"}}]}}`,
		`{"type":"user","uuid":"u2","sessionId":"s1","timestamp":"2026-11-15T07:00:06.000Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","content":"API_KEY=sk-live-123","is_error":false}]},"toolUseResult":{"stdout":"API_KEY=sk-live-123"}}`,
		`{"type":"user","uuid":"u3","sessionId":"s1","timestamp":"2026-11-15T07:00:07.000Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","content":"permission denied","is_error":true}]}}`,
		`{"type":"api-request-blob","sessionId":"s1","message":{"content":"the whole system prompt"}}`,
		`not json at all`,
		`{"type":"brand-new-kind","uuid":"x1","sessionId":"s1","timestamp":"2026-11-15T07:00:08.000Z","value":42}`,
		`{"type":"assistant","uuid":"a2","sessionId":"s1","isSidechain":true,"timestamp":"2026-11-15T07:00:09.000Z","message":{"content":[{"type":"text","text":"subagent chatter"}]}}`,
		``,
		`{"type":"assistant","uuid":"a3","sessionId":"s1","timestamp":"2026-11-15T07:00:10.000Z","message":{"content":[{"type":"text","text":"Two commits need a look."}]}}`,
	)
	tr := readTranscript("s1", data)
	if tr.SessionID != "s1" || tr.FirstText != "Review yesterday's commits." || tr.FirstAt.IsZero() {
		t.Fatalf("head = %+v", tr)
	}
	var kinds []string
	for _, l := range tr.Lines {
		kinds = append(kinds, l.ID+"="+l.Type)
	}
	want := "s1:u1=user s1:a1=assistant s1:u3=user s1:n7=unreadable s1:x1=brand-new-kind s1:a3=assistant"
	if strings.Join(kinds, " ") != want {
		t.Errorf("lines = %v\nwant    %s", kinds, want)
	}
	all := ""
	for _, l := range tr.Lines {
		all += string(l.JSON)
	}
	for _, secret := range []string{"acct-secret", "org-secret", "secret thoughts", "cat .env", "sk-live-123", "system prompt", "not json", "subagent"} {
		if strings.Contains(all, secret) {
			t.Errorf("Semper kept %q: %s", secret, all)
		}
	}
	var a1 map[string]any
	json.Unmarshal(tr.Lines[1].JSON, &a1)
	blocks := a1["message"].(map[string]any)["content"].([]any)
	if len(blocks) != 2 || blocks[1].(map[string]any)["name"] != "Bash" {
		t.Errorf("assistant blocks = %v", blocks)
	}
	if !tr.Lines[0].First || tr.Lines[2].First {
		t.Errorf("first flags = %v, %v", tr.Lines[0].First, tr.Lines[2].First)
	}
	if tr.Lines[2].Tool != "Bash" {
		t.Errorf("a tool error names its tool: %+v", tr.Lines[2])
	}
	for i := 1; i < len(tr.Lines); i++ {
		if tr.Lines[i].Seq <= tr.Lines[i-1].Seq {
			t.Errorf("seq does not grow at %d: %d then %d", i, tr.Lines[i-1].Seq, tr.Lines[i].Seq)
		}
	}
}

// TestALongUnknownLineIsKeptWithoutItsContent: an unknown line over 16 KiB
// is kept as other, with its type and size only.
func TestALongUnknownLineIsKeptWithoutItsContent(t *testing.T) {
	big := `{"type":"huge","uuid":"h1","timestamp":"2026-11-15T07:00:00Z","blob":"` + strings.Repeat("x", 20000) + `"}`
	tr := readTranscript("s1", lines(big))
	if len(tr.Lines) != 1 || tr.Lines[0].Type != "huge" || len(tr.Lines[0].JSON) > 200 || !strings.Contains(string(tr.Lines[0].JSON), "left_out") {
		t.Errorf("lines = %+v", tr.Lines)
	}
}

// FuzzReadTranscript: any bytes give lines, never a panic.
func FuzzReadTranscript(f *testing.F) {
	f.Add([]byte(`{"type":"user","uuid":"u","message":{"content":[{"type":"text","text":"hi"}]}}`))
	f.Add([]byte("\x00\xff{]\n{\"type\":5}\n{\"message\":{\"content\":7}}"))
	f.Fuzz(func(t *testing.T, data []byte) {
		readTranscript("s", data)
	})
}
