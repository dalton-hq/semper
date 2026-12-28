package connlog

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/store"
)

// TestBothStoresKeepTheSameLog runs one script against the memory store and
// the SQLite one (migration 0031): entries kept newest first, a ref kept
// once, a refusal seen again counted on its line, a request settled once, a
// restart's forgotten requests ended, and a platform's log capped.
func TestBothStoresKeepTheSameLog(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "semper.db"), store.Options{NormalizeVersion: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	t0 := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	for name, s := range map[string]Store{"memory": NewMemStore(), "sqlite": SQLStore{Writer: db.Writer(), Reader: db.Reader()}} {
		t.Run(name, func(t *testing.T) {
			now := t0
			l := New(s, func() time.Time { return now }, nil)
			duet, dots := connector.DuetID, connector.DotsID

			l.Note(Entry{Provider: duet, Kind: KindRequest, Outcome: OutcomeWaiting, Ref: "creq_a", Client: "Claude", Host: "claude.ai", Words: "Claude asked to connect."})
			l.Note(Entry{Provider: duet, Kind: KindRequest, Outcome: OutcomeWaiting, Ref: "creq_a", Words: "the same request, again"})
			now = now.Add(time.Minute)
			l.Settle(duet, "creq_a", OutcomeAllowed, "You allowed it.")
			l.Settle(duet, "creq_a", OutcomeDenied, "a second ending changes nothing")
			l.Note(Entry{Provider: duet, Kind: KindRequest, Outcome: OutcomeWaiting, Ref: "creq_b", Client: "Claude", Words: "Claude asked to connect."})
			l.Note(Entry{Provider: dots, Kind: KindRequest, Outcome: OutcomeWaiting, Ref: "creq_c", Client: "ChatGPT", Words: "ChatGPT asked to connect."})

			// The same refusal three times in ten minutes is one line; a different one is its own.
			for range 3 {
				now = now.Add(2 * time.Minute)
				l.Note(Entry{Provider: duet, Kind: KindRefused, Outcome: WhyUnknownToken, Words: "Called with a token Semper does not know."})
			}
			l.Note(Entry{Provider: duet, Kind: KindRefused, Outcome: WhyArguments, Agent: "blog", Tool: "semper_report", Words: "status must be one of done, failed, blocked or working"})
			now = now.Add(RepeatWindow + time.Minute)
			l.Note(Entry{Provider: duet, Kind: KindRefused, Outcome: WhyArguments, Agent: "blog", Tool: "semper_report", Words: "status must be one of done, failed, blocked or working"})

			l.EndWaiting()

			got, err := l.List(ctx, duet, 10)
			if err != nil {
				t.Fatal(err)
			}
			var lines []string
			for _, e := range got {
				lines = append(lines, fmt.Sprintf("%s %s %s %q x%d", e.Kind, e.Outcome, e.Ref, e.Words, e.Count))
			}
			want := []string{
				`refused arguments  "status must be one of done, failed, blocked or working" x1`,
				`refused arguments  "status must be one of done, failed, blocked or working" x1`,
				`refused unknown_token  "Called with a token Semper does not know." x3`,
				`request expired creq_b "` + RestartWords + `" x1`,
				`request allowed creq_a "You allowed it." x1`,
			}
			if strings.Join(lines, "\n") != strings.Join(want, "\n") {
				t.Fatalf("the log:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
			}
			if got[2].LastAt.Sub(got[2].At) != 4*time.Minute || got[4].Client != "Claude" || got[4].Host != "claude.ai" {
				t.Fatalf("times and names: %+v", got)
			}
			if other, _ := l.List(ctx, dots, 10); len(other) != 1 || other[0].Outcome != OutcomeExpired {
				t.Fatalf("each platform has its own log: %+v", other)
			}

			// A platform keeps its newest maxOthers of what the person did.
			for i := range maxOthers + 5 {
				l.Note(Entry{Provider: dots, Kind: KindAddress, Ref: fmt.Sprintf("addr_%d", i), From: "a.trycloudflare.com", Host: "b.trycloudflare.com"})
			}
			all, _ := l.List(ctx, dots, 2*MaxEntries)
			if len(all) != maxOthers+1 || all[0].Ref != fmt.Sprintf("addr_%d", maxOthers+4) {
				t.Fatalf("kept %d, newest %q", len(all), all[0].Ref)
			}
			if d, _ := l.List(ctx, duet, 2*MaxEntries); len(d) != 5 {
				t.Fatalf("another platform's cap took duet's lines: %d", len(d))
			}
		})
	}
}

// Anyone who knows Semper's address can cause refusals and requests
// (DECISIONS 312). However many, the connections the person made and revoked
// stay in the log, and in the lines the sheet shows.
func TestAStrangerCannotPushOutWhatThePersonDid(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "semper.db"), store.Options{NormalizeVersion: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for name, s := range map[string]Store{"memory": NewMemStore(), "sqlite": SQLStore{Writer: db.Writer(), Reader: db.Reader()}} {
		t.Run(name, func(t *testing.T) {
			l := New(s, func() time.Time { return time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC) }, nil)
			duet := connector.DuetID
			l.Note(Entry{Provider: duet, Kind: KindConnected, Ref: "grant_1", Words: "Claude connected."})
			l.Note(Entry{Provider: duet, Kind: KindRevoked, Ref: "grant_0", Words: "You revoked Claude's connection."})
			for i := range MaxEntries {
				l.Note(Entry{Provider: duet, Kind: KindRefused, Outcome: WhyUnknownPath, Words: fmt.Sprintf("Refused a call to /mcp/%d.", i)})
				l.Note(Entry{Provider: duet, Kind: KindRequest, Outcome: OutcomeReplaced, Ref: fmt.Sprintf("creq_%d", i), Words: "Claude asked to connect."})
			}
			count := func(n int) map[string]int {
				es, err := l.List(ctx, duet, n)
				if err != nil {
					t.Fatal(err)
				}
				if len(es) > n {
					t.Fatalf("%d lines, want at most %d", len(es), n)
				}
				if es[0].Ref != fmt.Sprintf("creq_%d", MaxEntries-1) || es[1].Words != fmt.Sprintf("Refused a call to /mcp/%d.", MaxEntries-1) {
					t.Errorf("not newest first: %+v", es[:2])
				}
				kinds := map[string]int{}
				for _, e := range es {
					kinds[e.Kind]++
				}
				return kinds
			}
			if got := count(100); got[KindConnected] != 1 || got[KindRevoked] != 1 || got[KindRefused] != 50 || got[KindRequest] != 25 {
				t.Errorf("a sheet of 100 lines: %v", got)
			}
			if got := count(4 * MaxEntries); got[KindConnected] != 1 || got[KindRevoked] != 1 || got[KindRefused] != maxRefused || got[KindRequest] != maxRequests {
				t.Errorf("kept: %v", got)
			}
		})
	}
}

// TestTheLogKeepsWordsNotSecrets: an entry's text is cleaned and capped, and
// a nil log writes nothing and never fails.
func TestTheLogKeepsWordsNotSecrets(t *testing.T) {
	s := NewMemStore()
	l := New(s, nil, nil)
	l.Note(Entry{Provider: connector.DuetID, Kind: KindRefused, Outcome: WhyArguments, Words: "a\x1b[31m red\nline " + strings.Repeat("x", 2*MaxWords)})
	got, _ := l.List(context.Background(), connector.DuetID, 1)
	if len(got) != 1 || strings.ContainsAny(got[0].Words, "\x1b\n") || len([]rune(got[0].Words)) != MaxWords || got[0].At.IsZero() {
		t.Fatalf("%+v", got)
	}
	var none *Log
	none.Note(Entry{Kind: KindRefused})
	none.Settle(connector.DuetID, "x", OutcomeDenied, "")
	none.EndWaiting()
	if e, err := none.List(context.Background(), connector.DuetID, 1); e != nil || err != nil {
		t.Fatal("a nil log lists nothing")
	}
}
