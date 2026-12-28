// Package standin plays agents that report to Semper through its connector:
// the lab's showcase (make lab-show) and the demo (semper serve --provider
// mock). Each does what the real one would, from the protocol, with words
// made up here. None of them is a real agent, and none reaches a platform.
package standin

import (
	"context"
	"fmt"
	"strings"

	"github.com/dalton-hq/semper/internal/suggest"
)

// Agent is one agent played here: a Claude Duet, OpenAI dot, Meta Muse, Rakazo, MCP
// agent or Grok Bot agent that reports to a Semper through its connector.
// It never answers anything for the person.
type Agent struct {
	Name   string // the name it checks in with
	BotKey string // <provider>:<name>, as the Inbox shows it
	// Questions and Works are what it asks and does, in turn.
	Questions []Question
	Works     []Work
	// Suggests is what it answers Suggest tasks with, through semper_suggest
	// (DECISIONS 255); none: it reads the message like any other.
	Suggests []Task
	// Replies is what it does with a message that holds certain words, first
	// match first. Any other message it only says it read.
	Replies []Reply
	// Chats: its platform keeps its conversations apart, so it says in every
	// call which one it is from, and what the person asked for (DECISIONS 334,
	// 335). Grok Bot has one conversation per agent: false.
	Chats bool

	chats map[string]string // the ids Semper gave its conversations, by what each is about
	here  string            // the conversation it was in last
	at    string            // the conversation of the run under way

	Call    Call   // how it calls Semper's tools
	openAsk string // the ask_id of its question that waits, "" when none
	working *Work  // the run it checked in for, reported once its beats are over
	left    int    // beats that run still takes before its report
	asked   int
	worked  int
}

type Question struct {
	Text    string
	Options []string
	Chat    string // the conversation it asks in, by what that is about; "": the one it was in last
	// Then is the run the answer starts, and After its report, with the
	// answer in place of %s. Without them the report names the answer.
	Then, After string
	Beats       int    // how many beats that run lasts; 0: one
	Hands       []Task // what that run suggests for other agents before it ends
}

// Reply is the run a message with Has in it starts, in any case.
type Reply struct {
	Has            string
	Title, Summary string
	Beats          int // how many beats that run lasts; 0: one
}

// Task is one task a stand-in suggests. For names another agent the task is
// for (DECISIONS 307); "" when it is its own.
type Task struct{ Title, Why, For string }

func toolTasks(list []Task) []any {
	out := make([]any, len(list))
	for i, t := range list {
		m := map[string]any{"title": t.Title, "why": t.Why}
		if t.For != "" {
			m["for"] = t.For
		}
		out[i] = m
	}
	return out
}

type Work struct {
	Title, Summary string
	// Chat is the conversation it is done in, by what that is about; "": one
	// of its own. Job is the name of a job it repeats, and Asked what the
	// person asked for in its own app.
	Chat, Job, Asked string
	Details          string // the fuller account in its report
	Link             string // what it made, an https address; "" when none
	Beats            int    // how many beats the run lasts; 0: one
	Hands            []Task // what it suggests for other agents before it ends
}

// Call calls one of Semper's MCP tools and returns its structured
// result.
type Call func(ctx context.Context, tool string, args map[string]any) (map[string]any, error)

// Waiting says the agent asked its first question before it started here,
// under this ask_id, and still waits for the answer.
func (s *Agent) Waiting(askID string) { s.openAsk, s.asked = askID, 1 }

// Knows says the agent has this conversation already, under this chat id.
func (s *Agent) Knows(about, chat string) {
	if s.chats == nil {
		s.chats = map[string]string{}
	}
	s.chats[about], s.here = chat, chat
}

// Asking reports whether a question of the agent waits for its answer.
func (s *Agent) Asking() bool { return s.openAsk != "" }

// Beat is one turn of the stand-in, as a run of a real agent would start:
// finish the run it started before once that is over, then pick up what waits
// (answers to its questions, messages from the person or a hook) and report
// back with each, start a run when doWork, and ask its next question when
// none waits.
// waiting says whether a question of this agent is in the person's Inbox
// now, its own or one an earlier pulse asked: it never asks a second, and
// one the person dismissed gets no answer, so it asks again. It returns
// one line a thing it did, for the pulse's log.
func (s *Agent) Beat(ctx context.Context, doWork, waiting bool) ([]string, error) {
	var did []string
	// Mid-run it picks up nothing: what waits is read when a run starts, so a
	// report never lands on a message that came after its work began.
	if s.working != nil {
		if s.left > 1 {
			s.left--
			return did, nil
		}
		if err := s.finish(ctx, &did); err != nil {
			return did, err
		}
	}
	started := false // a run began this beat: it ends in a later one
	items, err := s.answers(ctx)
	if err != nil {
		return did, err
	}
	for _, it := range items {
		chat, _ := it["chat"].(string)
		text, _ := it["text"].(string)
		kind, _ := it["kind"].(string)
		var title, summary string
		switch {
		case kind == "answer":
			if id, _ := it["ask_id"].(string); id != "" && id == s.openAsk {
				s.openAsk = ""
				if q := s.Questions[(s.asked-1)%len(s.Questions)]; q.Then != "" {
					// The answer starts a run of its own, reported when it ends.
					if err := s.start(ctx, &did, Work{Title: q.Then, Summary: fmt.Sprintf(q.After, strings.TrimSuffix(short(text), ".")), Beats: q.Beats, Hands: q.Hands}, chat); err != nil {
						return did, err
					}
					started = true
					continue
				}
			}
			title, summary = "Act on your answer", "Used your answer: "+short(text)
		case strings.Contains(text, suggest.Ask) && len(s.Suggests) > 0:
			if _, err := s.Call(ctx, "semper_suggest", s.args(chat, map[string]any{"tasks": toolTasks(s.Suggests)})); err != nil {
				return did, err
			}
			title, summary = "Suggest tasks", fmt.Sprintf("Suggested %d tasks. They wait in Suggested for you.", len(s.Suggests))
		case strings.HasPrefix(text, suggest.StartPrefix):
			// Start: work on the task, and report it done next beat.
			t := s.startedTask(text)
			w := Work{Title: t, Summary: "Did what you started from Suggested: " + t + "."}
			if r := s.reply(text); r != nil {
				w = Work{Title: r.Title, Summary: r.Summary, Beats: r.Beats}
			}
			if err := s.start(ctx, &did, w, chat); err != nil {
				return did, err
			}
			started = true
			continue
		default:
			if r := s.reply(text); r != nil {
				if err := s.start(ctx, &did, Work{Title: r.Title, Summary: r.Summary, Beats: r.Beats}, chat); err != nil {
					return did, err
				}
				started = true
				continue
			}
			title, summary = "Read your message", readWords(text)
		}
		if err := s.checkin(ctx, Work{Title: title, Chat: title}, chat); err != nil {
			return did, err
		}
		if _, err := s.Call(ctx, "semper_report", s.args(s.at, map[string]any{"status": "done", "summary": summary})); err != nil {
			return did, err
		}
		did = append(did, s.Name+" reported back: "+summary)
	}
	if s.openAsk != "" && !waiting && len(items) == 0 {
		did = append(did, s.Name+"'s question is gone from the Inbox, so it asks again")
		s.openAsk = ""
	}

	if doWork && !started && len(s.Works) > 0 {
		w := s.Works[s.worked%len(s.Works)]
		s.worked++
		if err := s.start(ctx, &did, w, ""); err != nil {
			return did, err
		}
	}

	if s.openAsk == "" && !waiting && len(s.Questions) > 0 {
		q := s.Questions[s.asked%len(s.Questions)]
		args := map[string]any{"question": q.Text}
		if len(q.Options) > 0 {
			args["options"] = q.Options
		}
		chat := s.chats[q.Chat]
		if chat == "" {
			chat = s.here
		}
		out, err := s.Call(ctx, "semper_ask", s.args(chat, args))
		if err != nil {
			return did, err
		}
		s.asked++
		s.openAsk, _ = out["ask_id"].(string)
		if s.openAsk == "" {
			return did, fmt.Errorf("semper_ask gave %s no ask_id", s.Name)
		}
		did = append(did, fmt.Sprintf("%s asked %q", s.Name, q.Text))
	}
	return did, nil
}

// answers picks up what waits: for the conversation it was in last, and for
// each other one Semper says has something, each item with its "chat".
func (s *Agent) answers(ctx context.Context) ([]map[string]any, error) {
	var out []map[string]any
	read := func(chat string) (map[string]any, error) {
		res, err := s.Call(ctx, "semper_answers", s.args(chat, nil))
		if err != nil {
			return nil, err
		}
		items, _ := res["items"].([]any)
		for _, raw := range items {
			if it, ok := raw.(map[string]any); ok {
				it["chat"] = chat
				out = append(out, it)
			}
		}
		return res, nil
	}
	res, err := read(s.here)
	if err != nil {
		return nil, err
	}
	others, _ := res["elsewhere"].([]any)
	for _, raw := range others {
		o, _ := raw.(map[string]any)
		if chat, _ := o["chat"].(string); chat != "" {
			if _, err := read(chat); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// checkin starts a run in a conversation: this one, the one the work is
// about, or a new one, whose id Semper gives.
func (s *Agent) checkin(ctx context.Context, w Work, chat string) error {
	about := w.Chat
	if about == "" {
		about = w.Title
	}
	args := map[string]any{"run_title": w.Title}
	if s.Chats {
		if chat == "" {
			chat = s.chats[about]
		}
		if w.Job != "" {
			args["job"] = w.Job
		}
		if w.Asked != "" {
			args["asked"] = w.Asked
		}
	}
	out, err := s.Call(ctx, "semper_checkin", s.args(chat, args))
	if err != nil {
		return err
	}
	if id, _ := out["chat"].(string); id != "" {
		if chat == "" {
			s.Knows(about, id)
		}
		chat = id
	}
	s.at, s.here = chat, chat
	return nil
}

// start checks in for a run, after the report on one still under way.
func (s *Agent) start(ctx context.Context, did *[]string, w Work, chat string) error {
	if s.working != nil {
		if err := s.finish(ctx, did); err != nil {
			return err
		}
	}
	if err := s.checkin(ctx, w, chat); err != nil {
		return err
	}
	s.working, s.left = &w, w.Beats
	*did = append(*did, s.Name+" started "+w.Title)
	return nil
}

// finish reports the run under way as done.
func (s *Agent) finish(ctx context.Context, did *[]string) error {
	w := s.working
	if len(w.Hands) > 0 {
		if _, err := s.Call(ctx, "semper_suggest", s.args(s.at, map[string]any{"tasks": toolTasks(w.Hands)})); err != nil {
			return err
		}
		*did = append(*did, s.Name+" suggested "+w.Hands[0].Title+" for "+w.Hands[0].For)
	}
	args := map[string]any{"status": "done", "summary": w.Summary}
	if s.Chats && w.Details != "" {
		args["details"] = w.Details
	}
	if w.Link != "" {
		args["links"] = []map[string]string{{"url": w.Link, "title": w.Title}}
	}
	if _, err := s.Call(ctx, "semper_report", s.args(s.at, args)); err != nil {
		return err
	}
	s.working = nil
	*did = append(*did, s.Name+" finished "+w.Title)
	return nil
}

// startedTask is the title of the task a Start message names: one this
// agent suggested when the message starts with its words, else the
// message's first sentence.
func (s *Agent) startedTask(text string) string {
	for _, t := range s.Suggests {
		if strings.HasPrefix(text, suggest.StartText(t.Title, "")) {
			return t.Title
		}
	}
	rest, _, _ := strings.Cut(strings.TrimPrefix(text, suggest.StartPrefix), "\n")
	if i := strings.Index(rest, ". "); i >= 0 {
		rest = rest[:i]
	}
	return strings.TrimSuffix(strings.TrimSpace(rest), ".")
}

// reply is what the agent does with this message, nil when nothing of its
// own fits.
func (s *Agent) reply(text string) *Reply {
	text = strings.ToLower(text)
	for i, r := range s.Replies {
		if strings.Contains(text, strings.ToLower(r.Has)) {
			return &s.Replies[i]
		}
	}
	return nil
}

// args are a call's, from one of its conversations when its platform has any.
func (s *Agent) args(chat string, more map[string]any) map[string]any {
	out := map[string]any{"agent": s.Name}
	if s.Chats && chat != "" {
		out["chat"] = chat
	}
	for k, v := range more {
		out[k] = v
	}
	return out
}

// readWords is the report on a message: what a hook sent, by the hook's
// name and the mail's subject or the delivery's body, rather than Semper's
// framing around it; else the message itself.
func readWords(text string) string {
	rest, ok := strings.CutPrefix(text, `Semper hook "`)
	name, rest, named := strings.Cut(rest, `" sent this.`)
	if !ok || !named || strings.Contains(name, "\n") {
		return "Read your message: " + short(text)
	}
	for _, f := range []struct{ field, what string }{{"Subject: ", "email"}, {"Body: ", "delivery"}} {
		for _, line := range strings.Split(rest, "\n") {
			if v, ok := strings.CutPrefix(line, f.field); ok {
				return fmt.Sprintf("Read the %s your hook %q sent: %s", f.what, name, short(v))
			}
		}
	}
	return fmt.Sprintf("Read what your hook %q sent.", name)
}

// short is text on one line, cut to fit a report's summary, ending as a
// sentence does.
func short(text string) string {
	s := strings.Join(strings.Fields(text), " ")
	if r := []rune(s); len(r) > 140 {
		return strings.TrimSpace(string(r[:139])) + "…"
	}
	if !strings.HasSuffix(s, ".") && !strings.HasSuffix(s, "?") && !strings.HasSuffix(s, "!") {
		s += "."
	}
	return s
}
