package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// Favorites (DECISIONS 114): an agent or a saved group starred to keep it at
// the top of the sidebar. Starring and unstarring are command inputs, so a
// replay rebuilds them and every app on this Semper shows the same ones. A
// star stays when its agent leaves its provider or its group is archived:
// the apps leave those out of Favorites until they come back.

// CommandFavorite stars or unstars one agent or group.
const CommandFavorite = "favorite"

// What a favorite names.
const (
	FavoriteAgent = "agent" // Ref is a bot key, "provider:id"
	FavoriteGroup = "group" // Ref is a saved group's id
)

// ErrFavoriteUnavailable refuses a star for an agent removed from its
// provider or a group that is archived: it would not show.
var ErrFavoriteUnavailable = errors.New("it cannot be starred now")

// FavoriteCommand is a star or an unstar, as the person gave it.
type FavoriteCommand struct {
	Kind    string `json:"kind"`
	Ref     string `json:"ref"`
	Starred bool   `json:"starred"`
}

// FavoriteRow is one row of favorites.
type FavoriteRow struct {
	Kind      string    `json:"kind"`
	Ref       string    `json:"ref"`
	Starred   bool      `json:"starred"`
	StarredAt time.Time `json:"starred_at"` // when it was last starred
	// StarredSeq is the input that last starred it: Favorites are in this
	// order, so two stars recorded in the same millisecond keep theirs.
	StarredSeq int64     `json:"starred_seq"`
	UpdatedAt  time.Time `json:"updated_at"`
}

func favoriteKey(kind, ref string) string { return kind + "\x00" + ref }

func favoriteKind(kind string) bool { return kind == FavoriteAgent || kind == FavoriteGroup }

// favoriteCommand handles a star or an unstar. The reducer checks only that
// it names an agent or a group, so a stricter API later never drops a star
// on replay. A command that changes nothing makes no event: a second star
// keeps its place.
func (r *reducer) favoriteCommand(c *CommandInput) {
	fc := c.Favorite
	if fc == nil || fc.Ref == "" || !favoriteKind(fc.Kind) {
		return
	}
	cur, ok := r.m.Favorite(fc.Kind, fc.Ref)
	switch {
	case fc.Starred && !(ok && cur.Starred):
		f := FavoriteRow{Kind: fc.Kind, Ref: fc.Ref, Starred: true, StarredAt: r.in.At, StarredSeq: r.in.Seq, UpdatedAt: r.in.At}
		r.emit(Event{Type: EvFavoriteStarred, Favorite: &f})
	case !fc.Starred && ok && cur.Starred:
		cur.Starred, cur.UpdatedAt = false, r.in.At
		r.emit(Event{Type: EvFavoriteUnstarred, Favorite: &cur})
	}
}

// RecordFavorite records a star or an unstar and returns the favorite as it
// is after the commit. Checks that need the current state run in the writer:
// a star needs an agent Semper knows that is still at its provider, or a
// group that is not archived (ErrNotFound, ErrFavoriteUnavailable). An
// unstar needs neither, so a gone agent's star can go. A command that would
// change nothing records nothing and returns the favorite as it is.
func (w *Writer) RecordFavorite(ctx context.Context, c CommandInput) (FavoriteRow, error) {
	if c.Kind != CommandFavorite || c.Favorite == nil {
		return FavoriteRow{}, fmt.Errorf("record favorite: %q is not a favorite command", c.Kind)
	}
	fc := *c.Favorite
	c.Favorite = &fc
	var out FavoriteRow
	err := w.submit(ctx, job{fn: func(tx Tx, at time.Time, evs *[]Event) error {
		if fc.Ref == "" || !favoriteKind(fc.Kind) {
			return fmt.Errorf("a favorite needs an agent or a group: %w", ErrNotFound)
		}
		cur, exists := tx.Favorite(fc.Kind, fc.Ref)
		if !exists {
			cur = FavoriteRow{Kind: fc.Kind, Ref: fc.Ref}
		}
		if cur.Starred == fc.Starred {
			out = cur
			return tx.Err()
		}
		if fc.Starred {
			if err := favoriteTarget(tx, fc); err != nil {
				return err
			}
		}
		in := Input{At: at, Kind: InputCommand, Command: &c}
		if err := record(tx, in, evs); err != nil {
			return fmt.Errorf("record %s: %w", c.Kind, err)
		}
		out, _ = tx.Favorite(fc.Kind, fc.Ref)
		return tx.Err()
	}})
	return out, err
}

// favoriteTarget checks that what a star names shows in the sidebar now.
func favoriteTarget(tx Tx, fc FavoriteCommand) error {
	switch fc.Kind {
	case FavoriteAgent:
		p, id, ok := strings.Cut(fc.Ref, ":")
		if !ok || p == "" || id == "" {
			return fmt.Errorf("agent %q: %w", fc.Ref, ErrNotFound)
		}
		b, found := tx.Bot(provider.ID(p), id)
		switch {
		case !found:
			return fmt.Errorf("agent %s: %w", fc.Ref, ErrNotFound)
		case b.Gone:
			return fmt.Errorf("agent %s left its provider: %w", fc.Ref, ErrFavoriteUnavailable)
		}
	case FavoriteGroup:
		g, found := tx.Group(fc.Ref)
		switch {
		case !found:
			return fmt.Errorf("group %s: %w", fc.Ref, ErrNotFound)
		case g.Archived:
			return fmt.Errorf("group %s is archived: %w", fc.Ref, ErrFavoriteUnavailable)
		}
	}
	return nil
}

func (m *Model) Favorite(kind, ref string) (FavoriteRow, bool) {
	if f, ok := m.favorites[favoriteKey(kind, ref)]; ok {
		return f, true
	}
	if m.base != nil {
		return m.base.Favorite(kind, ref)
	}
	return FavoriteRow{}, false
}

func (m *Model) Favorites() []FavoriteRow {
	byKey := map[string]FavoriteRow{}
	if m.base != nil {
		for _, f := range m.base.Favorites() {
			byKey[favoriteKey(f.Kind, f.Ref)] = f
		}
	}
	for k, f := range m.favorites {
		byKey[k] = f
	}
	out := make([]FavoriteRow, 0, len(byKey))
	for _, k := range sortedKeys(byKey) {
		out = append(out, byKey[k])
	}
	return out
}

// SortFavorites orders favorites as the sidebar shows them: the oldest star
// first, by the input that starred it.
func SortFavorites(fs []FavoriteRow) {
	sort.SliceStable(fs, func(i, j int) bool {
		if fs[i].StarredSeq != fs[j].StarredSeq {
			return fs[i].StarredSeq < fs[j].StarredSeq
		}
		return favoriteKey(fs[i].Kind, fs[i].Ref) < favoriteKey(fs[j].Kind, fs[j].Ref)
	})
}

// ---- SQLite (migration 0010) ----

const favoriteCols = `kind, ref, starred, starred_at, starred_seq, updated_at`

func scanFavorite(sc interface{ Scan(...any) error }) (FavoriteRow, error) {
	var f FavoriteRow
	var starred int
	var at, updated int64
	if err := sc.Scan(&f.Kind, &f.Ref, &starred, &at, &f.StarredSeq, &updated); err != nil {
		return FavoriteRow{}, err
	}
	f.Starred, f.StarredAt, f.UpdatedAt = starred == 1, fromMs(at), fromMs(updated)
	return f, nil
}

func (t *sqlTx) Favorite(kind, ref string) (FavoriteRow, bool) {
	f, err := scanFavorite(t.tx.QueryRowContext(t.ctx, `SELECT `+favoriteCols+` FROM favorites WHERE kind = ? AND ref = ?`, kind, ref))
	return f, t.found(err)
}

func (t *sqlTx) Favorites() []FavoriteRow {
	out, err := queryAll(t.ctx, t.tx, `SELECT `+favoriteCols+` FROM favorites ORDER BY kind, ref`, scanFavorite)
	t.fail(err)
	return out
}

func (t *sqlTx) applyFavorite(f *FavoriteRow) error {
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO favorites (`+favoriteCols+`) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (kind, ref) DO UPDATE SET starred = excluded.starred, starred_at = excluded.starred_at,
		starred_seq = excluded.starred_seq, updated_at = excluded.updated_at`,
		f.Kind, f.Ref, boolInt(f.Starred), ms(f.StarredAt), f.StarredSeq, ms(f.UpdatedAt))
	return err
}

func loadFavorites(ctx context.Context, q Queryer, m *Model) error {
	fs, err := queryAll(ctx, q, `SELECT `+favoriteCols+` FROM favorites`, scanFavorite)
	if err != nil {
		return fmt.Errorf("favorites: %w", err)
	}
	for i := range fs {
		m.Apply(Event{Favorite: &fs[i]})
	}
	return nil
}

// StarredFavorites returns every star, in the order starred, the oldest
// first. Stars of gone agents and archived groups are in it too.
func StarredFavorites(ctx context.Context, q Queryer) ([]FavoriteRow, error) {
	out, err := queryAll(ctx, q, `SELECT `+favoriteCols+` FROM favorites WHERE starred = 1`, scanFavorite)
	if err != nil {
		return nil, fmt.Errorf("favorites: %w", err)
	}
	SortFavorites(out)
	return out, nil
}

// FavoriteOf returns one favorite's row, starred or not.
func FavoriteOf(ctx context.Context, q Queryer, kind, ref string) (FavoriteRow, bool, error) {
	f, err := scanFavorite(q.QueryRowContext(ctx, `SELECT `+favoriteCols+` FROM favorites WHERE kind = ? AND ref = ?`, kind, ref))
	if errors.Is(err, sql.ErrNoRows) {
		return FavoriteRow{}, false, nil
	}
	return f, err == nil, err
}
