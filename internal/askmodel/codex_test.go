package askmodel

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/codexapp"
	"github.com/dalton-hq/semper/internal/codexapp/codexmock"
)

// codexWith is a model of a stand-in Codex: no real one is started.
func codexWith(t *testing.T, brain func(codexmock.Request) codexmock.Answer) (Resumer, *codexmock.Server) {
	t.Helper()
	s := codexmock.New(codexmock.Options{Account: codexmock.ChatGPT, Brain: brain})
	t.Cleanup(func() {
		if n := s.Running(); n != 0 {
			t.Errorf("%d Codex still run", n)
		}
	})
	return NewCodex(CodexOptions{Launch: s.Launch, Version: "1", Setup: Setup{Where: Codex, Model: "stand-in-1", Effort: "medium"}}), s
}

// inTurn answers one request after the other.
func inTurn(list ...codexmock.Answer) func(codexmock.Request) codexmock.Answer {
	n := 0
	return func(codexmock.Request) codexmock.Answer {
		n++
		if n > len(list) {
			return codexmock.Answer{Text: "Nothing more."}
		}
		return list[n-1]
	}
}

func lists(id string, after ...time.Duration) codexmock.Call {
	c := codexmock.Call{ID: id, Tool: "tracker__list", Input: map[string]string{"id": id}}
	if len(after) > 0 {
		c.After = after[0]
	}
	return c
}

func shape(items []codexmock.Item) string {
	var out []string
	for _, i := range items {
		w := i.Type + i.Role
		if i.CallID != "" {
			w += " " + i.CallID
		}
		if s := i.Words(); s != "" {
			w += " " + s
		}
		out = append(out, w)
	}
	return strings.Join(out, "\n")
}

// While its tools answer quickly one Codex goes on in one turn, and what it
// used comes out whole.
func TestCodexGoesOnInOneTurn(t *testing.T) {
	var got codexmock.Request
	answer := inTurn(
		codexmock.Answer{Text: "I look.", Calls: []codexmock.Call{lists("a"), lists("b")}, In: 100, Out: 10},
		codexmock.Answer{Text: "Three are open.", In: 150, Cached: 100, Out: 5})
	m, s := codexWith(t, func(r codexmock.Request) codexmock.Answer { got = r; return answer(r) })
	k := resumed(t, m, Resume{System: "You are triage.", Tools: botTools})
	defer Close(t.Context(), k)
	k.Say("What is open?")
	one := nextTurn(t, k)
	if one.Stop != StopTools || one.Text != "I look." || len(one.Calls) != 2 || one.Calls[0].Name != "tracker__list" || string(one.Calls[1].Input) != `{"id":"b"}` {
		t.Fatalf("the first turn was %+v", one)
	}
	k.Answer([]Result{{CallID: "a", Content: "1 open"}, {CallID: "b", Content: "2 open"}}, false)
	two := nextTurn(t, k)
	if two.Stop != StopEnd || two.Text != "Three are open." || two.Model != "stand-in-1" {
		t.Fatalf("the second was %+v", two)
	}
	if u := one.Used.Add(two.Used); u.Input != 150 || u.CacheRead != 100 || u.Output != 15 || two.Tokens != two.Used.Total() {
		t.Fatalf("it used %+v and %+v", one.Used, two.Used)
	}
	if s.Starts() != 1 || len(s.Seen("turn/start")) != 1 {
		t.Fatalf("%d starts, %d turns", s.Starts(), len(s.Seen("turn/start")))
	}
	want := "messageuser What is open?\nmessageassistant I look.\nfunction_call a\nfunction_call b\nfunction_call_output a 1 open\nfunction_call_output b 2 open"
	if shape(got.Items) != want || got.System != "You are triage." || got.Effort != "medium" || !slices.Equal(got.Tools, []string{"tracker__list"}) {
		t.Fatalf("the model had %+v", got)
	}
}

// A bot that waits for the person has no Codex. When they answered, days or a
// restart later, a new one is told all that was said and done.
func TestCodexGoesOnAfterAWait(t *testing.T) {
	var got codexmock.Request
	answer := inTurn(codexmock.Answer{Calls: []codexmock.Call{lists("a")}, In: 100, Out: 10}, codexmock.Answer{Text: "Done.", In: 120, Out: 4})
	m, s := codexWith(t, func(r codexmock.Request) codexmock.Answer { got = r; return answer(r) })
	k := resumed(t, m, Resume{System: "You are triage.", Tools: botTools})
	k.Say("What is open?")
	one := nextTurn(t, k)
	kept := k.Messages()
	late := Close(t.Context(), k)
	if s.Running() != 0 {
		t.Fatal("a Codex runs while the bot waits")
	}
	if u := one.Used.Add(late); u.Input != 100 || u.Output != 10 {
		t.Fatalf("the first turn used %+v", u)
	}
	if n := len(s.Seen("turn/interrupt")); n != 1 {
		t.Fatalf("%d turns were ended", n)
	}

	k = resumed(t, m, Resume{System: "You are triage.", Tools: botTools, Messages: kept})
	defer Close(t.Context(), k)
	k.Answer([]Result{{CallID: "a", Content: "3 open"}}, false)
	two := nextTurn(t, k)
	if two.Text != "Done." || two.Used.Input != 120 {
		t.Fatalf("it went on with %+v", two)
	}
	if want := "messageuser What is open?\nfunction_call a\nfunction_call_output a 3 open\nmessageuser " + CodexGoOn; shape(got.Items) != want {
		t.Fatalf("the new one was told\n%s", shape(got.Items))
	}
	for _, m := range k.Messages() {
		if strings.Contains(string(m), CodexGoOn) {
			t.Fatal("Semper's own nudge is kept")
		}
	}
	if got.Items[1].Name != "tracker__list" || got.Items[1].Arguments != `{"id":"a"}` {
		t.Fatalf("the call was told as %+v", got.Items[1])
	}
}

// The person wrote while a tool ran: Codex takes no words in the middle of a
// turn, so a new one gets both.
func TestWordsInBetweenStartANewCodex(t *testing.T) {
	var got codexmock.Request
	answer := inTurn(codexmock.Answer{Calls: []codexmock.Call{lists("a")}, In: 100, Out: 10}, codexmock.Answer{Text: "Done.", In: 120, Out: 4})
	m, s := codexWith(t, func(r codexmock.Request) codexmock.Answer { got = r; return answer(r) })
	k := resumed(t, m, Resume{System: "s", Tools: botTools})
	defer Close(t.Context(), k)
	k.Say("What is open?")
	nextTurn(t, k)
	k.Answer([]Result{{CallID: "a", Content: "3 open"}}, false)
	k.Say("Only the old ones.")
	two := nextTurn(t, k)
	if s.Starts() != 2 || two.Used.Input != 220 || two.Used.Output != 14 {
		t.Fatalf("%d starts, used %+v", s.Starts(), two.Used)
	}
	if want := "messageuser What is open?\nfunction_call a\nfunction_call_output a 3 open\nmessageuser Only the old ones."; shape(got.Items) != want {
		t.Fatalf("it was told\n%s", shape(got.Items))
	}
}

// After its last word the same Codex takes one more message, such as Semper's
// "your last message was empty".
func TestOneMoreMessageGoesToTheSameCodex(t *testing.T) {
	m, s := codexWith(t, inTurn(codexmock.Answer{In: 10}, codexmock.Answer{Text: "The report.", In: 20, Cached: 10}))
	k := resumed(t, m, Resume{System: "s"})
	defer Close(t.Context(), k)
	k.Say("Go.")
	if one := nextTurn(t, k); one.Stop != StopEnd || one.Text != "" {
		t.Fatalf("got %+v", one)
	}
	k.Say("Your last message was empty.")
	if two := nextTurn(t, k); two.Text != "The report." || two.Used.Input != 10 || two.Used.CacheRead != 10 {
		t.Fatalf("got %+v", two)
	}
	if s.Starts() != 1 || len(s.Seen("turn/start")) != 2 {
		t.Fatalf("%d starts", s.Starts())
	}
}

// A call that comes after Semper went on with the first is taken with the next turn.
func TestALateCallIsNotLost(t *testing.T) {
	m, s := codexWith(t, inTurn(codexmock.Answer{Calls: []codexmock.Call{lists("a"), lists("b", 2*codexQuiet)}}, codexmock.Answer{Text: "Done."}))
	k := resumed(t, m, Resume{System: "s", Tools: botTools})
	defer Close(t.Context(), k)
	k.Say("Go.")
	var ran []string
	for {
		turn := nextTurn(t, k)
		if turn.Stop == StopEnd {
			break
		}
		var res []Result
		for _, c := range turn.Calls {
			ran = append(ran, c.ID)
			res = append(res, Result{CallID: c.ID, Content: "ok"})
		}
		k.Answer(res, false)
	}
	if !slices.Equal(ran, []string{"a", "b"}) || s.Starts() != 1 {
		t.Fatalf("ran %v with %d starts", ran, s.Starts())
	}
}

func TestWhatIsBeyondSempersTools(t *testing.T) {
	for name, a := range map[string]codexmock.Answer{
		"a command":            {Rogue: "commandExecution", Text: "x"},
		"a file change":        {Rogue: "fileChange", Text: "x"},
		"another MCP server":   {Rogue: "mcpToolCall", Text: "x"},
		"the web":              {Rogue: "webSearch", Text: "x"},
		"a shell approval":     {Asks: "item/commandExecution/requestApproval"},
		"a file approval":      {Asks: "item/fileChange/requestApproval"},
		"a permission":         {Asks: "item/permissions/requestApproval"},
		"a tool not given":     {Calls: []codexmock.Call{{ID: "c", Tool: "exec_command"}}},
		"a call twice":         {Calls: []codexmock.Call{lists("a"), lists("a")}},
		"an MCP elicitation":   {Asks: "mcpServer/elicitation/request"},
		"a question elsewhere": {Asks: "item/tool/requestUserInput"},
	} {
		t.Run(name, func(t *testing.T) {
			m, s := codexWith(t, inTurn(a))
			k := resumed(t, m, Resume{System: "s", Tools: botTools})
			k.Say("Go.")
			_, err := k.Next(t.Context(), nil)
			if KindOf(err) != FailBeyond {
				t.Fatalf("got %v", err)
			}
			if s.Running() != 0 {
				t.Fatal("it still runs")
			}
			if len(k.Messages()) != 1 {
				t.Fatalf("it kept %s", k.Messages())
			}
		})
	}
}

func TestWhyCodexDoesNotAnswer(t *testing.T) {
	status := func(n int) any {
		return map[string]any{"httpConnectionFailed": map[string]int{"httpStatusCode": n}}
	}
	for _, tc := range []struct {
		name string
		o    codexmock.Options
		fail any
		want string
	}{
		{"signed out", codexmock.Options{}, nil, FailSignedOut},
		{"too old", codexmock.Options{Account: codexmock.ChatGPT, Old: true}, nil, FailOld},
		{"far too old", codexmock.Options{Account: codexmock.ChatGPT, Ancient: true}, nil, FailOld},
		{"other models", codexmock.Options{Account: codexmock.Bedrock}, nil, FailOther},
		{"plan used up", codexmock.Options{Account: codexmock.ChatGPT}, "usageLimitExceeded", FailCredit},
		{"key's limit", codexmock.Options{Account: codexmock.APIKey}, "projectSpendLimitExceeded", FailCredit},
		{"sign-in ended", codexmock.Options{Account: codexmock.ChatGPT}, "unauthorized", FailSignedOut},
		{"401", codexmock.Options{Account: codexmock.ChatGPT}, status(401), FailSignedOut},
		{"busy", codexmock.Options{Account: codexmock.ChatGPT}, "serverOverloaded", FailBusy},
		{"slow down", codexmock.Options{Account: codexmock.ChatGPT}, status(429), FailRate},
		{"offline", codexmock.Options{Account: codexmock.ChatGPT}, map[string]any{"responseStreamDisconnected": map[string]any{}}, FailDown},
		{"no such model", codexmock.Options{Account: codexmock.ChatGPT}, "modelNotFound", FailModel},
		{"too long", codexmock.Options{Account: codexmock.ChatGPT}, "contextWindowExceeded", FailRequest},
		{"a new reason", codexmock.Options{Account: codexmock.ChatGPT}, "somethingNew", FailDown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.o.Brain = func(codexmock.Request) codexmock.Answer {
				return codexmock.Answer{Fail: tc.fail, FailSays: "The limit of " + codexmock.Address + " is reached.", In: 7}
			}
			s := codexmock.New(tc.o)
			m := NewCodex(CodexOptions{Launch: s.Launch, Setup: Setup{Where: Codex, Model: "stand-in-1"}})
			k := resumed(t, m, Resume{System: "s"})
			k.Say("My words.")
			turn, err := k.Next(t.Context(), nil)
			if KindOf(err) != tc.want {
				t.Fatalf("got %v", err)
			}
			if strings.Contains(err.Error(), codexmock.Address) {
				t.Errorf("the address is in %v", err)
			}
			if TooLong(err) != (tc.name == "too long") {
				t.Errorf("TooLong is %v", TooLong(err))
			}
			if tc.fail == nil && len(s.Seen("turn/start", "thread/inject_items")) > 0 {
				t.Error("it was told something")
			}
			if tc.fail != nil && turn.Used.Input != 7 {
				t.Errorf("it used %+v", turn.Used)
			}
			if s.Running() != 0 {
				t.Error("it still runs")
			}
		})
	}
	m := NewCodex(CodexOptions{Launch: func() (codexapp.Pipe, error) { return nil, &codexapp.StateError{State: codexapp.Missing} }})
	k := resumed(t, m, Resume{})
	k.Say("x")
	if _, err := k.Next(t.Context(), nil); KindOf(err) != FailMissing {
		t.Fatalf("with none installed: %v", err)
	}
}

func TestCodexThatDeclines(t *testing.T) {
	m, _ := codexWith(t, inTurn(codexmock.Answer{Fail: "cyberPolicy"}))
	k := resumed(t, m, Resume{System: "s"})
	k.Say("Go.")
	if turn := nextTurn(t, k); turn.Stop != StopRefusal {
		t.Fatalf("got %+v", turn)
	}
}

// Codex crashed while Semper ran its tool. The tool is not run again: a new
// Codex is told what it returned.
func TestACrashLosesNoCall(t *testing.T) {
	m, s := codexWith(t, inTurn(codexmock.Answer{Calls: []codexmock.Call{lists("a")}}, codexmock.Answer{Die: true}, codexmock.Answer{Text: "Done."}))
	k := resumed(t, m, Resume{System: "s", Tools: botTools})
	defer Close(t.Context(), k)
	k.Say("Go.")
	nextTurn(t, k)
	k.Answer([]Result{{CallID: "a", Content: "made"}}, false)
	if _, err := k.Next(t.Context(), nil); KindOf(err) != FailDown {
		t.Fatalf("the crash gave %v", err)
	}
	if turn := nextTurn(t, k); turn.Text != "Done." || len(turn.Calls) != 0 {
		t.Fatalf("then %+v", turn)
	}
	if s.Starts() != 2 {
		t.Fatalf("%d starts", s.Starts())
	}
}

func TestStopEndsCodexAtOnce(t *testing.T) {
	m, s := codexWith(t, inTurn(codexmock.Answer{Delay: time.Hour}))
	k := resumed(t, m, Resume{System: "s"})
	k.Say("Go.")
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	began := time.Now()
	if _, err := k.Next(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if s.Running() != 0 || time.Since(began) > 5*time.Second {
		t.Fatalf("%d run after %s", s.Running(), time.Since(began))
	}
	// One that waits for a call ends as fast.
	m, s = codexWith(t, inTurn(codexmock.Answer{Calls: []codexmock.Call{lists("a")}}))
	k = resumed(t, m, Resume{System: "s", Tools: botTools})
	k.Say("Go.")
	nextTurn(t, k)
	began = time.Now()
	Close(ctx, k)
	if s.Running() != 0 || time.Since(began) > codexStill {
		t.Fatalf("%d run after %s", s.Running(), time.Since(began))
	}
}

// Files go out as Codex takes them: pictures as pictures, text as text. One
// for another kind of model is not even read (DECISIONS 393).
func TestCodexGetsOnlyItsOwnFiles(t *testing.T) {
	var got codexmock.Request
	m, _ := codexWith(t, func(r codexmock.Request) codexmock.Answer { got = r; return codexmock.Answer{Text: "Seen."} })
	var read []string
	r := Resume{System: "s", Tools: botTools, Read: func(id string) ([]byte, error) { read = append(read, id); return []byte("bytes of " + id), nil }}
	k := resumed(t, m, r)
	defer Close(t.Context(), k)
	k.Say("Look.", File{ID: "pic", Name: "a.png", MIME: "image/png", For: Codex}, File{ID: "txt", Name: "a.txt", MIME: "text/plain", For: Codex},
		File{ID: "here", Name: "here.txt", MIME: "text/plain", For: Local}, File{ID: "claude", Name: "c.png", MIME: "image/png", For: Anthropic})
	nextTurn(t, k)
	it := got.Items[0]
	if !slices.Equal(read, []string{"pic", "txt"}) {
		t.Fatalf("it read %v", read)
	}
	if !slices.Equal(it.Images(), []string{"data:image/png;base64,Ynl0ZXMgb2YgcGlj"}) || !strings.Contains(it.Words(), "<file name=\"a.txt\">\nbytes of txt\n</file>") ||
		!strings.Contains(it.Words(), "here.txt was sent to another model") || !strings.Contains(it.Words(), "c.png was sent to another model") {
		t.Fatalf("it got %+v", it)
	}
	kept := k.Messages()
	if n := len(FilesIn(kept[0])); n != 4 || strings.Contains(string(kept[0]), "bytes of") {
		t.Fatalf("kept %d files in %s", n, kept[0])
	}
	// The same again from what was kept, and with a file a tool opened.
	k2 := resumed(t, m, Resume{System: "s", Tools: botTools, Read: r.Read, Messages: append(kept, json.RawMessage(`{"type":"function_call","call_id":"o","name":"tracker__list","arguments":"{}"}`))})
	defer Close(t.Context(), k2)
	k2.Answer([]Result{{CallID: "o", Content: "Here it is.", Files: []File{{ID: "pic2", MIME: "image/png", For: Codex}, {ID: "no", Name: "no.png", MIME: "image/png", For: Local}}}}, false)
	nextTurn(t, k2)
	out := got.Items[3]
	if out.Type != "function_call_output" || len(out.Images()) != 1 || !strings.HasPrefix(out.Words(), "Here it is.") || !strings.Contains(out.Words(), "no.png was sent to another model") {
		t.Fatalf("the tool's file came as %+v", out)
	}
	if len(got.Items[0].Images()) != 1 || slices.Contains(read, "no") || slices.Contains(read, "here") {
		t.Fatalf("read %v, first %+v", read, got.Items[0])
	}
}

func TestAFileThatIsGoneStartsNoCodex(t *testing.T) {
	m, s := codexWith(t, nil)
	k := resumed(t, m, Resume{Read: func(string) ([]byte, error) { return nil, errors.New("gone") }})
	k.Say("Look.", File{ID: "x", MIME: "image/png", For: Codex})
	if _, err := k.Next(t.Context(), nil); KindOf(err) != FailFile || s.Starts() != 0 {
		t.Fatalf("got %v after %d starts", err, s.Starts())
	}
}

func TestAToolCodexDoesNotTake(t *testing.T) {
	m, _ := codexWith(t, nil)
	k := resumed(t, m, Resume{Tools: append(slices.Clone(botTools), Tool{Name: "tracker__odd", Schema: json.RawMessage(`{"type":"null"}`)})})
	k.Say("x")
	if _, err := k.Next(t.Context(), nil); RefusedTool(err) != "tracker__odd" {
		t.Fatalf("got %v", err)
	}
	// A connector whose name makes one of Codex's own works under another.
	m, _ = codexWith(t, inTurn(codexmock.Answer{Calls: []codexmock.Call{{ID: "c", Tool: "semper_mcp__list"}}}))
	k = resumed(t, m, Resume{Tools: []Tool{{Name: "mcp__list", Schema: json.RawMessage(`{"type":"object"}`)}}})
	defer Close(t.Context(), k)
	k.Say("x")
	if turn := nextTurn(t, k); turn.Calls[0].Name != "mcp__list" {
		t.Fatalf("got %+v", turn)
	}
}

func TestAskSemperWithCodex(t *testing.T) {
	db := fixtureDB(t)
	answer := inTurn(codexmock.Answer{Calls: []codexmock.Call{{ID: "s", Tool: "search", Input: map[string]string{"text": "launch"}}}, In: 900, Out: 20},
		codexmock.Answer{Text: "blog drafted it.\nSources: run1", In: 1000, Cached: 900, Out: 30})
	m, s := codexWith(t, answer)
	var drafts strings.Builder
	a, err := Ask(t.Context(), Options{Model: m, Read: readerOf(db), Now: now, Loc: jerusalem, Draft: func(_ bool, s string) { drafts.WriteString(s) }}, "Who drafted the launch post?")
	if err != nil {
		t.Fatal(err)
	}
	if a.Text != "blog drafted it." || a.Calls != 1 || a.Tokens != 1950 || !strings.Contains(drafts.String(), "blog drafted it.") {
		t.Fatalf("got %+v, drafted %q", a, drafts.String())
	}
	if s.Running() != 0 || s.Starts() != 1 {
		t.Fatalf("%d of %d still run", s.Running(), s.Starts())
	}
}

func TestSetupWithCodex(t *testing.T) {
	s, err := Setup{Where: Codex, Model: " gpt-x ", BaseURL: "http://127.0.0.1:1", Effort: "low"}.Check()
	if err != nil || s != (Setup{Where: Codex, Model: "gpt-x", Effort: "low"}) || !s.On() {
		t.Fatalf("got %+v, %v", s, err)
	}
	if _, err := (Setup{Where: Codex, Model: "a\nb"}).Check(); err == nil {
		t.Error("a name of two lines passes")
	}
	if Name("gpt-x", Codex) != "Codex (gpt-x)" || Name("", Codex) != "Codex" || s.Host() != "OpenAI" || !strings.Contains(s.Sends(), "OpenAI") {
		t.Errorf("it is called %s, at %s: %s", Name("gpt-x", Codex), s.Host(), s.Sends())
	}
}
