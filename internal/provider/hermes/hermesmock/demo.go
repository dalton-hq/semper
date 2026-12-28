package hermesmock

import (
	"encoding/json"
	"time"

	"github.com/dalton-hq/semper/internal/suggest"
)

// DemoProfile is the model id the demo's default profile advertises.
const DemoProfile = "hermes-agent"

// Demo seeds the default profile, served unprefixed with Key: a morning
// chat on Telegram, the daily report from a cron job, a CLI session, two
// cron jobs, one paused, and a Suggest tasks the person typed on Telegram,
// answered with two lines Semper reads (DECISIONS 260, 261).
// Send it something about a build to see an approval, a "which" question to
// see a clarify, or ask it to fail to see a failed run say why.
func Demo(s *Server, now time.Time) {
	s.AddProfile("default", DemoProfile, Key)
	s.SetVersion("0.21.1") // what its health answer says (DECISIONS 149)
	at := func(ago time.Duration) float64 { return float64(now.Add(-ago).UnixMilli()) / 1000 }
	add := func(session, source string, ago time.Duration, m Message) {
		m.Timestamp = at(ago)
		s.AddMessage("default", session, source, m)
	}
	tg, cron, cli := "20261115_071200_a1b2c3", "cron_daily-report_20261115_070000", "20261114_221500_d4e5f6"

	add(cli, "cli", 11*time.Hour, Message{Role: "user", Content: "Keep an eye on the nightly backup and tell me if it fails."})
	add(cli, "cli", 11*time.Hour-30*time.Second, Message{Role: "assistant", Content: "Will do. I will check it at 03:00 and report here.", Finish: "stop"})

	add(cron, "cron", 2*time.Hour, Message{Role: "user", Content: "Write the daily report: inbox, calendar, backups."})
	calls, _ := json.Marshal([]any{map[string]any{"id": "call_r1", "type": "function",
		"function": map[string]any{"name": "calendar_list", "arguments": `{"day":"today"}`}}})
	add(cron, "cron", 2*time.Hour-20*time.Second, Message{Role: "assistant", ToolCalls: calls, Content: nil})
	add(cron, "cron", 2*time.Hour-21*time.Second, Message{Role: "tool", ToolCallID: "call_r1", ToolName: "calendar_list",
		Content: `{"events":[{"title":"standup","at":"09:00"},{"title":"1:1 with Dana","at":"14:00"}]}`})
	add(cron, "cron", 2*time.Hour-60*time.Second, Message{Role: "assistant", Finish: "stop",
		Content: "Daily report: 3 emails need a reply, standup at 9 and a 1:1 at 14, last night's backup finished.\n\n" +
			"```semper-receipt\n{\"v\":1,\"status\":\"ok\",\"summary\":\"Daily report posted\",\"duty\":null,\"artifacts\":[],\"needs\":null}\n```"})

	add(tg, "telegram", 40*time.Minute, Message{Role: "user", Content: "Can you move my 1:1 with Dana to Thursday?"})
	add(tg, "telegram", 39*time.Minute, Message{Role: "assistant", Finish: "stop",
		Content: "I asked Dana. She can do Thursday at 15:00. I will update the invite once she confirms."})
	add(tg, "telegram", 25*time.Minute, Message{Role: "user", Content: suggest.Prompt(false)})
	add(tg, "telegram", 24*time.Minute, Message{Role: "assistant", Finish: "stop", Content: DemoTelegramSuggests})
	s.SetTitle("default", tg, "Morning chat")
	s.SetTitle("default", cron, "Daily report")

	// The jobs behind the cron session, and one paused.
	ran := now.Add(-2 * time.Hour)
	s.AddJob("default", Job{ID: DemoDailyJob, Name: "Daily report", Prompt: "Write the daily report: inbox, calendar, backups.",
		Kind: "cron", Expr: "0 7 * * *", Display: "0 7 * * *", LastRunAt: &ran, LastStatus: "ok",
		Execution: &Execution{ID: "9f8e7d6c5b4a39281706f5e4d3c2b1a0", Status: "completed", At: ran}})
	s.AddJob("default", Job{ID: "0b1c2d3e4f5a", Name: "Weekly cleanup", Prompt: "Clean the downloads folder and tell me what you removed.",
		Kind: "cron", Expr: "0 9 * * 1", Display: "0 9 * * 1", Paused: true})
}

// DemoTelegramSuggests is Hermes's answer to the Suggest tasks typed on
// Telegram, and DemoSuggests its answer to one from Semper.
const (
	DemoTelegramSuggests = "Two things I could take on next:\n" +
		"- Suggested: Send Dana the new invite - She said Thursday at 15:00, and the invite still says today.\n" +
		"- Suggested: Draft replies to the 3 emails - They have waited since yesterday."
	DemoSuggests = "From what we have been doing:\n" +
		"- Suggested: Turn the weekly cleanup back on - The downloads folder fills up without it.\n" +
		"- Suggested: Check the backup at 03:30 - It finished late twice this week."
)

// DemoDailyJob is the id of the demo's daily report job.
const DemoDailyJob = "4d2c1b0a9f8e"

// BotsProfile is the second profile of --scenario bots, which sorts the mail.
const BotsProfile = "mailroom"

// BotsWork is what the person asked mailroom as the demo opens. It takes a
// while, so the demo opens with a Hermes agent at work.
const BotsWork = "Find November's invoices and put them in one folder."

// DemoBots is Demo with what --scenario bots adds (DECISIONS 405): Hermes
// blocks the time of a flight when another agent asks, and a second profile,
// mailroom, has sorted the night's mail.
func DemoBots(s *Server, now time.Time) {
	Demo(s, now)
	s.SetAnswers("default",
		Answer{Has: "block the time", Say: "Blocked Monday from 06:30 to 13:00 for the flight, and moved the 11:00 stand-up to 14:00."},
		Answer{Has: "still open", Say: "The backup of your laptop. It has to run before you fly on Monday, and I will start it on Sunday night."})

	s.AddProfile(BotsProfile, BotsProfile, Key)
	at := func(ago time.Duration) float64 { return float64(now.Add(-ago).UnixMilli()) / 1000 }
	mail, chat := "cron_night-mail_20261115_030000", "20261114_190000_b7c8d9"
	add := func(session, source, title string, ago, took time.Duration, asked, said string) {
		s.AddMessage(BotsProfile, session, source, Message{Role: "user", Content: asked, Timestamp: at(ago)})
		s.AddMessage(BotsProfile, session, source, Message{Role: "assistant", Content: said, Finish: "stop", Timestamp: at(ago - took)})
		s.SetTitle(BotsProfile, session, title)
	}
	add(chat, "telegram", "Last week's receipts", 11*time.Hour, 16*time.Minute, "Find my receipts from last week and put them in one folder.",
		"Found 12 receipts and put them in one folder. The taxi on Tuesday has none: ask the driver, or leave it out.")
	add(mail, "cron", "The night's mail", 6*time.Hour, 8*time.Minute, "Sort the night's mail. Tell me what needs me.",
		"Sorted 64 emails. Five need you, none of them today. Two are about Lisbon.")
	ran := now.Add(-6 * time.Hour)
	s.AddJob(BotsProfile, Job{ID: "7a6b5c4d3e2f", Name: "The night's mail", Prompt: "Sort the night's mail. Tell me what needs me.",
		Kind: "cron", Expr: "0 3 * * *", Display: "0 3 * * *", LastRunAt: &ran, LastStatus: "ok",
		Execution: &Execution{ID: "1a2b3c4d5e6f708192a3b4c5d6e7f809", Status: "completed", At: ran}})
	s.SetAnswers(BotsProfile,
		Answer{Has: "still open", Say: "Two emails about Lisbon have no answer yet: the venue's, and one from the airline."},
		Answer{Has: BotsWork, Say: "Found 9 invoices and put them in one folder. One has no date, so I wrote to the shop.", After: 8 * time.Minute})
}
