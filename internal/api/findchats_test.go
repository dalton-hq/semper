package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
)

// findEnv has two agents on Claude Duet and one that is gone, with chats a
// minute apart.
func findEnv(t *testing.T) (*env, func(agent, chat, title string, job bool)) {
	t.Helper()
	e := newEnv(t, chatsT0, func(o *ServiceOptions) {
		o.Providers = append(o.Providers, ProviderInfo{ID: connector.DuetID, CredentialSource: "keychain"})
	})
	n := 0
	open := func(agent, chat, title string, job bool) {
		t.Helper()
		n++
		*e.clock = chatsT0.Add(time.Duration(n) * time.Minute)
		c := map[string]any{"v": 1, "kind": "checkin", "id": fmt.Sprintf("c%d", n), "agent": agent, "chat": chat, "chat_title": title, "job": job, "run_title": "Working", "at_ms": e.clock.UnixMilli()}
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		page := provider.Page{Entries: []provider.RawEntry{{Provider: connector.DuetID, BotID: agent, EntryID: c["id"].(string), JSON: raw}}}
		if err := e.w.RecordPage(context.Background(), connector.DuetID, agent, page); err != nil {
			t.Fatal(err)
		}
	}
	return e, open
}

func (e *env) duetRoster(t *testing.T, bots ...provider.Bot) {
	t.Helper()
	if err := e.w.RecordRoster(context.Background(), connector.DuetID, bots); err != nil {
		t.Fatal(err)
	}
}

func (e *env) findChats(t *testing.T, query string, limit int32) string {
	t.Helper()
	res, err := e.client.ListChats(context.Background(), connect.NewRequest(&semperv1.ListChatsRequest{Query: query, Limit: limit}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Msg.NextBeforeChatId != "" || res.Msg.Other {
		t.Errorf("%q: %v, want one page and nothing about Other", query, res.Msg)
	}
	var ids []string
	for _, c := range res.Msg.Chats {
		if c.LastRun == nil {
			t.Errorf("%q: %s has no last run", query, c.Id)
		}
		ids = append(ids, strings.TrimPrefix(c.BotKey, "claude-duet:")+"/"+c.Id)
	}
	return strings.Join(ids, " ")
}

// TestFindChatsInEveryAgent: the jump box finds a chat by the words of its
// title, whichever agent it is with (DECISIONS 379).
func TestFindChatsInEveryAgent(t *testing.T) {
	e, open := findEnv(t)
	bots := []provider.Bot{{ID: "blog", Name: "Blog writer"}, {ID: "ops", Name: "Ops"}, {ID: "old", Name: "Old one"}}
	e.duetRoster(t, bots...)
	open("blog", "bbb1", "Launch plan", false)
	open("ops", "ooo1", "Launch plan", false)
	open("ops", "ooo2", "Relaunch the site, for Zoë", false)
	open("old", "xxx1", "Launch party", false)
	open("ops", "ooo3", "Morning report", true)
	open("blog", "bbb2", "", false)
	e.duetRoster(t, bots[:2]...)

	for _, tt := range []struct{ query, want string }{
		{"launch", "ops/ooo1 blog/bbb1 ops/ooo2"}, // a word that starts so first, then the newest
		{"LAUNCH pl", "ops/ooo1 blog/bbb1"},       // every word, in any case, the last one half typed
		{"plan, launch?", "ops/ooo1 blog/bbb1"},   // in any order, without the signs
		{"launch blog", "blog/bbb1"},              // two chats of one name: the agent's tells them apart
		{"zoë", "ops/ooo2"},                       // letters beyond ASCII
		{"report", "ops/ooo3"},                    // a job's chat too
		{"ops", ""},                               // an agent's name alone finds the agent, not all its chats
		{"party", ""},                             // the agent is gone
		{"launch zebra", ""},                      // one word nowhere
		{"100%", ""},                              // a sign that means something to SQL
		{"_", ""},                                 // no words at all
		{"plan'; DROP TABLE chats; --", ""},       // words, not SQL
	} {
		if got := e.findChats(t, tt.query, 6); got != tt.want {
			t.Errorf("%q finds %q, want %q", tt.query, got, tt.want)
		}
	}
	if got := e.findChats(t, "launch", 1); got != "ops/ooo1" {
		t.Errorf("one of them = %q, want the best", got)
	}
}

// TestFindChatsOlderThanTheSnapshot: the page holds each agent's newest
// chats only, and the search looks at all of them.
func TestFindChatsOlderThanTheSnapshot(t *testing.T) {
	e, open := findEnv(t)
	e.duetRoster(t, provider.Bot{ID: "blog", Name: "Blog writer"})
	open("blog", "first", "Quarterly budget", false)
	for i := range snapshotChats + 5 {
		open("blog", fmt.Sprintf("nnn%d", i), fmt.Sprintf("Post %d", i), false)
	}
	if got := e.findChats(t, "budget", 6); got != "blog/first" {
		t.Errorf("found %q, want the oldest chat", got)
	}
}

func TestFindChatsRefuses(t *testing.T) {
	e, open := findEnv(t)
	open("blog", "bbb1", "Launch plan", false)
	for name, req := range map[string]*semperv1.ListChatsRequest{
		"no agent and no words": {},
		"too many words":        {Query: strings.Repeat("a", 201)},
		"one agent's":           {Query: "launch", BotKey: "claude-duet:blog"},
		"a second page":         {Query: "launch", BeforeChatId: "bbb1"},
	} {
		if _, err := e.client.ListChats(context.Background(), connect.NewRequest(req)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: %v, want it refused", name, err)
		}
	}
}
