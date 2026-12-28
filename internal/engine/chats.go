package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"database/sql"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// Chats (DECISIONS 334): an agent can hold several conversations at once, and
// repeat a job on a schedule. Each is one chat with its own runs, so one
// chat's report never ends another's run, and an answer waits for the chat
// that asked. An agent on a platform with one transcript has none: its runs
// have no chat, and everything works on "" as it did before chats.

// Kinds of chat, as chats.kind stores them.
const (
	ChatKindChat = "chat" // one conversation
	ChatKindJob  = "job"  // one scheduled or repeated job: all its runs
)

// Event types for chats.
const (
	EvChatOpened  = "chat.opened"
	EvChatUpdated = "chat.updated"
)

// maxChatTitle caps a title Semper takes from the person's first line.
const maxChatTitle = 80

// ChatRow is one row of chats.
type ChatRow struct {
	Provider       provider.ID `json:"provider"`
	BotID          string      `json:"bot_id"`
	ChatID         string      `json:"chat_id"`
	Kind           string      `json:"kind"`
	Title          string      `json:"title"`
	Writable       bool        `json:"writable,omitempty"` // the person can write in it from Semper
	OpenedAt       time.Time   `json:"opened_at"`
	LastActivityAt time.Time   `json:"last_activity_at"`
}

// seeChat keeps the row of the chat an entry is from and returns its id, or
// "" for an entry that names none. A title the entry gives is the chat's
// now; a chat nobody named takes the person's first line.
func (r *reducer) seeChat(f fact.Fact) string {
	if f.Chat == nil || f.Chat.ID == "" {
		return ""
	}
	p, bot := r.in.Provider, r.in.BotID
	cur, ok := r.m.Chat(p, bot, f.Chat.ID)
	next := cur
	if !ok {
		next = ChatRow{Provider: p, BotID: bot, ChatID: f.Chat.ID, Kind: ChatKindChat, OpenedAt: f.At, LastActivityAt: f.At}
	}
	if f.Chat.Job {
		next.Kind = ChatKindJob
	}
	next.Writable = next.Writable || f.Chat.Writable
	if f.Chat.Title != "" {
		next.Title = f.Chat.Title
	} else if next.Title == "" && f.Kind == fact.UserMessage && next.Kind == ChatKindChat {
		next.Title = cutTitle(firstLine(f.Text))
	}
	if f.Kind == fact.UserMessage || f.Kind == fact.BotMessage {
		next.LastActivityAt = later(next.LastActivityAt, f.At)
	}
	switch {
	case !ok:
		r.emit(Event{Type: EvChatOpened, Chat: &next})
	case next != cur:
		r.emit(Event{Type: EvChatUpdated, Chat: &next})
	}
	return f.Chat.ID
}

// moveRun puts a run in the chat its entries now say they are from. Hermes
// names a job's session only after it ran, so a run read before that is in a
// chat of its own until a later read says which job it was.
func (r *reducer) moveRun(runID, chat string) {
	run, ok := r.m.Run(runID)
	if !ok || chat == "" || run.ChatID == chat {
		return
	}
	left := run.ChatID
	run.ChatID = chat
	r.emit(Event{Type: EvRunUpdated, Run: &run, Reason: "its chat has a name now"})
	if old, ok := r.m.Chat(run.Provider, run.BotID, left); ok {
		r.emit(Event{Type: EvChatUpdated, Chat: &old, Reason: "a run left"})
	}
	if c, ok := r.m.Chat(run.Provider, run.BotID, chat); ok && (run.OpenedAt.Before(c.OpenedAt) || run.LastActivityAt.After(c.LastActivityAt)) {
		if run.OpenedAt.Before(c.OpenedAt) {
			c.OpenedAt = run.OpenedAt
		}
		c.LastActivityAt = later(c.LastActivityAt, run.LastActivityAt)
		r.emit(Event{Type: EvChatUpdated, Chat: &c})
	}
}

func cutTitle(s string) string {
	if utf8.RuneCountInString(s) <= maxChatTitle {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:maxChatTitle-1])) + "…"
}

// openRunIn is the newest open run of one chat.
func (r *reducer) openRunIn(p provider.ID, bot, chat string) (RunRow, bool) {
	for _, run := range r.m.OpenRuns(p, bot) {
		if run.ChatID == chat {
			return run, true
		}
	}
	return RunRow{}, false
}

// chatOfRun is the chat a run belongs to, "" for none or an unknown run.
func (r *reducer) chatOfRun(runID string) string {
	run, _ := r.m.Run(runID)
	return run.ChatID
}

// takeWaiting makes the run of words that wait for no chat in particular the
// chat's own, when the agent checks in there: it is the run that waited for it
// (DECISIONS 328). A chat already at work keeps its run, and takes the words
// when it picks them up.
//
// A program that reads nothing the person writes takes nothing: those words
// are for an agent of the same name (DECISIONS 357).
func (r *reducer) takeWaiting(f fact.Fact, chat string) {
	if chat == "" || f.Chat != nil && !f.Chat.Writable {
		return
	}
	p, bot := r.in.Provider, r.in.BotID
	if _, busy := r.openRunIn(p, bot, chat); busy {
		return
	}
	run, ok := r.openRunIn(p, bot, "")
	if !ok || !r.notStarted(run) {
		return
	}
	run.ChatID = chat
	r.emit(Event{Type: EvRunUpdated, Run: &run, Reason: "taken by a chat"})
}

// OpenRun is the agent's open run that says the most: the newest at work or
// waiting for the person, else the newest whose words still wait for the agent.
func OpenRun(v interface {
	OpenRuns(p provider.ID, botID string) []RunRow
}, p provider.ID, botID string) (RunRow, bool) {
	runs := v.OpenRuns(p, botID)
	for _, run := range runs {
		if run.State != RunSending {
			return run, true
		}
	}
	if len(runs) > 0 {
		return runs[0], true
	}
	return RunRow{}, false
}

// Taker is who picks up what Semper holds for an agent.
type Taker struct {
	// Chat takes the messages for it, and those for no chat in particular.
	Chat string
	// NoWords: a program that reads nothing the person writes. What names no
	// chat is for an agent of the same name, never for it (DECISIONS 357).
	NoWords bool
	// Ask, when set, takes only the answer to this question, by its entry id.
	Ask string
}

func (t Taker) takes(m MessageRow, chat string) bool {
	switch {
	case t.Ask != "":
		return m.ReplyToID == t.Ask
	case chat == "":
		return !t.NoWords
	}
	return chat == t.Chat
}

// HeldFor lists the messages a taker may have, oldest first.
func HeldFor(v interface {
	HeldMessages(p provider.ID, botID string) []MessageRow
	Run(id string) (RunRow, bool)
}, p provider.ID, botID string, t Taker) []MessageRow {
	var out []MessageRow
	for _, m := range v.HeldMessages(p, botID) {
		run, _ := v.Run(m.RunID)
		if t.takes(m, run.ChatID) {
			out = append(out, m)
		}
	}
	return out
}

// sortOpen puts open runs newest first, by id when two opened at once.
func sortOpen(runs []RunRow) {
	sort.SliceStable(runs, func(i, j int) bool {
		if !runs[i].OpenedAt.Equal(runs[j].OpenedAt) {
			return runs[i].OpenedAt.After(runs[j].OpenedAt)
		}
		return runs[i].ID < runs[j].ID
	})
}

// ---------- model ----------

func chatKey(p provider.ID, botID, chat string) string { return botKey(p, botID) + "\x00" + chat }

// Chat is one of an agent's chats.
func (m *Model) Chat(p provider.ID, botID, chat string) (ChatRow, bool) {
	if c, ok := m.chats[chatKey(p, botID, chat)]; ok {
		return c, true
	}
	if m.base != nil {
		return m.base.Chat(p, botID, chat)
	}
	return ChatRow{}, false
}

// OpenRuns lists an agent's open runs, newest first.
func (m *Model) OpenRuns(p provider.ID, botID string) []RunRow {
	var out []RunRow
	for _, r := range m.runs {
		if r.Provider == p && r.BotID == botID && r.Open() {
			out = append(out, r)
		}
	}
	if m.base != nil {
		for _, r := range m.base.OpenRuns(p, botID) {
			if _, changed := m.runs[r.ID]; !changed {
				out = append(out, r)
			}
		}
	}
	sortOpen(out)
	return out
}

// OpenRun is the agent's open run that says the most (OpenRun).
func (m *Model) OpenRun(p provider.ID, botID string) (RunRow, bool) { return OpenRun(m, p, botID) }

// ---------- store ----------

const chatCols = `provider, bot_id, chat_id, kind, title, writable, opened_at, last_activity_at`

func scanChat(sc interface{ Scan(...any) error }) (ChatRow, error) {
	var c ChatRow
	var p string
	var writable int
	var opened, last int64
	if err := sc.Scan(&p, &c.BotID, &c.ChatID, &c.Kind, &c.Title, &writable, &opened, &last); err != nil {
		return ChatRow{}, err
	}
	c.Provider, c.Writable, c.OpenedAt, c.LastActivityAt = provider.ID(p), writable == 1, fromMs(opened), fromMs(last)
	return c, nil
}

func (t *sqlTx) Chat(p provider.ID, botID, chat string) (ChatRow, bool) {
	c, err := scanChat(t.tx.QueryRowContext(t.ctx, `SELECT `+chatCols+` FROM chats WHERE provider = ? AND bot_id = ? AND chat_id = ?`, p, botID, chat))
	return c, t.found(err)
}

func (t *sqlTx) OpenRuns(p provider.ID, botID string) []RunRow {
	out, err := queryAll(t.ctx, t.tx, `SELECT `+runCols+` FROM runs
		WHERE provider = ? AND bot_id = ? AND state IN ('sending', 'running', 'waiting_human') ORDER BY opened_at DESC, id`, scanRun, p, botID)
	t.fail(err)
	return out
}

func (t *sqlTx) applyChat(c *ChatRow) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO chats (`+chatCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (provider, bot_id, chat_id) DO UPDATE SET kind = excluded.kind, title = excluded.title, writable = excluded.writable,
		opened_at = excluded.opened_at, last_activity_at = excluded.last_activity_at`,
		c.Provider, c.BotID, c.ChatID, c.Kind, c.Title, boolInt(c.Writable), ms(c.OpenedAt), ms(c.LastActivityAt))
	return err
}

func loadChats(ctx context.Context, q Queryer, m *Model) error {
	chats, err := queryAll(ctx, q, `SELECT `+chatCols+` FROM chats`, scanChat)
	if err != nil {
		return fmt.Errorf("chats: %w", err)
	}
	for i := range chats {
		m.Apply(Event{Chat: &chats[i]})
	}
	return nil
}

// ---------- reads ----------

// ChatByID reads one of an agent's chats.
func ChatByID(ctx context.Context, q Queryer, p provider.ID, botID, chat string) (ChatRow, bool, error) {
	c, err := scanChat(q.QueryRowContext(ctx, `SELECT `+chatCols+` FROM chats WHERE provider = ? AND bot_id = ? AND chat_id = ?`, p, botID, chat))
	if errors.Is(err, sql.ErrNoRows) {
		return ChatRow{}, false, nil
	}
	return c, err == nil, err
}

// JobByTitle finds the chat of a job the agent repeats, by its name.
func JobByTitle(ctx context.Context, q Queryer, p provider.ID, botID, title string) (ChatRow, bool, error) {
	c, err := scanChat(q.QueryRowContext(ctx, `SELECT `+chatCols+` FROM chats WHERE provider = ? AND bot_id = ? AND kind = 'job'
		AND lower(title) = lower(?) ORDER BY opened_at, chat_id LIMIT 1`, p, botID, title))
	if errors.Is(err, sql.ErrNoRows) {
		return ChatRow{}, false, nil
	}
	return c, err == nil, err
}

// hasRuns leaves out a chat whose every run moved to another (moveRun).
const hasRuns = `EXISTS (SELECT 1 FROM runs r WHERE r.provider = chats.provider AND r.bot_id = chats.bot_id AND r.chat_id = chats.chat_id AND r.message_count > 0)`

// Chats lists an agent's chats, newest activity first, after the chat before
// ("" for the newest).
func Chats(ctx context.Context, q Queryer, p provider.ID, botID, before string, limit int) ([]ChatRow, error) {
	where, args := `provider = ? AND bot_id = ? AND `+hasRuns, []any{p, botID}
	if before != "" {
		c, ok, err := ChatByID(ctx, q, p, botID, before)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf("chat %s: %w", before, ErrNotFound)
		}
		where += ` AND (last_activity_at < ? OR (last_activity_at = ? AND chat_id > ?))`
		args = append(args, ms(c.LastActivityAt), ms(c.LastActivityAt), c.ChatID)
	}
	return queryAll(ctx, q, `SELECT `+chatCols+` FROM chats WHERE `+where+` ORDER BY last_activity_at DESC, chat_id LIMIT ?`, scanChat, append(args, limit)...)
}

// RecentChats lists every agent's perAgent newest chats, and each chat with
// an open run however old it is, newest activity first.
func RecentChats(ctx context.Context, q Queryer, perAgent int) ([]ChatRow, error) {
	return queryAll(ctx, q, `SELECT `+chatCols+` FROM (
			SELECT *, ROW_NUMBER() OVER (PARTITION BY provider, bot_id ORDER BY last_activity_at DESC, chat_id) AS place FROM chats WHERE `+hasRuns+`) c
		WHERE place <= ? OR EXISTS (SELECT 1 FROM runs r WHERE r.provider = c.provider AND r.bot_id = c.bot_id AND r.chat_id = c.chat_id
			AND r.state IN ('sending', 'running', 'waiting_human'))
		ORDER BY last_activity_at DESC, provider, bot_id, chat_id`, scanChat, perAgent)
}

// FindChats lists the chats of every agent that hold all the words: each in
// the title or in the agent's name, and one at least in the title, so an
// agent's name alone does not list all its chats (DECISIONS 379). Those where
// every word starts a word come first, then the newest activity. The words
// are matched here, not in SQL, whose lower() knows ASCII only.
func FindChats(ctx context.Context, q Queryer, query string, limit int) ([]ChatRow, error) {
	want := searchWords(query)
	if len(want) == 0 {
		return nil, nil
	}
	type row struct {
		chat ChatRow
		name string
	}
	all, err := queryAll(ctx, q, `SELECT `+chatCols+`, (SELECT name FROM bots b WHERE b.provider = chats.provider AND b.bot_id = chats.bot_id) FROM chats
		WHERE title <> '' AND EXISTS (SELECT 1 FROM bots b WHERE b.provider = chats.provider AND b.bot_id = chats.bot_id AND b.gone = 0) AND `+hasRuns+`
		ORDER BY last_activity_at DESC, provider, bot_id, chat_id`, func(sc interface{ Scan(...any) error }) (r row, err error) {
		r.chat, err = scanChat(with(sc, &r.name))
		return r, err
	})
	if err != nil {
		return nil, err
	}
	var starts, holds []ChatRow
	for _, r := range all {
		switch found, atStart := findWords(want, searchWords(r.chat.Title), searchWords(r.name)); {
		case found && atStart:
			starts = append(starts, r.chat)
		case found:
			holds = append(holds, r.chat)
		}
	}
	found := append(starts, holds...)
	return found[:min(limit, len(found))], nil
}

// scanWith scans one column more than a row's own scan asks for.
type scanWith struct {
	sc   interface{ Scan(...any) error }
	more []any
}

func with(sc interface{ Scan(...any) error }, more ...any) scanWith { return scanWith{sc, more} }

func (s scanWith) Scan(dest ...any) error { return s.sc.Scan(append(dest, s.more...)...) }

// searchWords are a text's words in lower case, without signs.
func searchWords(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) })
}

// findWords reports whether each word is in the title or the name, one at
// least in the title, and whether each starts a word there.
func findWords(want, title, name []string) (found, atStart bool) {
	inTitle := false
	atStart = true
	for _, w := range want {
		t, n := place(w, title), place(w, name)
		if t == 0 && n == 0 {
			return false, false
		}
		inTitle = inTitle || t > 0
		atStart = atStart && max(t, n) == 2
	}
	return inTitle, atStart
}

// place is where a word is among others: 2 at the start of one, 1 inside
// one, 0 in none.
func place(w string, in []string) int {
	at := 0
	for _, s := range in {
		if strings.HasPrefix(s, w) {
			return 2
		}
		if strings.Contains(s, w) {
			at = 1
		}
	}
	return at
}

// ChatRuns is how many runs a chat has, and its newest one.
func ChatRuns(ctx context.Context, q Queryer, c ChatRow) (n int, last RunRow, ok bool, err error) {
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE provider = ? AND bot_id = ? AND chat_id = ? AND message_count > 0`,
		c.Provider, c.BotID, c.ChatID).Scan(&n); err != nil {
		return 0, RunRow{}, false, err
	}
	last, err = scanRun(q.QueryRowContext(ctx, `SELECT `+runCols+` FROM runs WHERE provider = ? AND bot_id = ? AND chat_id = ? AND message_count > 0
		ORDER BY opened_at DESC, id LIMIT 1`, c.Provider, c.BotID, c.ChatID))
	if errors.Is(err, sql.ErrNoRows) {
		return n, RunRow{}, false, nil
	}
	return n, last, err == nil, err
}

// HasOther reports whether an agent has runs in no chat.
func HasOther(ctx context.Context, q Queryer, p provider.ID, botID string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM runs WHERE provider = ? AND bot_id = ? AND chat_id = '' AND message_count > 0)`, p, botID).Scan(&n)
	return n == 1, err
}

// Waiting is what Semper holds in one chat: "" for no chat in particular.
type Waiting struct {
	ChatID string
	Title  string
	N      int
	// First is the text of the oldest one.
	First string
	// Script: only programs that read nothing the person writes call from the
	// chat, so what waits there is an answer one of them comes back for.
	Script bool
}

// WaitingChats counts what Semper holds for an agent, by chat, the chat with
// the oldest waiting message first.
func WaitingChats(ctx context.Context, q Queryer, p provider.ID, botID string) ([]Waiting, error) {
	return queryAll(ctx, q, `SELECT COALESCE(r.chat_id, ''), COALESCE(c.title, ''), COUNT(*), m.text, COALESCE(c.writable, 1) = 0, MIN(m.at) FROM messages m
		LEFT JOIN runs r ON r.id = m.run_id
		LEFT JOIN chats c ON c.provider = m.provider AND c.bot_id = m.bot_id AND c.chat_id = r.chat_id
		WHERE m.provider = ? AND m.bot_id = ? AND m.held = 1 GROUP BY 1, 2 ORDER BY MIN(m.at), 1`,
		func(sc interface{ Scan(...any) error }) (Waiting, error) {
			var w Waiting
			var at int64 // SQLite takes m.text from the row that has the least m.at
			return w, sc.Scan(&w.ChatID, &w.Title, &w.N, &w.First, &w.Script, &at)
		}, p, botID)
}

// NewestHeld is the last message Semper took in that it still holds for an
// agent: its entry id and when.
func NewestHeld(ctx context.Context, q Queryer, p provider.ID, botID string) (entryID string, at time.Time, ok bool, err error) {
	var ms int64
	err = q.QueryRowContext(ctx, `SELECT entry_id, at FROM messages WHERE provider = ? AND bot_id = ? AND held = 1
		ORDER BY at DESC, entry_id DESC LIMIT 1`, p, botID).Scan(&entryID, &ms)
	if errors.Is(err, sql.ErrNoRows) {
		return "", time.Time{}, false, nil
	}
	if err != nil {
		return "", time.Time{}, false, fmt.Errorf("read what waits for %s: %w", botID, err)
	}
	return entryID, time.UnixMilli(ms), true, nil
}

// ChatLine is one message of a chat, as a person reads it.
type ChatLine struct {
	Role string // fact.RoleUser, fact.RoleBot, or fact.RoleApproval for a question
	Text string
}

// ChatLines reads the newest n messages the person and the agent wrote in a
// chat, oldest first, without the ones that still wait for the agent.
func ChatLines(ctx context.Context, q Queryer, p provider.ID, botID, chat string, n int) ([]ChatLine, error) {
	out, err := queryAll(ctx, q, `SELECT m.role, m.text FROM messages m JOIN runs r ON r.id = m.run_id
		WHERE m.provider = ? AND m.bot_id = ? AND r.chat_id = ? AND m.held = 0 AND m.role IN ('user', 'bot', 'approval') AND m.text <> ''
		ORDER BY m.at DESC, m.input_seq DESC LIMIT ?`,
		func(sc interface{ Scan(...any) error }) (ChatLine, error) {
			var l ChatLine
			return l, sc.Scan(&l.Role, &l.Text)
		}, p, botID, chat, n)
	slices.Reverse(out)
	return out, err
}
