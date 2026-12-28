package engine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Saved groups (DECISIONS 050): a name, up to
// 10 agents from any provider, and a note. Saving and archiving are command
// inputs, so a replay rebuilds every group with the same id, and every past
// send still says which group it went to.

// Group commands.
const (
	CommandGroupSave    = "group_save"
	CommandGroupArchive = "group_archive"
)

// MaxGroupMembers is the send cap: a group and a send move together.
const MaxGroupMembers = MaxBatch

var (
	// ErrStaleGroup refuses an edit made on an older version of a group.
	ErrStaleGroup = errors.New("the group changed since it was read")
	// ErrGroupNameTaken refuses a name another group that is not archived has.
	ErrGroupNameTaken = errors.New("another group has this name")
)

// GroupCommand is a group as the person saved it, or an archive or restore
// (Archived). Members are bot keys ("provider:id"), in the order picked,
// never resolved when saved.
type GroupCommand struct {
	ID         string   `json:"id"`
	Name       string   `json:"name,omitempty"`
	Members    []string `json:"members,omitempty"`
	Note       string   `json:"note,omitempty"`
	CopiedFrom string   `json:"copied_from,omitempty"`
	Archived   bool     `json:"archived,omitempty"`
}

// GroupRow is one row of agent_groups.
type GroupRow struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Members    []string   `json:"members"`
	Note       string     `json:"note"`
	CopiedFrom string     `json:"copied_from,omitempty"`
	Version    string     `json:"version"` // content hash, checked on edits
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	Archived   bool       `json:"archived"`
}

// groupVersion hashes what a person edits, so an edit made on an older
// version can be refused. When it was last used is not part of it.
func groupVersion(g GroupRow) string {
	b, _ := json.Marshal(struct {
		Name, Note, CopiedFrom string
		Members                []string
		Archived               bool
	}{g.Name, g.Note, g.CopiedFrom, g.Members, g.Archived})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// groupCommand handles a save or an archive. The reducer checks only what it
// needs (an id, a group to archive), so a stricter API later never drops a
// saved group on replay.
func (r *reducer) groupCommand(c *CommandInput) {
	gc := c.Group
	if gc == nil || gc.ID == "" {
		return
	}
	g, exists := r.m.Group(gc.ID)
	switch c.Kind {
	case CommandGroupSave:
		if !exists {
			g = GroupRow{ID: gc.ID, CreatedAt: r.in.At}
		}
		g.Name, g.Note, g.CopiedFrom = gc.Name, gc.Note, gc.CopiedFrom
		g.Members = append([]string{}, gc.Members...)
		g.UpdatedAt = r.in.At
		g.Version = groupVersion(g)
		r.emit(Event{Type: EvGroupSaved, Group: &g})
	case CommandGroupArchive:
		if !exists || g.Archived == gc.Archived {
			return
		}
		g.Archived, g.UpdatedAt = gc.Archived, r.in.At
		g.Version = groupVersion(g)
		r.emit(Event{Type: EvGroupArchived, Group: &g})
	}
}

// groupUsed marks a group used by a send that names it.
func (r *reducer) groupUsed(id string) {
	if id == "" {
		return
	}
	g, ok := r.m.Group(id)
	if !ok {
		return
	}
	at := r.in.At
	g.LastUsedAt = &at
	r.emit(Event{Type: EvGroupUsed, Group: &g})
}

// RecordGroup records a group command and returns the group as it is after
// the commit. Checks that need the current groups run in the writer, so two
// devices editing at once cannot both pass them: an edit or archive with a
// baseVersion must match the group's version (ErrStaleGroup), a group to
// edit or archive must exist (ErrNotFound), and a name must not be taken by
// another group that is not archived (ErrGroupNameTaken).
func (w *Writer) RecordGroup(ctx context.Context, c CommandInput, baseVersion string) (GroupRow, error) {
	if (c.Kind != CommandGroupSave && c.Kind != CommandGroupArchive) || c.Group == nil {
		return GroupRow{}, fmt.Errorf("record group: %q is not a group command", c.Kind)
	}
	gc := c.Group
	var out GroupRow
	err := w.submit(ctx, job{fn: func(tx Tx, at time.Time, evs *[]Event) error {
		cur, exists := tx.Group(gc.ID)
		switch {
		case gc.ID == "":
			return fmt.Errorf("a group needs an id: %w", ErrNotFound)
		case !exists && (c.Kind == CommandGroupArchive || baseVersion != ""):
			return fmt.Errorf("group %s: %w", gc.ID, ErrNotFound)
		case exists && baseVersion != "" && baseVersion != cur.Version:
			return ErrStaleGroup
		}
		name := gc.Name
		if c.Kind == CommandGroupArchive {
			name = cur.Name
		}
		if !(c.Kind == CommandGroupArchive && gc.Archived) {
			for _, g := range tx.Groups() {
				if g.ID != gc.ID && !g.Archived && strings.EqualFold(strings.TrimSpace(g.Name), strings.TrimSpace(name)) {
					return ErrGroupNameTaken
				}
			}
		}
		in := Input{At: at, Kind: InputCommand, Command: &c}
		if err := record(tx, in, evs); err != nil {
			return fmt.Errorf("record %s: %w", c.Kind, err)
		}
		out, _ = tx.Group(gc.ID)
		return tx.Err()
	}})
	return out, err
}

// ---- SQLite (migration 0007) ----

const groupCols = `id, name, members, note, copied_from, version, created_at, updated_at, last_used_at, archived`

func scanGroup(sc interface{ Scan(...any) error }) (GroupRow, error) {
	var g GroupRow
	var members string
	var copied sql.NullString
	var created, updated int64
	var used sql.NullInt64
	var archived int
	if err := sc.Scan(&g.ID, &g.Name, &members, &g.Note, &copied, &g.Version, &created, &updated, &used, &archived); err != nil {
		return GroupRow{}, err
	}
	if err := json.Unmarshal([]byte(members), &g.Members); err != nil {
		return GroupRow{}, fmt.Errorf("members: %w", err)
	}
	g.CopiedFrom, g.CreatedAt, g.UpdatedAt, g.LastUsedAt, g.Archived = copied.String, fromMs(created), fromMs(updated), timePtr(used), archived == 1
	return g, nil
}

func (t *sqlTx) Group(id string) (GroupRow, bool) {
	g, err := scanGroup(t.tx.QueryRowContext(t.ctx, `SELECT `+groupCols+` FROM agent_groups WHERE id = ?`, id))
	return g, t.found(err)
}

func (t *sqlTx) Groups() []GroupRow {
	out, err := queryAll(t.ctx, t.tx, `SELECT `+groupCols+` FROM agent_groups ORDER BY id`, scanGroup)
	t.fail(err)
	return out
}

func (t *sqlTx) applyGroup(g *GroupRow) error {
	members, _ := json.Marshal(nonNil(g.Members))
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO agent_groups (`+groupCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET name = excluded.name, members = excluded.members, note = excluded.note,
		copied_from = excluded.copied_from, version = excluded.version, created_at = excluded.created_at,
		updated_at = excluded.updated_at, last_used_at = excluded.last_used_at, archived = excluded.archived`,
		g.ID, g.Name, string(members), g.Note, nullStr(g.CopiedFrom), g.Version, ms(g.CreatedAt), ms(g.UpdatedAt),
		msPtr(g.LastUsedAt), boolInt(g.Archived))
	return err
}

func loadGroups(ctx context.Context, q Queryer, m *Model) error {
	groups, err := AllGroups(ctx, q)
	if err != nil {
		return err
	}
	for i := range groups {
		m.Apply(Event{Group: &groups[i]})
	}
	return nil
}

// AllGroups returns every group, archived ones too: most recently used
// first, then newest.
func AllGroups(ctx context.Context, q Queryer) ([]GroupRow, error) {
	out, err := queryAll(ctx, q, `SELECT `+groupCols+` FROM agent_groups`, scanGroup)
	if err != nil {
		return nil, fmt.Errorf("groups: %w", err)
	}
	SortGroups(out)
	return out, nil
}

// GroupByID returns one group.
func GroupByID(ctx context.Context, q Queryer, id string) (GroupRow, bool, error) {
	g, err := scanGroup(q.QueryRowContext(ctx, `SELECT `+groupCols+` FROM agent_groups WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return GroupRow{}, false, nil
	}
	return g, err == nil, err
}

// SortGroups orders groups most recently used first, then by when they were
// made, newest first.
func SortGroups(gs []GroupRow) {
	used := func(g GroupRow) time.Time {
		if g.LastUsedAt != nil {
			return *g.LastUsedAt
		}
		return g.CreatedAt
	}
	sort.SliceStable(gs, func(i, j int) bool {
		a, b := used(gs[i]), used(gs[j])
		if !a.Equal(b) {
			return a.After(b)
		}
		return gs[i].ID < gs[j].ID
	})
}
