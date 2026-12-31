package official

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/kept"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/provider/grokofficial"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
)

// The person's own bots on this computer (DECISIONS 353): a script, a cron
// job, their own code or an agent they run. They call the same five tools as
// every other agent that reports to Semper, over the control socket. Only a
// program of the same user can open that socket, so there is no key, no
// sign-in and no public address. `semper bot` is the client.

// LocalPath is the root of what the control socket serves them.
const LocalPath = "/bots/"

// NoWordsHeader is on the calls of a program that reads nothing the person
// writes: a script. Its chats take no messages, so nothing waits there for
// nobody. Only the control socket hears it.
const NoWordsHeader = "Semper-Bot-No-Words"

type noWordsKey struct{}

// noWords says whether the call came with NoWordsHeader. Every call written
// down carries it: one that does not opens the chat to messages for good.
func noWords(ctx context.Context) bool {
	v, _ := ctx.Value(noWordsKey{}).(bool)
	return v
}

// callerKey holds the context of the request a tool call came in: it ends
// when the program that called is gone, which the MCP library does not say.
type callerKey struct{}

const (
	// maxWait is the longest a semper_answers call is held open: clients give
	// up on a tool after a minute.
	maxWait = 50
	// maxExpiresIn is the longest a question can have before its bot goes on.
	maxExpiresIn = 30 * 24 * 3600
	// heartbeat is how often a listener hears from Semper with nothing new.
	heartbeat = 15 * time.Second
	// maxHistory is how many of a chat's messages a listener can read back.
	maxHistory = 40
)

// Line is one message of a bot's own chat.
type Line struct {
	From string `json:"from"` // "you" or "bot"
	Text string `json:"text"`
}

// WaitingIn is a chat with something waiting: chat "" is for whichever chat
// is next.
type WaitingIn struct {
	Chat    string `json:"chat"`
	Title   string `json:"title,omitempty"`
	Waiting int    `json:"waiting"`
	// First is the oldest of the words that wait there.
	First string `json:"first,omitempty"`
	// Script: only scripts call from this chat, so an answer that waits there
	// is for the one that asked, and no listener takes it.
	Script bool `json:"script,omitempty"`
}

// Answer is how one question stands.
type Answer struct {
	// State is AskOpen, AskAnswered with the person's Text, or AskOver.
	State string `json:"state"`
	// Decision is an approval's: approved or denied (DECISIONS 408).
	Decision string `json:"decision,omitempty"`
	Text     string `json:"text,omitempty"`
	// Why is how it ended without an answer: "dismissed" or "expired", "" for
	// any other way.
	Why string `json:"why,omitempty"`
}

// The states of a question.
const (
	AskOpen     = "open"
	AskAnswered = "answered"
	AskOver     = "over"
)

// Question is a question a bot asked, or an approval, as Semper has it.
type Question struct {
	Call normalize.Call
	// Open: the person can still answer it. Else Why is how it ended.
	Open bool
	Why  string
	// Answered: its answer was handed over before, and this is it.
	Answered bool
	Answer   string
	// Decision is how an approval ended: approved, denied, or "" for one that
	// waits, or that ended with neither. Only approved is a yes.
	Decision string
}

// QuestionOf is what a bot asked, from its call and how it stands.
func QuestionOf(c normalize.Call, in engine.InterruptRow) Question {
	q := Question{Call: c, Open: in.Active()}
	switch in.State {
	case engine.IntDismissed, engine.IntExpired:
		q.Why = in.State
	case engine.IntResolved:
		if r := in.Resolution; c.Kind == normalize.KindApproval && (r == grokofficial.Approved || r == grokofficial.Denied) {
			q.Decision = r
		}
	}
	return q
}

// said is what the person answered, as the bot reads it: their words, or for
// an approval the decision in words that stand on their own.
func (q Question) said(words string) string {
	if q.Call.Kind != normalize.KindApproval {
		return words
	}
	if words == engine.WordsApproved || words == engine.WordsDenied {
		words = "" // Semper's own, for a button
	}
	return grokofficial.Said(q.Decision, q.Call, words)
}

// Waits is what a listener hears.
type Waits struct {
	// Known: Semper has the bot. One that never called is not in the app yet.
	Known   bool        `json:"known"`
	Waiting []WaitingIn `json:"waiting"`
}

// LocalOptions are the door's, beside the connector's own.
type LocalOptions struct {
	Bell *connector.Bell
	// History reads the newest n messages of a bot's chat, oldest first.
	History func(ctx context.Context, bot, chat string, n int) ([]Line, error)
	// Quit is closed when Semper closes: who waits is told at once.
	Quit <-chan struct{}
	// First runs before a call about a run is taken: reports that waited in
	// the Semper home are older, so they go first (DECISIONS 384). Nil: none do.
	First func(ctx context.Context)
}

// Passing reports whether words Semper refused a call with say that the same
// call can go through a little later.
func Passing(words string) bool {
	return strings.Contains(words, "Try once more in a minute") || strings.Contains(words, "Wait a little, then go on")
}

// Local serves the person's own bots on the control socket.
type Local struct {
	s   *Server
	t   *tools
	opt LocalOptions
	// one at a time: two first runs of a job at once would each make its chat.
	one sync.Mutex
}

// NewLocal returns the door for this computer's own bots.
func NewLocal(o Options, lo LocalOptions) *Local {
	if o.Limits.PerConnMinute <= 0 { // a script reports in bursts
		o.Limits.PerConnMinute, o.Limits.PerConnBurst = 240, 120
	}
	l := &Local{opt: lo}
	if l.opt.Bell == nil {
		l.opt.Bell = connector.NewBell(nil)
	}
	l.s = newServer(o)
	l.t = &tools{s: l.s, p: connector.Local, w: wordsFor(connector.Local), local: l}
	l.s.serveTools(l.t)
	return l
}

// Handler answers under LocalPath.
func (l *Local) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /bots/mcp", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, l.s.opt.Limits.BodyBytes)
		r = r.WithContext(context.WithValue(r.Context(), callerKey{}, r.Context()))
		l.s.handlers[connector.LocalID].ServeHTTP(w, r)
	})
	mux.HandleFunc("POST /bots/run", l.run)
	mux.HandleFunc("GET /bots/waiting", l.forBot(func(w http.ResponseWriter, r *http.Request, bot string) {
		answerJSON(w, l.waits(r.Context(), bot))
	}))
	mux.HandleFunc("GET /bots/listen", l.forBot(l.listen))
	mux.HandleFunc("GET /bots/chat", l.forBot(l.history))
	mux.HandleFunc("POST /bots/answer", l.forBot(l.answer))
	mux.HandleFunc("POST /bots/close", l.forBot(l.closeAsk))
	return mux
}

func answerJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// forBot reads which bot a request is for.
func (l *Local) forBot(h func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		bot, err := normalize.AgentKey(r.URL.Query().Get("bot"))
		if err != nil {
			http.Error(w, "A bot's name is lowercase letters, digits and -, up to 48 characters, like blog.", http.StatusBadRequest)
			return
		}
		h(w, r, bot)
	}
}

// Began is what a program hears when Semper took what it said of a run.
type Began struct {
	Chat string `json:"chat"`
}

// run takes what a program says of one of its runs, live.
func (l *Local) run(w http.ResponseWriter, r *http.Request) {
	var rep kept.Report
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, kept.MaxReport)).Decode(&rep); err != nil {
		http.Error(w, "Semper could not read this report.", http.StatusBadRequest)
		return
	}
	if !l.mayCall(rep.Bot) {
		http.Error(w, "Too many calls at once. Wait a little, then go on.", http.StatusTooManyRequests)
		return
	}
	if l.opt.First != nil {
		l.opt.First(r.Context())
	}
	chat, err := l.Take(r.Context(), rep, kept.Gone{}, r.Header.Get(NoWordsHeader) != "")
	switch {
	case err == nil:
		answerJSON(w, Began{Chat: chat})
	case Passing(err.Error()):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	default:
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
	}
}

// CheckRun says what is wrong with what a program says of a run. The program
// asks too, before it leaves a report that nobody could take later.
func CheckRun(r kept.Report) error {
	if r.Run != "" && !kept.ID(r.Run) || r.ID != "" && !kept.ID(r.ID) || r.ID == "" && (r.Run == "" || r.Status != "") {
		return errors.New("a report needs the id of its run")
	}
	if r.Status == "" {
		return nil
	}
	return checkReport(reportIn{Status: r.Status, Summary: r.Summary, Details: r.Details, Deadline: r.Deadline, Links: linksOf(r)})
}

func linksOf(r kept.Report) (links []normalize.Link) {
	for _, u := range r.Links {
		links = append(links, normalize.Link{URL: u})
	}
	return links
}

// Take writes down what a program said of a run, with the times it gave: that
// the run began, unless Semper has that, and with a status how it goes
// (DECISIONS 384). The ids come from the program, so what it says twice, or
// says here and leaves in the folder too, Semper has once. gone is how many
// of the job's older runs are not here. It returns the run's chat. An error
// for which Passing is false is the same the next time.
func (l *Local) Take(ctx context.Context, r kept.Report, gone kept.Gone, noWords bool) (chat string, err error) {
	if err := CheckRun(r); err != nil {
		return "", err
	}
	key, roster, err := l.t.agent(r.Bot)
	if err != nil {
		return "", err
	}
	// A clock that was ahead, or set back in the middle of a run: what Semper
	// shows never lies in the future, and no run ends before it began.
	now := l.s.opt.Now().UnixMilli()
	at := min(r.AtMS, now)
	if at <= 0 {
		at = now
	}
	started := min(r.StartedMS, at)
	if started <= 0 {
		started = at
	}
	if r.Status == "" {
		at = started
	}

	l.one.Lock()
	defer l.one.Unlock()
	first := normalize.Call{Kind: normalize.KindCheckIn, ID: "chk_" + r.Run, Run: r.Run, RunTitle: r.Job, AtMS: started}
	if r.Run == "" {
		first.ID = "chk_" + r.ID
	}
	if _, err := l.t.startChat(ctx, key, checkinIn{Agent: key, Chat: r.Chat, Job: r.Job, RunTitle: r.Job}, &first); err != nil {
		return "", err
	}
	calls := []normalize.Call{first}
	if r.Run == "" && first.Chat == r.Chat {
		calls = nil // said in a chat that is going on: nothing begins
	}
	if n := gone.OK + gone.Failed; n > 0 {
		calls = append(calls, normalize.Call{Kind: normalize.KindGone, ID: "gone_" + r.ID, Run: r.Run, AtMS: started, Gone: n, GoneFailed: gone.Failed})
	}
	if r.Status != "" {
		calls = append(calls, normalize.Call{Kind: normalize.KindReport, ID: "rep_" + r.ID, Run: r.Run, AtMS: at,
			Status: r.Status, Summary: r.Summary, Details: r.Details, Deadline: r.Deadline, Links: linksOf(r)})
	}
	page := provider.Page{Once: true}
	for _, c := range calls {
		c.Agent, c.Chat, c.NoWords = key, first.Chat, noWords
		raw, err := json.Marshal(c)
		if err != nil {
			return "", err
		}
		page.Entries = append(page.Entries, provider.RawEntry{Provider: connector.LocalID, BotID: key, EntryID: c.ID, JSON: raw})
	}
	isNew := roster.Saw(key) // before the write: see tools.record
	if err := l.s.opt.Recorder.RecordPage(ctx, connector.LocalID, key, page); err != nil {
		if isNew {
			roster.Forget(key)
		}
		l.s.opt.Logger.Warn("could not record a run", "agent", key, "err", err)
		return "", provider.Words("Semper could not save this. Try once more in a minute")
	}
	if isNew {
		l.s.opt.OnNewAgent(connector.LocalID, key)
	}
	l.s.opt.Logger.Info("a run", "agent", key, "status", r.Status)
	return first.Chat, nil
}

func (l *Local) waits(ctx context.Context, bot string) Waits {
	out := Waits{Known: l.known(ctx, bot), Waiting: []WaitingIn{}}
	all, err := l.s.opt.Chats.Waiting(ctx, connector.LocalID, bot)
	if err != nil {
		l.s.opt.Logger.Warn("could not count what waits", "platform", connector.LocalID, "agent", bot, "err", err)
		return out
	}
	for _, w := range all {
		out.Waiting = append(out.Waiting, WaitingIn{Chat: w.ChatID, Title: w.Title, Waiting: w.N, First: w.First, Script: w.Script})
	}
	return out
}

func (l *Local) known(ctx context.Context, bot string) bool {
	list, ok := l.s.opt.Roster(connector.LocalID).(lister)
	if !ok {
		return false
	}
	bots, err := list.ListBots(ctx)
	return err == nil && slices.ContainsFunc(bots, func(b provider.Bot) bool { return b.ID == bot })
}

// listen holds the connection and writes one line of JSON (Waits) at the
// start, each time words come for the bot, and now and then between. While
// it is open Semper says that the bot listens, except with once=1: a program
// that waits for one answer. A program that gives its id is the bot's one
// listener: two would share its words, and each miss half of them.
func (l *Local) listen(w http.ResponseWriter, r *http.Request, bot string) {
	ear, done, ok := l.opt.Bell.HearAs(bot, r.URL.Query().Get("id"), r.URL.Query().Get("once") == "")
	if !ok {
		http.Error(w, bot+" listens already: another semper bot listen "+bot+" runs on this computer. Stop that one first, or give this one a name of its own.", http.StatusConflict)
		return
	}
	defer done()
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "application/x-ndjson")
	enc := json.NewEncoder(w)
	tick := time.NewTicker(heartbeat)
	defer tick.Stop()
	for {
		if enc.Encode(l.waits(r.Context(), bot)) != nil || rc.Flush() != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-l.opt.Quit:
			return
		case <-ear.C:
		case <-tick.C:
		}
	}
}

func (l *Local) history(w http.ResponseWriter, r *http.Request, bot string) {
	chat := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("chat")))
	lines := []Line{}
	if l.opt.History != nil && normalize.ChatID(chat) {
		got, err := l.opt.History(r.Context(), bot, chat, maxHistory)
		if err != nil {
			l.s.opt.Logger.Warn("could not read a chat", "platform", connector.LocalID, "agent", bot, "err", err)
			http.Error(w, "Semper could not read this chat. Try once more in a minute.", http.StatusInternalServerError)
			return
		}
		lines = append(lines, got...)
	}
	answerJSON(w, lines)
}

// question reads the question a request names, or answers that there is none.
func (l *Local) question(w http.ResponseWriter, r *http.Request, bot string) (q Question, ok bool) {
	id := r.URL.Query().Get("ask")
	q, ok, err := l.s.question(r.Context(), connector.LocalID, bot, id)
	switch {
	case err != nil:
		http.Error(w, "Semper could not read this question. Try once more in a minute.", http.StatusInternalServerError)
		return q, false
	case !ok:
		http.Error(w, "Semper knows no question "+strconv.Quote(id)+" of "+bot+".", http.StatusNotFound)
	}
	return q, ok
}

// answer says how one question stands, and hands its answer over: only that,
// so two programs that ask at the same time each get their own (DECISIONS
// 357). Who asks again hears it again: the first time may have been lost.
func (l *Local) answer(w http.ResponseWriter, r *http.Request, bot string) {
	q, ok := l.question(w, r, bot) // read first: an answer that comes now is found below
	if !ok {
		return
	}
	held, err := l.s.pickUp(r.Context(), connector.LocalID, bot, engine.Taker{Chat: q.Call.Chat, NoWords: r.Header.Get(NoWordsHeader) != "", Ask: q.Call.ID})
	switch {
	case r.Context().Err() != nil: // nobody hears it: the answer waits on
	case err != nil:
		l.s.opt.Logger.Warn("could not hand an answer over", "agent", bot, "err", err)
		http.Error(w, "Semper could not read the answer. Try once more in a minute.", http.StatusInternalServerError)
	case len(held) > 0:
		it := l.t.item(r.Context(), bot, held[len(held)-1])
		answerJSON(w, Answer{State: AskAnswered, Decision: it.Decision, Text: it.Text})
	case q.Answered:
		answerJSON(w, Answer{State: AskAnswered, Decision: q.Decision, Text: q.said(q.Answer)})
	case q.Open:
		answerJSON(w, Answer{State: AskOpen})
	default:
		answerJSON(w, Answer{State: AskOver, Why: q.Why})
	}
}

// closeAsk takes a question back.
func (l *Local) closeAsk(w http.ResponseWriter, r *http.Request, bot string) {
	q, ok := l.question(w, r, bot)
	if !ok {
		return
	}
	if !q.Open {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err := l.s.takeBack(r.Context(), connector.LocalID, bot, q); err != nil {
		http.Error(w, "Semper could not save this.", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// mayCall counts one bot's calls: a loop gone wrong slows only itself.
func (l *Local) mayCall(name string) bool {
	return l == nil || l.s.conns.take(strings.ToLower(strings.TrimSpace(name)))
}

// wait picks up what waits for a bot, and holds on for up to seconds when
// nothing does. It stops when the program that called is gone: what comes
// then waits for the next call. A nil Local never waits.
func (l *Local) wait(ctx context.Context, bot string, seconds int, pickUp func(context.Context) ([]engine.MessageRow, error)) ([]engine.MessageRow, error) {
	if caller, ok := ctx.Value(callerKey{}).(context.Context); ok {
		there, gone := context.WithCancel(ctx)
		defer gone()
		defer context.AfterFunc(caller, gone)()
		ctx = there
	}
	if l == nil || seconds <= 0 {
		return pickUp(ctx)
	}
	ear, done := l.opt.Bell.Hear(bot, false)
	defer done()
	end := time.NewTimer(time.Duration(min(seconds, maxWait)) * time.Second)
	defer end.Stop()
	for {
		held, err := pickUp(ctx)
		if err != nil || len(held) > 0 {
			return held, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-end.C:
			return nil, nil
		case <-l.opt.Quit:
			return nil, nil
		case <-ear.C:
		}
	}
}

// ---------- the same tools, for an MCP client on this computer ----------

// LocalTools are the tools as `semper bot mcp` lists them, so an agent gets
// them also while Semper is closed. With named, the command already says
// which bot it is, and the agent is not asked for a name.
func LocalTools(named bool) []*mcp.Tool {
	w := wordsFor(connector.Local)
	if named {
		w.checkinDescription = namedCheckinDescription
	}
	names := toolsFor(w)
	out := make([]*mcp.Tool, 0, len(names))
	for _, name := range names {
		t := toolFor(w, name)
		if s, ok := t.InputSchema.(*jsonschema.Schema); ok && named {
			delete(s.Properties, "agent")
			isAgent := func(p string) bool { return p == "agent" }
			s.PropertyOrder = slices.DeleteFunc(s.PropertyOrder, isAgent)
			s.Required = slices.DeleteFunc(s.Required, isAgent)
		}
		out = append(out, t)
	}
	return out
}

// LocalInstructions is what `semper bot mcp` tells an agent when it starts.
func LocalInstructions(name string) string {
	s := selfInstructions(connector.Local)
	if name == "" {
		return s
	}
	return strings.Replace(s, selfNameLine, "You are "+name+" in Semper.", 1)
}
