package normalize

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
)

var update = flag.Bool("update", false, "rewrite golden files")

const (
	fixtures = "../../../../testdata/fixtures/claude/agent.jsonl"
	golden   = "../../../../testdata/golden/claude-normalize/agent.json"
)

var seen = time.Date(2026, 11, 15, 9, 30, 0, 0, time.UTC)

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

func TestEvents(t *testing.T) {
	facts := byID(t)
	for _, tt := range []struct {
		id      string
		kind    fact.Kind
		role    string
		trigger fact.Trigger
		text    string
	}{
		{"sesn_01chat:sevt_101", fact.UserMessage, fact.RoleUser, fact.TriggerUser, "Where is my order #1234?"},
		{"sesn_01chat:sevt_102", fact.SystemNote, fact.RoleSystem, "", "Used web_fetch. Allowed by this agent's rule in Claude."},
		{"sesn_01chat:sevt_103", fact.SystemNote, fact.RoleSystem, "", "web_fetch finished"},
		{"sesn_01chat:sevt_104", fact.BotMessage, fact.RoleBot, "", "It shipped yesterday. Tracking: https://track.example.com/1234."},
		{"sesn_01cron:sevt_110", fact.UserMessage, fact.RoleUser, fact.TriggerSchedule, "Compile yesterday's orders into report.md."},
		{"sesn_01cron:sevt_111", fact.BotMessage, fact.RoleBot, "", "Wrote report.md."},
		{"sesn_01semper:sevt_120", fact.UserMessage, fact.RoleUser, fact.TriggerUser, "Clean the build folder and rebuild."},
		{"sesn_01semper:sevt_122", fact.SystemNote, fact.RoleSystem, "", "Allowed bash once"},
		{"sesn_01semper:sevt_123", fact.SystemNote, fact.RoleSystem, "", "bash failed"},
		{"sesn_01semper:sevt_124", fact.SystemNote, fact.RoleSystem, "", "Denied bash: Not on main"},
		{"sesn_01semper:sevt_126", fact.SystemNote, fact.RoleSystem, "", "Claude's auto mode blocked bash as high risk. It did not run."},
		{"sesn_01semper:sevt_127", fact.SystemNote, fact.RoleSystem, "", "Used read. Approved by Claude's auto mode."},
		{"sesn_01semper:sevt_128", fact.SystemNote, fact.RoleSystem, "", "Claude did not run write: the tool is not turned on for this agent."},
		{"sesn_01semper:sevt_129", fact.SystemNote, fact.RoleSystem, "", "Waits for the app that runs the custom tool lookup_customer."},
		{"sesn_01semper:sevt_130", fact.SystemNote, fact.RoleSystem, "", "The app answered lookup_customer."},
		{"sesn_01semper:sevt_131", fact.SystemNote, fact.RoleSystem, "", "Stopped."},
		{"sesn_01semper:sevt_132", fact.SystemNote, fact.RoleSystem, "", "Stopped after its retries ran out."},
		{"sesn_01semper:sevt_133", fact.SystemNote, fact.RoleSystem, "", "Stopped: this session reached its budget. Raise it in Claude to go on."},
		{"sesn_01semper:sevt_134", fact.SystemNote, fact.RoleSystem, "", "Error: The model is overloaded. Retrying."},
		{"sesn_01semper:sevt_135", fact.SystemNote, fact.RoleSystem, "", "The session ended."},
		{"sesn_01semper:sevt_136", fact.UserMessage, fact.RoleUser, fact.TriggerUser, "What is in this?\n[redacted]"},
		{"sesn_01semper:sevt_137", fact.SystemNote, fact.RoleSystem, "", "System message: The user's timezone is Asia/Jerusalem."},
		{"sesn_01semper:sevt_138", fact.UserMessage, fact.RoleUser, fact.TriggerUser, "Outcome: Build a DCF model in model.xlsx"},
		{"sesn_01semper:sevt_139", fact.BotMessage, fact.RoleBot, "", "Colors: red and \n[redacted]"},
		{"sesn_01semper:sevt_140", fact.KindUnknown, fact.RoleOther, "", ""},
		{"sesn_01semper:sevt_142", fact.SystemNote, fact.RoleSystem, "", "Claude wrote an empty reply."},
		{"sesn_01semper:sevt_163", fact.SystemNote, fact.RoleSystem, "", "Error: Your credit balance is too low."},
		{"sesn_01semper:sevt_164", fact.SystemNote, fact.RoleSystem, "", "Error: something went wrong in the session."},
		{"sesn_01semper:sevt_165", fact.SystemNote, fact.RoleSystem, "", "Claude refused this: This request may help someone attack a system."},
		{"sesn_01semper:sevt_166", fact.SystemNote, fact.RoleSystem, "", "Claude refused this and did not say why."},
		{"sesn_01semper:sevt_167", fact.SystemNote, fact.RoleSystem, "", "Stopped: something new."},
		{"x1", fact.KindUnknown, fact.RoleOther, "", ""},
	} {
		f := one(t, facts, tt.id)
		if f.Kind != tt.kind || f.Role != tt.role || f.Trigger != tt.trigger || f.Text != tt.text {
			t.Errorf("%s = %s %s %q %q, want %s %s %q %q", tt.id, f.Kind, f.Role, f.Trigger, f.Text, tt.kind, tt.role, tt.trigger, tt.text)
		}
	}
}

// TestHowATurnEnds: Claude ends the interrupted turn once it applied a
// user.interrupt (Docs, session event stream), so the run closes when the
// interrupt is read, not after 10 min of quiet (DECISIONS 096, 102): the
// person stopped it, so it did not fail. A turn that ended without doing the
// work failed, with the reason Claude gives (DECISIONS 378): its errors ran
// out of retries or ended the session, the answer was refused, the budget was
// reached. Nothing else says a turn ended: an error Claude tries again goes
// on, and a session also ends when somebody archives it.
func TestHowATurnEnds(t *testing.T) {
	facts := byID(t)
	failed := map[string]string{
		"sesn_01semper:sevt_132": "Stopped after its retries ran out",
		"sesn_01semper:sevt_133": "This session reached its budget. Raise it in Claude to go on",
		"sesn_01semper:sevt_163": "Your credit balance is too low",
		"sesn_01semper:sevt_164": "Something went wrong in the session",
		"sesn_01semper:sevt_165": "Claude refused this: This request may help someone attack a system",
		"sesn_01semper:sevt_166": "Claude refused this and did not say why",
	}
	for id, fs := range facts {
		f, why := fs[0], failed[id]
		if want := why != "" || id == "sesn_01semper:sevt_131"; f.TurnEnded != want {
			t.Errorf("%s: turn ended = %v, want %v", id, f.TurnEnded, want)
		}
		if f.TurnFailed != (why != "") || f.FailedWhy != why {
			t.Errorf("%s: failed = %v %q, want %q", id, f.TurnFailed, f.FailedWhy, why)
		}
	}
	if Version < 7 {
		t.Errorf("Version = %d: a failed turn needs a replay", Version)
	}
}

// TestADeploymentsSessionNamesItsRoutine: every entry of a session a
// scheduled deployment made says which, so its run carries the routine's name.
func TestADeploymentsSessionNamesItsRoutine(t *testing.T) {
	facts := byID(t)
	for id, want := range map[string]string{"sesn_01cron:sevt_110": "depl_01daily", "sesn_01cron:sevt_111": "depl_01daily", "sesn_01chat:sevt_101": ""} {
		if got := one(t, facts, id).RoutineID; got != want {
			t.Errorf("%s: routine = %q, want %q", id, got, want)
		}
	}
}

func TestTimeAndIdentity(t *testing.T) {
	facts := byID(t)
	f := one(t, facts, "sesn_01chat:sevt_101")
	if f.Seq == nil || *f.Seq != 1794730500250 || f.AtSource != fact.AtEntry || !f.At.Equal(time.UnixMilli(1794730500250).UTC()) {
		t.Errorf("sevt_101 = seq %v at %v (%s)", f.Seq, f.At, f.AtSource)
	}
	// A time outside 2000 to 2100, or none, is not trusted: the time Semper saw it.
	for _, id := range []string{"sesn_01semper:sevt_141", "sesn_01semper:sevt_142"} {
		if f := one(t, facts, id); f.AtSource != fact.AtSeen || !f.At.Equal(seen) {
			t.Errorf("%s = %v (%s), want the seen time", id, f.At, f.AtSource)
		}
	}
}

func TestReceiptsAndLinks(t *testing.T) {
	facts := byID(t)
	if f := one(t, facts, "sesn_01cron:sevt_111"); f.Receipt == nil || f.Receipt.Summary != "Daily report written" {
		t.Errorf("receipt = %+v", f.Receipt)
	}
	if l := one(t, facts, "sesn_01chat:sevt_104").Links; len(l) != 1 || l[0].URL != "https://track.example.com/1234" {
		t.Errorf("links = %v", l)
	}
}

// TestApprovals: a tool call that waits under always_ask (or auto with no
// determination) is a permission ask Semper answers with allow or deny for that
// one call. It names the session and the event an answer must quote.
func TestApprovals(t *testing.T) {
	facts := byID(t)
	versions := facts["sesn_01semper:sevt_121"]
	if len(versions) != 4 {
		t.Fatalf("versions = %d", len(versions))
	}
	pending := versions[0]
	a := pending.Ask
	if pending.Kind != fact.BotMessage || pending.Role != fact.RoleApproval || pending.AtSource != fact.AtEntry {
		t.Errorf("pending = %s %s %s", pending.Kind, pending.Role, pending.AtSource)
	}
	if a == nil || a.Kind != fact.AskPermission || !a.Open || !a.Resolvable || a.RunID != "sesn_01semper" || a.RequestID != "sevt_121" ||
		a.Title != "Run: rm -rf ./build && npm run build" || a.ExpiresAt != nil || pending.Text != a.Title {
		t.Fatalf("pending ask = %+v", a)
	}
	if !hasDetail(a, "tool", "bash") || !hasDetail(a, "command", "rm -rf ./build && npm run build") {
		t.Errorf("details = %+v", a.Details)
	}
	for i, want := range []struct{ status, answer string }{{"approved", "Allowed once"}, {"denied", "Denied"}, {"ended", ""}} {
		got := versions[i+1].Ask
		if got.Open || got.Resolvable || got.Status != want.status || got.Answer != want.answer {
			t.Errorf("%s: %+v", want.status, got)
		}
	}
	mcp := one(t, facts, "sesn_01semper:sevt_125").Ask
	if mcp == nil || !mcp.Open || !mcp.Resolvable || mcp.Title != "Use linear: create_issue" || !hasDetail(mcp, "why", "Claude's auto mode could not decide, so it asks you.") {
		t.Errorf("mcp ask = %+v", mcp)
	}
	if !hasDetail(mcp, "input", `{"title":"Build is red"}`) {
		t.Errorf("mcp details = %+v", mcp.Details)
	}
}

func TestUnknownIsKeptNotDropped(t *testing.T) {
	facts := byID(t)
	if a := one(t, facts, "broken").Ask; a == nil || a.Resolvable {
		t.Errorf("an ask without its ids must not be answerable: %+v", a)
	}
	for _, raw := range []string{``, `null`, `[]`, `{"kind":"event"}`, `{"kind":"event","event":{"type":42}}`, `{"kind":"event","event":{"type":"agent.message","content":"x"}}`} {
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
// testdata/golden/claude-normalize. After an intended change, run with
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

// TestAUserMessagesFilesAreItsAttachments: images and documents are the
// message's attachments, by the SHA-256 the adapter kept in place of their
// bytes (DECISIONS 135), not words in its text.
func TestAUserMessagesFilesAreItsAttachments(t *testing.T) {
	facts := byID(t)
	got := one(t, facts, "sesn_01semper:sevt_136").Attachments
	want := []fact.Attachment{{MIME: "image"}, {ID: "2d711642b726b04401627ca9fbac32f5c8530fb1903cc4db02258717921a4881", Name: "notes.txt", MIME: "text/plain", Size: 1}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("sevt_136 attachments = %+v, want %+v", got, want)
	}
	f := one(t, facts, "sesn_01semper:sevt_143")
	want = []fact.Attachment{{ID: "9f2c0a5b7d3e4f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8", MIME: "image/png", Size: 48213},
		{ID: "", Name: "Q3 plan.pdf", MIME: "application/pdf"}}
	if f.Text != "Why does this fail?" || !reflect.DeepEqual(f.Attachments, want) {
		t.Errorf("sevt_143 = %q %+v, want %+v", f.Text, f.Attachments, want)
	}
	if Version < 3 {
		t.Errorf("Version = %d: attachments need a replay", Version)
	}
}

// TestToolSteps: a tool call that ran and its result carry a step each,
// paired by the call's event id, with what the call touched (DECISIONS 215).
// A call that waits for a person is an ask, never a step.
func TestToolSteps(t *testing.T) {
	facts := byID(t)
	for _, tt := range []struct {
		id   string
		want []fact.ToolStep
	}{
		{"sesn_01chat:sevt_102", []fact.ToolStep{{Tool: "web_fetch", Target: "https://shop.example.com/orders/1234", CallID: "sevt_102"}}},
		{"sesn_01chat:sevt_103", []fact.ToolStep{{Tool: "web_fetch", CallID: "sevt_102", Result: true}}},
		{"sesn_01semper:sevt_123", []fact.ToolStep{{Tool: "bash", CallID: "sevt_121", Result: true, Failed: true}}},
		{"sesn_01semper:sevt_127", []fact.ToolStep{{Tool: "read", Target: "/workspace/README.md", CallID: "sevt_127"}}},
		{"sesn_01semper:sevt_129", []fact.ToolStep{{Tool: "lookup_customer", CallID: "sevt_129"}}},
		{"sesn_01semper:sevt_130", []fact.ToolStep{{Tool: "lookup_customer", CallID: "sevt_129", Result: true}}},
		{"sesn_01semper:sevt_144", []fact.ToolStep{{Tool: "linear: get_issue", Target: "build is red", CallID: "sevt_144"}}},
		{"sesn_01semper:sevt_145", []fact.ToolStep{{Tool: "linear: get_issue", CallID: "sevt_144", Result: true, Failed: true}}},
		{"sesn_01semper:sevt_121", nil}, // an ask
		{"sesn_01semper:sevt_126", nil}, // blocked: it never ran
		{"sesn_01chat:sevt_104", nil},
	} {
		if got := one(t, facts, tt.id).ToolSteps; !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: steps = %+v, want %+v", tt.id, got, tt.want)
		}
	}
	if Version < 6 {
		t.Errorf("Version = %d: steps need a replay", Version)
	}
}

// TestModelUsage: span.model_request_end says what one model request used.
// It is a usage report, no message (DECISIONS 217).
func TestModelUsage(t *testing.T) {
	facts := byID(t)
	f := one(t, facts, "sesn_01chat:sevt_105")
	want := fact.Tokens{Input: 3571, Output: 727, CacheRead: 6656, CacheWrite: 12}
	if f.Kind != fact.UsageReport || f.Tokens == nil || *f.Tokens != want || f.Text != "" {
		t.Errorf("sevt_105 = %s %+v %q, want a usage report of %+v", f.Kind, f.Tokens, f.Text, want)
	}
	if !f.At.Equal(time.Date(2026, 11, 15, 8, 15, 3, 300_000_000, time.UTC)) {
		t.Errorf("sevt_105 at %v", f.At)
	}
	// A span with no usage says nothing: a report of nothing, still not a message.
	if f := one(t, facts, "sesn_01chat:sevt_106"); f.Kind != fact.UsageReport || f.Tokens != nil {
		t.Errorf("sevt_106 = %s %+v, want an empty usage report", f.Kind, f.Tokens)
	}
}
