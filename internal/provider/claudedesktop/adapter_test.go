package claudedesktop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/claudedesktop/normalize"
	"github.com/dalton-hq/semper/internal/provider/providertest"
)

var now = time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)

// home is a fake Claude folder in a temp dir.
type home struct {
	t   *testing.T
	dir string
}

func newHome(t *testing.T) *home { return &home{t: t, dir: t.TempDir()} }

func (h *home) write(rel, content string, mod time.Time) {
	h.t.Helper()
	p := filepath.Join(h.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		h.t.Fatal(err)
	}
	if err := os.Chtimes(p, mod, mod); err != nil {
		h.t.Fatal(err)
	}
}

func (h *home) task(name, description, prompt string) {
	h.write("scheduled-tasks/"+name+"/SKILL.md", "---\nname: "+name+"\ndescription: "+description+"\n---\n\n"+prompt+"\n", now.Add(-48*time.Hour))
}

// session writes a session whose first message is first, at `at`, with a reply.
func (h *home) session(project, id, first string, at time.Time) {
	ts := func(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
	h.write("projects/"+project+"/"+id+".jsonl", string(lines(
		fmt.Sprintf(`{"type":"user","uuid":"%s-u1","sessionId":"%s","timestamp":"%s","message":{"role":"user","content":%q}}`, id, id, ts(at), first),
		fmt.Sprintf(`{"type":"assistant","uuid":"%s-a1","sessionId":"%s","timestamp":"%s","message":{"role":"assistant","content":[{"type":"text","text":"Done with %s."}]}}`, id, id, ts(at.Add(time.Minute)), id),
	)), at.Add(time.Minute))
}

func (h *home) adapter() *Adapter {
	return New(Options{FS: os.DirFS(h.dir), Dir: h.dir, Now: func() time.Time { return now }})
}

func seeded(t *testing.T) *home {
	h := newHome(t)
	h.task("daily-review", "Review yesterday's commits", "Look at every commit merged since yesterday and list what needs a second look.")
	h.task("dep-audit", "Check dependencies", "Run npm audit.")
	h.session("-Users-me-app", "s-prompt", "Look at every commit merged since yesterday and list what needs a second look.", now.Add(-26*time.Hour))
	h.session("-Users-me-app", "s-path", "Run the task in ~/.claude/scheduled-tasks/daily-review/SKILL.md", now.Add(-2*time.Hour))
	h.session("-Users-me-lib", "s-command", "<command-name>/dep-audit</command-name>", now.Add(-3*time.Hour))
	h.session("-Users-me-lib", "s-mine", "Help me rename this function.", now.Add(-time.Hour))
	h.session("-Users-me-app", "s-old", "Run npm audit.", now.Add(-40*24*time.Hour))
	h.write("projects/-Users-me-app/notes.txt", "not a session", now)
	h.write("scheduled-tasks/../escape/SKILL.md", "---\nname: escape\n---\nNo.", now)
	return h
}

func bots(t *testing.T, a *Adapter) map[string]provider.Bot {
	t.Helper()
	bs, err := a.ListBots(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]provider.Bot{}
	for _, b := range bs {
		out[b.ID] = b
	}
	return out
}

// TestTasksAreAgentsWithTheirInferredRuns: each task is an agent whose
// routine is itself; its runs are the sessions whose first message matched
// it, newest first, all marked inferred. Other sessions are not its runs.
func TestTasksAreAgentsWithTheirInferredRuns(t *testing.T) {
	bs := bots(t, seeded(t).adapter())
	if len(bs) != 2 {
		t.Fatalf("bots = %v", bs)
	}
	review := bs["daily-review"]
	if review.Name != "daily-review" || review.Title != Title || review.Description != "Review yesterday's commits" || len(review.Raw) == 0 {
		t.Errorf("bot = %+v", review)
	}
	r := review.Routines[0]
	if r.ID != "daily-review" || r.State != provider.RoutineUnknown || r.ScheduleNote != "Set in Claude Desktop" || r.CannotStart != CannotStart ||
		len(r.Actions) != 0 || r.OpenURL != HelpURL || !strings.HasPrefix(r.Prompt, "Look at every commit") {
		t.Errorf("routine = %+v", r)
	}
	if len(r.Runs) != 2 || r.Runs[0].SessionID != "s-path" || r.Runs[1].SessionID != "s-prompt" {
		t.Fatalf("runs = %+v", r.Runs)
	}
	for _, run := range r.Runs {
		if !run.Inferred || run.State != provider.RunSeen {
			t.Errorf("run = %+v", run)
		}
	}
	if got := bs["dep-audit"].Routines[0].Runs; len(got) != 1 || got[0].SessionID != "s-command" {
		t.Errorf("dep-audit runs = %+v (the 40-day-old session is past the window)", got)
	}
}

// TestFetchReadsOnlyTheTasksSessions: the thread holds the matched sessions'
// lines, the first message as the scheduled prompt, and nothing of the
// person's other sessions.
func TestFetchReadsOnlyTheTasksSessions(t *testing.T) {
	a := seeded(t).adapter()
	page, err := a.Fetch(context.Background(), "daily-review", provider.Cursor{}, provider.FetchOptions{Since: now.Add(-7 * 24 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range page.Entries {
		f := normalize.Entry(e.JSON, now)
		got = append(got, string(f.Role)+":"+f.Text)
		if strings.Contains(string(e.JSON), "rename this function") {
			t.Errorf("another session leaked into the thread: %s", e.JSON)
		}
	}
	want := []string{
		"user:Look at every commit merged since yesterday and list what needs a second look.", "bot:Done with s-prompt.",
		"user:Run the task in ~/.claude/scheduled-tasks/daily-review/SKILL.md", "bot:Done with s-path.",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("thread = %v\nwant     %v", got, want)
	}
	first := normalize.Entry(page.Entries[0].JSON, now)
	if first.Trigger != "schedule" {
		t.Errorf("the first message's trigger = %q, want schedule", first.Trigger)
	}
}

// tree is every file under dir with its content hash, size, mode and time.
func tree(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		line := fmt.Sprintf("%s %v %d %d", p, info.Mode(), info.Size(), info.ModTime().UnixNano())
		if !d.IsDir() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(b)
			line += " " + hex.EncodeToString(sum[:])
		}
		out = append(out, line)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

// TestSecurityNeverWritesIntoClaudesFolder: reading leaves every file and
// folder as it was, and works on a folder Semper cannot write to.
func TestSecurityNeverWritesIntoClaudesFolder(t *testing.T) {
	h := seeded(t)
	before := tree(t, h.dir)
	err := filepath.WalkDir(h.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.Chmod(p, 0o555)
		}
		return os.Chmod(p, 0o444)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		filepath.WalkDir(h.dir, func(p string, d fs.DirEntry, err error) error {
			if err == nil {
				os.Chmod(p, 0o755)
			}
			return nil
		})
	})
	readOnly := tree(t, h.dir)
	a := h.adapter()
	ctx := context.Background()
	if err := a.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := a.ListBots(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Fetch(ctx, "daily-review", provider.Cursor{}, provider.FetchOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if after := tree(t, h.dir); after != readOnly {
		t.Errorf("Claude's folder changed:\nbefore %s\nafter  %s", readOnly, after)
	}
	if before == "" {
		t.Error("empty tree")
	}
}

// TestSemperCannotStartALocalTask: a send is refused in words, and nothing is
// offered that would need one.
func TestSemperCannotStartALocalTask(t *testing.T) {
	a := seeded(t).adapter()
	d, err := a.Send(context.Background(), provider.SendRequest{BotID: "daily-review", Text: "go", Nonce: "n1"})
	if d != provider.DeliveryRejected || !errors.Is(err, errCannotSend) || !strings.Contains(err.Error(), "only Claude Desktop can start a local task") {
		t.Errorf("send = %v, %v", d, err)
	}
	if c := a.Capabilities(); c.Send || c.Approvals || c.Routines || !c.ListBots || !c.ReadHistory {
		t.Errorf("capabilities = %+v", c)
	}
}

// TestAnEmptyFolderHasNoTasks: no scheduled-tasks or projects folder is no
// agents, not an error; a folder that is gone cannot connect.
func TestAnEmptyFolderHasNoTasks(t *testing.T) {
	h := newHome(t)
	a := h.adapter()
	if bs := bots(t, a); len(bs) != 0 {
		t.Errorf("bots = %v", bs)
	}
	gone := New(Options{FS: os.DirFS(filepath.Join(h.dir, "nope")), Dir: filepath.Join(h.dir, "nope")})
	if err := gone.Connect(context.Background()); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("connect to a missing folder = %v", err)
	}
}

// ---------- the provider contract ----------

// failFS fails the next call with a scripted error, like a network provider's
// FailNext.
type failFS struct {
	fs.FS
	next *error
}

func (f failFS) Open(name string) (fs.File, error) {
	if *f.next != nil {
		err := *f.next
		*f.next = nil
		return nil, err
	}
	return f.FS.Open(name)
}

type harness struct {
	t     *testing.T
	h     *home
	a     *Adapter
	next  error
	n     map[string]int
	clock time.Time
}

func newHarness(t *testing.T) providertest.Harness {
	h := &harness{t: t, h: newHome(t), n: map[string]int{}, clock: now.Add(-24 * time.Hour)}
	h.a = New(Options{FS: failFS{FS: os.DirFS(h.h.dir), next: &h.next}, Dir: h.h.dir, Now: func() time.Time { return now }})
	return h
}

func (h *harness) Provider() provider.Provider { return h.a }

func (h *harness) AddBot(id, name string) {
	h.h.write("scheduled-tasks/"+id+"/SKILL.md", "---\nname: "+name+"\n---\nThe task "+id+" runs its checks every morning.\n", now)
}

func (h *harness) file(botID string) string {
	return filepath.Join(h.h.dir, "projects", "-p", "sess-"+botID+".jsonl")
}

// Append writes n lines, the first of a new session being the task's prompt.
func (h *harness) Append(botID string, n int) []string {
	var ids []string
	f, err := os.OpenFile(h.file(botID), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		os.MkdirAll(filepath.Dir(h.file(botID)), 0o755)
		if f, err = os.OpenFile(h.file(botID), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err != nil {
			h.t.Fatal(err)
		}
	}
	defer f.Close()
	for i := 0; i < n; i++ {
		h.n[botID]++
		h.clock = h.clock.Add(time.Second)
		uuid := fmt.Sprintf("u%05d", h.n[botID])
		id := "sess-" + botID + ":" + uuid
		var l string
		if h.n[botID] == 1 {
			l = fmt.Sprintf(`{"type":"user","uuid":"%s","sessionId":"sess-%s","timestamp":"%s","message":{"role":"user","content":"The task %s runs its checks every morning."}}`,
				uuid, botID, h.clock.Format(time.RFC3339Nano), botID)
		} else {
			l = fmt.Sprintf(`{"type":"assistant","uuid":"%s","sessionId":"sess-%s","timestamp":"%s","message":{"role":"assistant","content":[{"type":"text","text":"line %d"}]}}`,
				uuid, botID, h.clock.Format(time.RFC3339Nano), h.n[botID])
		}
		if _, err := f.WriteString(l + "\n"); err != nil {
			h.t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

// Change edits a line in place.
func (h *harness) Change(botID, entryID string) {
	b, err := os.ReadFile(h.file(botID))
	if err != nil {
		h.t.Fatal(err)
	}
	_, uuid, _ := strings.Cut(entryID, ":")
	var out []string
	for _, l := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		if strings.Contains(l, `"uuid":"`+uuid+`"`) {
			l = strings.Replace(l, "every morning.", "every morning. Changed.", 1)
		}
		out = append(out, l)
	}
	if err := os.WriteFile(h.file(botID), []byte(strings.Join(out, "\n")+"\n"), 0o644); err != nil {
		h.t.Fatal(err)
	}
	later := now.Add(time.Minute)
	os.Chtimes(h.file(botID), later, later)
}

func (h *harness) ExpireSession() {} // nothing signs in

func (h *harness) FailNext(status int) {
	if status == 429 {
		h.next = fmt.Errorf("%w: busy", provider.ErrRateLimited)
		return
	}
	h.next = fmt.Errorf("disk error %d", status)
}

func TestContract(t *testing.T) {
	providertest.Run(t, newHarness)
}

// TestTheDemoFolderHasTwoTasksAndARunEach: the demo reads like a real folder.
func TestTheDemoFolderHasTwoTasksAndARunEach(t *testing.T) {
	dir := t.TempDir()
	if err := WriteDemo(dir, now); err != nil {
		t.Fatal(err)
	}
	bs := bots(t, New(Options{FS: os.DirFS(dir), Dir: dir, Now: func() time.Time { return now }}))
	if len(bs) != 2 || len(bs["daily-review"].Routines[0].Runs) != 2 || len(bs["dependency-audit"].Routines[0].Runs) != 0 {
		t.Errorf("demo = %+v", bs)
	}
}

// TestToolVersionIsTheInstalledApps: the version comes from the reader the
// CLI gives (the app's bundle), never from Claude's folder (DECISIONS 149).
func TestToolVersionIsTheInstalledApps(t *testing.T) {
	var _ provider.Versioner = (*Adapter)(nil)
	if v, err := New(Options{}).ToolVersion(context.Background()); v != "" || err != nil {
		t.Errorf("without a reader = %q, %v", v, err)
	}
	a := New(Options{AppVersion: func() string { return "1.1.3830" }})
	if v, _ := a.ToolVersion(context.Background()); v != "1.1.3830" {
		t.Errorf("version = %q", v)
	}
	if got := DefaultAppBundles("darwin", "/Users/me"); len(got) != 2 || got[0] != "/Applications/Claude.app" || got[1] != "/Users/me/Applications/Claude.app" {
		t.Errorf("mac bundles = %v", got)
	}
	if got := DefaultAppBundles("linux", "/home/me"); len(got) != 0 {
		t.Errorf("linux bundles = %v", got)
	}
}
