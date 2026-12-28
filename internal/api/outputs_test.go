package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine/enginetest"
	"github.com/dalton-hq/semper/internal/provider"
)

// say records one agent message at `at`.
func (e *env) say(t *testing.T, bot, id string, at time.Time, text string) {
	t.Helper()
	*e.clock = at.Add(time.Second)
	if err := e.w.RecordPage(context.Background(), "testbot", bot, provider.Page{Entries: []provider.RawEntry{enginetest.Raw(bot, at.Unix(), at, enginetest.Say(id, text))},
		Next: provider.Cursor{LastEntryID: id}}); err != nil {
		t.Fatal(err)
	}
}

func TestListOutputsListsAndFindsWhatAgentsLinked(t *testing.T) {
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	e := newEnv(t, now, nil)
	ctx := context.Background()
	if err := e.w.RecordRoster(ctx, "testbot", []provider.Bot{{ID: "inbox", Name: "inbox"}, {ID: "muninn", Name: "Muninn"}}); err != nil {
		t.Fatal(err)
	}
	e.say(t, "inbox", "c1", now.Add(-26*time.Hour), "Dana's [Thursday 11:00 call](https://mail.google.com/mail/u/0/#all/1a03) is unanswered.")
	e.say(t, "inbox", "c2", now.Add(-2*time.Hour), "1. **P1 Acme Ventures:** Dana asked [whether Thursday at 11:00 works](https://mail.google.com/mail/u/0/#all/1a03).\n"+
		"2. **P2 Northwind pricing:** Lee [wrote back on Tuesday](https://mail.google.com/mail/u/0/#all/1a1a).")
	e.say(t, "muninn", "m1", now.Add(-time.Hour), "Moved [BUG-1877](https://linear.app/d/issue/BUG-1877/importer-starts-repeated-imports) to Done. "+
		"Callback: https://example.com/cb?token=hunter2")
	before := count(t, e, `SELECT COUNT(*) FROM inputs`)

	all, err := e.client.ListOutputs(ctx, connect.NewRequest(&semperv1.ListOutputsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, o := range all.Msg.Outputs {
		titles = append(titles, o.Title)
	}
	want := "example.com/cb|BUG-1877: Importer starts repeated imports|whether Thursday at 11:00 works|wrote back on Tuesday"
	if strings.Join(titles, "|") != want {
		t.Errorf("titles = %q, want %q", strings.Join(titles, "|"), want)
	}
	if o := all.Msg.Outputs[2]; o.BotKey != "testbot:inbox" || o.Tool != "gmail" || o.Host != "mail.google.com" || o.Made || o.Runs != 2 ||
		o.Kind != "link" || o.Context != "P1 Acme Ventures: Dana asked whether Thursday at 11:00 works." || o.RunId == "" || !o.At.AsTime().Equal(now.Add(-2*time.Hour)) {
		t.Errorf("gmail output = %v", o)
	}

	one, err := e.client.ListOutputs(ctx, connect.NewRequest(&semperv1.ListOutputsRequest{BotKey: "testbot:inbox", Query: "northwind pricing"}))
	if err != nil || len(one.Msg.Outputs) != 1 || one.Msg.Outputs[0].Title != "wrote back on Tuesday" || one.Msg.Total != 1 {
		t.Errorf("inbox, northwind pricing = %v, %v", one, err)
	}
	linear, err := e.client.ListOutputs(ctx, connect.NewRequest(&semperv1.ListOutputsRequest{Query: "the linear issue about importer"}))
	if err != nil || len(linear.Msg.Outputs) != 1 || linear.Msg.Outputs[0].BotKey != "testbot:muninn" {
		t.Errorf("linear = %v, %v", linear, err)
	}
	if secret, err := e.client.ListOutputs(ctx, connect.NewRequest(&semperv1.ListOutputsRequest{Query: "hunter2"})); err != nil || len(secret.Msg.Outputs) != 0 {
		t.Errorf("a token in a query matched: %v, %v", secret, err)
	}
	facet, err := e.client.ListOutputs(ctx, connect.NewRequest(&semperv1.ListOutputsRequest{Facet: "gmail", Limit: 1}))
	if err != nil || len(facet.Msg.Outputs) != 1 || facet.Msg.Total != 2 || len(facet.Msg.Facets) != 3 || facet.Msg.Facets[0].Key != "gmail" ||
		facet.Msg.Facets[0].Count != 2 || facet.Msg.Facets[2].Key != "site:example.com" {
		t.Errorf("gmail facet = %v, %v", facet, err)
	}
	if after := count(t, e, `SELECT COUNT(*) FROM inputs`); after != before {
		t.Errorf("inputs went from %d to %d: listing must record nothing", before, after)
	}
}

func TestListOutputsChecksTheRequest(t *testing.T) {
	e := newEnv(t, time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC), nil)
	ctx := context.Background()
	for _, req := range []*semperv1.ListOutputsRequest{{Query: strings.Repeat("a", 201)}, {BotKey: "nobody"}} {
		if _, err := e.client.ListOutputs(ctx, connect.NewRequest(req)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%.30q = %v, want invalid argument", req.Query+req.BotKey, err)
		}
	}
	res, err := e.client.ListOutputs(ctx, connect.NewRequest(&semperv1.ListOutputsRequest{BotKey: "testbot:nobody"}))
	if err != nil || len(res.Msg.Outputs) != 0 || res.Msg.Total != 0 {
		t.Errorf("an agent with nothing = %v, %v", res, err)
	}
}
