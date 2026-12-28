// Package providertest is the contract every provider adapter must pass
// (ARCHITECTURE 5): roster, paging, gap walks, re-seen entries, session
// expiry and error mapping. Sends and approvals join in M2.
package providertest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// Harness drives one adapter against a fake provider it can script.
type Harness interface {
	Provider() provider.Provider
	// AddBot adds a bot to the roster.
	AddBot(id, name string)
	// Append adds n new entries to a bot's transcript and returns their ids, oldest first.
	Append(botID string, n int) []string
	// Change edits an existing entry in place, as when an ask is answered.
	Change(botID, entryID string)
	// ExpireSession makes the provider refuse the current session once.
	ExpireSession()
	// FailNext makes the next call fail with this HTTP-like status.
	FailNext(status int)
}

// Run checks an adapter. newHarness must return a fresh, empty fake each time.
func Run(t *testing.T, newHarness func(t *testing.T) Harness) {
	ctx := context.Background()

	t.Run("roster", func(t *testing.T) {
		h := newHarness(t)
		h.AddBot("b1", "standup")
		h.AddBot("b2", "blog")
		bots, err := h.Provider().ListBots(ctx)
		if err != nil {
			t.Fatal(err)
		}
		names := map[string]string{}
		for _, b := range bots {
			names[b.ID] = b.Name
			if len(b.Raw) == 0 {
				t.Errorf("bot %s has no raw record", b.ID)
			}
		}
		if names["b1"] != "standup" || names["b2"] != "blog" || len(bots) != 2 {
			t.Errorf("bots = %v", names)
		}
	})

	t.Run("first fetch reads the newest page", func(t *testing.T) {
		h := newHarness(t)
		h.AddBot("b1", "x")
		ids := h.Append("b1", 80)
		page := fetch(t, h, provider.Cursor{}, provider.FetchOptions{PageSize: 50})
		assertIDs(t, page, ids[30:])
		if page.Next.LastEntryID != ids[79] || page.GapWalk {
			t.Errorf("next = %+v, gap = %v", page.Next, page.GapWalk)
		}
	})

	t.Run("first fetch with since reads back far enough", func(t *testing.T) {
		h := newHarness(t)
		h.AddBot("b1", "x")
		ids := h.Append("b1", 120)
		page := fetch(t, h, provider.Cursor{}, provider.FetchOptions{PageSize: 50, Since: time.Unix(0, 0)})
		assertIDs(t, page, ids)
	})

	t.Run("nothing new", func(t *testing.T) {
		h := newHarness(t)
		h.AddBot("b1", "x")
		h.Append("b1", 5)
		first := fetch(t, h, provider.Cursor{}, provider.FetchOptions{})
		again := fetch(t, h, first.Next, provider.FetchOptions{})
		if len(again.Entries) != 0 || again.Next.LastEntryID != first.Next.LastEntryID {
			t.Errorf("entries = %d, next = %+v; want none and the same cursor", len(again.Entries), again.Next)
		}
	})

	t.Run("only what is new, in order", func(t *testing.T) {
		h := newHarness(t)
		h.AddBot("b1", "x")
		h.Append("b1", 5)
		first := fetch(t, h, provider.Cursor{}, provider.FetchOptions{})
		ids := h.Append("b1", 3)
		assertIDs(t, fetch(t, h, first.Next, provider.FetchOptions{}), ids)
	})

	t.Run("walks back to the cursor", func(t *testing.T) {
		h := newHarness(t)
		h.AddBot("b1", "x")
		h.Append("b1", 2)
		first := fetch(t, h, provider.Cursor{}, provider.FetchOptions{})
		ids := h.Append("b1", 120)
		page := fetch(t, h, first.Next, provider.FetchOptions{PageSize: 50})
		assertIDs(t, page, ids)
		if page.GapWalk {
			t.Error("gap reported, but the cursor was found")
		}
	})

	t.Run("a gap past the walk limit is reported", func(t *testing.T) {
		h := newHarness(t)
		h.AddBot("b1", "x")
		h.Append("b1", 2)
		first := fetch(t, h, provider.Cursor{}, provider.FetchOptions{})
		ids := h.Append("b1", 300)
		page := fetch(t, h, first.Next, provider.FetchOptions{PageSize: 50, MaxWalk: 100})
		if !page.GapWalk {
			t.Error("want GapWalk when the cursor is beyond MaxWalk")
		}
		if n := len(page.Entries); n < 100 || n > 150 {
			t.Errorf("entries = %d, want what was walked (100 to 150)", n)
		}
		if page.Next.LastEntryID != ids[len(ids)-1] {
			t.Errorf("next = %+v, want the newest entry", page.Next)
		}
	})

	t.Run("an entry changed in place is returned again when asked", func(t *testing.T) {
		h := newHarness(t)
		h.AddBot("b1", "x")
		ids := h.Append("b1", 60)
		first := fetch(t, h, provider.Cursor{}, provider.FetchOptions{PageSize: 50})
		h.Change("b1", ids[0]) // older than the newest page
		page := fetch(t, h, first.Next, provider.FetchOptions{PageSize: 50, EnsureIDs: []string{ids[0]}})
		if len(page.Entries) != 1 || page.Entries[0].EntryID != ids[0] {
			t.Fatalf("entries = %v, want only the changed entry", entryIDs(page))
		}
		plain := fetch(t, h, first.Next, provider.FetchOptions{PageSize: 50})
		if len(plain.Entries) != 0 {
			t.Errorf("without EnsureIDs: entries = %v, want none", entryIDs(plain))
		}
	})

	t.Run("raw entries are untouched", func(t *testing.T) {
		h := newHarness(t)
		h.AddBot("b1", "x")
		ids := h.Append("b1", 1)
		e := fetch(t, h, provider.Cursor{}, provider.FetchOptions{}).Entries[0]
		var m map[string]any
		if err := json.Unmarshal(e.JSON, &m); err != nil || m["id"] != ids[0] {
			t.Errorf("raw = %s (%v)", e.JSON, err)
		}
		if e.BotID != "b1" || e.Seq == nil || e.Provider == "" {
			t.Errorf("entry = %+v, want bot, seq and provider set", e)
		}
	})

	t.Run("an expired session is refreshed once", func(t *testing.T) {
		h := newHarness(t)
		h.AddBot("b1", "x")
		h.Append("b1", 1)
		h.ExpireSession()
		if _, err := h.Provider().Fetch(ctx, "b1", provider.Cursor{}, provider.FetchOptions{}); err != nil {
			t.Fatalf("fetch after expiry: %v", err)
		}
	})

	t.Run("errors are mapped", func(t *testing.T) {
		for _, tt := range []struct {
			status int
			want   error
		}{{429, provider.ErrRateLimited}, {500, provider.ErrUnavailable}, {503, provider.ErrUnavailable}} {
			t.Run(fmt.Sprint(tt.status), func(t *testing.T) {
				h := newHarness(t)
				h.AddBot("b1", "x")
				h.FailNext(tt.status)
				_, err := h.Provider().Fetch(ctx, "b1", provider.Cursor{}, provider.FetchOptions{})
				if !errors.Is(err, tt.want) {
					t.Fatalf("err = %v, want %v", err, tt.want)
				}
				if _, err := h.Provider().Fetch(ctx, "b1", provider.Cursor{}, provider.FetchOptions{}); err != nil {
					t.Errorf("the call after: %v", err)
				}
			})
		}
	})
}

func fetch(t *testing.T, h Harness, cur provider.Cursor, opt provider.FetchOptions) provider.Page {
	t.Helper()
	page, err := h.Provider().Fetch(context.Background(), "b1", cur, opt)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	return page
}

func entryIDs(p provider.Page) []string {
	out := make([]string, len(p.Entries))
	for i, e := range p.Entries {
		out[i] = e.EntryID
	}
	return out
}

func assertIDs(t *testing.T, p provider.Page, want []string) {
	t.Helper()
	got := entryIDs(p)
	if len(got) != len(want) {
		t.Fatalf("got %d entries, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("entry %d = %s, want %s (oldest first)", i, got[i], want[i])
		}
	}
}
