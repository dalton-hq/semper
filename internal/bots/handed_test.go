package bots

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/askmodel/askmock"
)

// Which model gets a file (DECISIONS 382, 393): the kind it was sent to. A
// file for a model on this computer never reaches Anthropic, whatever the
// person switches and when.

var claude = askmodel.Setup{Where: askmodel.Anthropic, Model: askmodel.ModelSonnet}

// here is a model on this computer that sees, and what it was sent.
type here struct {
	askmodel.Setup
	mu   sync.Mutex
	down bool
	got  []string
}

func newHere(t *testing.T) *here {
	h := &here{}
	h.Setup = askmodel.Setup{Where: askmodel.Local, Model: "small:4b", BaseURL: localServer(t, `,"vision"`, func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.got = append(h.got, string(b)); h.down {
			http.Error(w, "loading", http.StatusInternalServerError)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Read here."},"finish_reason":"stop"}],"usage":{"prompt_tokens":9,"completion_tokens":3}}`)
	})}
	return h
}

func (h *here) fail(down bool) { h.mu.Lock(); h.down = down; h.mu.Unlock() }

func (h *here) sent() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(h.got, "\n")
}

// toClaude is everything Anthropic was sent.
func (r *rig) toClaude() string {
	var b strings.Builder
	for _, req := range r.srv.Requests() {
		j, _ := json.Marshal(req["messages"])
		b.Write(j)
	}
	return b.String()
}

// noFileAtClaude fails when a picture or a document went to Anthropic.
func (r *rig) noFileAtClaude() {
	r.Helper()
	if got := r.toClaude(); strings.Contains(got, `"type":"image"`) || strings.Contains(got, `"type":"document"`) || strings.Contains(got, pixel[:40]) {
		r.Errorf("Anthropic got a file that was sent to the model on this computer: %.400s", got)
	}
}

// What a run could not hand to the model goes on in the next one. The file of
// a message to the model on this computer does not, once that is Claude.
func TestAScheduledRunAfterASwitchLeavesALocalFileHere(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "All quiet."}, askmock.Turn{Text: "Still quiet."})
	small := newHere(t)
	small.fail(true)
	r.daily()
	r.clock.add(time.Hour)
	r.tick()
	r.models.setup = small.Setup
	r.sends(jobChat, "Private, what is it?", r.keep("passport.png", png(7)))
	r.models.setup = claude
	r.clock.add(24 * time.Hour)
	r.tick()
	r.noFileAtClaude()
	if h := r.heard(); !strings.Contains(h, "Private, what is it?") || !strings.Contains(h, `You do not have \"passport.png\"`) {
		t.Errorf("the next run heard %s", h)
	}
}

// The other way: Claude reads a PDF, a model on this computer would get its
// raw bytes among the words.
func TestAScheduledRunAfterASwitchGivesALocalModelNoPDF(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "All quiet."})
	small := newHere(t)
	r.daily()
	r.clock.add(time.Hour)
	r.tick()
	r.srv.Fail(500, `{"type":"error","error":{"type":"api_error","message":"no"}}`)
	r.sends(jobChat, "Read this", r.keep("bill.pdf", []byte("%PDF-1.7 raw bytes here")))
	r.models.setup = small.Setup
	r.clock.add(24 * time.Hour)
	r.tick()
	if got := small.sent(); !strings.Contains(got, "Read this") || strings.Contains(got, "raw bytes here") || !strings.Contains(got, "You do not have") {
		t.Errorf("the model on this computer got %s", got)
	}
}

// With no model at all, what waits is kept as it is for the one that comes.
func TestAScheduledRunWithNoModelKeepsTheFile(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "All quiet."}, askmock.Turn{Text: "A bill."})
	r.daily()
	r.clock.add(time.Hour)
	r.tick()
	r.srv.Fail(500, `{"type":"error","error":{"type":"api_error","message":"no"}}`)
	r.sends(jobChat, "Read this", r.keep("shot.png", png(3)))
	r.models.setup = askmodel.Setup{}
	r.clock.add(24 * time.Hour)
	r.tick()
	r.models.setup = claude
	r.srv.Fail(0, "")
	n := len(r.srv.Requests())
	r.sends(jobChat, "And now?")
	if got := r.kinds(n); got != "user: image text" {
		t.Errorf("sent %s", got)
	}
}

// fill takes every place to think, until free gives them back.
func (r *rig) fill() (free func()) {
	slots := r.rt.slots
	for range MaxThinking {
		slots <- struct{}{}
	}
	return func() {
		for range MaxThinking {
			<-slots
		}
	}
}

// waitsForASlot is when a bot has read what it sends, and only waits.
func (r *rig) waitsForASlot() {
	r.Helper()
	r.wait(r.rt.Working)
	time.Sleep(200 * time.Millisecond)
}

// A bot that waits for its turn to think looks again at which model it is.
func TestASwitchWhileABotWaitsToThink(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "I cannot see it."})
	small := newHere(t)
	r.models.setup = small.Setup
	free := r.fill()
	if err := r.rt.Say(context.Background(), r.bot.ID, "", "Private, what is it?", "", "n1", r.keep("passport.png", png(7))); err != nil {
		t.Fatal(err)
	}
	r.waitsForASlot()
	r.models.set(claude)
	free()
	r.settle()
	r.noFileAtClaude()
	if len(r.srv.Requests()) != 1 || !strings.Contains(r.heard(), `You do not have \"passport.png\"`) {
		t.Errorf("Claude heard %s", r.toClaude())
	}
}

// The switch can come after the last look, while the key is read. Then the
// model that opens is not the one the conversation is with.
func TestASwitchWhileTheModelOpens(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "I cannot see it."})
	small := newHere(t)
	r.models.setup = small.Setup
	r.models.opening = func() { r.models.set(claude) }
	r.sends("", "Private, what is it?", r.keep("passport.png", png(7)))
	r.noFileAtClaude()
	if len(r.srv.Requests()) != 1 || !strings.Contains(r.heard(), `You do not have \"passport.png\"`) {
		t.Errorf("Claude heard %s", r.toClaude())
	}
}

// There and back: the file was sent while the model on this computer was on,
// in a chat that Claude still has. Both looks at the model find Claude.
func TestAFileSentHereWhileClaudesChatWaits(t *testing.T) {
	t.Parallel()
	two := askmock.Turn{Calls: []askmock.Call{{ID: "toolu_1", Name: "tracker__create_issue", Input: `{"title":"a"}`}, {ID: "toolu_2", Name: "tracker__create_issue", Input: `{"title":"b"}`}}}
	r := newRig(t, two, askmock.Turn{Text: "I cannot see it."})
	small := newHere(t)
	r.sends("", "Go")
	r.models.setup = small.Setup
	if err := r.rt.Say(context.Background(), r.bot.ID, "", "No. Private, what is it?", r.ask().ID, "n2", r.keep("passport.png", png(7))); err != nil {
		t.Fatal(err)
	}
	r.settle()
	r.models.setup = claude
	r.answer(r.ask(), "approve")
	r.noFileAtClaude()
	if h := r.heard(); !strings.Contains(h, "Private, what is it?") || !strings.Contains(h, "passport.png was sent to another model") {
		t.Errorf("Claude heard %s", h)
	}
}

// Every other way a run goes on after the switch: stopped and written to
// again, cut off by a restart, and with a file open_file opened here.
func TestALocalFileStaysHereHoweverTheRunGoesOn(t *testing.T) {
	t.Parallel()
	for name, on := range map[string]func(r *rig, chat string, free func()){
		"stopped, and written to again": func(r *rig, chat string, free func()) {
			if _, err := r.rt.Stop(context.Background(), r.bot.ID); err != nil {
				r.Fatal(err)
			}
			free()
			r.models.set(claude)
			r.sends(chat, "Try again")
		},
		"cut off, and started again": func(r *rig, _ string, free func()) {
			r.halt()
			free()
			r.models.set(claude)
			r.start()
		},
		"with a file it opened again": func(r *rig, chat string, free func()) {
			r.halt()
			free()
			s, _, err := latest(context.Background(), r.db.Reader(), r.bot.ID, chat)
			if err != nil {
				r.Fatal(err)
			}
			s.Calls = []call{{ID: "c1", Name: toolOpen, Input: json.RawMessage(`{"name":"passport.png"}`), State: callDone, Result: "This is it.", Files: s.Said[0].Files, For: askmodel.Local}}
			if err := r.rt.change(context.Background(), func(t *txn) error { return t.saveSession(s) }); err != nil {
				r.Fatal(err)
			}
			r.models.set(claude)
			r.start()
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, askmock.Turn{Text: "I cannot see it."})
			r.models.setup = newHere(t).Setup
			free := r.fill()
			if err := r.rt.Say(context.Background(), r.bot.ID, "", "Private, what is it?", "", "n1", r.keep("passport.png", png(7))); err != nil {
				t.Fatal(err)
			}
			r.waitsForASlot()
			on(r, r.chat(), free)
			r.settle()
			r.noFileAtClaude()
			if !strings.Contains(r.toClaude(), "Private, what is it?") {
				t.Errorf("Claude heard %s", r.toClaude())
			}
		})
	}
}
