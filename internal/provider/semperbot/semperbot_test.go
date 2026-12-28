package semperbot

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/askmodel/askmock"
	"github.com/dalton-hq/semper/internal/attach"
	"github.com/dalton-hq/semper/internal/bots"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
	"github.com/dalton-hq/semper/internal/provider/semperbot/normalize"
	"github.com/dalton-hq/semper/internal/store"
)

type models struct{ url string }

func (m models) Setup() askmodel.Setup {
	return askmodel.Setup{Where: askmodel.Anthropic, Model: askmodel.ModelSonnet}
}

func (m models) OpenBot(_ context.Context, claude string) (askmodel.Resumer, error) {
	a, err := askmodel.NewAnthropic(askmodel.AnthropicOptions{Key: askmock.Key, Model: claude, BaseURL: m.url, Policy: claudeapi.Policy{AllowLoopback: true}})
	if err != nil {
		return nil, err
	}
	return a.(askmodel.Resumer), nil
}

// at is a Monday, 07:00 in London.
var at = time.Date(2026, 12, 28, 7, 0, 0, 0, time.UTC)

type rig struct {
	*testing.T
	a     *Adapter
	rt    *bots.Runtime
	bot   bots.Status
	srv   *askmock.Server
	files *attach.Store
}

func newRig(t *testing.T, turns ...askmock.Turn) *rig {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "semper.db"), store.Options{NormalizeVersion: 1})
	if err != nil {
		t.Fatal(err)
	}
	files, err := attach.Open(filepath.Join(t.TempDir(), "attachments"))
	if err != nil {
		t.Fatal(err)
	}
	srv := askmock.New(turns...)
	rt := bots.New(bots.Options{Files: files, Writer: db.Writer(), Reader: db.Reader(), Models: models{srv.URL()}, Now: func() time.Time { return at }, Zone: time.UTC})
	ran := make(chan struct{})
	go func() { defer close(ran); rt.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-ran; srv.Close(); db.Close() })
	r := &rig{T: t, a: New(rt), rt: rt, srv: srv, files: files}
	if r.bot, err = rt.Save(ctx, bots.Bot{Name: "triage", Job: "Keep the issues tidy.", Schedule: "0 8 * * *", TimeZone: "Europe/London"}, 0); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *rig) roster() provider.Bot {
	r.Helper()
	list, err := r.a.ListBots(context.Background())
	if err != nil || len(list) != 1 {
		r.Fatalf("bots = %+v, %v", list, err)
	}
	return list[0]
}

func (r *rig) until(ok func(provider.Bot) bool) provider.Bot {
	r.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(2 * time.Millisecond) {
		b := r.roster()
		if ok(b) {
			return b
		}
		if time.Now().After(end) {
			r.Fatalf("it never happened; the bot is %+v", b)
		}
	}
}

func (r *rig) fetch(cur provider.Cursor, also ...string) ([]normalize.Entry, provider.Cursor) {
	r.Helper()
	page, err := r.a.Fetch(context.Background(), r.bot.ID, cur, provider.FetchOptions{EnsureIDs: also})
	if err != nil {
		r.Fatal(err)
	}
	out := make([]normalize.Entry, len(page.Entries))
	for i, e := range page.Entries {
		if err := json.Unmarshal(e.JSON, &out[i]); err != nil || e.EntryID != out[i].ID || e.Seq == nil {
			r.Fatalf("entry %+v is not what it says it is: %v", e, err)
		}
	}
	return out, page.Next
}

func TestTheRosterShowsABotAndItsSchedule(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	b := r.roster()
	if b.ID != r.bot.ID || b.Name != "triage" || b.Description != "Keep the issues tidy." || b.Running || b.AwaitingUser || b.NewestEntryID != "" {
		t.Errorf("bot = %+v", b)
	}
	if len(b.Routines) != 1 || b.Routines[0].State != provider.RoutineActive || b.Routines[0].NextRunAt == nil || !b.Routines[0].NextRunAt.Equal(at.Add(time.Hour)) {
		t.Fatalf("routine = %+v", b.Routines)
	}
	if err := r.a.ActOnRoutine(context.Background(), provider.RoutineRequest{BotID: b.ID, RoutineID: bots.ScheduleID, Action: provider.RoutinePause}); err != nil {
		t.Fatal(err)
	}
	if got := r.roster().Routines[0]; got.State != provider.RoutinePaused || got.NextRunAt != nil || got.Actions[1] != provider.RoutineResume {
		t.Errorf("paused = %+v", got)
	}
	if _, err := r.rt.Archive(context.Background(), b.ID, true); err != nil {
		t.Fatal(err)
	}
	if list, err := r.a.ListBots(context.Background()); err != nil || len(list) != 0 {
		t.Errorf("an archived bot is still listed: %+v, %v", list, err)
	}
}

func TestAReadGivesOnlyWhatIsNewAndWhatChanged(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, askmock.Turn{Calls: []askmock.Call{{ID: "toolu_1", Name: "ask_person", Input: `{"question":"Which list?","options":["Bugs","Ideas"]}`}}}, askmock.Turn{Text: "Bugs it is."})
	how, err := r.a.Send(ctx, provider.SendRequest{BotID: r.bot.ID, Text: "Tidy up", Nonce: "n1"})
	if err != nil || how != provider.DeliveryAccepted {
		t.Fatalf("send = %v, %v", how, err)
	}
	b := r.until(func(b provider.Bot) bool { return b.AwaitingUser })
	first, cur := r.fetch(provider.Cursor{})
	if first[0].Nonce != "n1" || first[0].Text != "Tidy up" {
		t.Errorf("the person's words = %+v", first[0])
	}
	var ask normalize.Entry
	for _, e := range first {
		if e.Kind == normalize.KindAsk {
			ask = e
		}
	}
	if ask.ID == "" || ask.Ask.State != "" {
		t.Fatalf("no open question in %+v", first)
	}
	if again, next := r.fetch(cur); len(again) != 0 || *next.LastSeq != *cur.LastSeq {
		t.Errorf("read twice: %+v", again)
	}
	if err := r.a.AnswerAsk(ctx, provider.AnswerRequest{BotID: b.ID, EntryID: ask.ID, Action: provider.AnswerChoose, Values: []string{"Bugs"}}); err != nil {
		t.Fatal(err)
	}
	done := r.until(func(b provider.Bot) bool { return !b.AwaitingUser && !b.Running && b.NewestEntryID != "" })
	if done.NewestEntryID == b.NewestEntryID {
		t.Error("the roster does not say something is new")
	}
	news, _ := r.fetch(cur)
	if news[0].ID != ask.ID || news[0].Ask.State != normalize.Answered || news[0].Ask.Answer != "Bugs" {
		t.Errorf("the answered question is not read again: %+v", news[0])
	}
	if last := news[len(news)-1]; last.Text != "Bugs it is." || last.Chat.ID != first[0].Chat.ID {
		t.Errorf("the last entry = %+v", last)
	}
	// An older entry the engine asks for by name comes too, and once.
	_, end := r.fetch(cur)
	if old, _ := r.fetch(end, first[0].ID); len(old) != 1 || old[0].ID != first[0].ID {
		t.Errorf("the entry asked for = %+v", old)
	}
	if err := r.a.AnswerAsk(ctx, provider.AnswerRequest{BotID: b.ID, EntryID: ask.ID, Action: provider.AnswerSkip}); !errors.Is(err, provider.ErrAskGone) {
		t.Errorf("a second answer = %v", err)
	}
}

func TestASendIsTakenOnceAndGoesToItsChat(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, askmock.Turn{Text: "One."}, askmock.Turn{Text: "Two."}, askmock.Turn{Text: "Three."})
	send := func(text, nonce, chat string) (provider.Delivery, error) {
		how, err := r.a.Send(ctx, provider.SendRequest{BotID: r.bot.ID, Text: text, Nonce: nonce, ChatID: chat})
		r.until(func(b provider.Bot) bool { return !b.Running })
		return how, err
	}
	for range 2 {
		if how, err := send("First", "n1", ""); err != nil || how != provider.DeliveryAccepted {
			t.Fatalf("send = %v, %v", how, err)
		}
	}
	list, _ := r.fetch(provider.Cursor{})
	chat := list[0].Chat.ID
	if _, err := send("Second", "n2", chat); err != nil {
		t.Fatal(err)
	}
	if _, err := send("Elsewhere", "n3", ""); err != nil {
		t.Fatal(err)
	}
	list, _ = r.fetch(provider.Cursor{})
	said := map[string]string{}
	for _, e := range list {
		if e.From == normalize.FromPerson {
			if said[e.Text] != "" {
				t.Errorf("%q was taken twice", e.Text)
			}
			said[e.Text] = e.Chat.ID
		}
	}
	if said["First"] != chat || said["Second"] != chat || said["Elsewhere"] == chat || said["Elsewhere"] == "" {
		t.Errorf("chats = %v", said)
	}
	if how, err := r.a.SendStatus(ctx, r.bot.ID, "n2"); err != nil || how != provider.DeliveryAccepted {
		t.Errorf("status of a send = %v, %v", how, err)
	}
	if how, err := r.a.SendStatus(ctx, r.bot.ID, "never"); err != nil || how != provider.DeliveryNotFound {
		t.Errorf("status of no send = %v, %v", how, err)
	}
	if how, err := r.a.Send(ctx, provider.SendRequest{BotID: r.bot.ID, Text: "Hi", Nonce: "n4", ChatID: "none"}); how != provider.DeliveryRejected || !errors.Is(err, provider.ErrRefused) {
		t.Errorf("a chat it does not have = %v, %v", how, err)
	}
}

// A file goes to the bot by its id: what it is comes from the folder, not
// from the send.
func TestASendBringsItsFiles(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "Read it."})
	m, err := r.files.Put("plan.md", "", []byte("# Plan"))
	if err != nil {
		t.Fatal(err)
	}
	send := func(nonce, id string) (provider.Delivery, error) {
		return r.a.Send(context.Background(), provider.SendRequest{BotID: r.bot.ID, Nonce: nonce,
			Attachments: []provider.Attachment{{Attachment: fact.Attachment{ID: id, Name: "plan.md", MIME: attach.PNG}}}})
	}
	if how, err := send("n1", m.ID); err != nil || how != provider.DeliveryAccepted {
		t.Fatalf("send = %v, %v", how, err)
	}
	r.until(func(b provider.Bot) bool { return !b.Running })
	list, _ := r.fetch(provider.Cursor{})
	if f := list[0].Files; len(f) != 1 || f[0].Name != "plan.md" || f[0].MIME != attach.Markdown || f[0].Size != 6 {
		t.Errorf("the chat has %+v", f)
	}
	if b, _ := json.Marshal(r.srv.Requests()[0]["messages"]); !strings.Contains(string(b), "# Plan") {
		t.Errorf("the model got %s", b)
	}
	if how, err := send("n2", strings.Repeat("0", 64)); how != provider.DeliveryRejected || !errors.Is(err, provider.ErrRefused) {
		t.Errorf("a file Semper does not have = %v, %v", how, err)
	}
}

func TestFollowSaysWhichBotHasNews(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "One."})
	ctx, cancel := context.WithCancel(context.Background())
	news, over := make(chan string, 16), make(chan struct{})
	go func() { defer close(over); r.a.Follow(ctx, func(id string) { news <- id }) }()
	defer func() { cancel(); <-over }()
	for n := 0; ; n++ {
		if _, err := r.a.Send(ctx, provider.SendRequest{BotID: r.bot.ID, Text: "Hello", Nonce: string(rune('a' + n))}); err != nil {
			t.Fatal(err)
		}
		select {
		case id := <-news:
			if id != r.bot.ID {
				t.Errorf("news of %q", id)
			}
			return
		case <-time.After(500 * time.Millisecond):
			if n > 10 {
				t.Fatal("no news")
			}
		}
	}
}

func TestItCanAnswerWhatItAsks(t *testing.T) {
	c := newRig(t).a.Capabilities()
	if !c.Send || !c.Stop || !c.AskReplies || len(c.Asks[fact.AskChoice]) != 3 || len(c.Asks[fact.AskPermission]) != 3 || !c.Attach.Images() || !c.Attach.Files() {
		t.Errorf("capabilities = %+v", c)
	}
}
