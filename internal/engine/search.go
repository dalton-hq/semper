package engine

import (
	"context"
	"strings"
	"time"
	"unicode"

	"github.com/dalton-hq/semper/internal/provider"
)

// MessageSearch is what SearchMessages looks for.
type MessageSearch struct {
	// Words to find. Each is cut to its letters and digits; a word with none
	// is left out. Every word must be in a message, unless Any is set.
	Words []string
	Any   bool
	// One agent's messages when BotID is set.
	Provider provider.ID
	BotID    string
	// Since and Until bound when the message was written; zero is open.
	Since, Until time.Time
	Limit        int
}

// SearchWords cuts text into the words SearchMessages takes: runs of
// letters and digits, lowercased.
func SearchWords(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

// ftsQuery is an FTS5 query that matches the words as words, never as FTS5
// syntax: each is quoted, so a word like NEAR or a stray quote is just text.
func ftsQuery(words []string, any bool) string {
	var parts []string
	for _, w := range words {
		for _, part := range SearchWords(w) {
			parts = append(parts, `"`+part+`"`)
		}
	}
	join := " AND "
	if any {
		join = " OR "
	}
	return strings.Join(parts, join)
}

// SearchMessages finds messages by their words through the FTS5 index
// (migration 0016), the best match first, then the newest. Porter stemming
// lets "launching" find "launch".
func SearchMessages(ctx context.Context, q Queryer, s MessageSearch) ([]MessageRow, error) {
	match := ftsQuery(s.Words, s.Any)
	if match == "" {
		return nil, nil
	}
	cols := "m." + strings.ReplaceAll(msgCols, ", ", ", m.")
	query := `SELECT ` + cols + ` FROM messages_fts f JOIN messages m ON m.rowid = f.rowid WHERE messages_fts MATCH ?`
	args := []any{match}
	if s.BotID != "" {
		query += ` AND m.provider = ? AND m.bot_id = ?`
		args = append(args, s.Provider, s.BotID)
	}
	if !s.Since.IsZero() {
		query += ` AND m.at >= ?`
		args = append(args, ms(s.Since))
	}
	if !s.Until.IsZero() {
		query += ` AND m.at <= ?`
		args = append(args, ms(s.Until))
	}
	limit := s.Limit
	if limit <= 0 {
		limit = 20
	}
	query += ` ORDER BY f.rank, m.at DESC LIMIT ?`
	args = append(args, limit)
	return queryAll(ctx, q, query, scanMessage, args...)
}

// RunsBetween returns the runs of one agent (or every agent when botID is
// empty) that were active between since and until, newest first: open runs
// and runs that closed after since. Zero bounds are open.
func RunsBetween(ctx context.Context, q Queryer, p provider.ID, botID string, since, until time.Time, limit int) ([]RunRow, error) {
	query := `SELECT ` + runCols + ` FROM runs WHERE (closed_at IS NULL OR last_activity_at >= ?)`
	args := []any{ms(since)}
	if !until.IsZero() {
		query += ` AND opened_at <= ?`
		args = append(args, ms(until))
	}
	if botID != "" {
		query += ` AND provider = ? AND bot_id = ?`
		args = append(args, p, botID)
	}
	query += ` ORDER BY last_activity_at DESC, id LIMIT ?`
	args = append(args, limit)
	return queryAll(ctx, q, query, scanRun, args...)
}
