package bots

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/semperbot/normalize"
	"github.com/dalton-hq/semper/internal/secrets"
)

const (
	tickEvery = 20 * time.Second
	// turnTimeout bounds one model turn: a hard one thinks for minutes.
	turnTimeout = 10 * time.Minute
	callTimeout = 3 * time.Minute
	lateAfter   = 10 * time.Minute
	// maxKept is how large a conversation grows before its chat goes on in a
	// new one that starts from the last messages, in bytes. With Codex less:
	// each time a chat goes on, OpenAI reads all of it anew (DECISIONS 397).
	maxKept      = 1_500_000
	maxKeptCodex = 400_000
	// maxFails is how often a run that ends on an error of Semper's own, such
	// as a full disk, is tried again before it ends for good.
	maxFails = 3
)

// Options configures a Runtime.
type Options struct {
	Writer, Reader *sql.DB
	Models         Models
	Connectors     Connectors      // nil: none
	Read           askmodel.Reader // for the bots that may see the others; nil: none may
	Files          Files           // what the person attached; nil: none
	// Zone is this computer's, for the days and the times a bot is told.
	Zone   *time.Location
	Now    func() time.Time
	Sleep  func(ctx context.Context, d time.Duration) error
	NewID  func() string
	Logger *slog.Logger
	// Registry holds the secrets Semper knows, to keep them out of the bots'
	// notes. nil: by their look only.
	Registry *secrets.Registry
	// MaxTurns overrides the cap (tests).
	MaxTurns int
}

// Runtime runs the bots.
type Runtime struct {
	o     Options
	st    *store
	slots chan struct{} // one per bot that thinks now

	mu      sync.Mutex
	ctx     context.Context // Run's: nil until it runs
	workers map[string]*worker
	doing   map[string]string // what a session does now, in words
	lookups map[string]*askmodel.Lookups
	held    map[string]askmodel.Keeper // chats whose Codex waits for what Semper's tools return
	fails   map[string]int             // how often a session's worker ended on an error, in a row
	seen    seen                       // if the model on this computer sees images
	hear    []func(botID string)
	wg      sync.WaitGroup
}

// worker goes on with one session. again: something came while it worked.
type worker struct {
	cancel context.CancelFunc
	done   chan struct{}
	again  bool
}

// New returns a Runtime. Nothing runs until Run.
func New(o Options) *Runtime {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Zone == nil {
		o.Zone = time.Local
	}
	if o.Connectors == nil {
		o.Connectors = noConnectors{}
	}
	if o.Files == nil {
		o.Files = noFiles{}
	}
	if o.NewID == nil {
		o.NewID = NewID
	}
	if o.Sleep == nil {
		o.Sleep = sleep
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.MaxTurns <= 0 {
		o.MaxTurns = MaxTurns
	}
	return &Runtime{o: o, st: &store{w: o.Writer, r: calm{o.Reader}, now: o.Now}, slots: make(chan struct{}, MaxThinking),
		workers: map[string]*worker{}, doing: map[string]string{}, lookups: map[string]*askmodel.Lookups{}, held: map[string]askmodel.Keeper{}, fails: map[string]int{}}
}

// NewID is a random id for a bot, a chat or a session.
func NewID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:4])
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// OnChange adds what hears that a bot said or did something, or changed.
func (rt *Runtime) OnChange(f func(botID string)) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.hear = append(rt.hear, f)
}

func (rt *Runtime) tell(bots map[string]bool) {
	rt.mu.Lock()
	hear := rt.hear
	rt.mu.Unlock()
	for id := range bots {
		for _, f := range hear {
			f(id)
		}
	}
}

// change writes and then says who changed.
func (rt *Runtime) change(ctx context.Context, fn func(t *txn) error) error {
	changed, err := rt.st.change(ctx, fn)
	if err != nil {
		return err
	}
	rt.tell(changed)
	return nil
}

// Run goes on with what was open when Semper stopped, starts scheduled runs
// when they are due, and runs until ctx ends.
func (rt *Runtime) Run(ctx context.Context) {
	rt.mu.Lock()
	rt.ctx = ctx
	rt.mu.Unlock()
	defer rt.wg.Wait()
	for {
		if err := rt.Tick(ctx); err != nil && ctx.Err() == nil {
			rt.o.Logger.Warn("semper bots: could not look at the schedules", "err", err)
		}
		if sleep(ctx, tickEvery) != nil {
			return
		}
	}
}

// pickUp goes on with every open run nobody works on: those that were open
// when Semper stopped, and one whose worker ended on an error.
func (rt *Runtime) pickUp(ctx context.Context) error {
	open, err := openSessions(ctx, rt.st.r, working, "")
	if err != nil {
		return err
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	for _, s := range open {
		if rt.workers[s.ID] == nil {
			rt.startLocked(s.ID)
		}
	}
	return nil
}

func (rt *Runtime) failed(id string) int {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.fails[id]
}

// unclear settles a call nobody knows the outcome of.
func (rt *Runtime) unclear(t *txn, s session, c *call, why string) error {
	c.done(why+" It may have gone through or not. Check before you make it again.", true)
	_, err := t.add(s, normalize.Entry{Kind: normalize.KindStep, Steps: []normalize.Step{{Tool: rt.toolLabel(s, c.Name), CallID: c.ID, Result: true, Failed: true}}})
	return err
}

// kick makes sure a worker goes on with a session.
func (rt *Runtime) kick(id string) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.startLocked(id)
}

func (rt *Runtime) startLocked(id string) {
	if rt.ctx == nil || rt.ctx.Err() != nil {
		return // Run picks up every open session
	}
	if w := rt.workers[id]; w != nil {
		w.again = true
		return
	}
	ctx, cancel := context.WithCancel(rt.ctx)
	w := &worker{cancel: cancel, done: make(chan struct{})}
	rt.workers[id] = w
	rt.wg.Add(1)
	go func() {
		defer rt.wg.Done()
		defer cancel()
		for {
			err := rt.goOn(ctx, id)
			if err != nil && ctx.Err() == nil {
				rt.o.Logger.Error("semper bots: a run stopped on an error", "session", id, "err", err)
			}
			rt.mu.Lock()
			if err == nil {
				delete(rt.fails, id)
			} else if ctx.Err() == nil {
				rt.fails[id]++ // the next Tick tries it again
			}
			if w.again && ctx.Err() == nil {
				w.again = false
				rt.mu.Unlock()
				continue
			}
			if chat := rt.held[id]; chat != nil {
				// Nothing runs while a bot waits or rests: a Codex ends here, and
				// the worker is done once it is gone.
				delete(rt.held, id)
				delete(rt.doing, id)
				rt.mu.Unlock()
				rt.letGo(ctx, id, chat)
				rt.mu.Lock()
				if w.again && ctx.Err() == nil { // answered in the meantime
					w.again = false
					rt.mu.Unlock()
					continue
				}
			}
			delete(rt.workers, id)
			delete(rt.doing, id)
			delete(rt.lookups, id)
			close(w.done)
			if w.again { // stopped, and written to since
				rt.startLocked(id)
			}
			rt.mu.Unlock()
			return
		}
	}()
}

// Working reports whether anything runs now (tests).
func (rt *Runtime) Working() bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return len(rt.workers) > 0
}

func (rt *Runtime) does(botID, sessionID, what string) {
	rt.mu.Lock()
	rt.doing[sessionID] = what
	rt.mu.Unlock()
	rt.tell(map[string]bool{botID: true})
}

// ---------- what the person does ----------

// noModel is what a bot says when there is nothing to think with.
const noModel = provider.Refused("Your bots have no model to think with. Set one up in Settings, Ask Semper: the Codex on this computer, your Anthropic key, or a model that runs here.")

// begin is the setup of a conversation that starts now.
func (rt *Runtime) begin(ctx context.Context, b Bot) (setup, error) {
	m := rt.o.Models.Setup()
	if !m.On() {
		return setup{}, noModel
	}
	conns, err := rt.o.Connectors.Get(ctx, b.Connectors)
	if err != nil {
		return setup{}, fmt.Errorf("read the bot's connectors: %w", err)
	}
	s := setup{Where: m.Where, Model: m.Model, System: instructions(b, conns), Tools: ownTools(), takes: rt.Takes()}
	if m.Where == askmodel.Anthropic {
		s.Model, s.Web = b.Model, b.Web
		if !knownModel(s.Model) {
			s.Model = askmodel.BotModels()[0].ID
		}
	}
	if b.SeesBots && rt.o.Read != nil {
		s.Tools = append(s.Tools, askmodel.LookupTools()...)
	}
	taken := map[string]bool{}
	for _, c := range conns {
		for _, tool := range c.Tools {
			name := toolName(c, tool.Name)
			if taken[name] {
				name = "t_" + shortHash(c.ID+"\x00"+tool.Name) // two connectors with one name
			}
			taken[name] = true
			s.Tools = append(s.Tools, askmodel.Tool{Name: name, Description: tool.Description, Schema: tool.Schema})
			s.Links = append(s.Links, link{Name: name, Connector: c.ID, Tool: tool.Name, Label: label(c, tool.Name)})
		}
	}
	return s, nil
}

// goesOn reports whether a conversation can go on as it began. It cannot
// with another kind of model, and does not once the person took back
// something it began with that Semper cannot refuse call by call: the web,
// which runs at Anthropic. It does not when it has files and was left for so
// long that going on would cost as much as all of it again (files.go), nor
// when it began before bots had notes: anew it gets them.
func (rt *Runtime) goesOn(ctx context.Context, q queryer, s session, b Bot) (bool, error) {
	if !rt.fits(s, b) || !s.Setup.has(toolRemember) {
		return false, nil
	}
	var size int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(SUM(LENGTH(body)), 0) FROM semper_bot_messages WHERE session_id = ?`, s.ID).Scan(&size)
	most := int64(maxKept)
	if s.Setup.Where == askmodel.Codex {
		most = maxKeptCodex
	}
	if err != nil || size > most {
		return false, err
	}
	rested, err := rt.rested(ctx, q, s)
	return !rested, err
}

// fits is goesOn without the length, which a run that is open may outgrow.
func (rt *Runtime) fits(s session, b Bot) bool {
	m := rt.o.Models.Setup()
	if !m.On() {
		return true // nothing to begin anew with: the turn says so
	}
	return s.Setup.Where == m.Where && (m.Where == askmodel.Anthropic || s.Setup.Model == m.Model) && (!s.Setup.Web || b.Web)
}

// Say gives a bot the person's words. chatID is the chat they are for; with
// none, the chat of the message they answer, else a new one. The same nonce
// is taken once. files are what they attached: with some, words are not needed.
func (rt *Runtime) Say(ctx context.Context, botID, chatID, text, replyTo, nonce string, files ...fact.Attachment) error {
	text = strings.TrimSpace(text)
	if text == "" && len(files) == 0 {
		return provider.Refused("Write something first.")
	}
	b, err := botOf(ctx, rt.st.r, botID)
	if err != nil {
		return err
	}
	if b.Archived {
		return errArchived
	}
	if text == DoJob && chatID == "" && replyTo == "" && len(files) == 0 {
		return rt.fire(ctx, b, rt.o.Now(), byHand{click: true, said: text, nonce: nonce})
	}
	set, err := rt.begin(ctx, b)
	if err != nil {
		return err
	}
	if files, err = rt.taken(files, set.takes); err != nil {
		return err
	}
	shown, sentTo := text, ""
	if len(files) > 0 {
		sentTo = set.Where
		if text == "" {
			shown = listed(files)
		}
	}
	var id string
	err = rt.change(ctx, func(t *txn) error {
		if dup, err := hasNonce(t.ctx, t.tx, nonce); err != nil || dup {
			return err
		}
		if b, err := botOf(t.ctx, t.tx, botID); err != nil {
			return err
		} else if b.Archived {
			return errArchived // put away since
		}
		quoted := ""
		if replyTo != "" {
			e, ok, err := entryOf(t.ctx, t.tx, botID, replyTo)
			if err != nil {
				return err
			}
			if ok {
				quoted = e.Text
				if e.Ask != nil {
					quoted = e.Ask.Title
				}
				if chatID == "" {
					chatID = e.Chat.ID
				}
			}
		}
		s, ok, err := session{}, false, error(nil)
		if chatID != "" {
			if s, ok, err = latest(t.ctx, t.tx, botID, chatID); err != nil {
				return err
			}
			if !ok {
				return provider.Refused("The bot has no such chat. Write to it on its own page to start a new one.")
			}
		}
		switch {
		case !ok:
			s = rt.session(t, b, set, chatIDOf(nonce, rt.o.NewID), chatTitle(shown), false)
			if err := t.newSession(s); err != nil {
				return err
			}
		case s.State == idle:
			goes, err := rt.goesOn(t.ctx, t.tx, s, b)
			if err != nil {
				return err
			}
			if !goes {
				if s, err = rt.anew(t, s, b, set); err != nil {
					return err
				}
			}
		}
		if _, err := t.add(s, normalize.Entry{Kind: normalize.KindMessage, From: normalize.FromPerson, Text: text, Files: files, ReadBy: sentTo, Nonce: nonce, ReplyTo: replyTo}); err != nil {
			return err
		}
		rests := s.State == idle
		if rests {
			s.Turns = 0
		}
		toBot, toOne := true, replyTo != "" && s.askedBy(replyTo)
		for i := range s.Calls {
			c := &s.Calls[i]
			if c.State != callAsking || (toOne && c.Entry != replyTo) {
				continue
			}
			// Words instead of a click answer what waits: a question, in
			// words; an approval, with no (DECISIONS 341). Files go with the
			// message that follows, and are never a yes.
			inWords := c.Entry == replyTo && len(files) == 0
			if err := rt.answered(t, s, c, answerWords(c, shown, inWords)); err != nil {
				return err
			}
			toBot = toBot && !inWords
		}
		if toBot {
			unread, named := s.newFiles(), files
			if len(files) > 0 {
				chat, err := filesOf(t.ctx, t.tx, botID, s.ChatID)
				if err != nil {
					return err
				}
				named = calledIn(chat, files)
			}
			s.Said = append(s.Said, word{Text: said(text, quoted, named, t.now, rt.o.Zone), Files: named, For: sentTo})
			if len(files) > 0 && !rt.room(s.newFiles()...) {
				if rests { // nothing runs: no answer comes by itself
					return provider.Refused("The bot has not read " + listedFiles(unread) + " yet, and has no room for more next to it. Write to it without a file, so it reads that first. Then send these.")
				}
				return provider.Refused("The bot has not read the files you sent before yet. Wait for its answer, then send these.")
			}
		}
		s.State = working
		id = s.ID
		return t.saveSession(s)
	})
	if err == nil && id != "" {
		rt.kick(id)
	}
	return err
}

const errArchived = provider.Refused("This bot is archived. Take it back in Settings, Semper bots, then write to it.")

func (s *session) askedBy(entry string) bool {
	for _, c := range s.Calls {
		if c.State == callAsking && c.Entry == entry {
			return true
		}
	}
	return false
}

// chatIDOf names a new chat after the send that began it.
func chatIDOf(nonce string, newID func() string) string {
	if nonce == "" {
		return "chat-" + newID()
	}
	return "chat-" + shortHash(nonce) + shortHash("chat\x00"+nonce)
}

func (rt *Runtime) session(t *txn, b Bot, set setup, chatID, title string, job bool) session {
	return session{ID: rt.o.NewID(), BotID: b.ID, ChatID: chatID, Title: title, Job: job, State: idle, Setup: set, CreatedAt: t.now, UpdatedAt: t.now}
}

// left is what a conversation that ends has not told the model: what its
// calls returned, each cut to most characters, then what waits to be said.
func (rt *Runtime) left(s session, most int) []word {
	var out []word
	if r := returnedEarlier(s.Calls, most, func(name string) string { return rt.toolLabel(s, name) }); r != "" {
		out = append(out, word{Kind: wordLeft, Text: r})
	}
	for _, w := range s.Said {
		if w.Kind != wordRecap && w.Kind != wordAgain {
			out = append(out, w)
		}
	}
	return out
}

// anew goes on with a chat in a new conversation, which knows the chat's
// last messages and what the old one was not told.
func (rt *Runtime) anew(t *txn, old session, b Bot, set setup) (session, error) {
	list, err := words(t.ctx, t.tx, old.BotID, old.ChatID, 40)
	if err != nil {
		return old, err
	}
	most := maxRecapPart
	if set.Where != askmodel.Local {
		most = math.MaxInt // it asked for them a moment ago, and has the room
	}
	left := rt.left(old, most)
	for i := range left {
		left[i] = left[i].handedTo(set)
	}
	files, err := filesOf(t.ctx, t.tx, old.BotID, old.ChatID)
	if err != nil {
		return old, err
	}
	for i := range list {
		list[i].Files = calledIn(files, list[i].Files)
	}
	var open, gone []fact.Attachment
	for _, f := range files {
		switch {
		case slices.ContainsFunc(left, func(w word) bool {
			return slices.ContainsFunc(w.Files, func(x fact.Attachment) bool { return x.ID == f.ID })
		}):
		case rt.opens(set, f):
			open = append(open, f.Attachment)
		default:
			gone = append(gone, f.Attachment)
		}
	}
	if len(open) > 0 {
		set.Tools = append(slices.Clone(set.Tools), openTool())
	}
	s := rt.session(t, b, set, old.ChatID, old.Title, old.Job)
	if r := recap(list, rt.o.Zone); r != "" {
		s.Said = append(s.Said, word{Kind: wordRecap, Text: r + filesLeft(open, gone)})
	}
	s.Said = append(s.Said, left...)
	if old.State != idle {
		old.State = idle
		if err := t.saveSession(old); err != nil {
			return s, err
		}
	}
	return s, t.newSession(s)
}

// answer is how the person settled an ask.
type answer struct {
	state string // of the ask
	shown string // on the ask
	run   bool   // the call runs now: approved
	told  string // the call's result, when it does not run
	no    bool   // told as a refusal
}

func answerWords(c *call, text string, toThis bool) answer {
	if c.Name == toolAsk {
		if toThis {
			return answer{state: normalize.Answered, shown: text, told: "The person answered: " + text}
		}
		return answer{state: normalize.Answered, shown: text, told: "The person answered in a message, which follows."}
	}
	if toThis {
		return answer{state: normalize.Denied, shown: text, no: true, told: "The person did not approve this call, so it was not made. They said: " + text}
	}
	return answer{state: normalize.Denied, shown: text, no: true, told: "The person did not approve this call, so it was not made. They wrote a message instead, which follows."}
}

// answered settles one ask, on its entry and its call.
func (rt *Runtime) answered(t *txn, s session, c *call, a answer) error {
	if a.run {
		c.State = callApproved
	} else {
		c.done(a.told, a.no)
		c.Told = true
		if c.Name != toolAsk {
			step := normalize.Step{Tool: rt.toolLabel(s, c.Name), CallID: c.ID, Result: true, Failed: true}
			if _, err := t.add(s, normalize.Entry{Kind: normalize.KindStep, Steps: []normalize.Step{step}}); err != nil {
				return err
			}
		}
	}
	return t.closeAsk(s.BotID, c.Entry, a.state, a.shown)
}

// askGone is an answer that came too late.
const askGone = provider.AskGone("This was already answered, or the run was stopped. Nothing was sent.")

// Answer settles one ask with the person's click or words.
func (rt *Runtime) Answer(ctx context.Context, req provider.AnswerRequest) error {
	sessionID, _, ok := strings.Cut(req.EntryID, ":")
	if !ok {
		return askGone
	}
	err := rt.change(ctx, func(t *txn) error {
		s, err := sessionOf(t.ctx, t.tx, sessionID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && s.BotID != req.BotID) {
			return askGone
		}
		if err != nil {
			return err
		}
		if b, err := botOf(t.ctx, t.tx, s.BotID); err != nil {
			return err
		} else if b.Archived {
			return askGone
		}
		for i := range s.Calls {
			c := &s.Calls[i]
			if c.State != callAsking || c.Entry != req.EntryID {
				continue
			}
			a, err := answerOf(c, req)
			if err != nil {
				return err
			}
			if err := rt.answered(t, s, c, a); err != nil {
				return err
			}
			s.State = working
			return t.saveSession(s)
		}
		return askGone
	})
	if err == nil {
		rt.kick(sessionID)
	}
	return err
}

func answerOf(c *call, req provider.AnswerRequest) (answer, error) {
	text := strings.TrimSpace(req.Text)
	if c.Name == toolAsk {
		switch {
		case req.Action == provider.AnswerChoose && len(req.Values) == 1 && req.Values[0] != "":
			return answer{state: normalize.Answered, shown: req.Values[0], told: "The person answered: " + req.Values[0]}, nil
		case req.Action == provider.AnswerCustom && text != "":
			return answer{state: normalize.Answered, shown: text, told: "The person answered: " + text}, nil
		case req.Action == provider.AnswerSkip:
			return answer{state: normalize.Skipped, told: "The person skipped this question. Go on without an answer if you can, or say what you could not do."}, nil
		}
		return answer{}, provider.Refused("Semper cannot answer this question that way. Pick an answer or write one.")
	}
	switch {
	case req.Action == provider.AnswerApprove:
		return answer{state: normalize.Approved, run: true}, nil
	case req.Action == provider.AnswerDeny:
		return answer{state: normalize.Denied, no: true, told: "The person did not approve this call, so it was not made."}, nil
	case req.Action == provider.AnswerChange && text != "":
		return answer{state: normalize.Denied, shown: text, no: true, told: "The person did not approve this call, so it was not made. They said: " + text}, nil
	}
	return answer{}, provider.Refused("Semper can only approve or deny this.")
}

// Stop ends what a bot does now. Runs that only wait for the person stay.
func (rt *Runtime) Stop(ctx context.Context, botID string) (bool, error) {
	open, err := openSessions(ctx, rt.st.r, working, botID)
	if err != nil {
		return false, err
	}
	stopped := false
	for _, s := range open {
		did, err := rt.end(ctx, s.ID, "You stopped this run.", normalize.EndStopped)
		if err != nil {
			return stopped, err
		}
		stopped = stopped || did
	}
	return stopped, nil
}

// end ends one open run for the person. It is on record first, all at once:
// from then on its worker makes no call and keeps no answer, and nothing
// starts it again. Then the worker stops.
func (rt *Runtime) end(ctx context.Context, sessionID, why, how string) (bool, error) {
	did := false
	err := rt.change(ctx, func(t *txn) error {
		s, err := sessionOf(t.ctx, t.tx, sessionID)
		if err != nil || s.State == idle {
			return err
		}
		did = true
		if err := rt.finish(t, &s, personStopped, why, how); err != nil {
			return err
		}
		return t.saveSession(s)
	})
	if err == nil {
		rt.halt(ctx, sessionID)
	}
	return did, err
}

const personStopped = "The person stopped the run"

// finish ends an open run: every call that is not done gets a result, every
// open ask closes, and the chat says why.
func (rt *Runtime) finish(t *txn, s *session, who, why, how string) error {
	for i := range s.Calls {
		c := &s.Calls[i]
		switch c.State {
		case callRunning:
			if err := rt.unclear(t, *s, c, who+" while this call ran."); err != nil {
				return err
			}
		case callAsking:
			c.done(who+" before they answered.", true)
			if err := t.closeAsk(s.BotID, c.Entry, normalize.Ended, ""); err != nil {
				return err
			}
		case callTodo, callApproved:
			c.done(who+" before this call was made. It was not made.", true)
		default:
			continue
		}
		c.Told = true
	}
	s.State = idle
	e := normalize.Entry{Kind: normalize.KindNote, Text: why, End: how}
	if how == normalize.EndFailed {
		e.Why = why
	}
	_, err := t.add(*s, e)
	return err
}

// halt stops a session's worker and waits until it is quiet, or ctx ends.
func (rt *Runtime) halt(ctx context.Context, sessionID string) {
	rt.mu.Lock()
	w := rt.workers[sessionID]
	rt.mu.Unlock()
	if w == nil {
		return
	}
	w.cancel()
	select {
	case <-w.done:
	case <-ctx.Done():
	}
}
