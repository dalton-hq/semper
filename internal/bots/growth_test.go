package bots

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/askmodel/askmock"
)

// A bot that runs every 15 minutes has 35,040 runs after a year. What each
// began with, its instructions and tools, is some 40 KB, and is read only
// while the run can go on.
func TestOnlyTheNewestConversationOfAChatKeepsItsSetup(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "One."}, askmock.Turn{Text: "Two."}, askmock.Turn{Text: "Three."}, askmock.Turn{Text: "Hello."}, askmock.Turn{Text: "Hello again."})
	r.daily()
	r.clock.add(time.Hour)
	for range 3 {
		r.tick()
		r.clock.add(24 * time.Hour)
	}
	r.say("", "Hi") // another chat, which goes on anew with another model
	r.models.setup.Where = askmodel.Local
	r.say(r.chat(), "Hi again")
	list, err := rowsOf(context.Background(), r.db.Reader(), scanSession, `SELECT `+sessionCols+` FROM semper_bot_sessions ORDER BY rowid`)
	if err != nil {
		t.Fatal(err)
	}
	var has []bool
	for _, s := range list {
		has = append(has, s.Setup.System != "" && len(s.Setup.Tools) > 0)
	}
	if len(has) != 5 || has[0] || has[1] || !has[2] || has[3] || !has[4] {
		t.Errorf("kept: %v", has)
	}
}

// What the bot's page and every message ask for does not read a year of runs.
func TestTheBotsQueriesUseAnIndex(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	args := map[string][]any{runsQuery: {"b", 1}, filesQuery: {"b", "c"}, wordsQuery: {"b", "c", 1}}
	for query, want := range map[string]string{runsQuery: "semper_bot_sessions_by_job", filesQuery: "semper_bot_entries_with_files", wordsQuery: "semper_bot_entries_messages"} {
		rows, err := r.db.Reader().Query(`EXPLAIN QUERY PLAN `+query, args[query]...)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var a, b, c int
			var line string
			if err := rows.Scan(&a, &b, &c, &line); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, line)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(plan, "; "); !strings.Contains(got, want) || strings.Contains(got, "TEMP") {
			t.Errorf("%s: %s", query, got)
		}
	}
}
