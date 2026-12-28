package daemon

import (
	"time"

	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
	"github.com/dalton-hq/semper/internal/standin"
)

// newGrokBotDemoAgents are --scenario bots' Grok Bot agents (DECISIONS 405):
// planner, travel and studio, made up, in official mode with the demo's key.
// Grok Bot has one conversation per agent, so none of them names a chat. Each
// has a night behind it. planner and travel have a question that waits, and
// studio asks one after a while. travel hands work to Hermes, and planner to
// travel. Nothing reaches Grok Bot.
func newGrokBotDemoAgents() []*demoAgent {
	const h = time.Hour
	run := func(ago, took time.Duration, title, summary string, links ...normalize.Link) []demoCall {
		return []demoCall{
			{ago, normalize.Call{Kind: normalize.KindCheckIn, RunTitle: title}},
			{ago - took, normalize.Call{Kind: normalize.KindReport, Status: normalize.StatusDone, Summary: summary, Links: links}},
		}
	}
	night := func(runs ...[]demoCall) (out []demoCall) {
		for _, r := range runs {
			out = append(out, r...)
		}
		return out
	}
	// asks begins the run the open question is in.
	asks := func(ago time.Duration, title string) []demoCall {
		return []demoCall{{ago, normalize.Call{Kind: normalize.KindCheckIn, RunTitle: title}}}
	}
	agents := []*demoAgent{
		{askedAgo: 38 * time.Minute, worksAt: 80,
			night: night(
				run(26*h, 6*time.Minute, "Morning brief", "Your brief is ready: 4 meetings, and a free afternoon."),
				run(9*h, 11*time.Minute, "Sort yesterday's notes", "Sorted 9 notes. Three became tasks for this week."),
				run(50*time.Minute, 9*time.Minute, "Morning brief", "Your brief is ready: 5 meetings. Two of them overlap at 15:00.",
					normalize.Link{URL: "https://docs.example.com/morning-brief", Title: "Morning brief"}),
				asks(39*time.Minute, "Clear the overlap at 15:00")),
			agent: standin.Agent{Name: "planner",
				Questions: []standin.Question{
					{Text: "The design review and the call with Dana overlap at 15:00. Which one should I move?", Options: []string{"Move the review", "Move the call"},
						Then: "Clear the overlap at 15:00", After: "%s: done. It is on Thursday at 10:00 now, and everyone has the new time.", Beats: 3,
						Hands: []standin.Task{{Title: "Book a quiet room in Lisbon for Thursday at 10:00", Why: "You will be there that day, and the review needs a good line.", For: "travel"}}},
					{Text: "Should tomorrow's brief include the launch checklist?", Options: []string{"Yes", "No"},
						Then: "Set up tomorrow's brief", After: "Tomorrow's brief is set up. The launch checklist: %s.", Beats: 2}},
				Works: []standin.Work{{Title: "Draft the review agenda", Summary: "Drafted the agenda for the design review: three parts, 25 minutes in all.",
					Link: "https://docs.example.com/review-agenda", Beats: 5}},
				Replies: []standin.Reply{
					{Has: "quiet room", Title: "Put the room in the invite", Summary: "The room is in Thursday's invite, with the address.", Beats: 2},
					{Has: "still open", Title: "Look at what is open for Lisbon", Summary: "Two meetings on Monday still need a new time. I have a slot for both.", Beats: 2}},
				Suggests: []standin.Task{
					{Title: "Write up the review notes", Why: "The notes in the shared folder have no summary yet."},
					{Title: "Protect Friday morning", Why: "Two meetings are creeping into your focus time."}}}},
		{askedAgo: 2*h + 5*time.Minute, worksAt: 60,
			night: night(
				run(8*h, 12*time.Minute, "Look for a hotel", "Found 11 hotels in Lisbon. Four have a desk and a quiet side."),
				run(7*h, 25*time.Minute, "Compare flights to Lisbon", "Compared 14 flights to Lisbon. Two fit your calendar.",
					normalize.Link{URL: "https://docs.example.com/lisbon-flights", Title: "Flights to Lisbon"}),
				asks(2*h+6*time.Minute, "Hold a flight to Lisbon")),
			agent: standin.Agent{Name: "travel",
				Questions: []standin.Question{
					{Text: "Which flight should I hold for Lisbon?", Options: []string{"08:10, direct", "11:45, one stop"},
						Then: "Hold the flight", After: "Holding the %s until 18:00 today.", Beats: 3,
						Hands: []standin.Task{{Title: "Block the time for Monday's flight", Why: "Your calendar has a stand-up at 11:00 that day.", For: "Hermes"}}},
					{Text: "A hotel near the venue or in the old town?", Options: []string{"Near the venue", "Old town"},
						Then: "Pick a hotel", After: "%s it is. Three hotels fit, and the best one holds a room until Friday.", Beats: 3}},
				Works: []standin.Work{{Title: "Check the hotels in Lisbon", Summary: "Checked 11 hotels. Three have a quiet room and a desk.", Beats: 6}},
				Replies: []standin.Reply{
					{Has: "blocked monday", Title: "Plan around the calendar", Summary: "The calendar is clear for Monday's flight. Online check-in opens the day before, and I will do it then.", Beats: 2},
					{Has: "quiet room in lisbon", Title: "Book a quiet room for the review", Summary: "Booked a quiet room at the venue for Thursday, 09:45 to 11:15. The address is in the invite.", Beats: 3},
					{Has: "still open", Title: "Look at what is open for Lisbon", Summary: "The hotel. Three fit, and the best one holds a room until Friday.", Beats: 3}},
				Suggests: []standin.Task{
					{Title: "Book the train to the venue", Why: "The direct flight lands an hour before the first talk."},
					{Title: "Ask for a late checkout", Why: "Your flight home leaves at 19:00."}}}},
		{worksAt: 100,
			night: night(
				run(5*h, 14*time.Minute, "Read last night's comments", "Read 48 comments. Three ask about opening hours."),
				run(85*time.Minute, 12*time.Minute, "Draft the spring post", "The spring post is drafted, with two covers to pick from.",
					normalize.Link{URL: "https://docs.example.com/spring-post", Title: "Spring post, draft"})),
			agent: standin.Agent{Name: "studio",
				Questions: []standin.Question{
					{Text: "Which cover should the spring post use?", Options: []string{"The workshop", "The lake"},
						Then: "Finish the spring post", After: "The spring post is ready. Cover: %s. It waits for you to post it.", Beats: 3},
					{Text: "Should the reel go out in the morning or in the evening?", Options: []string{"Morning", "Evening"},
						Then: "Plan the reel", After: "The reel is planned. Time: %s. You post it yourself.", Beats: 2}},
				Works: []standin.Work{{Title: "Sort this week's photos", Summary: "Sorted 212 photos and starred 9 for the shop.", Beats: 6}},
				Replies: []standin.Reply{
					{Has: "still open", Title: "Look at what is open for Lisbon", Summary: "The posts for the week. Four are drafted, and Thursday has none yet.", Beats: 4}},
				Suggests: []standin.Task{
					{Title: "Answer the three opening hours questions", Why: "They are a day old, and all three ask the same thing."},
					{Title: "Cut a short version of the workshop reel", Why: "Most people stop watching at 12 seconds."}}}},
	}
	for _, a := range agents {
		a.token = DemoOfficialKey
		if a.askedAgo > 0 {
			a.agent.Waiting(a.askID())
		}
	}
	return agents
}
