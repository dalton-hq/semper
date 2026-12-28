package daemon

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/kept"
	"github.com/dalton-hq/semper/internal/localbot"
)

// Runs that ended while Semper was closed (DECISIONS 384): the real program,
// the real folder and a Semper that really closes and opens.

func (m *mine) quit() {
	m.t.Helper()
	m.r.cancel()
	select {
	case err := <-m.r.errc:
		m.r.errc <- err // the test's own end waits for it too
	case <-time.After(10 * time.Second):
		m.t.Fatal("Semper did not close")
	}
}

// away runs a command as semper bot run does, whether or not Semper is open.
func away(t *testing.T, home, bot, job, script string, change ...func(*localbot.RunOptions)) (code int, out string) {
	t.Helper()
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("needs a shell")
	}
	var o, errs words
	opts := localbot.RunOptions{Bot: bot, Job: job, Keep: filepath.Join(home, kept.Dir),
		Command: []string{"/bin/sh", "-c", script}, Stdout: &o, Stderr: &errs, Env: os.Environ()}
	for _, f := range change {
		f(&opts)
	}
	end, err := localbot.New(filepath.Join(home, "semper.sock")).Script().Run(context.Background(), opts)
	if err != nil || errs.String() != "" {
		t.Fatalf("%v, %q", err, errs.String())
	}
	return end.Code, o.String()
}

func waits(t *testing.T, home string) (reps []kept.Report, names []string) {
	t.Helper()
	dir := filepath.Join(home, kept.Dir)
	entries, foreign, err := kept.List(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		names = append(names, e.Name)
		if r, err := kept.Read(dir, e); err == nil {
			reps = append(reps, r)
		}
	}
	return reps, append(names, foreign...)
}

func (m *mine) failures() (got []*semperv1.Interrupt) {
	m.t.Helper()
	res, err := m.client.GetSnapshot(context.Background(), connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		m.t.Fatal(err)
	}
	for _, in := range res.Msg.Interrupts {
		if strings.HasPrefix(in.BotKey, "local:") {
			got = append(got, in)
		}
	}
	return got
}

func same(at *timestamppb.Timestamp, ms int64) bool { return at.AsTime().UnixMilli() == ms }

func TestRunsFromWhenSemperWasClosed(t *testing.T) {
	home := shortDir(t)
	m := mineIn(t, home)
	away(t, home, "backup", "Nightly", "echo 'the first one'")
	m.quit()

	if code, out := away(t, home, "backup", "Nightly", "echo '412 files copied'"); code != 0 || out != "412 files copied\n" {
		t.Fatalf("%d, %q", code, out)
	}
	if code, _ := away(t, home, "backup", "Nightly", "echo 'disk full'; exit 2"); code != 2 {
		t.Fatalf("code %d", code)
	}
	away(t, home, "cleaner", "Clean up", "echo 'a bot Semper never saw'") // its first run ever
	want, _ := waits(t, home)
	if len(want) != 3 {
		t.Fatalf("%d wait", len(want))
	}
	time.Sleep(1100 * time.Millisecond) // so that now is another time than then

	for open := 1; open <= 2; open++ { // the second time brings nothing new
		m = mineIn(t, home)
		if _, names := waits(t, home); len(names) != 0 {
			t.Fatalf("still in the folder: %q", names)
		}
		waitFor(t, m.client, "the new bot", func(s *semperv1.GetSnapshotResponse) bool {
			return hasBot(s, "local:cleaner") && hasBot(s, "local:backup")
		})
		runs := m.runs("backup")
		if len(runs) != 3 || runs[0].Summary != "disk full (exit code 2)" || runs[0].State != semperv1.RunState_RUN_STATE_FAILED ||
			runs[1].Summary != "412 files copied" || runs[1].State != semperv1.RunState_RUN_STATE_SUCCEEDED || runs[2].Summary != "the first one" {
			t.Fatalf("open %d: runs = %v", open, runs)
		}
		for i, r := range []*semperv1.Run{runs[1], runs[0], m.runs("cleaner")[0]} {
			if !same(r.OpenedAt, want[i].StartedMS) || !same(r.ClosedAt, want[i].AtMS) || !same(r.LastActivityAt, want[i].AtMS) {
				t.Errorf("open %d: %s ran %v to %v, want %d to %d", open, r.Summary, r.OpenedAt.AsTime(), r.ClosedAt.AsTime(), want[i].StartedMS, want[i].AtMS)
			}
		}
		if runs[0].ChatId != runs[2].ChatId {
			t.Error("the job got a second chat")
		}
		if c := m.chats("backup"); len(c) != 1 || !same(c[0].LastActivityAt, want[1].AtMS) || c[0].Writable {
			t.Errorf("open %d: its chat = %v", open, c)
		}
		if in := m.failures(); len(in) != 1 || in[0].Title != "disk full (exit code 2)" || !same(in[0].CreatedAt, want[1].AtMS) {
			t.Errorf("open %d: the Inbox has %v", open, in)
		}
		if got := strings.Join(m.thread("backup"), "\n"); strings.Count(got, "412 files copied") != 1 {
			t.Errorf("open %d: the thread says %q", open, got)
		}
		m.quit()
	}
}

// Semper closes in the middle of a run, and opens in the middle of another.
func TestARunAcrossClosingAndOpening(t *testing.T) {
	was := lookEvery
	lookEvery = 50 * time.Millisecond
	t.Cleanup(func() { lookEvery = was })
	home := shortDir(t)
	gate := func() (string, func()) {
		dir := t.TempDir() // gone after the test: a script that still waits ends too
		f := filepath.Join(dir, "go")
		return fmt.Sprintf("while [ -d '%s' ] && [ ! -e '%s' ]; do sleep 0.02; done", dir, f), func() {
			if err := os.WriteFile(f, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	runs := func(bot, script string, change ...func(*localbot.RunOptions)) <-chan struct{} {
		done := make(chan struct{})
		go func() { defer close(done); away(t, home, bot, "", script, change...) }()
		return done
	}
	// On a busy computer Semper may miss that a run began: "still running" says it again.
	again := func(o *localbot.RunOptions) {
		o.After = func(time.Duration) <-chan time.Time { return time.After(time.Second) }
	}

	m := mineIn(t, home)
	hold, free := gate()
	first := runs("early", hold+"; echo done early", again)
	eventually(t, "it to begin", func() bool { return hasBotNow(m, "local:early") && len(m.runs("early")) == 1 })
	id := m.runs("early")[0].Id
	m.quit()
	free()
	<-first

	hold, free = gate()
	began := time.Now()
	second := runs("late", hold+"; echo done late")
	time.Sleep(300 * time.Millisecond)
	m = mineIn(t, home)
	if got := m.runs("early"); len(got) != 1 || got[0].Id != id || got[0].State != semperv1.RunState_RUN_STATE_SUCCEEDED || got[0].Summary != "done early" {
		t.Errorf("the one that was going when Semper closed: %v", got)
	}
	opened := time.Now()
	free()
	<-second
	// On a busy computer its last report gets no answer in time: it lands in the folder, and Semper looks there.
	eventually(t, "the late one to end", func() bool { got := m.runs("late"); return len(got) == 1 && got[0].Summary == "done late" })
	if got := m.runs("late"); len(got) != 1 || got[0].Summary != "done late" || got[0].OpenedAt.AsTime().After(opened.Add(-200*time.Millisecond)) || got[0].OpenedAt.AsTime().Before(began.Add(-time.Second)) || got[0].ClosedAt.AsTime().Before(opened.Add(-time.Millisecond)) {
		t.Errorf("the one that ended once Semper was open again: %v", got)
	}
}

func hasBotNow(m *mine, key string) bool {
	res, err := m.client.GetSnapshot(context.Background(), connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	return err == nil && hasBot(res.Msg, key)
}

// A report lands beside a Semper that runs: it got no answer in time. It may
// also have got through, and whatever it says next comes after it.
func TestAReportThatLandsWhileSemperRuns(t *testing.T) {
	was := lookEvery
	lookEvery = 50 * time.Millisecond
	t.Cleanup(func() { lookEvery = was })
	home := shortDir(t)
	m := mineIn(t, home)
	at := time.Now().Add(-time.Minute)
	r := kept.Report{V: kept.Version, Run: kept.NewID(), Bot: "backup", Job: "Nightly", StartedMS: at.UnixMilli(), AtMS: at.Add(time.Second).UnixMilli(), Status: "failed", Summary: "disk full"}
	r.ID = r.Run
	if _, err := m.c.Script().Say(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	for range 2 { // both ways, and once more
		if err := kept.Write(filepath.Join(home, kept.Dir), r); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the folder to be empty", func() bool { _, names := waits(t, home); return len(names) == 0 })
	}
	if runs := m.runs("backup"); len(runs) != 1 || runs[0].Summary != "disk full" || len(m.thread("backup")) != 2 || len(m.failures()) != 1 {
		t.Errorf("runs = %v, thread %q, Inbox %v", runs, m.thread("backup"), m.failures())
	}
}

// Semper ends after it saved a report and before it took the file away, or
// another Semper on the same home had it: nothing is there twice.
func TestAReportIsTakenOnce(t *testing.T) {
	home := shortDir(t)
	away(t, home, "backup", "Nightly", "echo one; exit 1")
	away(t, home, "backup", "Nightly", "echo two; exit 1")
	dir := filepath.Join(home, kept.Dir)
	job := kept.JobKey("backup", "Nightly")
	if err := os.WriteFile(filepath.Join(dir, job+".gone"), []byte("+++-"), 0o600); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, f := range must(os.ReadDir(dir))(t) {
		files[f.Name()] = must(os.ReadFile(filepath.Join(dir, f.Name())))(t)
	}
	var threads []string
	for range 3 {
		m := mineIn(t, home)
		if runs := m.runs("backup"); len(runs) != 2 || len(m.failures()) != 1 {
			t.Fatalf("%d runs, Inbox %v", len(runs), m.failures())
		}
		threads = append(threads, strings.Join(m.thread("backup"), "\n"))
		m.quit()
		if left := must(os.ReadDir(dir))(t); len(left) != 0 {
			t.Errorf("left in the folder: %v", left)
		}
		for name, b := range files {
			if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if threads[0] != threads[1] || threads[1] != threads[2] || !strings.Contains(threads[0], "4 older runs are not here. 3 went well, 1 failed.") {
		t.Errorf("the thread says %q", threads)
	}
}

func must[T any](v T, err error) func(*testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// Nothing in the folder stops a start.
func TestWhatIsNoReportIsSetAside(t *testing.T) {
	home := shortDir(t)
	away(t, home, "backup", "Nightly", "echo ok")
	dir := filepath.Join(home, kept.Dir)
	name := func(at int, id string) string {
		return fmt.Sprintf("%013d-ok-%s-%s.json", at, kept.JobKey("backup", "Nightly"), id)
	}
	secret := filepath.Join(t.TempDir(), "secret")
	put := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(name(1, "brokenbroken"), `{"v":1,"id":"broken`)
	put(name(2, "emptyempty00"), "")
	put(name(3, "nonsense0000"), `{"v":1,"id":"nonsense0000","run":"nonsense0000","bot":"No Such Name!","status":"done","summary":"x"}`)
	put(name(4, "newernewer00"), `{"v":99,"id":"newernewer00"}`)
	put(name(5, "toolarge0000"), strings.Repeat("x", kept.MaxReport+1))
	put("notes.txt", "mine")
	if err := os.WriteFile(secret, []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(dir, name(6, "symlink00000"))); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "a folder"), 0o700); err != nil {
		t.Fatal(err)
	}

	m := mineIn(t, home)
	if runs := m.runs("backup"); len(runs) != 1 || runs[0].Summary != "ok" {
		t.Errorf("runs = %v", runs)
	}
	if _, names := waits(t, home); !slices.Equal(names, []string{name(4, "newernewer00")}) {
		t.Errorf("in the folder: %q", names)
	}
	if aside := must(os.ReadDir(filepath.Join(dir, kept.Aside)))(t); len(aside) != 7 {
		t.Errorf("set aside: %v", aside)
	}
	if b := must(os.ReadFile(secret))(t); string(b) != "s" {
		t.Errorf("the file behind the link is %q", b)
	}
}

// A script that failed all night while Semper was closed, more often than there
// is room for (kept.Write counts those): one card, and a line that says how
// many are gone.
func TestANightOfFailures(t *testing.T) {
	const left = 12
	home := shortDir(t)
	dir := filepath.Join(home, kept.Dir)
	night := time.Now().Add(-10 * time.Hour)
	end := func(i int) int64 { return night.Add(time.Duration(i)*time.Minute + time.Second).UnixMilli() }
	for i := range left {
		id := kept.NewID()
		if err := kept.Write(dir, kept.Report{V: kept.Version, ID: id, Run: id, Bot: "sync", Job: "Sync", StartedMS: end(i) - 1000, AtMS: end(i), Status: "failed", Summary: fmt.Sprintf("no network, try %d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, kept.JobKey("sync", "Sync")+".gone"), []byte(strings.Repeat("-", 20)), 0o600); err != nil {
		t.Fatal(err)
	}
	m := mineIn(t, home)
	if in := m.failures(); len(in) != 1 || in[0].Title != fmt.Sprintf("no network, try %d", left-1) || !same(in[0].CreatedAt, end(left-1)) {
		t.Errorf("the Inbox has %v", in)
	}
	if got := strings.Join(m.thread("sync"), "\n"); strings.Count(got, "no network") != left || !strings.HasPrefix(got, "Started.\nThis job ran more often") || !strings.Contains(got, "20 older runs are not here. They failed.") {
		t.Errorf("the thread says %q", got)
	}
	// The next one that goes well ends it.
	if _, err := m.c.Script().Run(context.Background(), localbot.RunOptions{Bot: "sync", Job: "Sync", Command: []string{"/bin/sh", "-c", "echo synced"}, Stdout: io.Discard, Stderr: io.Discard, Env: os.Environ()}); err != nil {
		t.Fatal(err)
	}
	if in := m.failures(); len(in) != 0 {
		t.Errorf("the Inbox still has %v", in)
	}
}
