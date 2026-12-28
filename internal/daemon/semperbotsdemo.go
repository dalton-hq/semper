package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/askmodel/askmock"
	"github.com/dalton-hq/semper/internal/botconn"
	"github.com/dalton-hq/semper/internal/botconn/connmock"
	"github.com/dalton-hq/semper/internal/bots"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
	"github.com/dalton-hq/semper/internal/secrets"
)

// Semper's own bots in the demo (DECISIONS 339): New bot works, but a
// made-up model on this computer answers, and the one connector is a made-up
// issue tracker. Everything else is the real thing: the runtime, the tools,
// the approvals and the schedule. No key is used and nothing is sent to
// Anthropic.

const (
	demoBotsNote = "This is the demo: a made-up model on this computer answers for your bots. Nothing is sent to Anthropic."
	// DemoTracker is the demo's connector, and DemoOwnBot the bot that uses it.
	DemoTracker = "Tracker"
	DemoOwnBot  = "triage"
	// demoOwnBotID is fixed, so the demo's links and the tests can name it.
	demoOwnBotID = "de3000000013"
	demoIssue    = "TRK-104"
	// demoThinks is how long the made-up model takes over a turn, so a run
	// can be seen working.
	demoThinks = 1500 * time.Millisecond
)

// SemperBotsDemo starts the made-up model and tracker. With a bot, one that
// looks after the tracker is there already, and waits for a yes. Call the
// function it returns when serve stops.
func SemperBotsDemo(zone *time.Location, withBot bool) (*SemperBotsOptions, func(), error) {
	return semperBotsDemo(zone, withBot, demoThinks)
}

func semperBotsDemo(zone *time.Location, withBot bool, thinks time.Duration) (*SemperBotsOptions, func(), error) {
	tracker, err := connmock.New(connmock.Options{})
	if err != nil {
		return nil, nil, fmt.Errorf("start the demo's tracker: %w", err)
	}
	reg := secrets.NewRegistry()
	model := askmock.NewThinking(func(req map[string]any) askmock.Turn {
		t := demoBrain(req)
		t.Delay = thinks
		return t
	})
	var next atomic.Pointer[string] // the id of what is made next
	newID := func() string {
		if id := next.Swap(nil); id != nil {
			return *id
		}
		return bots.NewID()
	}
	o := &SemperBotsOptions{NewID: newID, Models: demoBotModels{url: model.URL(), reg: reg}, Secrets: &memKeychain{items: map[string]string{}}, Registry: reg, Zone: zone, Note: demoBotsNote,
		Seed: func(ctx context.Context, rt *bots.Runtime, conns *botconn.Manager) error {
			old, err := conns.List(ctx)
			if err != nil {
				return err
			}
			c, err := conns.Add(ctx, DemoTracker, tracker.URL(), "")
			if err != nil {
				return err
			}
			// A lab keeps its home: the last start's tracker is gone, so the
			// bots that used it get this one.
			made, err := moveToTracker(ctx, rt, conns, old, c.ID)
			if err != nil || !withBot || made {
				return err
			}
			id := demoOwnBotID
			next.Store(&id)
			b, err := rt.Save(ctx, bots.Bot{Name: DemoOwnBot, Connectors: []string{c.ID}, Schedule: "0 9 * * 1-5", TimeZone: zone.String(),
				Job: "Look after our issues in Tracker. Read what is open, tell me what needs a person, and close what is done."}, 0)
			if err != nil {
				return err
			}
			return rt.ActOnRoutine(ctx, provider.RoutineRequest{BotID: b.ID, RoutineID: bots.ScheduleID, Action: provider.RoutineRunNow})
		}}
	return o, func() { model.Close(); tracker.Close() }, nil
}

// moveToTracker gives every bot that used an earlier start's tracker the new
// one, and removes the old. made says whether the demo's own bot is there.
func moveToTracker(ctx context.Context, rt *bots.Runtime, conns *botconn.Manager, old []botconn.Connector, id string) (made bool, err error) {
	gone := map[string]bool{}
	for _, c := range old {
		gone[c.ID] = c.Name == DemoTracker
	}
	list, err := rt.List(ctx)
	if err != nil {
		return false, err
	}
	for _, b := range list {
		made = made || b.Name == DemoOwnBot
		used := false
		for i, c := range b.Connectors {
			if gone[c] {
				b.Connectors[i], used = id, true
			}
		}
		if used {
			if _, err := rt.Save(ctx, b.Bot, b.Version); err != nil {
				return made, err
			}
		}
	}
	for c, was := range gone {
		if was {
			if err := conns.Remove(ctx, c); err != nil {
				return made, err
			}
		}
	}
	return made, nil
}

// demoBotModels opens the made-up model. The loopback exception is set here
// in code, for this fake only, as NewMock does.
type demoBotModels struct {
	url string
	reg *secrets.Registry
}

// Setup is a Claude setup, so New bot looks as it does with your own key.
func (demoBotModels) Setup() askmodel.Setup {
	return askmodel.Setup{Where: askmodel.Anthropic, Model: askmodel.ModelSonnet}
}

func (m demoBotModels) OpenBot(_ context.Context, claude string) (askmodel.Resumer, error) {
	a, err := askmodel.NewAnthropic(askmodel.AnthropicOptions{Key: askmock.Key, Model: claude, BaseURL: m.url, Policy: claudeapi.Policy{AllowLoopback: true}, Registry: m.reg})
	if err != nil {
		return nil, err
	}
	return a.(askmodel.Resumer), nil
}

// memKeychain keeps the demo's connector tokens in memory only.
type memKeychain struct {
	mu    sync.Mutex
	items map[string]string
}

func (k *memKeychain) Get(item string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	v, ok := k.items[item]
	if !ok {
		return "", secrets.ErrNotFound
	}
	return v, nil
}

func (k *memKeychain) Set(item, value string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.items[item] = value
	return nil
}

func (k *memKeychain) Delete(item string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.items, item)
	return nil
}

// ---------- the made-up model ----------

// demoTurn is what the made-up model goes by: what the person wrote last,
// which files came with it, how many tools it used since, and what the last one returned.
type demoTurn struct {
	first, tracker bool
	said, result   string
	files          string // the names of those that came with it
	used           int
}

func demoTurnOf(req map[string]any) demoTurn {
	d := demoTurn{first: true}
	tools, _ := req["tools"].([]any)
	for _, t := range tools {
		tool, _ := t.(map[string]any)
		name, _ := tool["name"].(string)
		d.tracker = d.tracker || name == "tracker__close_issue"
	}
	msgs, _ := req["messages"].([]any)
	for i, m := range msgs {
		msg, _ := m.(map[string]any)
		if msg["role"] != "user" {
			continue
		}
		texts, results := demoParts(msg["content"])
		if results == nil {
			d.first = i == 0
			d.said, d.files, d.result, d.used = strings.Join(texts, "\n"), "", "", 0
			if _, after, ok := strings.Cut(d.said, "They attached: "); ok {
				d.files, _, _ = strings.Cut(after, ". What a file says")
			}
			continue
		}
		d.used++
		d.result = results[len(results)-1]
	}
	return d
}

func demoParts(content any) (texts, results []string) {
	if s, ok := content.(string); ok {
		return []string{s}, nil
	}
	list, _ := content.([]any)
	for _, b := range list {
		block, _ := b.(map[string]any)
		switch block["type"] {
		case "text":
			s, _ := block["text"].(string)
			texts = append(texts, s)
		case "tool_result":
			inner, _ := demoParts(block["content"])
			results = append(results, strings.Join(inner, "\n"))
		}
	}
	return texts, results
}

func demoCallTurn(text, name string, input any) askmock.Turn {
	in, _ := json.Marshal(input)
	return askmock.Turn{Text: text, Thinking: true, Calls: []askmock.Call{{ID: fmt.Sprintf("toolu_%s_%d", name, time.Now().UnixNano()), Name: name, Input: string(in)}}, In: 2100, Out: 140}
}

// demoBrain plays a bot: a file it only names. With the tracker it reads, then asks to close one
// issue; with no connector it asks the person one question, writes the answer
// in its notes and says what it would do.
func demoBrain(req map[string]any) askmock.Turn {
	d := demoTurnOf(req)
	say := func(s string) askmock.Turn { return askmock.Turn{Text: s, Thinking: true, In: 2400, Out: 160} }
	refused := strings.Contains(d.result, "did not approve")
	if d.files != "" && d.used == 0 {
		return say("I got " + strings.ReplaceAll(d.files, `"`, "") + ". I am a made-up model, so I cannot read files. In your own Semper, your bot reads them and answers.")
	}
	if d.tracker {
		switch {
		case d.used == 0:
			return demoCallTurn("Reading what is open.", "tracker__list_issues", map[string]string{"status": "open"})
		case d.used == 1 && strings.Contains(d.result, demoIssue):
			return demoCallTurn("", "tracker__get_issue", map[string]string{"id": demoIssue})
		case d.used == 1:
			return say("Nothing new since my last report. TRK-101 and TRK-112 are still open, and TRK-112 has nobody on it.")
		case d.used == 2:
			return demoCallTurn("TRK-104 looks done, so I would like to close it.", "tracker__close_issue",
				map[string]string{"id": demoIssue, "reason": "Fixed in Friday's release. Both people who wrote in say the second email is gone."})
		case refused:
			return say("TRK-104 stays open.\n\nStill open: TRK-101, exports that stop at 500 rows, with Mara. TRK-112, faint chart labels, has nobody on it.")
		}
		return say("I closed TRK-104.\n\nStill open: TRK-101, exports that stop at 500 rows, with Mara. TRK-112, faint chart labels, has nobody on it: pick someone and I will tell them.")
	}
	answer, answered := strings.CutPrefix(d.result, "The person answered: ")
	switch {
	case d.first && d.used == 0 && !strings.Contains(d.said, "<notes>"):
		return demoCallTurn("", "ask_person", map[string]any{"question": "How long should my reports be?", "options": []string{"One line", "A short list", "Everything"}})
	case answered:
		return demoCallTurn("", "remember", map[string]string{"add": "They want my reports like this: " + strings.ToLower(answer) + "."})
	case d.used > 0:
		return say("Noted. I am a made-up model, so this is as far as the demo goes: in your own Semper I would do my job now and report here.")
	}
	return say("I read your message. I am a made-up model, so I cannot do the work here. In your own Semper, your bot answers.")
}
