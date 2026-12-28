package daemon

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"time"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/official"
	"github.com/dalton-hq/semper/internal/official/oauth"
	"github.com/dalton-hq/semper/internal/provider"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/provider/grokofficial"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
	"github.com/dalton-hq/semper/internal/standin"
)

// The demo's agents on the platforms that report through the Semper
// connector (DECISIONS 304): planner on Claude Duet, travel on OpenAI dots,
// studio on Meta Muse and mailroom on Rakazo (DECISIONS 336). All four are
// made up. Each comes with a night of history, all but mailroom with one
// question that waits, then calls Semper's own MCP server on 127.0.0.1 with a
// token of its own, the way the real one would: it picks up your answer, works
// on it and reports. Nothing reaches a platform.
//
// Their connections are written to the demo's throwaway database when it
// starts, as if you allowed them days ago. Only the demo can: newDemoAgents
// is used by OfficialDemo alone, and seedDemo does nothing
// outside a demo. For the person there is no such way in: every real
// connection waits for a click on Allow (DECISIONS 283).

const (
	demoAgentBeat = 3 * time.Second
	// demoQuietBeats is how long an agent stays quiet after its question is
	// answered before it asks the next one.
	demoQuietBeats = 60
	// demoWorkEvery is how often one of the agents starts a run on its own.
	demoWorkEvery = 25
)

// demoAgent is one of them, or a Grok Bot agent of --scenario bots
// (botsdemo.go), which has a key and no connection.
type demoAgent struct {
	platform mcpconn.Platform // none: Grok Bot, in official mode
	client   string           // the client's name, as Settings lists the connection
	callback string
	agent    standin.Agent
	chats    []demoChat // the last is the one it asked in, and where it was last
	night    []demoCall
	askedAgo time.Duration // when it asked its first question, if it has any
	worksAt  int           // the beat of its first live run
	token    string
}

// demoCall is one call the agent made before the demo opened.
type demoCall struct {
	ago  time.Duration
	call normalize.Call
}

func (a *demoAgent) askID() string { return "ask_demo_" + a.agent.Name }

// where is the agent's provider and the path it calls Semper at.
func (a *demoAgent) where() (provider.ID, string) {
	if a.platform.ID == "" {
		return grokofficial.ID, official.Path
	}
	return a.platform.ID, a.platform.Path()
}

// demoChat is one conversation of a demo agent, or a job it repeats
// (DECISIONS 334), under the id Semper would have given it.
type demoChat struct {
	id, about string
	job       bool
}

func newDemoAgents() []*demoAgent {
	const h = time.Hour
	// run is a check-in and its report: what the person asked for in the
	// agent's app, "" for a job, and the line and the account it came back with.
	run := func(c demoChat, ago, took time.Duration, title, asked, summary, details string, links ...normalize.Link) []demoCall {
		return []demoCall{
			{ago, normalize.Call{Kind: normalize.KindCheckIn, Chat: c.id, ChatTitle: c.about, Job: c.job, RunTitle: title, Asked: asked}},
			{ago - took, normalize.Call{Kind: normalize.KindReport, Chat: c.id, Status: normalize.StatusDone, Summary: summary, Details: details, Links: links}},
		}
	}
	// ask starts the run its open question is in.
	ask := func(c demoChat, ago time.Duration, title, asked string) []demoCall {
		return []demoCall{{ago, normalize.Call{Kind: normalize.KindCheckIn, Chat: c.id, ChatTitle: c.about, RunTitle: title, Asked: asked}}}
	}
	join := func(runs ...[]demoCall) (out []demoCall) {
		for _, r := range runs {
			out = append(out, r...)
		}
		return out
	}
	brief, notes, review := demoChat{"brf7k2", "Morning brief", true}, demoChat{"nts4m9", "Notes into tasks", false}, demoChat{"rvw3t8", "Thursday's design review", false}
	trip, hotels := demoChat{"lsb5w2", "Flights to Lisbon", false}, demoChat{"htl8c4", "A hotel in Lisbon", false}
	mail, receipts := demoChat{"mlr6p2", "The night's mail", true}, demoChat{"rcp3d9", "Last week's receipts", false}
	comments, spring := demoChat{"cmt6x3", "Last night's comments", true}, demoChat{"spr2v7", "The spring post", false}
	agents := []*demoAgent{
		{platform: mcpconn.Duet, client: "Claude", callback: "https://claude.ai/api/mcp/auth_callback", askedAgo: 38 * time.Minute, worksAt: 80,
			chats: []demoChat{brief, notes, review},
			night: join(
				run(brief, 26*h, 6*time.Minute, "Morning brief", "", "Your brief is ready: 4 meetings, and a free afternoon.", ""),
				run(notes, 9*h, 11*time.Minute, "Sort yesterday's notes", "Go through my notes from yesterday and turn anything I have to do into tasks.",
					"Sorted 9 notes. Three became tasks for this week.",
					"The three tasks:\n\n1. Send Dana the budget draft by Wednesday.\n2. Pick a date for the team dinner.\n3. Reply to the Lisbon organisers about the badge names.\n\nThe other six are ideas with no next step, so I left them in your notes."),
				run(brief, 50*time.Minute, 9*time.Minute, "Morning brief", "", "Your brief is ready: 5 meetings. Two of them overlap at 15:00.",
					"The overlap is the design review and the call with Dana. I am looking at it in its own chat.",
					normalize.Link{URL: "https://docs.example.com/morning-brief", Title: "Morning brief"}),
				ask(review, 39*time.Minute, "Clear the overlap at 15:00", "Make sure nothing clashes with the design review this week.")),
			agent: standin.Agent{Name: "planner",
				Questions: []standin.Question{
					{Chat: review.about, Text: "The design review and the call with Dana overlap at 15:00. Which one should I move?", Options: []string{"Move the review", "Move the call"},
						Then: "Clear the overlap at 15:00", After: "%s: done. It is on Thursday at 10:00 now, and everyone has the new time.", Beats: 3,
						Hands: []standin.Task{{Title: "Book a quiet room in Lisbon for Thursday at 10:00", Why: "You will be there that day, and the review needs a good line.", For: "travel"}}},
					{Chat: brief.about, Text: "Should tomorrow's brief include the launch checklist?", Options: []string{"Yes", "No"},
						Then: "Set up tomorrow's brief", After: "Tomorrow's brief is set up. The launch checklist: %s.", Beats: 2}},
				Works: []standin.Work{{Title: "Draft the review agenda", Chat: review.about, Summary: "Drafted the agenda for the design review.",
					Details: "Three parts: what changed since last time, the two open questions, and who does what next. 25 minutes in all.",
					Link:    "https://docs.example.com/review-agenda", Beats: 5}},
				Replies: []standin.Reply{
					{Has: "quiet room", Title: "Put the room in the invite", Summary: "The room is in Thursday's invite, with the address.", Beats: 2},
					{Has: "block the time", Title: "Block the flight in the calendar", Summary: "Blocked Monday from 06:30 to 13:00 for the flight, and moved the 11:00 stand-up to 14:00.", Beats: 2},
					{Has: "still open", Title: "Look at what is open for Lisbon", Summary: "Two meetings on Monday still need a new time. I have a slot for both.", Beats: 2}},
				Suggests: []standin.Task{
					{Title: "Write up the review notes", Why: "The notes in the shared folder have no summary yet."},
					{Title: "Protect Friday morning", Why: "Two meetings are creeping into your focus time."}}}},
		{platform: mcpconn.Dots, client: "ChatGPT", callback: "https://chatgpt.com/connector_platform_oauth_redirect", askedAgo: 2*h + 5*time.Minute, worksAt: 60,
			chats: []demoChat{hotels, trip},
			night: join(
				run(hotels, 8*h, 12*time.Minute, "Look for a hotel", "Find me a quiet hotel in Lisbon with a desk, Monday to Thursday.",
					"Found 11 hotels. Four have a desk and a quiet side.", "All four are under 160 a night. I will check their rooms for noise next."),
				run(trip, 7*h, 25*time.Minute, "Compare flights to Lisbon", "Find me a flight to Lisbon on Monday. Direct if you can.",
					"Compared 14 flights to Lisbon. Two fit your calendar.",
					"08:10, direct: lands at 11:20, an hour before the first talk.\n11:45, one stop: lands at 17:05, and you miss the opening.\n\nThe direct one costs 40 more.",
					normalize.Link{URL: "https://docs.example.com/lisbon-flights", Title: "Flights to Lisbon"}),
				ask(trip, 2*h+6*time.Minute, "Hold a flight", "")),
			agent: standin.Agent{Name: "travel",
				Questions: []standin.Question{
					{Chat: trip.about, Text: "Which flight should I hold for Lisbon?", Options: []string{"08:10, direct", "11:45, one stop"},
						Then: "Hold the flight", After: "Holding the %s until 18:00 today.", Beats: 3,
						Hands: []standin.Task{{Title: "Block the time for Monday's flight", Why: "Your calendar has a stand-up at 11:00 that day.", For: "planner"}}},
					{Chat: hotels.about, Text: "A hotel near the venue or in the old town?", Options: []string{"Near the venue", "Old town"},
						Then: "Pick a hotel", After: "%s it is. Three hotels fit, and the best one holds a room until Friday.", Beats: 3}},
				Works: []standin.Work{{Title: "Check the hotels in Lisbon", Chat: hotels.about, Summary: "Checked 11 hotels. Three have a quiet room and a desk.", Beats: 6}},
				Replies: []standin.Reply{
					{Has: "blocked monday", Title: "Plan around the calendar", Summary: "The calendar is clear for Monday's flight. Online check-in opens the day before, and I will do it then.", Beats: 2},
					{Has: "quiet room in lisbon", Title: "Book a quiet room for the review", Summary: "Booked a quiet room at the venue for Thursday, 09:45 to 11:15. The address is in the invite.", Beats: 3},
					{Has: "still open", Title: "Look at what is open for Lisbon", Summary: "The hotel. Three fit, and the best one holds a room until Friday.", Beats: 3}},
				Suggests: []standin.Task{
					{Title: "Book the train to the venue", Why: "The direct flight lands an hour before the first talk."},
					{Title: "Ask for a late checkout", Why: "Your flight home leaves at 19:00."}}}},
		{platform: mcpconn.Muse, client: "Muse", callback: "https://muse.ai/api/hatch/oauth/callback", askedAgo: 71 * time.Minute, worksAt: 4,
			chats: []demoChat{comments, spring},
			night: join(
				run(comments, 5*h, 14*time.Minute, "Read last night's comments", "", "Read 48 comments. Three ask about opening hours.", ""),
				run(spring, 85*time.Minute, 12*time.Minute, "Draft the spring post", "Write a post for the spring opening. Warm, and short.",
					"The spring post is drafted, with two covers to pick from.",
					"The text is 90 words and ends with the new opening hours. The covers are the workshop in the morning and the lake at noon.",
					normalize.Link{URL: "https://docs.example.com/spring-post", Title: "Spring post, draft"}),
				ask(spring, 72*time.Minute, "Pick the cover", "")),
			agent: standin.Agent{Name: "studio",
				Questions: []standin.Question{
					{Chat: spring.about, Text: "Which cover should the spring post use?", Options: []string{"The workshop", "The lake"},
						Then: "Finish the spring post", After: "The spring post is ready. Cover: %s. It waits in Muse for you to post it.", Beats: 3},
					{Chat: spring.about, Text: "Should the reel go out in the morning or in the evening?", Options: []string{"Morning", "Evening"},
						Then: "Plan the reel", After: "The reel is planned. Time: %s. You post it in Muse.", Beats: 2}},
				Works: []standin.Work{{Title: "Sort this week's photos", Asked: "Sort this week's photos and star the ones good enough for the shop.",
					Summary: "Sorted 212 photos and starred 9 for the shop.", Details: "Five show the workshop, three the lake and one the new sign. I left out everything with a face in it.", Beats: 6}},
				Replies: []standin.Reply{
					{Has: "still open", Title: "Look at what is open for Lisbon", Summary: "The posts for the week. Four are drafted, and Thursday has none yet.", Beats: 4}},
				Suggests: []standin.Task{
					{Title: "Answer the three opening hours questions", Why: "They are a day old, and all three ask the same thing."},
					{Title: "Cut a short version of the workshop reel", Why: "Most people stop watching at 12 seconds."}}}},
		// It asks for nothing: a bot that only reports is part of the story.
		{platform: mcpconn.Rakazo, client: "Rakazo", callback: "http://127.0.0.1:5173/mcp/oauth/callback", worksAt: 100,
			chats: []demoChat{receipts, mail},
			night: join(
				run(receipts, 11*h, 16*time.Minute, "Find last week's receipts", "Find my receipts from last week and put them in one folder.",
					"Found 12 receipts and put them in one folder.", "Ten were in your mail and two in the shared folder. The taxi on Tuesday has none: ask the driver, or leave it out.",
					normalize.Link{URL: "https://docs.example.com/receipts", Title: "Last week's receipts"}),
				run(mail, 6*h, 8*time.Minute, "Sort the night's mail", "", "Sorted 64 emails. Five need you, none of them today.",
					"The five have the label Needs you. Two are about Lisbon.")),
			agent: standin.Agent{Name: "mailroom",
				Works: []standin.Work{{Title: "Sort the morning's mail", Chat: mail.about, Job: mail.about, Summary: "Sorted 21 emails. Nothing new needs you.", Beats: 4}},
				Replies: []standin.Reply{
					{Has: "still open", Title: "Look at what is open for Lisbon", Summary: "Two emails about Lisbon have no answer yet: the venue's, and one from the airline.", Beats: 3}},
				Suggests: []standin.Task{
					{Title: "Unsubscribe from the six newsletters you never open", Why: "They are a third of the night's mail."},
					{Title: "Draft an answer to the venue", Why: "They asked twice."}}}},
	}
	for _, a := range agents {
		a.token = "smp_at_demo_" + rand.Text()
		a.agent.Chats = true
		for _, c := range a.chats {
			a.agent.Knows(c.about, c.id)
		}
		if len(a.agent.Questions) > 0 {
			a.agent.Waiting(a.askID())
		}
	}
	return agents
}

// demoPlatforms are the platforms the demo's agents are on.
func demoPlatforms(agents []*demoAgent) (on []provider.ID) {
	for _, a := range agents {
		on = append(on, a.platform.ID)
	}
	return on
}

// seedDemo writes the demo agents' connections and their night, before the
// connector opens. It does nothing outside a demo.
func (c *mcpConnectorCtl) seedDemo(ctx context.Context) error {
	if !c.door.opt.Demo {
		return nil
	}
	store := oauth.SQLStore{Writer: c.door.db.Writer(), Reader: c.door.db.Reader()}
	now := c.opt.Now()
	for _, a := range c.opt.demoAgents {
		back, err := url.Parse(a.callback)
		if err != nil {
			return fmt.Errorf("the demo's %s: %w", a.agent.Name, err)
		}
		allowed := now.Add(-3 * 24 * time.Hour)
		client := oauth.Client{ID: "demo_client_" + a.platform.Slug, Provider: a.platform.ID, Kind: oauth.KindDCR, Name: a.client, RedirectURIs: []string{a.callback}, CreatedAt: allowed}
		grant := oauth.Grant{ID: "demo_connection_" + a.platform.Slug, Provider: a.platform.ID, ClientID: client.ID, ClientName: a.client, RedirectHost: back.Host, CreatedAt: allowed}
		if err := store.AddClient(ctx, client); err != nil {
			return fmt.Errorf("the demo's %s: %w", a.agent.Name, err)
		}
		if err := store.AddGrant(ctx, grant); err != nil {
			return fmt.Errorf("the demo's %s: %w", a.agent.Name, err)
		}
		if err := store.AddToken(ctx, oauth.Token{Hash: oauth.Hash(a.token), GrantID: grant.ID, Kind: oauth.KindAccess, ExpiresAt: now.Add(365 * 24 * time.Hour)}); err != nil {
			return fmt.Errorf("the demo's %s: %w", a.agent.Name, err)
		}
		if err := a.recordNight(ctx, c.door.w, now); err != nil {
			return err
		}
	}
	return nil
}

// recordNight writes what the agent did before the demo opened, and the
// question that waits.
func (a *demoAgent) recordNight(ctx context.Context, w *engine.Writer, now time.Time) error {
	calls := append([]demoCall(nil), a.night...)
	if a.askedAgo > 0 {
		q := a.agent.Questions[0]
		ask := normalize.Call{Kind: normalize.KindAsk, ID: a.askID(), Question: q.Text, Options: q.Options}
		if len(a.chats) > 0 {
			ask.Chat = a.chats[len(a.chats)-1].id
		}
		calls = append(calls, demoCall{a.askedAgo, ask})
	}
	id, _ := a.where()
	page := provider.Page{}
	for i, d := range calls {
		d.call.Agent, d.call.AtMS = a.agent.Name, now.Add(-d.ago).UnixMilli()
		if d.call.ID == "" {
			d.call.ID = fmt.Sprintf("demo_%s_%02d", a.agent.Name, i)
		}
		raw, err := json.Marshal(d.call)
		if err != nil {
			return fmt.Errorf("the demo's %s: %w", a.agent.Name, err)
		}
		page.Entries = append(page.Entries, provider.RawEntry{Provider: id, BotID: a.agent.Name, EntryID: d.call.ID, JSON: raw})
	}
	if err := w.RecordPage(ctx, id, a.agent.Name, page); err != nil {
		return fmt.Errorf("the demo's %s: %w", a.agent.Name, err)
	}
	return nil
}

// play runs the agent against the demo's own MCP server until ctx ends or
// its connection does: you can turn its platform off in Settings.
func (a *demoAgent) play(ctx context.Context, port int, log *slog.Logger, beat time.Duration) {
	_, path := a.where()
	a.agent.Call = standin.Session("semper-demo-"+a.agent.Name, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), bearerTransport{a.token})
	t := time.NewTicker(beat)
	defer t.Stop()
	quiet, failed := 0, 0
	for n := 1; ; n++ {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if quiet++; a.agent.Asking() {
			quiet = 0
		}
		work := n == a.worksAt || n > a.worksAt && (n-a.worksAt)%(demoWorkEvery*3) == 0
		if _, err := a.agent.Beat(ctx, work, quiet < demoQuietBeats); err != nil {
			if failed++; failed == 5 {
				log.Info("the demo's agent stops: Semper does not take its calls", "agent", a.agent.Name, "err", err)
				return
			}
			continue
		}
		failed = 0
	}
}
