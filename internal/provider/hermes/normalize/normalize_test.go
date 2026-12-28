package normalize

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
)

var update = flag.Bool("update", false, "rewrite golden files")

const (
	fixtures = "../../../../testdata/fixtures/hermes/profile.jsonl"
	golden   = "../../../../testdata/golden/hermes-normalize/profile.json"
)

var seen = time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)

// byID normalizes every fixture line and indexes the facts by entry id. An
// id seen twice (the same ask in several states) keeps every version.
func byID(t *testing.T) map[string][]fact.Fact {
	t.Helper()
	out := map[string][]fact.Fact{}
	for _, line := range readLines(t, fixtures) {
		f := Entry(json.RawMessage(line), seen)
		out[f.EntryID] = append(out[f.EntryID], f)
	}
	return out
}

func one(t *testing.T, facts map[string][]fact.Fact, id string) fact.Fact {
	t.Helper()
	fs := facts[id]
	if len(fs) == 0 {
		t.Fatalf("no fact for %s", id)
	}
	return fs[0]
}

func TestMessages(t *testing.T) {
	facts := byID(t)
	for _, tt := range []struct {
		id      string
		kind    fact.Kind
		role    string
		trigger fact.Trigger
		text    string
	}{
		{"m101", fact.UserMessage, fact.RoleUser, fact.TriggerUser, "What is on my calendar today?"},
		{"m102", fact.SystemNote, fact.RoleSystem, "", "Used calendar_list"},
		{"m103", fact.SystemNote, fact.RoleSystem, "", "calendar_list finished"},
		{"m104", fact.BotMessage, fact.RoleBot, "", "You have two meetings: standup at 9 and a 1:1 at 14. Agenda: https://docs.example.com/agenda."},
		{"m110", fact.UserMessage, fact.RoleUser, fact.TriggerSchedule, "Write the daily report."},
		{"m120", fact.UserMessage, fact.RoleUser, fact.TriggerUser, "Clean the build folder and rebuild."},
		{"m121", fact.BotMessage, fact.RoleBot, "", "I will clear ./build first."},
		{"m122", fact.SystemNote, fact.RoleSystem, "", "Blocked: No answer within 5 minutes — the command did not run."},
		{"m123", fact.SystemNote, fact.RoleSystem, "", "Blocked: You denied this command — it did not run."},
		{"m124", fact.SystemNote, fact.RoleSystem, "", "terminal ran after an approval"},
		{"m125", fact.SystemNote, fact.RoleSystem, "", "terminal failed (exit code 1)"},
		{"m126", fact.SystemNote, fact.RoleSystem, "", "Answered: Which environment? Staging"},
		{"m127", fact.BotMessage, fact.RoleBot, "", "Rebuilt on staging. All green."},
		// Seen live (2026-11-15): Hermes stores the prompt of a run started through
		// its API as an internal_notification row. In Semper's own session every
		// user row is a prompt Semper sent.
		{"m128", fact.UserMessage, fact.RoleUser, fact.TriggerUser, "Check the deploy log."},
		{"m130", fact.SystemNote, fact.RoleSystem, "", "System prompt: You are Hermes."},
		{"m131", fact.SystemNote, fact.RoleSystem, "", "Hermes hid this row."},
		{"m132", fact.SystemNote, fact.RoleSystem, "", "The model provider timed out. Try again."},
		{"m133", fact.UserMessage, fact.RoleUser, fact.TriggerUser, "also check the logs"},
		{"m134", fact.UserMessage, fact.RoleUser, fact.TriggerUser, "What is in this screenshot?\n[image]"},
		{"m135", fact.SystemNote, fact.RoleSystem, "", "Background process finished: tests passed."},
		{"m136", fact.KindUnknown, fact.RoleOther, "", ""},
	} {
		f := one(t, facts, tt.id)
		if f.Kind != tt.kind || f.Role != tt.role || f.Trigger != tt.trigger || f.Text != tt.text {
			t.Errorf("%s = %s %s %q %q, want %s %s %q %q", tt.id, f.Kind, f.Role, f.Trigger, f.Text, tt.kind, tt.role, tt.trigger, tt.text)
		}
	}
}

// TestViaSaysWhereAMessageCameFrom: every row keeps its session's source, so
// the thread can say "via Telegram". Semper's own session says
// nothing: those are the person's own messages from Semper.
func TestViaSaysWhereAMessageCameFrom(t *testing.T) {
	facts := byID(t)
	for id, want := range map[string]string{
		"m101": "telegram", "m104": "telegram", "m110": "cron", "m130": "cli", "m133": "cli",
		"m120": "", "m128": "", // Semper's own session
		"ask:" + run + ":a1b2c3d4e5": "",
	} {
		if got := one(t, facts, id).Via; got != want {
			t.Errorf("%s via = %q, want %q", id, got, want)
		}
	}
	// A source is free text: it is sanitized and cut, never trusted.
	long := `{"kind":"message","id":"m9","seq":9,"session":{"id":"s","source":"\u001b[31mmy` + strings.Repeat("x", 80) + `"},"message":{"id":9,"role":"user","content":"hi","timestamp":1794730500}}`
	if got := Entry(json.RawMessage(long), seen).Via; strings.ContainsRune(got, 0x1b) || len([]rune(got)) != 40 {
		t.Errorf("long source = %q", got)
	}
}

func TestTheOwnSessionMarkerDoesNotChangeTheFact(t *testing.T) {
	// The adapter marks rows of its own session with "via" and the product's
	// name. Rows stored before a rename keep the old word (DECISIONS 070), so
	// the fact must not depend on which word it is, only on the marker being
	// there.
	var withVia int
	for _, line := range readLines(t, fixtures) {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatal(err)
		}
		if _, ok := m["via"]; !ok {
			continue
		}
		withVia++
		want := Entry(json.RawMessage(line), seen)
		for _, via := range []any{"orus", "semper"} { // rename:keep
			m["via"] = via
			b, _ := json.Marshal(m)
			got, _ := json.Marshal(Entry(b, seen))
			if w, _ := json.Marshal(want); string(got) != string(w) {
				t.Errorf("%v with via %v:\n got %s\nwant %s", m["id"], via, got, w)
			}
		}
	}
	if withVia == 0 {
		t.Fatal("no fixture row carries via")
	}
}

func TestTimeAndIdentity(t *testing.T) {
	facts := byID(t)
	f := one(t, facts, "m101")
	if f.Seq == nil || *f.Seq != 101 || f.AtSource != fact.AtEntry || !f.At.Equal(time.UnixMilli(1794730500250).UTC()) {
		t.Errorf("m101 = seq %v at %v (%s)", f.Seq, f.At, f.AtSource)
	}
	// A time outside 2000 to 2100 is not trusted: the time Semper saw it is used.
	if f := one(t, facts, "m137"); f.AtSource != fact.AtSeen || !f.At.Equal(seen) {
		t.Errorf("m137 = %v (%s), want the seen time", f.At, f.AtSource)
	}
}

func TestReceiptsAndLinks(t *testing.T) {
	facts := byID(t)
	f := one(t, facts, "m111")
	if f.Receipt == nil || f.Receipt.Summary != "Daily report posted" || f.Text != "Posted the report." {
		t.Errorf("m111 = receipt %+v, text %q", f.Receipt, f.Text)
	}
	if l := one(t, facts, "m104").Links; len(l) != 1 || l[0].URL != "https://docs.example.com/agenda" {
		t.Errorf("m104 links = %v", l)
	}
}

const run = "run_0123456789abcdef0123456789abcdef"

func TestApprovalAsks(t *testing.T) {
	facts := byID(t)
	versions := facts["ask:"+run+":0f1e2d3c4b5a69788796a5b4c3d2e1f0"]
	if len(versions) != 5 {
		t.Fatalf("approval versions = %d", len(versions))
	}
	pending := versions[0]
	a := pending.Ask
	seenAt := time.UnixMilli(1794731405000).UTC()
	if pending.Kind != fact.BotMessage || pending.Role != fact.RoleApproval || pending.AtSource != fact.AtSeen || !pending.At.Equal(seenAt) {
		t.Errorf("pending = %s %s %v %s", pending.Kind, pending.Role, pending.At, pending.AtSource)
	}
	if a == nil || a.Kind != fact.AskPermission || !a.Open || !a.Resolvable || a.RequestID != "0f1e2d3c4b5a69788796a5b4c3d2e1f0" ||
		a.RunID != run || a.Generation == nil || *a.Generation != 3 || a.Title != "Run: rm -rf ./build && npm run build" {
		t.Fatalf("pending ask = %+v", a)
	}
	if a.ExpiresAt == nil || !a.ExpiresAt.Equal(seenAt.Add(300*time.Second)) {
		t.Errorf("expires at = %v, want 300 s after Semper saw it", a.ExpiresAt)
	}
	if !hasDetail(a, "command", "rm -rf ./build && npm run build") || !hasDetail(a, "why", "recursive delete") ||
		!hasDetail(a, "expires", "Hermes denies it if nobody answers within 5 min (its default approvals.timeout).") {
		t.Errorf("details = %+v", a.Details)
	}
	for i, want := range []struct{ status, answer string }{{"approved", "Approved once"}, {"denied", "Denied"}, {"expired", ""}, {"settled", ""}} {
		got := versions[i+1].Ask
		if got.Open || got.Status != want.status || got.Answer != want.answer {
			t.Errorf("%s: open %v status %q answer %q", want.status, got.Open, got.Status, got.Answer)
		}
	}
	// A prompt that offers only once and deny (an edit) is still once or deny.
	edit := one(t, facts, "ask:"+run+":1f1e2d3c4b5a69788796a5b4c3d2e1f0").Ask
	if !edit.Resolvable || !edit.Open {
		t.Errorf("edit approval = %+v", edit)
	}
}

func TestClarifyAsks(t *testing.T) {
	facts := byID(t)
	versions := facts["ask:"+run+":a1b2c3d4e5"]
	if len(versions) != 3 {
		t.Fatalf("clarify versions = %d", len(versions))
	}
	a := versions[0].Ask
	if a.Kind != fact.AskChoice || !a.Open || !a.AllowCustom || a.MultiSelect || a.Title != "Which environment?" ||
		len(a.Options) != 2 || a.Options[0].Value != "Staging" || a.Options[1].Label != "Production" || a.RunID != run {
		t.Fatalf("clarify = %+v", a)
	}
	if a.ExpiresAt == nil || !a.ExpiresAt.Equal(time.UnixMilli(1794731405000).UTC().Add(90*time.Second)) {
		t.Errorf("clarify expires at = %v", a.ExpiresAt)
	}
	if got := versions[1].Ask; got.Open || got.Answer != "Staging" || got.Status != "answered" {
		t.Errorf("answered = %+v", got)
	}
	if got := versions[2].Ask; got.Open || got.Answer != "" || got.Status != "skipped" {
		t.Errorf("skipped = %+v", got)
	}
	if free := one(t, facts, "ask:"+run+":b2c3d4e5f6").Ask; len(free.Options) != 0 || !free.AllowCustom {
		t.Errorf("free question = %+v", free)
	}
}

func TestUnknownIsKeptNotDropped(t *testing.T) {
	facts := byID(t)
	for _, id := range []string{"x1", "ask:broken"} {
		f := one(t, facts, id)
		if id == "x1" && (f.Kind != fact.KindUnknown || f.Role != fact.RoleOther) {
			t.Errorf("%s = %s %s", id, f.Kind, f.Role)
		}
		if id == "ask:broken" && (f.Ask == nil || f.Ask.Resolvable) {
			t.Errorf("a prompt without its ids must not be answerable: %+v", f.Ask)
		}
	}
	for _, raw := range []string{``, `null`, `[]`, `{"kind":"message"}`, `{"kind":"message","message":{"role":42}}`} {
		f := Entry(json.RawMessage(raw), seen)
		if f.Role == "" || (f.AtSource != fact.AtEntry && f.AtSource != fact.AtSeen) {
			t.Errorf("%q = %+v", raw, f)
		}
	}
}

func hasDetail(a *fact.Ask, key, value string) bool {
	for _, d := range a.Details {
		if d.Key == key && d.Value == value {
			return true
		}
	}
	return false
}

// TestGolden runs every fixture through Entry and compares the facts with
// testdata/golden/hermes-normalize. After an intended change, run with
// -update and read the diff.
func TestGolden(t *testing.T) {
	var out bytes.Buffer
	for _, line := range readLines(t, fixtures) {
		b, err := json.MarshalIndent(Entry(json.RawMessage(line), seen), "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		out.Write(b)
		out.WriteByte('\n')
	}
	if *update {
		if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, out.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden (run with -update to create it): %v", err)
	}
	if !bytes.Equal(out.Bytes(), want) {
		t.Errorf("facts differ from %s; run with -update and read the diff", golden)
	}
}

func FuzzEntry(f *testing.F) {
	data, _ := os.ReadFile(fixtures)
	for _, line := range bytes.Split(data, []byte("\n")) {
		if len(line) > 0 {
			f.Add(line)
		}
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		fa := Entry(json.RawMessage(raw), seen) // must never panic
		if fa.Role == "" {
			t.Errorf("empty role for %q", raw)
		}
		if _, err := json.Marshal(fa); err != nil {
			t.Errorf("fact does not encode: %v", err)
		}
	})
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// TestASetTimeoutSaysSo: a timeout the person told Semper is the deadline, and
// the detail says it is theirs, not Hermes's default.
func TestASetTimeoutSaysSo(t *testing.T) {
	a := one(t, byID(t), "ask:"+run+":2f1e2d3c4b5a69788796a5b4c3d2e1f0").Ask
	if a.ExpiresAt == nil || !a.ExpiresAt.Equal(time.UnixMilli(1794731405000).UTC().Add(10*time.Minute)) {
		t.Errorf("expires at = %v, want 10 min after Semper saw it", a.ExpiresAt)
	}
	if !hasDetail(a, "expires", "Hermes denies it if nobody answers within 10 min (approvals.timeout, as you told Semper).") {
		t.Errorf("details = %+v", a.Details)
	}
}

// TestRunEnds: how a run Semper started ended, when it did not complete
// (HERMES_API 2.3). Only the run.failed event carries Hermes's reason; a run
// whose end Semper learned from a read says it does not know why. Each note
// ends the turn, at Hermes's time when the event gave one.
func TestRunEnds(t *testing.T) {
	facts := byID(t)
	for _, tt := range []struct {
		id, text string
		at       string
	}{
		{"end:run_0123456789abcdef0123456789abcdef", "Run failed: The model provider timed out after 3 retries.", fact.AtEntry},
		{"end:run_1123456789abcdef0123456789abcdef", "Run failed. Semper lost its live view of this run, so it does not know why.", fact.AtSeen},
		{"end:run_2123456789abcdef0123456789abcdef", "Run failed. Semper was not following it live, so it does not know why.", fact.AtSeen},
		{"end:run_3123456789abcdef0123456789abcdef", "Run stopped in Hermes.", fact.AtEntry},
		{"end:run_4123456789abcdef0123456789abcdef", "Run interrupted: Gateway shutdown interrupted the run.", fact.AtEntry},
		{"end:run_5123456789abcdef0123456789abcdef", "Run failed: iteration budget.", fact.AtEntry},
		{"end:run_6123456789abcdef0123456789abcdef", "Run ended in Hermes: exploded.", fact.AtSeen},
	} {
		f := one(t, facts, tt.id)
		if f.Kind != fact.SystemNote || f.Role != fact.RoleSystem || f.Text != tt.text || !f.TurnEnded || f.AtSource != tt.at || f.Via != "" {
			t.Errorf("%s = %s %s %q turn ended %v at %s via %q, want a note %q at %s", tt.id, f.Kind, f.Role, f.Text, f.TurnEnded, f.AtSource, f.Via, tt.text, tt.at)
		}
	}
	// Hermes says "interrupted" only when it shut down or restarted under the
	// run, never when a person stopped it: that is "cancelled" (DECISIONS 378).
	for id, why := range map[string]string{
		"end:run_0123456789abcdef0123456789abcdef": "The model provider timed out after 3 retries",
		"end:run_3123456789abcdef0123456789abcdef": "-",
		"end:run_4123456789abcdef0123456789abcdef": "Gateway shutdown interrupted the run",
		"end:run_6123456789abcdef0123456789abcdef": "-",
	} {
		if f := one(t, facts, id); f.TurnFailed != (why != "-") || f.TurnFailed && f.FailedWhy != why {
			t.Errorf("%s: failed = %v %q, want %q", id, f.TurnFailed, f.FailedWhy, why)
		}
	}
	if f := one(t, facts, "end:run_0123456789abcdef0123456789abcdef"); !f.At.Equal(time.UnixMilli(1794731409500).UTC()) {
		t.Errorf("at = %v, want the event's time", f.At)
	}
	if f := one(t, facts, "end:run_1123456789abcdef0123456789abcdef"); !f.At.Equal(time.UnixMilli(1794731410000).UTC()) {
		t.Errorf("at = %v, want when Semper learned of it", f.At)
	}
}

// TestToolSteps: an assistant row's tool calls and each tool row are steps,
// paired by the call's id, with what the call touched (DECISIONS 215). A
// row with words stays a message and keeps its steps too.
func TestToolSteps(t *testing.T) {
	facts := byID(t)
	for _, tt := range []struct {
		id   string
		want []fact.ToolStep
	}{
		{"m102", []fact.ToolStep{{Tool: "calendar_list", CallID: "call_1"}}},
		{"m103", []fact.ToolStep{{Tool: "calendar_list", CallID: "call_1", Result: true}}},
		{"m121", []fact.ToolStep{{Tool: "terminal", Target: "rm -rf ./build && npm run build", CallID: "call_9"}}},
		{"m122", []fact.ToolStep{{Tool: "terminal", CallID: "call_9", Result: true, Failed: true}}},  // blocked
		{"m124", []fact.ToolStep{{Tool: "terminal", CallID: "call_11", Result: true}}},               // ran after an approval
		{"m125", []fact.ToolStep{{Tool: "terminal", CallID: "call_12", Result: true, Failed: true}}}, // exit code 1
		{"m126", []fact.ToolStep{{Tool: "clarify", CallID: "call_13", Result: true}}},
		{"m101", nil},
		{"m104", nil},
	} {
		if got := one(t, facts, tt.id).ToolSteps; !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: steps = %+v, want %+v", tt.id, got, tt.want)
		}
	}
	if f := one(t, facts, "m121"); f.Kind != fact.BotMessage {
		t.Errorf("m121 is %s: a row with words stays a message", f.Kind)
	}
	if Version < 7 {
		t.Errorf("Version = %d: steps need a replay", Version)
	}
}

// TestAScheduledJobSaysItsNameAndHowItEnded: a job's session is titled with
// the job's name, a turn Hermes could not run is marked, and a job with
// nothing to say answers with a token Hermes never delivers.
func TestAScheduledJobSaysItsNameAndHowItEnded(t *testing.T) {
	row := func(title, msg string) fact.Fact {
		return Entry(json.RawMessage(`{"kind":"message","id":"m1","seq":1,"session":{"id":"s","source":"cron","title":`+strconv.Quote(title)+`},"message":`+msg+`}`), seen)
	}
	const title = "Call Analysis · Dec 24 09:12"
	for _, tt := range []struct {
		name, title, msg string
		text, routine    string
		ended, failed    bool
	}{
		{"the prompt", title, `{"role":"user","content":"Read the calls."}`, "Read the calls.", "Call Analysis", false, false},
		{"a report", title, `{"role":"assistant","content":"Two calls.","finish_reason":"stop"}`, "Two calls.", "Call Analysis", true, false},
		{"nothing new", title, `{"role":"assistant","content":" [SILENT] ","finish_reason":"stop"}`, "Nothing new to report.", "Call Analysis", true, false},
		{"a failed turn", title, `{"role":"assistant","content":"Your request was not processed.","display_kind":"failed_turn"}`, "Your request was not processed.", "Call Analysis", true, true},
		{"it says a part failed", title, `{"role":"assistant","content":"[CRON_FAILURE]\nThe sync did not finish.","finish_reason":"stop"}`, "The sync did not finish.", "Call Analysis", true, true},
		{"a name with a dot", "Sales · North · Dec 24 09:12", `{"role":"user","content":"Go."}`, "Go.", "Sales · North", false, false},
		{"a title of its own", "Weekly numbers", `{"role":"user","content":"Go."}`, "Go.", "Weekly numbers", false, false},
		{"no title yet", "", `{"role":"user","content":"Go."}`, "Go.", "", false, false},
	} {
		f := row(tt.title, tt.msg)
		if f.Text != tt.text || f.Routine != tt.routine || f.TurnEnded != tt.ended || f.TurnFailed != tt.failed {
			t.Errorf("%s = text %q, routine %q, ended %v, failed %v; want %q, %q, %v, %v", tt.name, f.Text, f.Routine, f.TurnEnded, f.TurnFailed,
				tt.text, tt.routine, tt.ended, tt.failed)
		}
	}
	// A person's own chat is no job, whatever its title, and may say [SILENT].
	f := Entry(json.RawMessage(`{"kind":"message","id":"m1","session":{"id":"s","source":"telegram","title":"Trip · Dec 24 09:12"},"message":{"role":"assistant","content":"[SILENT]","finish_reason":"stop"}}`), seen)
	if f.Routine != "" || f.Text != "[SILENT]" {
		t.Errorf("a chat = routine %q, text %q", f.Routine, f.Text)
	}
}
