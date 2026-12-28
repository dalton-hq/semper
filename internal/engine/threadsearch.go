package engine

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// ThreadHit is one place in an agent's thread that holds the words looked
// for (DECISIONS 214): a message, or a run's report.
type ThreadHit struct {
	RunID string
	// EntryID is the message's; empty for a report.
	EntryID string
	At      time.Time
	Role    string // the message's role; RoleBot for a report
	Author  string // a group chat member's name, as the message carries it
	// Parts are the words around the match, in order, the matched ones marked.
	Parts []HitPart
}

// HitPart is a piece of a hit's text.
type HitPart struct {
	Text  string
	Match bool
}

// Report reports whether the hit is a run's report rather than a message.
func (h ThreadHit) Report() bool { return h.EntryID == "" }

// Snippet markers: control characters, which sanitized text never holds.
const (
	hitOpen  = "\x02"
	hitClose = "\x03"
	// hitTokens is how many words a snippet shows around its match.
	hitTokens = 24
)

// threadQuery is an FTS5 query that needs every word, the last one as a
// prefix, so a word being typed finds what it starts. Each word is quoted, so
// it is never FTS5 syntax.
func threadQuery(text string) string {
	words := SearchWords(text)
	if len(words) == 0 {
		return ""
	}
	parts := make([]string, len(words))
	for i, w := range words {
		parts[i] = `"` + w + `"`
	}
	parts[len(parts)-1] += "*"
	return strings.Join(parts, " AND ")
}

// SearchThread finds the words of text in one agent's thread: its messages
// that are in a run, and its runs' reports, through the FTS5 indexes
// (migrations 0016 and 0022). Newest first; at the same time a report comes
// before its run's messages. A report whose words are already one of its
// run's messages (an official report, DECISIONS 175) is found once, as the
// message. more says there were more than limit.
func SearchThread(ctx context.Context, q Queryer, p provider.ID, botID, text string, limit int) (hits []ThreadHit, more bool, err error) {
	match := threadQuery(text)
	if match == "" {
		return nil, false, nil
	}
	if limit <= 0 {
		limit = 30
	}
	msgs, err := q.QueryContext(ctx, `SELECT m.run_id, m.entry_id, m.at, m.role, m.author,
			snippet(messages_fts, 0, ?, ?, '…', ?)
		FROM messages_fts f JOIN messages m ON m.rowid = f.rowid
		WHERE messages_fts MATCH ? AND m.provider = ? AND m.bot_id = ? AND m.run_id IS NOT NULL
		ORDER BY m.at DESC, m.entry_id DESC LIMIT ?`, hitOpen, hitClose, hitTokens, match, p, botID, limit+1)
	if err != nil {
		return nil, false, fmt.Errorf("search messages: %w", err)
	}
	if err := scanHits(msgs, &hits, false); err != nil {
		return nil, false, err
	}
	// A report comes when its run ends: it is dated by the run's close, or its last activity while open.
	reports, err := q.QueryContext(ctx, `SELECT r.id, '', COALESCE(r.closed_at, r.last_activity_at), ?, '',
			snippet(runs_fts, 0, ?, ?, '…', ?)
		FROM runs_fts f JOIN runs r ON r.rowid = f.rowid
		WHERE runs_fts MATCH ? AND r.provider = ? AND r.bot_id = ? AND r.source = 'receipt'
			AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.run_id = r.id AND m.text = r.summary)
		ORDER BY COALESCE(r.closed_at, r.last_activity_at) DESC, r.id DESC LIMIT ?`, fact.RoleBot, hitOpen, hitClose, hitTokens, match, p, botID, limit+1)
	if err != nil {
		return nil, false, fmt.Errorf("search reports: %w", err)
	}
	if err := scanHits(reports, &hits, true); err != nil {
		return nil, false, err
	}
	sort.SliceStable(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		if !a.At.Equal(b.At) {
			return a.At.After(b.At)
		}
		if a.Report() != b.Report() {
			return a.Report()
		}
		return a.EntryID > b.EntryID
	})
	if len(hits) > limit {
		return hits[:limit], true, nil
	}
	return hits, false, nil
}

func scanHits(rows *sql.Rows, hits *[]ThreadHit, report bool) error {
	defer rows.Close()
	for rows.Next() {
		var h ThreadHit
		var at int64
		var snippet string
		if err := rows.Scan(&h.RunID, &h.EntryID, &at, &h.Role, &h.Author, &snippet); err != nil {
			return fmt.Errorf("scan hit: %w", err)
		}
		h.At, h.Parts = fromMs(at), hitParts(snippet)
		*hits = append(*hits, h)
	}
	if err := rows.Err(); err != nil {
		what := "messages"
		if report {
			what = "reports"
		}
		return fmt.Errorf("read %s: %w", what, err)
	}
	return nil
}

// hitParts splits a snippet at its markers.
func hitParts(s string) []HitPart {
	var out []HitPart
	for s != "" {
		i := strings.Index(s, hitOpen)
		if i < 0 {
			out = append(out, HitPart{Text: s})
			break
		}
		if i > 0 {
			out = append(out, HitPart{Text: s[:i]})
		}
		s = s[i+len(hitOpen):]
		j := strings.Index(s, hitClose)
		if j < 0 {
			j = len(s)
		}
		out = append(out, HitPart{Text: s[:j], Match: true})
		s = strings.TrimPrefix(s[j:], hitClose)
	}
	return out
}

// AgentTokens sums what one agent's runs opened since since used, as their
// provider reported it (DECISIONS 217), and how many runs reported any.
func AgentTokens(ctx context.Context, q Queryer, p provider.ID, botID string, since time.Time) (fact.Tokens, int, error) {
	rows, err := q.QueryContext(ctx, `SELECT usage FROM runs WHERE provider = ? AND bot_id = ? AND usage IS NOT NULL AND opened_at >= ?`,
		p, botID, ms(since))
	if err != nil {
		return fact.Tokens{}, 0, fmt.Errorf("agent tokens: %w", err)
	}
	defer rows.Close()
	var sum fact.Tokens
	n := 0
	for rows.Next() {
		var col sql.NullString
		if err := rows.Scan(&col); err != nil {
			return fact.Tokens{}, 0, fmt.Errorf("scan usage: %w", err)
		}
		var t fact.Tokens
		if err := jsonCol(col, &t); err != nil {
			return fact.Tokens{}, 0, fmt.Errorf("usage: %w", err)
		}
		if !t.Zero() {
			sum, n = sum.Add(t), n+1
		}
	}
	return sum, n, rows.Err()
}
