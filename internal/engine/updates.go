package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dalton-hq/semper/internal/provider"
)

// Updates (DECISIONS 149): what changed in the tools Semper connects to and
// in each agent's setup. The reducer derives them from two roster inputs in a
// row, and from the version inputs the poller records when a tool's version
// changes, so a replay rebuilds the same rows with the same ids. They are
// information: never an interrupt, never a notification. Messages and runs
// are not updates; the Inbox and the threads have them.

// What an update says changed.
const (
	UpdateVersion         = "version"     // a tool's version: From, To
	UpdateAdded           = "added"       // a new agent at a provider Semper already read
	UpdateRenamed         = "renamed"     // From, To
	UpdateTitle           = "title"       // From, To
	UpdateDescription     = "description" // From, To
	UpdateLook            = "look"        // "shape color" From, To: the avatar names a provider sends, never drawn (DECISIONS 171)
	UpdateHidden          = "hidden"      // hidden in its provider's app
	UpdateShown           = "shown"
	UpdateMembers         = "members" // a group chat's members: Added, Removed
	UpdateGone            = "gone"    // removed from its provider
	UpdateBack            = "back"
	UpdateRoutineAdded    = "routine_added"    // Subject; To is its schedule
	UpdateRoutineRemoved  = "routine_removed"  // Subject; From is its schedule
	UpdateRoutineRenamed  = "routine_renamed"  // From, To
	UpdateRoutinePaused   = "routine_paused"   // Subject
	UpdateRoutineResumed  = "routine_resumed"  // Subject
	UpdateRoutineSchedule = "routine_schedule" // From, To: a schedule
	UpdateRoutinePrompt   = "routine_prompt"   // From, To
)

// CommandUpdatesSeen marks every update up to an input as seen.
const CommandUpdatesSeen = "updates_seen"

// maxUpdateText is the most of one value an update keeps.
const maxUpdateText = 2000

// VersionInput is the version of a provider's tool, as the poller read it
// (provider.Versioner). Recorded only when it differs from the last one.
type VersionInput struct {
	Version string `json:"version"`
}

// UpdateRow is one row of updates.
type UpdateRow struct {
	ID       string      `json:"id"`
	Provider provider.ID `json:"provider"`
	BotID    string      `json:"bot_id,omitempty"` // empty for a tool's own update
	Kind     string      `json:"kind"`
	// SubjectID and Subject name what inside the agent changed: a routine,
	// by its id and its name as it is now.
	SubjectID string   `json:"subject_id,omitempty"`
	Subject   string   `json:"subject,omitempty"`
	From      string   `json:"from,omitempty"`
	To        string   `json:"to,omitempty"`
	Added     []string `json:"added,omitempty"`   // a group's new members, by bot id
	Removed   []string `json:"removed,omitempty"` // and the ones that left
	// First marks the first version Semper saw of a tool: how it is, not a
	// change. Lists of updates leave it out.
	First    bool      `json:"first,omitempty"`
	At       time.Time `json:"at"` // when Semper noticed: the input's time
	InputSeq int64     `json:"input_seq"`
	Ord      int       `json:"ord"` // its place among the updates of one input
}

// UpdatesSeenRow is how far the person has looked: every update of an input
// up to ThroughSeq is seen.
type UpdatesSeenRow struct {
	ThroughSeq int64     `json:"through_seq"`
	At         time.Time `json:"at"`
}

func (r *reducer) emitUpdate(u UpdateRow) {
	u.Provider, u.At, u.InputSeq = r.in.Provider, r.in.At, r.in.Seq
	u.Ord = r.updates
	r.updates++
	u.ID = ID("upd", string(u.Provider), u.BotID, u.Kind, u.SubjectID, strconv.FormatInt(u.InputSeq, 10), strconv.Itoa(u.Ord))
	u.From, u.To = clipUpdate(u.From), clipUpdate(u.To)
	r.emit(Event{Type: EvUpdateRecorded, Update: &u})
}

func clipUpdate(s string) string {
	if utf8.RuneCountInString(s) <= maxUpdateText {
		return s
	}
	return string([]rune(s)[:maxUpdateText-1]) + "…"
}

// version records a tool's version: the first one Semper sees as how it is,
// a new one as an update from the last.
func (r *reducer) version() {
	v := strings.TrimSpace(r.in.Version.Version)
	if v == "" {
		return
	}
	cur, ok := r.m.ToolVersion(r.in.Provider)
	if ok && cur.To == v {
		return
	}
	u := UpdateRow{Kind: UpdateVersion, To: v, First: !ok}
	if ok {
		u.From = cur.To
	}
	r.emitUpdate(u)
}

// rosterSeen is what the provider's agents carried before this roster, for
// telling a first or failed read from a change.
type rosterSeen struct {
	known          bool // the provider had agents: a new one is news
	routinesBefore bool // some agent had routines
	routinesAfter  bool // some agent in this roster has routines
	looksBefore    bool // some agent had a look of its own
}

func newRosterSeen(before []BotRow, roster []provider.Bot) rosterSeen {
	s := rosterSeen{known: len(before) > 0}
	for _, b := range before {
		s.routinesBefore = s.routinesBefore || (!b.Gone && len(b.Routines) > 0)
		s.looksBefore = s.looksBefore || b.AvatarShape != "" || b.AvatarColor != ""
	}
	for _, b := range roster {
		s.routinesAfter = s.routinesAfter || len(b.Routines) > 0
	}
	return s
}

// agentUpdates says what changed in one agent between two rosters. A field
// is compared only once a roster filled the row: an agent Semper first met
// in its history has no name yet.
func (r *reducer) agentUpdates(cur, next BotRow, exists bool, seen rosterSeen) {
	id := next.BotID
	if !exists {
		if seen.known {
			r.emitUpdate(UpdateRow{BotID: id, Kind: UpdateAdded, To: next.Name})
		}
		return
	}
	if cur.Gone {
		r.emitUpdate(UpdateRow{BotID: id, Kind: UpdateBack, To: next.Name})
	}
	if cur.Name == "" && len(cur.Raw) == 0 {
		return
	}
	if cur.Name != next.Name && cur.Name != "" && next.Name != "" {
		r.emitUpdate(UpdateRow{BotID: id, Kind: UpdateRenamed, From: cur.Name, To: next.Name})
	}
	// A title that only mirrors the name changes with it: the rename says it.
	if cur.Title != next.Title && !(cur.Title == cur.Name && next.Title == next.Name) {
		r.emitUpdate(UpdateRow{BotID: id, Kind: UpdateTitle, From: cur.Title, To: next.Title})
	}
	if cur.Description != next.Description {
		r.emitUpdate(UpdateRow{BotID: id, Kind: UpdateDescription, From: cur.Description, To: next.Description})
	}
	// A look someone gave the agent in its tool, or changed, is news. A look
	// that goes is the pick an older Semper stored for an agent with none of
	// its own (DECISIONS 145, dropped by 171), and the first roster with any
	// look is Semper starting to read them: neither is a change in the tool.
	if seen.looksBefore && look(next) != "" && look(cur) != look(next) {
		r.emitUpdate(UpdateRow{BotID: id, Kind: UpdateLook, From: look(cur), To: look(next)})
	}
	switch {
	case !cur.Hidden && next.Hidden:
		r.emitUpdate(UpdateRow{BotID: id, Kind: UpdateHidden})
	case cur.Hidden && !next.Hidden:
		r.emitUpdate(UpdateRow{BotID: id, Kind: UpdateShown})
	}
	if cur.IsGroup && next.IsGroup {
		if added, removed := setDiff(cur.MemberIDs, next.MemberIDs); len(added)+len(removed) > 0 {
			r.emitUpdate(UpdateRow{BotID: id, Kind: UpdateMembers, Added: added, Removed: removed})
		}
	}
	// Every routine of the provider appearing or going at once is a first
	// read, or one that failed or was switched off: not a change.
	if seen.routinesBefore && seen.routinesAfter {
		r.routineUpdates(id, cur.Routines, next.Routines)
	}
}

func look(b BotRow) string { return strings.TrimSpace(b.AvatarShape + " " + b.AvatarColor) }

// setDiff returns what b has that a has not, and what a has that b has not, sorted.
func setDiff(a, b []string) (added, removed []string) {
	in := func(xs []string) map[string]bool {
		m := map[string]bool{}
		for _, x := range xs {
			m[x] = true
		}
		return m
	}
	ia, ib := in(a), in(b)
	for x := range ib {
		if !ia[x] {
			added = append(added, x)
		}
	}
	for x := range ia {
		if !ib[x] {
			removed = append(removed, x)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	return added, removed
}

// routineUpdates compares one agent's routines by id, in id order.
func (r *reducer) routineUpdates(botID string, cur, next []provider.Routine) {
	before := map[string]provider.Routine{}
	for _, rt := range cur {
		before[rt.ID] = rt
	}
	after := map[string]provider.Routine{}
	for _, rt := range next {
		after[rt.ID] = rt
	}
	ids := make([]string, 0, len(before)+len(after))
	for id := range before {
		ids = append(ids, id)
	}
	for id := range after {
		if _, ok := before[id]; !ok {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, rid := range ids {
		a, had := before[rid]
		b, has := after[rid]
		u := UpdateRow{BotID: botID, SubjectID: rid, Subject: b.Name}
		switch {
		case !had:
			u.Kind, u.To = UpdateRoutineAdded, scheduleText(b)
			r.emitUpdate(u)
			continue
		case !has:
			u.Kind, u.Subject, u.From = UpdateRoutineRemoved, a.Name, scheduleText(a)
			r.emitUpdate(u)
			continue
		}
		if a.Name != b.Name {
			u.Kind, u.From, u.To = UpdateRoutineRenamed, a.Name, b.Name
			r.emitUpdate(u)
		}
		switch {
		case a.State == provider.RoutineActive && b.State == provider.RoutinePaused:
			r.emitUpdate(UpdateRow{BotID: botID, SubjectID: rid, Subject: b.Name, Kind: UpdateRoutinePaused})
		case a.State == provider.RoutinePaused && b.State == provider.RoutineActive:
			r.emitUpdate(UpdateRow{BotID: botID, SubjectID: rid, Subject: b.Name, Kind: UpdateRoutineResumed})
		}
		if rescheduled(a, b) {
			r.emitUpdate(UpdateRow{BotID: botID, SubjectID: rid, Subject: b.Name, Kind: UpdateRoutineSchedule, From: scheduleText(a), To: scheduleText(b)})
		}
		// A prompt Semper starts or stops reading is not a new prompt.
		if a.Prompt != b.Prompt && a.Prompt != "" && b.Prompt != "" {
			r.emitUpdate(UpdateRow{BotID: botID, SubjectID: rid, Subject: b.Name, Kind: UpdateRoutinePrompt, From: a.Prompt, To: b.Prompt})
		}
	}
}

// scheduleText is a routine's schedule as one value: its cron with its zone
// ("CRON_TZ=Europe/Paris 0 9 * * *"), else the provider's words.
func scheduleText(rt provider.Routine) string {
	if rt.Schedule == "" {
		return rt.ScheduleNote
	}
	if rt.TimeZone != "" {
		return "CRON_TZ=" + rt.TimeZone + " " + rt.Schedule
	}
	return rt.Schedule
}

var rawCron = regexp.MustCompile(`^(CRON_TZ=\S+\s+)?[\d*/,?-]+(\s+[\w*/,?#-]+){4}$`)

// rescheduled reports a new schedule. Semper compares the provider's words
// as words: a raw cron in one and words in the other is the same schedule
// read another way, not a new one.
func rescheduled(a, b provider.Routine) bool {
	if a.Schedule != b.Schedule || a.TimeZone != b.TimeZone {
		return true
	}
	if a.Schedule != "" || a.ScheduleNote == b.ScheduleNote {
		return false // the cron is the schedule; its words may change on their own
	}
	return rawCron.MatchString(strings.TrimSpace(a.ScheduleNote)) == rawCron.MatchString(strings.TrimSpace(b.ScheduleNote))
}

// updatesSeen moves the seen mark forward; it never goes back.
func (r *reducer) updatesSeen(c *CommandInput) {
	if c.SeenThrough <= r.m.UpdatesSeen().ThroughSeq {
		return
	}
	r.emit(Event{Type: EvUpdatesSeen, UpdatesSeen: &UpdatesSeenRow{ThroughSeq: c.SeenThrough, At: r.in.At}})
}

// RecordVersion records a tool's version when it is not the one Semper has.
func (w *Writer) RecordVersion(ctx context.Context, p provider.ID, version string) error {
	version = strings.TrimSpace(version)
	if version == "" {
		return nil
	}
	return w.submit(ctx, job{fn: func(tx Tx, at time.Time, out *[]Event) error {
		if cur, ok := tx.ToolVersion(p); ok && cur.To == version {
			return tx.Err()
		}
		if err := tx.Err(); err != nil {
			return err
		}
		return record(tx, Input{At: at, Kind: InputProvider, Provider: p, Version: &VersionInput{Version: version}}, out)
	}})
}

// RecordUpdatesSeen marks every update up to an input as seen, at most the
// newest there is, and returns the mark as it is after. A mark that would not
// move records nothing.
func (w *Writer) RecordUpdatesSeen(ctx context.Context, through int64) (UpdatesSeenRow, error) {
	var out UpdatesSeenRow
	err := w.submit(ctx, job{fn: func(tx Tx, at time.Time, evs *[]Event) error {
		cur := tx.UpdatesSeen()
		through := min(through, tx.NewestUpdateSeq())
		if err := tx.Err(); err != nil {
			return err
		}
		if through <= cur.ThroughSeq {
			out = cur
			return nil
		}
		c := CommandInput{Kind: CommandUpdatesSeen, SeenThrough: through}
		if err := record(tx, Input{At: at, Kind: InputCommand, Command: &c}, evs); err != nil {
			return fmt.Errorf("record %s: %w", c.Kind, err)
		}
		out = tx.UpdatesSeen()
		return tx.Err()
	}})
	return out, err
}

// ---- Model ----

func (m *Model) Update(id string) (UpdateRow, bool) {
	if u, ok := m.updates[id]; ok {
		return u, true
	}
	if m.base != nil {
		return m.base.Update(id)
	}
	return UpdateRow{}, false
}

func newerUpdate(a, b UpdateRow) bool {
	if a.InputSeq != b.InputSeq {
		return a.InputSeq > b.InputSeq
	}
	return a.Ord > b.Ord
}

// ToolVersion is a tool's newest version row, the first sighting too.
func (m *Model) ToolVersion(p provider.ID) (UpdateRow, bool) {
	var best UpdateRow
	found := false
	if m.base != nil {
		best, found = m.base.ToolVersion(p)
	}
	for _, u := range m.updates {
		if u.Provider == p && u.Kind == UpdateVersion && (!found || newerUpdate(u, best)) {
			best, found = u, true
		}
	}
	return best, found
}

func (m *Model) UpdatesSeen() UpdatesSeenRow {
	if m.seen != nil {
		return *m.seen
	}
	if m.base != nil {
		return m.base.UpdatesSeen()
	}
	return UpdatesSeenRow{}
}

// NewestUpdateSeq is the input of the newest update that is a change.
func (m *Model) NewestUpdateSeq() int64 {
	var n int64
	if m.base != nil {
		n = m.base.NewestUpdateSeq()
	}
	for _, u := range m.updates {
		if !u.First {
			n = max(n, u.InputSeq)
		}
	}
	return n
}

// ---- SQLite (migration 0014) ----

const updateCols = `id, provider, bot_id, kind, subject_id, subject, from_value, to_value, added, removed, first, at, input_seq, ord`

func scanUpdate(sc interface{ Scan(...any) error }) (UpdateRow, error) {
	var u UpdateRow
	var added, removed sql.NullString
	var first int
	var at int64
	if err := sc.Scan(&u.ID, &u.Provider, &u.BotID, &u.Kind, &u.SubjectID, &u.Subject, &u.From, &u.To, &added, &removed,
		&first, &at, &u.InputSeq, &u.Ord); err != nil {
		return UpdateRow{}, err
	}
	if added.Valid {
		if err := json.Unmarshal([]byte(added.String), &u.Added); err != nil {
			return UpdateRow{}, fmt.Errorf("update %s added: %w", u.ID, err)
		}
	}
	if removed.Valid {
		if err := json.Unmarshal([]byte(removed.String), &u.Removed); err != nil {
			return UpdateRow{}, fmt.Errorf("update %s removed: %w", u.ID, err)
		}
	}
	u.First, u.At = first == 1, fromMs(at)
	return u, nil
}

func idList(ids []string) sql.NullString {
	if len(ids) == 0 {
		return sql.NullString{}
	}
	b, _ := json.Marshal(ids)
	return sql.NullString{String: string(b), Valid: true}
}

func (t *sqlTx) Update(id string) (UpdateRow, bool) {
	u, err := scanUpdate(t.tx.QueryRowContext(t.ctx, `SELECT `+updateCols+` FROM updates WHERE id = ?`, id))
	return u, t.found(err)
}

func (t *sqlTx) ToolVersion(p provider.ID) (UpdateRow, bool) {
	u, err := scanUpdate(t.tx.QueryRowContext(t.ctx, `SELECT `+updateCols+` FROM updates WHERE provider = ? AND kind = ?
		ORDER BY input_seq DESC, ord DESC LIMIT 1`, p, UpdateVersion))
	return u, t.found(err)
}

func (t *sqlTx) UpdatesSeen() UpdatesSeenRow {
	s, err := scanSeen(t.tx.QueryRowContext(t.ctx, `SELECT through_seq, at FROM updates_seen WHERE id = 1`))
	if errors.Is(err, sql.ErrNoRows) {
		return UpdatesSeenRow{}
	}
	t.fail(err)
	return s
}

func (t *sqlTx) NewestUpdateSeq() int64 {
	var n sql.NullInt64
	t.fail(t.tx.QueryRowContext(t.ctx, `SELECT MAX(input_seq) FROM updates WHERE first = 0`).Scan(&n))
	return n.Int64
}

func scanSeen(sc interface{ Scan(...any) error }) (UpdatesSeenRow, error) {
	var s UpdatesSeenRow
	var at int64
	err := sc.Scan(&s.ThroughSeq, &at)
	s.At = fromMs(at)
	return s, err
}

func (t *sqlTx) applyUpdate(u *UpdateRow) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO updates (`+updateCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET provider = excluded.provider, bot_id = excluded.bot_id, kind = excluded.kind,
		subject_id = excluded.subject_id, subject = excluded.subject, from_value = excluded.from_value, to_value = excluded.to_value,
		added = excluded.added, removed = excluded.removed, first = excluded.first, at = excluded.at,
		input_seq = excluded.input_seq, ord = excluded.ord`,
		u.ID, u.Provider, u.BotID, u.Kind, u.SubjectID, u.Subject, u.From, u.To, idList(u.Added), idList(u.Removed),
		boolInt(u.First), ms(u.At), u.InputSeq, u.Ord)
	return err
}

func (t *sqlTx) applySeen(s *UpdatesSeenRow) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO updates_seen (id, through_seq, at) VALUES (1, ?, ?)
		ON CONFLICT (id) DO UPDATE SET through_seq = excluded.through_seq, at = excluded.at`, s.ThroughSeq, ms(s.At))
	return err
}

func loadUpdates(ctx context.Context, q Queryer, m *Model) error {
	us, err := queryAll(ctx, q, `SELECT `+updateCols+` FROM updates`, scanUpdate)
	if err != nil {
		return fmt.Errorf("updates: %w", err)
	}
	for i := range us {
		m.Apply(Event{Update: &us[i]})
	}
	s, err := scanSeen(q.QueryRowContext(ctx, `SELECT through_seq, at FROM updates_seen WHERE id = 1`))
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return fmt.Errorf("updates_seen: %w", err)
	default:
		m.Apply(Event{UpdatesSeen: &s})
	}
	return nil
}

// UpdateFilter narrows a list of updates.
type UpdateFilter struct {
	Provider  provider.ID // with BotID: one agent's; alone: everything of one provider
	BotID     string
	ToolsOnly bool  // a tool's own updates only
	BeforeSeq int64 // only updates of inputs before this one: the next page
	Limit     int   // default 100, at most 500
}

// Updates lists updates newest first, without first sightings.
func Updates(ctx context.Context, q Queryer, f UpdateFilter) ([]UpdateRow, error) {
	where := []string{"first = 0"}
	var args []any
	if f.Provider != "" {
		where, args = append(where, "provider = ?"), append(args, f.Provider)
	}
	if f.BotID != "" {
		where, args = append(where, "bot_id = ?"), append(args, f.BotID)
	}
	if f.ToolsOnly {
		where = append(where, "bot_id = ''")
	}
	if f.BeforeSeq > 0 {
		where, args = append(where, "input_seq < ?"), append(args, f.BeforeSeq)
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	limit = min(limit, 500)
	args = append(args, limit)
	out, err := queryAll(ctx, q, `SELECT `+updateCols+` FROM updates WHERE `+strings.Join(where, " AND ")+`
		ORDER BY input_seq DESC, ord ASC LIMIT ?`, scanUpdate, args...)
	if err != nil {
		return nil, fmt.Errorf("updates: %w", err)
	}
	return out, nil
}

// ToolVersions returns each tool's newest version row: To is the version,
// From the one before it, First when it is the first Semper saw.
func ToolVersions(ctx context.Context, q Queryer) (map[provider.ID]UpdateRow, error) {
	rows, err := queryAll(ctx, q, `SELECT `+updateCols+` FROM updates WHERE kind = ? ORDER BY input_seq, ord`, scanUpdate, UpdateVersion)
	if err != nil {
		return nil, fmt.Errorf("tool versions: %w", err)
	}
	out := map[provider.ID]UpdateRow{}
	for _, u := range rows {
		out[u.Provider] = u
	}
	return out, nil
}

// UpdatesSeenState returns the seen mark and how many updates came after it.
func UpdatesSeenState(ctx context.Context, q Queryer) (UpdatesSeenRow, int, error) {
	s, err := scanSeen(q.QueryRowContext(ctx, `SELECT through_seq, at FROM updates_seen WHERE id = 1`))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return UpdatesSeenRow{}, 0, fmt.Errorf("updates_seen: %w", err)
	}
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM updates WHERE first = 0 AND input_seq > ?`, s.ThroughSeq).Scan(&n); err != nil {
		return UpdatesSeenRow{}, 0, fmt.Errorf("unseen updates: %w", err)
	}
	return s, n, nil
}
