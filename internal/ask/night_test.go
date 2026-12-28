package ask

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/engine/enginetest"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/store"
)

func init() { engine.SetNormalizer(enginetest.Provider, enginetest.Normalizer) }

const nightProvider = enginetest.Provider

// postSummary is the run that meets blog's deadline.
const postSummary = "Drafted a post on OOMKilled triage and opened a PR"

// report is an agent's words with its report after them.
func report(text, status, summary, needs string, artifacts ...map[string]string) string {
	r := map[string]any{"v": 1, "status": status, "summary": summary}
	if needs != "" {
		r["needs"] = needs
	}
	if len(artifacts) > 0 {
		r["artifacts"] = artifacts
	}
	if summary == postSummary {
		r["duty"] = "blog-daily"
	}
	b, _ := json.Marshal(r)
	return text + "\n```semper-receipt\n" + string(b) + "\n```"
}

// nightEntry is one entry of the scripted night, at before its end.
type nightEntry struct {
	at  time.Duration
	bot string
	e   map[string]any
}

// night is seven agents' night: routines, a post that went out, a run with no
// report, and one agent for each way to need the person.
func night() []nightEntry {
	h, m := time.Hour, time.Minute
	var out []nightEntry
	add := func(at time.Duration, bot string, e map[string]any) { out = append(out, nightEntry{at, bot, e}) }
	say := enginetest.Say
	link := func(kind, url, title string) map[string]string {
		return map[string]string{"kind": kind, "url": url, "title": title}
	}

	// inbox: every 2 hours, and one run it did not report.
	for at := -9 * h; at < 0; at += 2 * h {
		add(at, "inbox", say("i"+at.String(), "Checking the inbox."))
		add(at+4*m, "inbox", say("j"+at.String(), report("Labeled new mail.", "ok", "Labeled 6 emails and drafted 2 replies", "")))
	}
	add(-150*m, "inbox", say("invite", "Sent Maya's invite."))
	// triage: every hour, one failure, and a command that waits.
	for at := -9*h + 15*m; at < 0; at += h {
		if at == -5*h+15*m {
			add(at, "triage", say("t"+at.String(), report("The alerts API timed out.", "failed", "Could not read alerts: the API timed out", "")))
			continue
		}
		add(at, "triage", say("t"+at.String(), report("No new alerts.", "ok", "Checked alerts, nothing new", "")))
	}
	add(-11*m, "triage", enginetest.Permission("clear", "req-1", "rm -rf /var/cache/build/*", "pending"))
	// research: the weekly brief.
	add(-6*h, "research", say("brief", report("The brief is ready.", "ok", "Wrote the weekly reliability tooling brief", "",
		link("doc", "https://docs.example.com/brief", "Weekly reliability tooling brief"))))
	// blog: yesterday's plan, and this morning's post.
	add(-15*h, "blog", say("plan", report("The next post is planned.", "ok", "Scheduled the OOMKilled post for 10:00", "")))
	add(-28*m, "blog", say("post", report("The post is up for review.", "ok", postSummary, "",
		link("pr", "https://github.com/example/site/pull/142", "OOMKilled triage"))))
	// standup: blocked on a sign-in, so its deadline is missed.
	add(-36*m, "standup", say("notes", report("I cannot post the notes.", "blocked", "Could not post the team notes", "Sign in to Slack")))
	// social: its work is done, and it waits for a yes.
	add(-6*m, "social", say("draft", "The weekly changelog post is drafted."))
	add(-4*m, "social", enginetest.Choice("publish", "Publish the weekly changelog post to the company page?", "Publish", "Not yet"))
	// muninn: triaged, then a question.
	add(-8*h, "muninn", say("triaged", report("Four issues sorted.", "ok", "Triaged 4 issues", "")))
	add(-33*m, "muninn", enginetest.Choice("merge", "Both report pod restarts after the 1.9 upgrade. Merge them?", "Merge", "Keep both"))
	// reliability: at work for three hours.
	add(-3*h, "reliability", enginetest.Prompt("go", "Find out why the nightly load test got slower."))
	add(-2*m, "reliability", say("step", "Comparing the last two weeks of traces."))
	return out
}

// demoView is that night as Semper holds it at its end, 09:05 on a Wednesday
// in Jerusalem, read at once; two deadlines, blog's daily post (met this
// morning) and standup's team notes (missed at 09:00); and a saved group.
func demoView(t *testing.T) View {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "semper.db"), store.Options{NormalizeVersion: engine.NormalizerVersion})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	clock := new(time.Time)
	w := engine.NewWriter(engine.WriterOptions{Store: engine.NewSQLStore(db.Writer()), Now: func() time.Time { return *clock }})
	wctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { w.Run(wctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	start := now.UTC()
	var bots []provider.Bot
	for _, name := range []string{"muninn", "inbox", "triage", "research", "blog", "standup", "social", "reliability"} {
		bots = append(bots, provider.Bot{ID: name, Name: name, Raw: json.RawMessage(`{}`)})
	}
	*clock = start.Add(-16 * time.Hour)
	must(t, w.RecordRoster(ctx, nightProvider, bots))
	for _, d := range []struct{ bot, id, name, cron string }{
		{"blog", "blog-daily", "Daily post", "0 10 * * *"},
		{"standup", "team-notes", "Team notes", "50 8 * * *"},
	} {
		must(t, w.RecordDuty(ctx, nightProvider, d.bot, engine.CommandInput{Kind: engine.CommandDutyUpsert, Duty: &engine.DutyCommand{
			ID: d.id, Name: d.name, Schedule: d.cron, TimeZone: "Asia/Jerusalem", GraceMs: 10 * 60_000, LookbackMs: 12 * 3_600_000, Expect: "receipt_ok"}}))
	}
	if _, err := w.RecordGroup(ctx, engine.CommandInput{Kind: engine.CommandGroupSave, Group: &engine.GroupCommand{ID: "grp_launch", Name: "Launch team",
		Members: []string{string(nightProvider) + ":blog", string(nightProvider) + ":social", string(nightProvider) + ":research"}}}, ""); err != nil {
		t.Fatal(err)
	}

	*clock = start
	script := night()
	sort.SliceStable(script, func(i, j int) bool { return script[i].at < script[j].at })
	byBot := map[string][]provider.RawEntry{}
	for i, s := range script {
		byBot[s.bot] = append(byBot[s.bot], enginetest.Raw(s.bot, int64(i+1), start.Add(s.at), s.e))
	}
	for _, b := range bots {
		es := byBot[b.ID]
		last := es[len(es)-1]
		must(t, w.RecordPage(ctx, nightProvider, b.ID, provider.Page{Entries: es, Next: provider.Cursor{LastEntryID: last.EntryID, LastSeq: last.Seq}}))
	}
	due := time.Date(2026, 11, 18, 8, 50, 0, 0, jerusalem).UTC()
	must(t, w.RecordClock(ctx, nightProvider, engine.ClockInput{Reason: engine.ClockWindow, DutyID: "team-notes", WindowDue: &due, Due: due.Add(10 * time.Minute)}))
	must(t, w.RecordHealth(ctx, nightProvider, "ok", ""))

	v, err := Load(ctx, db.Reader(), start, jerusalem)
	if err != nil {
		t.Fatal(err)
	}
	v.Providers = []Provider{{ID: nightProvider, Name: "Testbot", Health: "ok", LastRead: start.Add(-40 * time.Second)}}
	return v
}
