package normalize

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
)

func entry(t *testing.T, s string) fact.Fact {
	t.Helper()
	return Entry(json.RawMessage(s), time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC))
}

// A call names the chat it is from, and the check-in that started the chat
// names what it is about (DECISIONS 334).
func TestACallNamesItsChat(t *testing.T) {
	f := entry(t, `{"kind":"checkin","id":"c1","agent":"blog","chat":"k3x9ab","chat_title":"Launch\u001b[31m plan","run_title":"Plan"}`)
	if f.Chat == nil || *f.Chat != (fact.Chat{ID: "k3x9ab", Title: "Launch plan", Writable: true}) {
		t.Errorf("check-in's chat = %+v", f.Chat)
	}
	if f = entry(t, `{"kind":"checkin","id":"c1","agent":"blog","chat":"k3x9ab","chat_title":"Daily post","job":true}`); f.Chat == nil || !f.Chat.Job {
		t.Errorf("a job's chat = %+v", f.Chat)
	}
	for _, kind := range []string{`"report","status":"done","summary":"x"`, `"ask","question":"q"`, `"answers","delivered":["a:sent"]`, `"suggest","tasks":[{"title":"t"}]`} {
		if f := entry(t, `{"id":"e1","agent":"blog","chat":"k3x9ab","kind":`+kind+`}`); f.Chat == nil || f.Chat.ID != "k3x9ab" || f.Chat.Title != "" {
			t.Errorf("%s: chat = %+v", kind, f.Chat)
		}
	}
	for _, bad := range []string{"", "K3X9AB", "abc", "a b c d", strings.Repeat("a", 25), "../../x"} {
		b, _ := json.Marshal(bad)
		if f := entry(t, `{"kind":"checkin","id":"c1","agent":"blog","chat":`+string(b)+`}`); f.Chat != nil || f.Kind != fact.BotMessage {
			t.Errorf("chat %q = %+v, %s; want none and the call kept", bad, f.Chat, f.Kind)
		}
	}
}

// What the person asked and the fuller account are text of several lines:
// cleaned and cut, never dropped whole (DECISIONS 335).
func TestAskedAndDetails(t *testing.T) {
	f := entry(t, `{"kind":"checkin","id":"c1","agent":"blog","asked":"  Write the plan.\r\n\n\n\nKeep it \u001b[1mshort. "}`)
	if f.Asked != "Write the plan.\n\nKeep it short." || f.Text != "Checked in." {
		t.Errorf("asked = %q, text %q", f.Asked, f.Text)
	}
	f = entry(t, `{"kind":"report","id":"r1","agent":"blog","status":"done","summary":"Plan written.","details":"I read the notes.\n\nThen I wrote it."}`)
	if f.Text != "Plan written.\n\nI read the notes.\n\nThen I wrote it." || f.Receipt == nil || f.Receipt.Summary != "Plan written." {
		t.Errorf("report = %q, receipt %+v", f.Text, f.Receipt)
	}
	for _, status := range []string{"working", "blocked", "resting"} {
		if f = entry(t, `{"kind":"report","id":"r1","agent":"blog","status":"`+status+`","summary":"Half way.","details":"Two of four."}`); !strings.HasSuffix(f.Text, "Half way.\n\nTwo of four.") {
			t.Errorf("%s = %q", status, f.Text)
		}
	}
	if f = entry(t, `{"kind":"report","id":"r1","agent":"blog","status":"done","summary":"Same.","details":"Same."}`); f.Text != "Same." {
		t.Errorf("details that say the same = %q", f.Text)
	}
	long, _ := json.Marshal(strings.Repeat("é", MaxDetails+50))
	if f = entry(t, `{"kind":"report","id":"r1","agent":"blog","status":"done","summary":"S","details":`+string(long)+`}`); len([]rune(f.Text)) != MaxDetails+3 || !strings.HasSuffix(f.Text, "…") {
		t.Errorf("long details = %d characters", len([]rune(f.Text)))
	}
}

// A run's line is read as plain text everywhere, so the marks an agent writes
// in it stay in its message alone. What a script printed is not markdown.
func TestARunsLineIsPlain(t *testing.T) {
	f := entry(t, `{"kind":"report","id":"r1","agent":"blog","status":"done","summary":"**Got it.** See `+"`main.go`"+`.","details":"- one"}`)
	if f.Receipt == nil || f.Receipt.Summary != "Got it. See main.go." || f.Text != "**Got it.** See `main.go`.\n\n- one" {
		t.Errorf("text = %q, receipt %+v", f.Text, f.Receipt)
	}
	f = entry(t, `{"kind":"report","id":"r1","agent":"backup","status":"done","summary":"# 3 files","no_words":true}`)
	if f.Receipt == nil || f.Receipt.Summary != "# 3 files" {
		t.Errorf("a script's line = %+v", f.Receipt)
	}
}

// A script starts; it does not check in. Its chat has its name already.
func TestAScriptStarts(t *testing.T) {
	if f := entry(t, `{"kind":"checkin","id":"c1","agent":"backup","chat":"k3x9ab","job":true,"run_title":"backup","no_words":true}`); f.Text != "Started." {
		t.Errorf("text = %q", f.Text)
	}
}

// A call can name its run, by an id that the program made (DECISIONS 384).
func TestACallNamesItsRun(t *testing.T) {
	for _, kind := range []string{`"checkin"`, `"report","status":"done","summary":"x"`, `"gone","gone":2`} {
		if f := entry(t, `{"id":"e1","agent":"backup","chat":"k3x9ab","run":"r1b2c3d4e5","kind":`+kind+`}`); f.RunKey != "r1b2c3d4e5" {
			t.Errorf("%s: run = %q", kind, f.RunKey)
		}
	}
	for _, bad := range []string{"", "short", "R1B2C3D4E5", "../../../x", strings.Repeat("a", 41)} {
		b, _ := json.Marshal(bad)
		if f := entry(t, `{"kind":"checkin","id":"c1","agent":"blog","run":`+string(b)+`}`); f.RunKey != "" || f.Kind != fact.BotMessage {
			t.Errorf("run %q = %q, %s; want none and the call kept", bad, f.RunKey, f.Kind)
		}
	}
}

// Runs that Semper did not keep are counted in words, with how they went.
func TestRunsThatAreGone(t *testing.T) {
	const why = "This job ran more often while Semper was closed than Semper keeps. "
	for in, want := range map[string]string{
		`"gone":37`:                    "37 older runs are not here. They went well.",
		`"gone":40,"gone_failed":3`:    "40 older runs are not here. 37 went well, 3 failed.",
		`"gone":1`:                     "1 older run is not here. It went well.",
		`"gone":1,"gone_failed":1`:     "1 older run is not here. It failed.",
		`"gone":2,"gone_failed":2`:     "2 older runs are not here. They failed.",
		`"gone":-1,"gone_failed":-900`: "1 older run is not here. It went well.",
	} {
		if f := entry(t, `{"kind":"gone","id":"g1","agent":"backup",`+in+`}`); f.Kind != fact.SystemNote || f.Role != fact.RoleSystem || f.Text != why+want {
			t.Errorf("%s = %s, %q", in, f.Kind, f.Text)
		}
	}
}
