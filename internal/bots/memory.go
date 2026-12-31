package bots

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/semperbot/normalize"
	"github.com/dalton-hq/semper/internal/secrets"
)

// What a bot remembers from one chat to the next (DECISIONS 380): one short
// note, a line a thing. The bot changes it a line at a time, by what the note
// says at that moment, so two chats at once lose nothing of each other. The
// person reads, edits and clears it, and sees every change with what was
// there before.
//
// The note is data. Text from a page or an issue can end up in it, so nothing
// in this package goes by what it says: not an approval, not the read-only
// rule, not a limit. The model gets it in a block, as its own notes.

const (
	toolRemember = "remember"
	// maxNotes is the whole note, in characters: about 500 tokens, in every
	// chat and run.
	maxNotes = 2000
	// maxNoteLine is one line a bot writes.
	maxNoteLine = 300
	// keptChanges is how many changes the person can look back on.
	keptChanges = 20
	// maxShownLine is a line in the chat, which the bot's page shows whole.
	maxShownLine = 150
	// noted begins the result of a change that went as asked.
	noted = "Noted."
)

// Memory is a bot's note, and how it came to be.
type Memory struct {
	Text    string
	Version int64          // grows with every change; 0: it never had one
	Changes []MemoryChange // newest first
}

// MemoryChange is one change of the note.
type MemoryChange struct {
	At             time.Time
	ByPerson       bool // else the bot
	Added, Removed []string
	Before         string // the whole note before it
	// HadRead is what the bot had used in that chat until then, by name:
	// words from there may be in the change.
	HadRead []string
}

// MaxMemory is the most a bot's note holds, in characters.
const MaxMemory = maxNotes

// rememberTool says all there is to say about the note. Not a word of it is in
// the instructions: a small model that reads it there notes things in every run
// of its job, and loses its way (DECISIONS 381).
func rememberTool() askmodel.Tool {
	return askmodel.Tool{Name: toolRemember, Description: "Your notes for later chats, one line a thing. Only when the person says how they want things from now on, or when a later run must know where you stopped. Not for what this run is about. Never a password or a key.",
		Schema: json.RawMessage(`{"type": "object", "properties": {
		"add": {"type": "string", "description": "The line to keep, short."},
		"remove": {"type": "string", "description": "A line of your notes that no longer holds."}
	}, "additionalProperties": false}`)}
}

// ---------- the note in the tables ----------

type noteRow struct {
	Version  int64
	Body     string
	ByPerson bool
	HadRead  []string
	At       time.Time
}

func scanNote(sc scanner) (noteRow, error) {
	var n noteRow
	var read string
	var ms sql.NullInt64
	if err := sc.Scan(&n.Version, &n.Body, &n.ByPerson, &read, &ms); err != nil {
		return n, err
	}
	n.At = timeOf(ms)
	return n, json.Unmarshal([]byte(read), &n.HadRead)
}

const noteCols = `version, body, by_person, had_read, at`

// noteOf is a bot's note as it is now. Version 0: it never had one.
func noteOf(ctx context.Context, q queryer, botID string) (noteRow, error) {
	n, err := scanNote(q.QueryRowContext(ctx, `SELECT `+noteCols+` FROM semper_bot_memory WHERE bot_id = ? ORDER BY version DESC LIMIT 1`, botID))
	if errors.Is(err, sql.ErrNoRows) {
		return noteRow{}, nil
	}
	return n, err
}

// saveNote writes the note's next version, and drops what is older than the
// person can look back on.
func (t *txn) saveNote(botID string, n noteRow) error {
	if n.HadRead == nil {
		n.HadRead = []string{}
	}
	read, _ := json.Marshal(n.HadRead)
	if _, err := t.tx.ExecContext(t.ctx, `INSERT INTO semper_bot_memory (bot_id, `+noteCols+`) VALUES (?, ?, ?, ?, ?, ?)`,
		botID, n.Version, n.Body, n.ByPerson, string(read), t.now.UnixMilli()); err != nil {
		return err
	}
	t.changed[botID] = true
	_, err := t.tx.ExecContext(t.ctx, `DELETE FROM semper_bot_memory WHERE bot_id = ? AND version < ?`, botID, n.Version-keptChanges)
	return err
}

// ---------- what the person does ----------

// Memory is what a bot remembers, and its last changes.
func (rt *Runtime) Memory(ctx context.Context, botID string) (Memory, error) {
	if _, err := botOf(ctx, rt.st.r, botID); err != nil {
		return Memory{}, err
	}
	rows, err := rowsOf(ctx, rt.st.r, scanNote, `SELECT `+noteCols+` FROM semper_bot_memory WHERE bot_id = ? ORDER BY version DESC`, botID)
	if err != nil || len(rows) == 0 {
		return Memory{}, err
	}
	for i := range rows {
		rows[i].Body = rt.scrub(rows[i].Body)
	}
	m := Memory{Text: rows[0].Body, Version: rows[0].Version}
	for i, n := range rows {
		if i == keptChanges {
			break
		}
		c := MemoryChange{At: n.At, ByPerson: n.ByPerson, HadRead: n.HadRead}
		if i+1 < len(rows) {
			c.Before = rows[i+1].Body
		}
		was, is := noteLines(c.Before), noteLines(n.Body)
		c.Added, c.Removed = without(is, was), without(was, is)
		m.Changes = append(m.Changes, c)
	}
	return m, nil
}

// without is what is in a and not in b.
func without(a, b []string) []string {
	return slices.DeleteFunc(slices.Clone(a), func(s string) bool { return slices.Contains(b, s) })
}

// errMemoryChanged refuses an edit made from an older version of the note.
const errMemoryChanged = provider.Refused("What it remembers changed while you were writing. Look at what it says now, then save again.")

// SetMemory changes a bot's note to what the person wrote. base is the
// version they started from. clear empties it instead, from any version, and
// forgets how it was before.
func (rt *Runtime) SetMemory(ctx context.Context, botID, text string, base int64, clear bool) (Memory, error) {
	text = strings.Join(noteLines(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text)), "\n")
	switch {
	case clear:
		text = ""
	case utf8.RuneCountInString(text) > maxNotes:
		return Memory{}, provider.Refused(fmt.Sprintf("Keep it to %s characters: the bot reads all of it in every chat and run.", number(maxNotes)))
	case fact.Hidden(text):
		return Memory{}, provider.Refused("This holds characters nobody can see. Type it instead of pasting it.")
	case rt.secret(text):
		return Memory{}, provider.Refused("This looks like it holds a password or a key. Leave it out: the bot gives what it remembers to its model in every chat.")
	}
	err := rt.change(ctx, func(t *txn) error {
		if _, err := botOf(t.ctx, t.tx, botID); err != nil {
			return err
		}
		cur, err := noteOf(t.ctx, t.tx, botID)
		if err != nil {
			return err
		}
		switch {
		case clear && cur.Version == 0:
			return nil
		case !clear && cur.Version != base:
			return errMemoryChanged
		case !clear && text == cur.Body:
			return nil
		}
		if clear {
			if _, err := t.tx.ExecContext(t.ctx, `DELETE FROM semper_bot_memory WHERE bot_id = ?`, botID); err != nil {
				return err
			}
		}
		return t.saveNote(botID, noteRow{Version: cur.Version + 1, Body: text, ByPerson: true})
	})
	if err != nil {
		return Memory{}, err
	}
	return rt.Memory(ctx, botID)
}

// ---------- what the bot does ----------

// remember changes the note as the bot asked, by what it says now: another
// chat of the bot, or the person, may have changed it a moment ago.
func (rt *Runtime) remember(ctx context.Context, s session, c call) error {
	add, remove := noteInput(c.Input)
	return rt.edit(ctx, s.ID, func(t *txn, s *session) error {
		cur, err := noteOf(t.ctx, t.tx, s.BotID)
		if err != nil {
			return err
		}
		lines := noteLines(cur.Body)
		next, told, ok := rt.changed(lines, add, remove)
		if ok {
			cur = noteRow{Version: cur.Version + 1, Body: strings.Join(next, "\n")}
			if cur.HadRead, err = used(t, *s); err != nil {
				return err
			}
			if err := t.saveNote(s.BotID, cur); err != nil {
				return err
			}
			if _, err := t.add(*s, normalize.Entry{Kind: normalize.KindNote, Text: rt.scrub(rememberedWords(without(next, lines), without(lines, next)))}); err != nil {
				return err
			}
		}
		k := s.call(c.ID)
		if told == noted && s.MemorySeen == cur.Version-1 {
			// It knows the rest. Back to the job, with what the person just
			// said: a small model that reads its notes here asks it again.
			if k.Asked != nil {
				told += " " + k.Asked.Result
			}
			told += "\n\nGo on with your job."
		} else {
			told += "\n\n" + rt.notes("Your notes now:", cur.Body, "Your notes are empty.")
		}
		s.MemorySeen = cur.Version
		k.done(told, !ok)
		return nil
	})
}

// promise is a bot saying that it will remember something. A bare "Noted." is
// none: people say it to say that they heard. In English only:
// in another language the missing line in the chat is what tells.
var promise = regexp.MustCompile(`(?i)\bI(?:['’]ll| will)(?: (?:now|also|always))? (?:remember|keep (?:this|that|it) in mind|note (?:this|that|it))\b` +
	`|\bI(?:['’]ve| have)(?: (?:now|also))? (?:remembered|noted (?:this|that|it|your))\b|(?:^|[.!?:\n])[\s*_]*(?:remembered\b|noted[*_]*:)`)

// wished is a person asking to have something remembered, recalls the same
// word about the past, or about what to do in this run: "and don't forget to
// add the link".
var (
	wished  = regexp.MustCompile(`(?i)\b(?:remember|keep in mind|(?:do not|don['’]?t) forget|from now on|for next time)\b`)
	recalls = regexp.MustCompile(`(?i)\b(?:(?:do|did)(?: not|n['’]?t)? (?:you|I|we|they)|I|we|they)(?: (?:still|even|already))? remember\b|\b(?:do not|don['’]?t) forget to\b`)
)

func wish(text string) bool { return wished.MatchString(recalls.ReplaceAllString(text, "")) }

// unnoted is what a bot is told when the person asked it to remember
// something, or it says that it will, and it noted nothing; else "". Small
// models do that every other time (DECISIONS 381), and the person would find
// out in the next chat. Only words the person typed ask: a file's do not, nor
// a tool's.
func unnoted(t *txn, was session, text string) (string, error) {
	if !was.Setup.has(toolRemember) ||
		slices.ContainsFunc(was.Calls, func(c call) bool { return c.Name == toolRemember }) { // it tried, and heard why not
		return "", nil
	}
	last, err := rowsOf(t.ctx, t.tx, scanEntry, `SELECT rev, body FROM semper_bot_entries WHERE bot_id = ? AND entry_id >= ? AND entry_id < ?
		AND json_extract(body, '$.kind') = 'message' AND json_extract(body, '$.from') = 'person' ORDER BY rev DESC LIMIT 1`, was.BotID, was.ID+":", was.ID+";")
	if err != nil || len(last) == 0 || last[0].Entry.Text == DoJob { // a run of its job: nobody told it anything
		return "", err
	}
	if !wish(last[0].Entry.Text) && !promise.MatchString(text) {
		return "", nil
	}
	var did bool
	err = t.tx.QueryRowContext(t.ctx, `SELECT EXISTS (SELECT 1 FROM semper_bot_memory WHERE bot_id = ? AND by_person = 0 AND at >= ?)`,
		was.BotID, last[0].Entry.AtMS-1000).Scan(&did)
	if err != nil || did {
		return "", err
	}
	return "You noted nothing, so what the person wants remembered is lost when this chat ends. The person has not seen that message. Call " + toolRemember + " with the line to keep, then write your message again.", nil
}

// changed is a note after a bot's change, and what the bot is told. Not ok:
// nothing changed.
func (rt *Runtime) changed(lines, add, remove []string) (next []string, told string, ok bool) {
	no := func(why string) ([]string, string, bool) { return lines, why, false }
	if len(add) == 0 && len(remove) == 0 {
		return no("Nothing changed. Give add with one short line, remove with a line of your notes, or both.")
	}
	for _, l := range add {
		if utf8.RuneCountInString(l) > maxNoteLine {
			return no(fmt.Sprintf("Nothing changed: keep a line to %d characters. Say it shorter.", maxNoteLine))
		}
	}
	switch all := strings.Join(add, "\n"); {
	case rt.secret(all):
		return no("Nothing changed: this looks like a password or a key, and your notes never hold one.")
	case fact.Hidden(all):
		return no("Nothing changed: this holds characters nobody can see. Write it again without them.")
	}
	next, at, why := slices.Clone(lines), -1, ""
	for _, r := range remove {
		i, problem := lineSaying(next, r)
		if i < 0 && listNumber.MatchString(r) { // it counted the lines itself
			i, problem = lineSaying(next, listNumber.ReplaceAllString(r, ""))
		}
		if i < 0 {
			why = problem
			continue
		}
		next, at = slices.Delete(next, i, i+1), i
	}
	if len(add) == 0 && why != "" && at < 0 {
		return no("Nothing changed. " + why)
	}
	fresh := slices.DeleteFunc(slices.Clone(add), func(l string) bool {
		return slices.ContainsFunc(next, func(have string) bool { return sameLine(have, l) })
	})
	if at < 0 || len(remove) != 1 {
		at = len(next)
	}
	next = slices.Insert(next, at, fresh...) // in the place of the one it replaces
	if slices.Equal(next, lines) {
		return no("Nothing changed: that is in your notes already.")
	}
	size := func(l []string) int { return utf8.RuneCountInString(strings.Join(l, "\n")) }
	if n := size(next); n > maxNotes && n > size(lines) {
		return no(fmt.Sprintf("Nothing changed: your notes are full, at %s characters. Remove a line that matters less in the same call.", number(maxNotes)))
	}
	if why != "" {
		return next, "Added, but nothing was removed. " + why, true
	}
	return next, noted, true
}

// lineSaying is the line a bot means: the same words, else the only one with
// those words in it.
func lineSaying(lines []string, says string) (int, string) {
	if i := slices.IndexFunc(lines, func(l string) bool { return sameLine(l, says) }); i >= 0 {
		return i, ""
	}
	at, n := -1, 0
	if says = bare(says); utf8.RuneCountInString(says) >= 4 {
		for i, l := range lines {
			if l = bare(l); strings.Contains(l, says) || (utf8.RuneCountInString(l) >= 8 && strings.Contains(says, l)) {
				at, n = i, n+1
			}
		}
	}
	switch n {
	case 0:
		return -1, "No line of your notes says that."
	case 1:
		return at, ""
	}
	return -1, fmt.Sprintf("%d lines of your notes say that. Give the whole line.", n)
}

func sameLine(a, b string) bool { return bare(a) == bare(b) }

// bare is a line without what a model writes one way or another.
func bare(s string) string { return strings.TrimRight(strings.ToLower(s), " .;,!") }

// bullet and listNumber are what stands before an item of a list.
var (
	bullet     = regexp.MustCompile(`^[-*•]\s+`)
	listNumber = regexp.MustCompile(`^(\d{1,2})[.)]\s+`)
)

// unnumbered takes the numbers off a list a bot wrote. "5. May: the rent is
// due." is none: a list has more than one line, and counts from 1.
func unnumbered(text string) string {
	var out []string
	numbers := false
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		if at := listNumber.FindStringSubmatch(l); at != nil && at[1] == strconv.Itoa(len(out)+1) {
			numbers, l = true, l[len(at[0]):]
		} else if !bullet.MatchString(l) {
			return text
		}
		out = append(out, l)
	}
	if !numbers || len(out) < 2 {
		return text
	}
	return strings.Join(out, "\n")
}

// noteLines are the lines of a note, without bullets, blanks and doubles.
func noteLines(text string) []string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		l = strings.Join(strings.Fields(fact.Sanitize(l)), " ")
		l = bullet.ReplaceAllString(l, "")
		if l == "" || l == "-" || slices.ContainsFunc(out, func(have string) bool { return sameLine(have, l) }) {
			continue
		}
		out = append(out, l)
	}
	return out
}

// noteInput reads remember's input. Small models call an input by another
// name, give a list for a text, and write "none" for nothing.
func noteInput(input json.RawMessage) (add, remove []string) {
	var in map[string]any
	_ = json.Unmarshal(input, &in)
	pick := func(names ...string) []string {
		for _, n := range names {
			if l := noteText(in[n]); len(l) > 0 {
				return l
			}
		}
		return nil
	}
	return pick("add", "text", "note", "notes", "line", "content", "memory", "remember", "new"), pick("remove", "delete", "forget", "replace", "old")
}

func noteText(v any) []string {
	var out []string
	switch v := v.(type) {
	case string:
		for _, l := range noteLines(unnumbered(v)) {
			switch strings.ToLower(l) {
			case "none", "null", "nothing", "n/a", "[]", "{}", `""`:
			default:
				out = append(out, l)
			}
		}
	case []any:
		var texts []string
		for _, x := range v {
			if s, ok := x.(string); ok {
				texts = append(texts, s)
			} else {
				out = append(out, noteText(x)...)
			}
		}
		if len(texts) > 0 {
			out = append(out, noteText(strings.Join(texts, "\n"))...)
		}
	case map[string]any:
		for _, k := range []string{"text", "add", "line", "note"} {
			if l := noteText(v[k]); len(l) > 0 {
				return l
			}
		}
	}
	return out
}

// rememberedWords says a change of the note in the chat.
func rememberedWords(added, removed []string) string {
	quote := func(list []string) string {
		out := make([]string, len(list))
		for i, l := range list {
			out[i] = "“" + cut(l, maxShownLine) + "”"
		}
		return strings.Join(out, ", ")
	}
	switch {
	case len(removed) == 0:
		return "It will remember: " + quote(added)
	case len(added) == 0:
		return "It no longer remembers: " + quote(removed)
	}
	return "It changed what it remembers: " + quote(removed) + " is now " + quote(added)
}

// used is what a conversation used until now, as the person knows it.
func used(t *txn, s session) ([]string, error) {
	list, err := rowsOf(t.ctx, t.tx, scanEntry, `SELECT rev, body FROM semper_bot_entries WHERE bot_id = ? AND entry_id >= ? AND entry_id < ?
		AND (json_extract(body, '$.steps') IS NOT NULL OR json_extract(body, '$.files') IS NOT NULL) ORDER BY rev`, s.BotID, s.ID+":", s.ID+";")
	if err != nil {
		return nil, err
	}
	var out []string
	add := func(name string) {
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	const file = "a file you attached"
	for _, e := range list {
		if len(e.Entry.Files) > 0 {
			add(file)
		}
		for _, st := range e.Entry.Steps {
			name, what, _ := strings.Cut(st.Tool, ": ")
			switch {
			case name == "Web":
				name = "the web"
			case name == "Semper" && what == plainName(toolOpen):
				name = file
			case name == "Semper":
				name = "your other agents"
			}
			add(name)
		}
	}
	return out, nil
}

// ---------- the note as the model reads it ----------

// notes is a note in its block, or what to say when it is empty.
func (rt *Runtime) notes(lead, body, empty string) string {
	lines := noteLines(rt.scrub(body))
	if len(lines) == 0 {
		return empty
	}
	return lead + "\n<notes>\n- " + inside(strings.Join(lines, "\n- ")) + "\n</notes>"
}

// notesFor is what a conversation is told about the bot's note now, and the
// version that is. Nothing when it knows, or began before bots had one.
func (rt *Runtime) notesFor(ctx context.Context, s session, began bool) (string, int64, error) {
	if !s.Setup.has(toolRemember) {
		return "", s.MemorySeen, nil
	}
	n, err := noteOf(ctx, rt.st.r, s.BotID)
	if err != nil || n.Version == s.MemorySeen {
		return "", s.MemorySeen, err
	}
	lead, empty := "Your notes from earlier chats and runs:", ""
	if began {
		lead = "Your notes changed since you read them last. They say now:"
	}
	if s.MemorySeen > 0 {
		empty = "Your notes are empty now: what they said no longer holds."
	}
	return rt.notes(lead, n.Body, empty), n.Version, nil
}

// scrub takes out every secret Semper knows, also one it learned after the
// note was written.
func (rt *Runtime) scrub(s string) string {
	if rt.o.Registry == nil {
		return s
	}
	return rt.o.Registry.Scrub(s)
}

// tells is a password in a sentence, as a bot notes it: "The password for the
// tracker is hunter2". One with no digit in it reads like any other word.
var tells = regexp.MustCompile(`(?i)\b(pass ?(?:word|phrase|code)|pin(?: code)?|(?:api|access|secret) key|secret|token)\b(?: ([^\s.:;,]+))?(?: [^\s.:;,]+){0,4}? (?:is|was)(?: now)?:? (\S*\d\S*)`)

var (
	// besides are the words after "token" or "password" that make it another
	// thing: a token limit, a password manager, Secret Santa.
	besides = regexp.MustCompile(`(?i)^(?:limits?|counts?|budgets?|usage|use|prices?|costs?|cap|totals?|window|quota|rate|spend|manager|policy|length|santa)$`)
	// amount is a number no password looks like: 12, or 51.5.
	amount = regexp.MustCompile(`^(?:\d{1,2}|\d+\.\d+)$`)
)

func (rt *Runtime) secret(s string) bool {
	for rest := s; ; {
		m := tells.FindStringSubmatchIndex(rest)
		if m == nil {
			return secrets.LooksLikeCredential(s, rt.o.Registry)
		}
		next, value := "", strings.TrimRight(rest[m[6]:m[7]], ".,;:!?)")
		if m[4] >= 0 {
			next = rest[m[4]:m[5]]
		}
		if !besides.MatchString(next) && !amount.MatchString(value) {
			return true
		}
		rest = rest[m[3]:] // another may come right after the word
	}
}
