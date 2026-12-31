package bots

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/botconn"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider/semperbot/normalize"
)

// maxPauses is how many times one turn may pause for Anthropic's own tools.
const maxPauses = 10

// retries are the waits before the model is asked again, when it was only
// busy, slowed Semper down or could not be reached.
var retries = []time.Duration{5 * time.Second, 20 * time.Second, time.Minute}

// goOn takes a session as far as it goes now: it makes the calls that may be
// made, then asks the model, until the run ends or waits for the person.
func (rt *Runtime) goOn(ctx context.Context, id string) error {
	// After an error, see first that Semper can write again: a model's turn
	// that cannot be kept is paid for and lost.
	if n := rt.failed(id); n >= maxFails {
		return rt.edit(ctx, id, func(t *txn, s *session) error {
			return rt.finish(t, s, "Semper had to end the run", "Semper could not save what this run did, so it ended it. See that this computer has free disk space, then write to the bot to go on.", normalize.EndFailed)
		})
	} else if n > 0 {
		if err := rt.edit(ctx, id, func(*txn, *session) error { return nil }); err != nil {
			return err
		}
	}
	for ctx.Err() == nil {
		s, err := sessionOf(ctx, rt.st.r, id)
		if err != nil {
			return err
		}
		if s.State != working {
			return nil
		}
		b, err := botOf(ctx, rt.st.r, s.BotID)
		if err != nil {
			return err
		}
		if i := slices.IndexFunc(s.Calls, func(c call) bool { return c.State == callRunning }); i >= 0 {
			// It went out, and then Semper stopped or could not write down what
			// came back. It is never made again (DECISIONS 341).
			lost := s.Calls[i].ID
			err := rt.edit(ctx, id, func(t *txn, s *session) error {
				c := s.call(lost)
				if c.State != callRunning {
					return nil
				}
				return rt.unclear(t, *s, c, "Semper stopped, or could not save the answer, while this call ran.")
			})
			if err != nil {
				return err
			}
			continue
		}
		if i := next(s.Calls); i >= 0 {
			if err := rt.call(ctx, s, b, s.Calls[i]); err != nil {
				return err
			}
			continue
		}
		if s.asking() || (len(s.Calls) == 0 && len(s.Said) == 0) {
			// Looked at again inside the change: an answer may have come since.
			err := rt.edit(ctx, id, func(_ *txn, s *session) error {
				switch {
				case next(s.Calls) >= 0:
				case s.asking():
					s.State = waiting
				case len(s.Calls) == 0 && len(s.Said) == 0:
					s.State = idle
				}
				return nil
			})
			if err != nil {
				return err
			}
			continue
		}
		if err := rt.think(ctx, s, b); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// next is the first call that can go on, or -1.
func next(calls []call) int {
	for i, c := range calls {
		if c.State == callTodo || c.State == callApproved {
			return i
		}
	}
	return -1
}

// edit changes a session that is still open.
func (rt *Runtime) edit(ctx context.Context, id string, fn func(t *txn, s *session) error) error {
	return rt.change(ctx, func(t *txn) error {
		s, err := sessionOf(t.ctx, t.tx, id)
		if err != nil || s.State == idle {
			return err
		}
		if err := fn(t, &s); err != nil {
			return err
		}
		return t.saveSession(s)
	})
}

func (s *session) call(id string) *call {
	for i := range s.Calls {
		if s.Calls[i].ID == id {
			return &s.Calls[i]
		}
	}
	return &call{}
}

// fail ends a run that cannot go on, in words the person can act on.
func (rt *Runtime) fail(ctx context.Context, id, why string, also func(s *session)) error {
	return rt.edit(ctx, id, func(t *txn, s *session) error {
		s.State = idle
		if also != nil {
			also(s)
		}
		_, err := t.add(*s, normalize.Entry{Kind: normalize.KindNote, Text: why, End: normalize.EndFailed, Why: why})
		return err
	})
}

// ---------- the model ----------

func (rt *Runtime) think(ctx context.Context, s session, b Bot) error {
	if !rt.fits(s, b) {
		return rt.startAnew(ctx, s, b)
	}
	now := rt.o.Now()
	if s.Turns >= rt.o.MaxTurns {
		return rt.fail(ctx, s.ID, fmt.Sprintf("It took %d turns and was not done, so Semper stopped it. Write to it to let it go on.", s.Turns), nil)
	}
	used, err := usedOn(ctx, rt.st.r, b.ID, day(now.In(rt.o.Zone)))
	if err != nil {
		return err
	}
	if used >= b.DailyTokens {
		return rt.fail(ctx, s.ID, fmt.Sprintf("It reached its limit of %s tokens for today. It can go on tomorrow, or raise the limit in the bot's settings.", number(b.DailyTokens)), nil)
	}
	kept, err := messagesOf(ctx, rt.st.r, s.ID)
	if err != nil {
		return err
	}
	if had := filesIn(kept); len(had) > 0 && !rt.room(append(had, s.newFiles(had...)...)...) {
		return rt.startAnew(ctx, s, b) // the new files go, the old ones can be opened
	}
	if rested, err := rt.rested(ctx, rt.st.r, s); err != nil {
		return err
	} else if rested {
		return rt.startAnew(ctx, s, b) // an answer can take hours: it goes along, in words
	}
	notes := ""
	if len(s.Said) > 0 { // never in between a tool's result and what the model does with it
		if notes, s.MemorySeen, err = rt.notesFor(ctx, s, len(kept) > 0); err != nil {
			return err
		}
	}
	select {
	case rt.slots <- struct{}{}:
	case <-ctx.Done():
		return nil
	}
	defer func() { <-rt.slots }()
	if !rt.fits(s, b) {
		return nil // the person changed the model while it waited: looked at again from the start
	}
	rt.does(b.ID, s.ID, "Thinking")

	turn, tokens, chat, err := rt.ask(ctx, s, kept, notes)
	if err == nil && turn.Stop == askmodel.StopLength && s.Setup.Where == askmodel.Local {
		// A small model can think itself in circles. Here another go costs
		// nothing, and mostly works (DECISIONS 372).
		rt.o.Logger.Info("semper bots: the model was cut off, asking it once more", "session", s.ID, "model", s.Setup.Model)
		first := tokens
		turn, tokens, chat, err = rt.ask(ctx, s, kept, notes)
		tokens = tokens.Add(first)
	}
	if err != nil && tokens != (fact.Tokens{}) {
		// Turns that paused and then came to nothing were paid for too.
		if err := rt.change(ctx, func(t *txn) error { return t.use(b.ID, day(now.In(rt.o.Zone)), spent(tokens)) }); err != nil {
			rt.o.Logger.Warn("semper bots: could not count a turn", "session", s.ID, "err", err)
		}
	}
	if ctx.Err() != nil {
		return nil // stopped: whoever stopped it settles the run
	}
	if errors.Is(err, errTakenBack) {
		return nil // looked at again from the start
	}
	if err != nil {
		if i := slices.IndexFunc(s.Setup.Links, func(l link) bool { return l.Name == askmodel.RefusedTool(err) }); i >= 0 && len(kept) == 0 {
			rt.o.Logger.Warn("semper bots: the model refused a tool, going on without it", "session", s.ID, "tool", s.Setup.Links[i].Tool, "err", err)
			return rt.without(ctx, s.ID, s.Setup.Links[i])
		}
		if handled, failed := rt.noFile(ctx, s, b, kept, err); handled {
			rt.o.Logger.Warn("semper bots: the model could not be given a file", "session", s.ID, "err", err)
			return failed
		}
		if askmodel.KindOf(err) == askmodel.FailRequest && len(kept) > 0 && s.Setup.Where != askmodel.Local {
			// The kept conversation was refused: a new key's account cannot
			// read the old one's thinking, for one. The chat goes on in a
			// new conversation, once: that one has nothing kept to refuse.
			rt.o.Logger.Warn("semper bots: a kept conversation was refused, starting it anew", "session", s.ID, "err", err)
			return rt.startAnew(ctx, s, b)
		}
		rt.o.Logger.Warn("semper bots: the model did not answer", "session", s.ID, "err", err)
		return rt.fail(ctx, s.ID, rt.whyNot(s, err), nil)
	}
	return rt.took(ctx, s, b, len(kept), turn, tokens, chat, now)
}

func (rt *Runtime) whyNot(s session, err error) string {
	return whyNot(err, askmodel.Setup{Where: s.Setup.Where, Model: s.Setup.Model, BaseURL: rt.o.Models.Setup().BaseURL})
}

// spent is what counts toward a bot's daily limit. Not what is read again
// from the cache: that is a tenth of the price or less, and grows with every
// turn (DECISIONS 340).
func spent(t fact.Tokens) int64 { return t.Input + t.CacheWrite + t.Output }

// errTakenBack ends a turn after the person took back what it goes by: the web,
// while it paused, or the model, before it was asked.
var errTakenBack = errors.New("the web or the model was taken back")

// ask gives the model what it has not had yet, the bot's notes first, and
// gets its turn, trying again when it was only busy. A turn that pauses for Anthropic's own tools
// is asked to go on.
func (rt *Runtime) ask(ctx context.Context, s session, kept []json.RawMessage, notes string) (askmodel.Turn, fact.Tokens, askmodel.Keeper, error) {
	var none askmodel.Turn
	var tokens fact.Tokens
	chat := rt.heldChat(s.ID)
	if chat != nil && !sameChat(chat.Messages(), kept) {
		tokens = askmodel.Close(ctx, chat) // what it said last was not kept
		chat = nil
	}
	if chat == nil {
		m, err := rt.o.Models.OpenBot(ctx, s.Setup.Model)
		if err != nil {
			return none, tokens, nil, err
		}
		if m.Where() != s.Setup.Where {
			return none, tokens, nil, errTakenBack // changed since the last look
		}
		chat, err = m.Resume(askmodel.Resume{System: s.Setup.System, Tools: s.Setup.Tools, Web: s.Setup.Web, Messages: kept, Container: s.Container, Read: rt.read})
		if err != nil {
			return none, tokens, nil, err
		}
	}
	had := filesIn(kept) // no file goes twice
	before := len(had)
	if len(s.Calls) > 0 {
		results := make([]askmodel.Result, len(s.Calls))
		for i, c := range s.Calls {
			results[i] = askmodel.Result{CallID: c.ID, Content: c.Result, IsError: c.Failed, Files: modelFiles(c.Files, c.For)}
			had = append(had, results[i].Files...)
		}
		chat.Answer(results, false)
	}
	if len(s.Said) > 0 {
		var texts []string
		if notes != "" {
			texts = append(texts, notes)
		}
		var files []askmodel.File
		for _, w := range s.Said {
			text, fresh := w.told(had, before)
			texts, files, had = append(texts, text), append(files, fresh...), append(had, fresh...)
		}
		chat.Say(strings.Join(texts, "\n\n"), files...)
	}
	var searches []string
	for pauses := 0; ; pauses++ {
		turn, used, err := rt.turn(ctx, chat)
		tokens = tokens.Add(used)
		if err != nil {
			return none, tokens.Add(askmodel.Close(ctx, chat)), nil, err
		}
		searches = append(searches, turn.Searches...)
		if turn.Stop != askmodel.StopPause {
			turn.Searches = searches
			rt.hold(s.ID, chat)
			return turn, tokens, chat, nil
		}
		if pauses == maxPauses {
			return none, tokens, nil, &askmodel.Error{Kind: askmodel.FailTimedOut, Detail: "it paused too often"}
		}
		if b, err := botOf(ctx, rt.st.r, s.BotID); err != nil {
			return none, tokens, nil, err
		} else if !rt.fits(s, b) {
			return none, tokens, nil, errTakenBack
		}
	}
}

// hold keeps a chat whose Codex runs, for the next turn of the same work:
// it waits for what its calls return. Its worker ends it (letGo).
func (rt *Runtime) hold(id string, chat askmodel.Keeper) {
	if _, ok := chat.(askmodel.Holder); !ok {
		return
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.held[id] = chat
}

func (rt *Runtime) heldChat(id string) askmodel.Keeper {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	chat := rt.held[id]
	delete(rt.held, id)
	return chat
}

// sameChat reports whether a chat is where what was kept ends.
func sameChat(has, kept []json.RawMessage) bool {
	return slices.EqualFunc(has, kept, func(a, b json.RawMessage) bool { return bytes.Equal(a, b) })
}

// letGo ends a chat's Codex, and counts what it used that no turn told of.
func (rt *Runtime) letGo(ctx context.Context, id string, chat askmodel.Keeper) {
	used := askmodel.Close(ctx, chat)
	if used.Zero() {
		return
	}
	err := rt.change(context.WithoutCancel(ctx), func(t *txn) error {
		s, err := sessionOf(t.ctx, t.tx, id)
		if err != nil {
			return err
		}
		if err := t.use(s.BotID, day(rt.o.Now().In(rt.o.Zone)), spent(used)); err != nil || s.State == idle {
			return err
		}
		_, err = t.add(s, normalize.Entry{Kind: normalize.KindUsage, Tokens: &used})
		return err
	})
	if err != nil {
		rt.o.Logger.Warn("semper bots: could not count a turn", "session", id, "err", err)
	}
}

// turn is one turn of the model, and what it used, with the tries that came
// to nothing.
func (rt *Runtime) turn(ctx context.Context, chat askmodel.Keeper) (askmodel.Turn, fact.Tokens, error) {
	var used fact.Tokens
	for try := 0; ; try++ {
		tctx, cancel := context.WithTimeout(ctx, turnTimeout)
		turn, err := chat.Next(tctx, nil)
		cancel()
		used = used.Add(turn.Used)
		if err == nil || ctx.Err() != nil || try == len(retries) {
			return turn, used, err
		}
		switch askmodel.KindOf(err) {
		case askmodel.FailBusy, askmodel.FailRate, askmodel.FailDown:
		default:
			return turn, used, err
		}
		if err := rt.o.Sleep(ctx, retries[try]); err != nil {
			return turn, used, err
		}
	}
}

// without takes a connector's tool out of a conversation that has not begun:
// one that the model's host does not take would refuse every turn (DECISIONS 350).
func (rt *Runtime) without(ctx context.Context, id string, l link) error {
	return rt.edit(ctx, id, func(t *txn, s *session) error {
		model := map[string]string{askmodel.Anthropic: "Claude", askmodel.Codex: "Codex"}[s.Setup.Where]
		s.Setup.Tools = slices.DeleteFunc(s.Setup.Tools, func(x askmodel.Tool) bool { return x.Name == l.Name })
		s.Setup.Links = slices.DeleteFunc(s.Setup.Links, func(x link) bool { return x.Name == l.Name })
		if err := t.saveSetup(*s); err != nil {
			return err
		}
		_, err := t.add(*s, normalize.Entry{Kind: normalize.KindNote, Text: model + " does not take " + l.Label + ", so this chat goes on without that tool."})
		return err
	})
}

func (rt *Runtime) startAnew(ctx context.Context, s session, b Bot) error {
	set, err := rt.begin(ctx, b)
	if err != nil {
		return rt.fail(ctx, s.ID, err.Error(), nil)
	}
	var id string
	err = rt.edit(ctx, s.ID, func(t *txn, old *session) error {
		fresh, err := rt.anew(t, *old, b, set)
		if err != nil {
			return err
		}
		fresh.State, fresh.Turns, id = working, old.Turns, fresh.ID
		old.State, old.Calls, old.Said = idle, nil, nil
		return t.saveSession(fresh)
	})
	if err == nil && id != "" {
		rt.kick(id)
	}
	return err
}

// took records one turn: what the model said, the tools it wants, what it
// used, and the conversation as it is now.
func (rt *Runtime) took(ctx context.Context, was session, b Bot, kept int, turn askmodel.Turn, tokens fact.Tokens, chat askmodel.Keeper, began time.Time) error {
	return rt.edit(ctx, was.ID, func(t *txn, s *session) error {
		if err := t.use(b.ID, day(began.In(rt.o.Zone)), spent(tokens)); err != nil {
			return err
		}
		// Codex says what a turn with a call used once the call returned: with
		// the next turn, or when it ends (letGo).
		if !tokens.Zero() || s.Setup.Where != askmodel.Codex {
			if _, err := t.add(*s, normalize.Entry{Kind: normalize.KindUsage, Tokens: &tokens}); err != nil {
				return err
			}
		}
		s.Turns++
		switch turn.Stop {
		case askmodel.StopRefusal:
			// What it refused is left out, so the chat can go on.
			s.Said = s.Said[len(was.Said):]
			return rt.failNow(t, s, "The model declined to go on with this. Say it another way, or start a new chat.")
		case askmodel.StopLength:
			return rt.failNow(t, s, "The model's answer was too long and was cut off, so Semper stopped the run. Ask for less at once.")
		case askmodel.StopEnd, askmodel.StopTools:
		default:
			return rt.failNow(t, s, "The model stopped in a way Semper does not know. Write to the bot to try again.")
		}

		if err := t.keep(s.ID, kept, chat.Messages()[kept:]); err != nil {
			return err
		}
		s.Container, s.MemorySeen = chat.Container(), was.MemorySeen
		s.Said = s.Said[len(was.Said):]
		s.Calls = nil
		var steps []normalize.Step
		for i, q := range turn.Searches {
			id := fmt.Sprintf("web-%d-%d", s.Turns, i+1)
			steps = append(steps, normalize.Step{Tool: "Web", Target: q, CallID: id}, normalize.Step{Tool: "Web", CallID: id, Result: true})
		}
		asked := settledAsk(was)
		for _, c := range turn.Calls {
			k := call{ID: c.ID, Name: c.Name, Input: c.Input, Bad: c.Bad, State: callTodo}
			if in, ok := tidy(c.Input); ok && !c.Bad {
				k.Input = in
			} else {
				k.Bad = true
				k.Input, _ = json.Marshal(string(c.Input))
			}
			if told := justAnswered(asked, k); told != "" {
				k.done(told, false)
				k.Told = true
			}
			if k.Name == toolSuggest || k.Name == toolRemember {
				k.Asked = asked
			}
			s.Calls = append(s.Calls, k)
			if c.Name != toolAsk && c.Name != toolSuggest && c.Name != toolRemember {
				steps = append(steps, normalize.Step{Tool: rt.toolLabel(*s, c.Name), Target: fact.StepTarget(k.Input), CallID: c.ID})
			}
		}
		e := normalize.Entry{Kind: normalize.KindMessage, From: normalize.FromBot, Text: strings.TrimSpace(turn.Text), Steps: steps}
		// The person may have written while it thought: then it goes on.
		over := turn.Stop == askmodel.StopEnd && len(s.Said) == 0
		if over && !slices.ContainsFunc(was.Said, func(w word) bool { return w.Kind == wordAgain }) { // once
			say := again(e.Text, s.Setup.Tools)
			if say == "" {
				var err error
				if say, err = unnoted(t, was, e.Text); err != nil {
					return err
				}
			}
			if say != "" {
				s.Said, over, e.Text = append(s.Said, word{Kind: wordAgain, Text: say}), false, ""
			}
		}
		if over {
			s.State, e.End = idle, normalize.EndDone
		}
		if e.Text == "" {
			switch {
			case over:
				e.Kind, e.From, e.Text = normalize.KindNote, "", "It finished and wrote nothing."
			case len(steps) > 0:
				e.Kind, e.From = normalize.KindStep, ""
			default:
				return nil
			}
		}
		_, err := t.add(*s, e)
		return err
	})
}

// settledAsk is the question the person settled last, when nothing was done
// since: they wrote nothing more, and the bot only suggested tasks or changed
// its notes.
func settledAsk(was session) *call {
	if len(was.Said) > 0 {
		return nil
	}
	var asked, before *call
	for i := range was.Calls {
		switch c := &was.Calls[i]; {
		case c.Name == toolSuggest || c.Name == toolRemember:
			before = c.Asked
		case c.Name == toolAsk && c.Told && asked == nil:
			asked = c
		default:
			return nil
		}
	}
	if asked == nil {
		return before
	}
	return asked
}

// justAnswered is what a bot is told when it asks again what the person has
// just settled; else "". Small models do that now and then (DECISIONS 369).
// Only once: an ask that was answered this way has no entry, so the next one
// goes to the person.
func justAnswered(asked *call, k call) string {
	if asked == nil || asked.Entry == "" || k.Bad || k.Name != toolAsk {
		return ""
	}
	before, _ := question(asked.Input)
	now, _ := question(k.Input)
	if now.Title == "" || now.Title != before.Title || !slices.Equal(now.Options, before.Options) {
		return ""
	}
	return "You just asked this. " + asked.Result + "\n\nThat still holds: go on with the job, and do not ask it again."
}

func (rt *Runtime) failNow(t *txn, s *session, why string) error {
	s.State = idle
	_, err := t.add(*s, normalize.Entry{Kind: normalize.KindNote, Text: why, End: normalize.EndFailed, Why: why})
	return err
}

// ---------- the tools ----------

// toolLabel is a tool as the person reads it in a run's steps.
func (rt *Runtime) toolLabel(s session, name string) string {
	for _, l := range s.Setup.Links {
		if l.Name == name {
			return l.Label
		}
	}
	return "Semper: " + plainName(name)
}

// call takes one call as far as it goes: it runs, or opens an ask.
func (rt *Runtime) call(ctx context.Context, s session, b Bot, c call) error {
	refuse := func(why string) error { return rt.returned(ctx, s, c.ID, why, true, false) }
	if c.Bad {
		raw, _ := json.Marshal(map[string]json.RawMessage{"INVALID_JSON": c.Input})
		return refuse(string(raw))
	}
	switch c.Name {
	case toolAsk:
		q, why := question(c.Input)
		if why != "" {
			return refuse(why)
		}
		return rt.open(ctx, s, c.ID, q)
	case toolSuggest:
		list := tasks(c.Input)
		if len(list) == 0 {
			return refuse("Give at least one task with a title.")
		}
		return rt.edit(ctx, s.ID, func(t *txn, s *session) error {
			if _, err := t.add(*s, normalize.Entry{Kind: normalize.KindSuggest, Tasks: list}); err != nil {
				return err
			}
			s.call(c.ID).done("The person sees them in Semper.", false)
			return nil
		})
	}
	switch c.Name {
	case toolRemember:
		return rt.remember(ctx, s, c)
	case toolOpen:
		return rt.openFile(ctx, s, c)
	}
	if l := rt.look(s); l != nil && l.Has(c.Name) {
		if !b.SeesBots {
			return refuse("The person no longer lets you see their other bots.")
		}
		rt.does(b.ID, s.ID, "Reading what the other bots did")
		r := l.Call(ctx, askmodel.Call{ID: c.ID, Name: c.Name, Input: c.Input}, rt.o.Now())
		if ctx.Err() != nil {
			return nil
		}
		return rt.returned(ctx, s, c.ID, r.Content, r.IsError, true)
	}
	return rt.connector(ctx, s, b, c)
}

// look is the session's view of the other bots, when it began with one. Its
// refs are numbered on from the conversation's length, so after a restart a
// new ref is never an old one.
func (rt *Runtime) look(s session) *askmodel.Lookups {
	if rt.o.Read == nil {
		return nil
	}
	has := false
	for _, t := range s.Setup.Tools {
		has = has || t.Name == "list_agents"
	}
	if !has {
		return nil
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	l := rt.lookups[s.ID]
	if l == nil {
		l = askmodel.NewLookups(rt.o.Read, rt.o.Zone, int(rt.o.Now().Unix()%1_000_000)*100)
		rt.lookups[s.ID] = l
	}
	return l
}

// connector runs a connector's tool, or asks the person first. The state it
// goes by is the one now, not the one when the chat began: a connector taken
// from the bot, or set to always ask, is so from the next call on.
func (rt *Runtime) connector(ctx context.Context, s session, b Bot, c call) error {
	refuse := func(why string) error { return rt.returned(ctx, s, c.ID, why, true, true) }
	var l link
	for _, x := range s.Setup.Links {
		if x.Name == c.Name {
			l = x
		}
	}
	if l.Name == "" {
		return refuse("You have no tool with this name.")
	}
	conns, err := rt.o.Connectors.Get(ctx, []string{l.Connector})
	if err != nil {
		return err
	}
	if len(conns) == 0 || !b.uses(l.Connector) {
		return refuse("The person took this connector away, so the call was not made.")
	}
	con := conns[0]
	var tool *botconn.Tool
	for i := range con.Tools {
		if con.Tools[i].Name == l.Tool {
			tool = &con.Tools[i]
		}
	}
	if tool == nil {
		return refuse(con.Name + " no longer has this tool, so the call was not made.")
	}
	reads := tool.Reads && !con.AskAll
	if !reads && c.State != callApproved {
		switch {
		case len(c.Input) > maxInput:
			return refuse("This call is too long for the person to read before they approve it. Send less at once.")
		case hiddenIn(c.Input):
			return refuse("This call holds characters nobody can see, so the person could not approve what it sends. Write it again without them.")
		}
		return rt.open(ctx, s, c.ID, normalize.Ask{Kind: normalize.AskPermission,
			Title: fmt.Sprintf("Use “%s” in %s?", plainName(tool.Name), con.Name), Fields: fields(c.Input)})
	}
	if !reads {
		// On record before it goes out: if Semper stops now, nobody makes
		// this call again (DECISIONS 341).
		gone := false
		err := rt.edit(ctx, s.ID, func(_ *txn, s *session) error {
			k := s.call(c.ID)
			gone = k.State == callApproved
			if gone {
				k.State = callRunning
			}
			return nil
		})
		if err != nil || !gone {
			return err
		}
	}
	rt.does(b.ID, s.ID, "Using "+label(con, tool.Name))
	cctx, cancel := context.WithTimeout(ctx, callTimeout)
	res, err := rt.o.Connectors.Call(cctx, con.ID, tool.Name, c.Input)
	cancel()
	switch {
	case ctx.Err() != nil:
		return nil // stopped: whoever stopped it settles the call
	case err == nil:
		text := res.Text
		if text == "" {
			text = "It answered with nothing."
		}
		if r := []rune(text); len(r) > maxToolResult {
			text = string(r[:maxToolResult]) + fmt.Sprintf("\n[Semper cut this answer: %s more characters. Ask for less at once.]", number(int64(len(r)-maxToolResult)))
		}
		return rt.returned(ctx, s, c.ID, text, res.IsError, true)
	case errors.Is(err, botconn.ErrNotSent), errors.Is(err, botconn.ErrNotFound):
		return refuse(fmt.Sprintf("The call was not made: %s", why(err, con)))
	case reads:
		return refuse(con.Name + " did not answer. Try again, or go on without it.")
	}
	rt.o.Logger.Warn("semper bots: a call's outcome is unknown", "session", s.ID, "connector", con.ID, "tool", tool.Name)
	return refuse(con.Name + " did not say if this went through. It may have. Check before you make it again.")
}

func why(err error, con botconn.Connector) string {
	if con.Why != "" {
		return con.Why
	}
	if s := strings.TrimPrefix(err.Error(), botconn.ErrNotSent.Error()+": "); s != botconn.ErrNotSent.Error() {
		return s
	}
	return con.Name + " refused it. The person can look at the connector in Settings."
}

func hiddenIn(input json.RawMessage) bool {
	v, ok := decode(input)
	if !ok {
		return true
	}
	var look func(v any) bool
	look = func(v any) bool {
		switch v := v.(type) {
		case string:
			return fact.Hidden(v)
		case []any:
			for _, x := range v {
				if look(x) {
					return true
				}
			}
		case map[string]any:
			for k, x := range v {
				if fact.Hidden(k) || look(x) {
					return true
				}
			}
		}
		return false
	}
	return look(v)
}

// open asks the person, and waits.
func (rt *Runtime) open(ctx context.Context, s session, callID string, q normalize.Ask) error {
	return rt.edit(ctx, s.ID, func(t *txn, s *session) error {
		c := s.call(callID)
		if c.State != callTodo {
			return nil
		}
		id, err := t.add(*s, normalize.Entry{Kind: normalize.KindAsk, Ask: &q})
		c.State, c.Entry = callAsking, id
		return err
	})
}

// returned records a call's result. step: it shows in the run's steps.
func (rt *Runtime) returned(ctx context.Context, s session, callID, result string, failed, step bool) error {
	return rt.edit(ctx, s.ID, func(t *txn, s *session) error {
		c := s.call(callID)
		if c.State == callDone {
			return nil // the person stopped it in between
		}
		c.done(result, failed)
		if !step {
			return nil
		}
		_, err := t.add(*s, normalize.Entry{Kind: normalize.KindStep,
			Steps: []normalize.Step{{Tool: rt.toolLabel(*s, c.Name), CallID: callID, Result: true, Failed: failed}}})
		return err
	})
}
