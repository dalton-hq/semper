package normalize

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
)

var seen = time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)

func factOf(t *testing.T, e Entry) fact.Fact {
	t.Helper()
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	return FactOf(raw, seen)
}

func at(min int) int64 { return seen.Add(time.Duration(min) * time.Minute).UnixMilli() }

func TestThePersonsMessageNamesItsSendAndItsChat(t *testing.T) {
	f := factOf(t, Entry{ID: "s1:1", Kind: KindMessage, AtMS: at(1), From: FromPerson, Text: "Hi\x1b[31m", Nonce: "n1", ReplyTo: "s1:0", Chat: Chat{ID: "c1", Title: "Say hi"}})
	want := fact.Fact{Kind: fact.UserMessage, EntryID: "s1:1", Role: fact.RoleUser, At: seen.Add(time.Minute), AtSource: fact.AtEntry, Text: "Hi",
		Trigger: fact.TriggerUser, ClientNonce: "n1", ReplyToID: "s1:0", Chat: &fact.Chat{ID: "c1", Title: "Say hi", Writable: true}}
	if !reflect.DeepEqual(f, want) {
		t.Errorf("fact = %+v\nwant   %+v", f, want)
	}
}

func TestAMessageShowsItsFiles(t *testing.T) {
	files := []fact.Attachment{{ID: "abc", Name: "shot.png", MIME: "image/png", Size: 9, Width: 3, Height: 2}}
	if f := factOf(t, Entry{ID: "s1:1", Kind: KindMessage, AtMS: at(1), From: FromPerson, Files: files, ReadBy: "local"}); !reflect.DeepEqual(f.Attachments, files) || f.Text != "" {
		t.Errorf("fact = %+v", f)
	}
}

func TestAScheduledRunIsAJobsChat(t *testing.T) {
	f := factOf(t, Entry{ID: "s1:1", Kind: KindMessage, AtMS: at(0), From: FromSchedule, Text: "Its schedule started it.", Routine: "Daily brief", Chat: Chat{ID: "schedule", Title: "Daily brief", Job: true}})
	if f.Trigger != fact.TriggerSchedule || f.Routine != "Daily brief" || !f.Chat.Job || !f.Chat.Writable {
		t.Errorf("fact = %+v", f)
	}
}

func TestTheBotsLastWordsEndTheRun(t *testing.T) {
	f := factOf(t, Entry{ID: "s1:2", Kind: KindMessage, AtMS: at(2), From: FromBot, Text: "Done: https://example.com/pr/1", End: EndDone, Steps: []Step{{Tool: "Tracker: list issues", CallID: "t1"}}})
	if f.Kind != fact.BotMessage || !f.TurnEnded || !f.IsReport || f.TurnFailed || len(f.Links) != 1 || len(f.ToolSteps) != 1 {
		t.Errorf("fact = %+v", f)
	}
}

func TestAFailedRunSaysWhy(t *testing.T) {
	f := factOf(t, Entry{ID: "s1:3", Kind: KindNote, AtMS: at(2), Text: "Anthropic refused the API key.", End: EndFailed, Why: "Anthropic refused the API key."})
	if f.Kind != fact.SystemNote || !f.TurnEnded || !f.TurnFailed || f.FailedWhy != "Anthropic refused the API key" {
		t.Errorf("fact = %+v", f)
	}
	if f := factOf(t, Entry{ID: "s1:4", Kind: KindNote, Text: "You stopped this run.", End: EndStopped}); !f.TurnEnded || f.TurnFailed {
		t.Errorf("stopped = %+v", f)
	}
}

func TestAnAskOpensAndCloses(t *testing.T) {
	q := &Ask{Kind: AskQuestion, Title: "Which day?", Options: []string{"Monday", "Friday"}}
	f := factOf(t, Entry{ID: "s1:5", Kind: KindAsk, Ask: q})
	if a := f.Ask; a == nil || a.Kind != fact.AskChoice || !a.Open || !a.Resolvable || !a.AllowCustom || len(a.Options) != 2 || a.RequestID != "s1:5" {
		t.Fatalf("question = %+v", f.Ask)
	}
	q.State, q.Answer = Answered, "Friday"
	if a := factOf(t, Entry{ID: "s1:5", Kind: KindAsk, Ask: q}).Ask; a.Open || a.Resolvable || a.Answer != "Friday" {
		t.Errorf("answered = %+v", a)
	}

	p := &Ask{Kind: AskPermission, Title: "Use Create issue in Tracker?", Fields: []Field{{"title", "Fix login"}, {"body", "Two\nlines"}}}
	f = factOf(t, Entry{ID: "s1:6", Kind: KindAsk, Ask: p})
	if a := f.Ask; f.Role != fact.RoleApproval || a.Kind != fact.AskPermission || !a.Open || a.Truncated ||
		!reflect.DeepEqual(a.Details, []fact.Detail{{Key: "title", Value: "Fix login"}, {Key: "body", Value: "Two\nlines"}}) {
		t.Errorf("permission = %+v", f.Ask)
	}
	for _, state := range []string{Approved, Denied, Ended} {
		p.State = state
		if a := factOf(t, Entry{ID: "s1:6", Kind: KindAsk, Ask: p}).Ask; a.Open || a.Status != state {
			t.Errorf("%s = %+v", state, a)
		}
	}
}

func TestStepsSuggestionsAndUsage(t *testing.T) {
	f := factOf(t, Entry{ID: "s1:7", Kind: KindStep, Steps: []Step{{Tool: "Tracker: get issue", Target: "SEM-1", CallID: "t2", Result: true, Failed: true}}})
	if f.Kind != fact.SystemNote || f.Text != "Tracker: get issue failed" || !f.ToolSteps[0].Failed || !f.ToolSteps[0].Result {
		t.Errorf("step = %+v", f)
	}
	f = factOf(t, Entry{ID: "s1:8", Kind: KindSuggest, Tasks: []Task{{Title: "Write tests", Why: "None yet", For: "scout"}, {Title: " "}}})
	if f.Text != "Suggested 1 task." || !reflect.DeepEqual(f.Suggestions, []fact.Suggestion{{Title: "Write tests", Why: "None yet", For: "scout"}}) {
		t.Errorf("suggest = %+v", f)
	}
	f = factOf(t, Entry{ID: "s1:9", Kind: KindUsage, Tokens: &fact.Tokens{Input: 10, CacheRead: 5}})
	if f.Kind != fact.UsageReport || f.Tokens.Total() != 15 {
		t.Errorf("usage = %+v", f)
	}
}

func TestWhatItDoesNotKnowIsKeptAsOther(t *testing.T) {
	for _, raw := range []string{`{"id":"x","kind":"later"}`, `{"id":1}`, `[]`, `nope`} {
		if f := FactOf(json.RawMessage(raw), seen); f.Kind != fact.KindUnknown || !f.At.Equal(seen) {
			t.Errorf("%s: %+v", raw, f)
		}
	}
	if f := FactOf(json.RawMessage(`{"id":"y","kind":"ask"}`), seen); f.Ask == nil || f.Ask.Title == "" {
		t.Errorf("an ask with nothing in it = %+v", f)
	}
}
