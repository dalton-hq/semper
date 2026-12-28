//go:build !windows

package localbot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/kept"
	"github.com/dalton-hq/semper/internal/official"
)

// door is a Semper that answers each call as a test says.
type door struct {
	mu    sync.Mutex
	runs  []kept.Report
	calls []string // the tool or the path, and what was said
	on    func(n int, what string, args map[string]any) (any, error)
}

func (d *door) RoundTrip(r *http.Request) (*http.Response, error) {
	what, args := strings.TrimPrefix(r.URL.Path, official.LocalPath), map[string]any{}
	if what == "mcp" {
		var in struct {
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			return nil, err
		}
		what, args = in.Params.Name, in.Params.Arguments
	}
	d.mu.Lock()
	if what == "run" { // it begins, or how it goes
		var rep kept.Report
		if err := json.NewDecoder(r.Body).Decode(&rep); err != nil {
			return nil, err
		}
		d.runs, what, args = append(d.runs, rep), "begins", map[string]any{"summary": rep.Summary}
		if rep.Status != "" {
			what = "says"
		}
	}
	n := len(d.calls)
	said, _ := args["summary"].(string)
	d.calls = append(d.calls, strings.TrimSpace(what+" "+said))
	d.mu.Unlock()
	out, err := d.on(n, what, args)
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(out)
	if r.URL.Path == official.LocalPath+"mcp" {
		b = []byte(`{"result":{"structuredContent":` + string(b) + `}}`)
	}
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(b)), Request: r}, nil
}

func (d *door) said() string { d.mu.Lock(); defer d.mu.Unlock(); return strings.Join(d.calls, "\n") }

var errReset = &os.SyscallError{Syscall: "read", Err: syscall.ECONNRESET}

func open(int, string, map[string]any) (any, error) { return map[string]any{"chat": "k3x9ab"}, nil }

type sink struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *sink) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *sink) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func sh(script string) []string { return []string{"/bin/sh", "-c", script} }

func TestACommandIsToldWhatSemperIsTold(t *testing.T) {
	d := &door{on: open}
	signals := make(chan os.Signal, 4)
	var out sink
	done := make(chan Ending, 1)
	go func() {
		// It decides itself what to do about it, and how it ends.
		end, _ := NewOver(d).Run(context.Background(), RunOptions{Bot: "b", Command: sh(`trap 'echo usr' USR1; trap 'echo term; exit 5' TERM; echo ready; while :; do sleep 0.02; done`),
			Stdout: &out, Stderr: io.Discard, Env: os.Environ(), Signals: signals})
		done <- end
	}()
	for _, step := range []struct {
		until string
		sig   os.Signal
	}{{"ready", syscall.SIGUSR1}, {"usr", syscall.SIGTERM}} {
		for i := 0; !strings.Contains(out.String(), step.until); i++ {
			if i > 1000 {
				t.Fatalf("never said %q: %q", step.until, out.String())
			}
			time.Sleep(5 * time.Millisecond)
		}
		signals <- step.sig
	}
	if end := <-done; end != (Ending{Code: 5}) || strings.Count(out.String(), "term") != 1 {
		t.Errorf("end = %+v, %q", end, out.String())
	}
	if got := d.said(); !strings.Contains(got, "says term (exit code 5)") {
		t.Errorf("Semper heard %q", got)
	}
}

// What a command says about its own end counts, also after a signal: it can
// take one and go on.
func TestACommandThatTookASignalSaysHowItWent(t *testing.T) {
	for script, want := range map[string]string{
		"trap '' TERM; echo ready; sleep 0.6; echo database is full; exit 7":       "database is full (exit code 7)",
		"trap 'echo saved; exit 0' TERM; echo ready; while :; do sleep 0.02; done": "saved",
		"trap 'exit 0' TERM; echo ready >&2; while :; do sleep 0.02; done":         "ready",
		"echo ready; exec sleep 9":                                       "Stopped after",
		"trap 'exit 143' TERM; echo ready; while :; do sleep 0.02; done": "Stopped after",
	} {
		d, signals := &door{on: open}, make(chan os.Signal, 1)
		var out sink
		go func() {
			for !strings.Contains(out.String(), "ready") {
				time.Sleep(5 * time.Millisecond)
			}
			signals <- syscall.SIGTERM
		}()
		if _, err := NewOver(d).Run(context.Background(), RunOptions{Bot: "b", Command: sh(script), Stdout: &out, Stderr: &out, Env: os.Environ(), Signals: signals}); err != nil || !strings.Contains(d.said(), "says "+want) {
			t.Errorf("%s: %v, %q", script, err, d.said())
		}
	}
}

// TestHelperRun is a program of its own around a command, for the test below.
func TestHelperRun(t *testing.T) {
	script := os.Getenv("SEMPER_TEST_RUN")
	if script == "" {
		t.Skip("only for TestASignalReachesTheCommandOnce")
	}
	signals, stop := Signals()
	defer stop()
	_, _ = NewOver(&door{on: open}).Run(context.Background(), RunOptions{Bot: "b", Command: sh(script), Stdout: os.Stdout, Stderr: os.Stderr, Env: []string{"PATH=" + os.Getenv("PATH")}, Signals: signals})
}

// A signal can be for one program (`kill 123`), or for it and everything
// beside it (a service manager, timeout, a terminal): the command gets it
// once in both cases, as it does alone.
func TestASignalReachesTheCommandOnce(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP} {
		for _, group := range []bool{true, false} {
			t.Run(fmt.Sprintf("%v, group %v", sig, group), func(t *testing.T) {
				t.Parallel()
				cmd := exec.Command(os.Args[0], "-test.run", "^TestHelperRun$")
				cmd.Env = append(os.Environ(), `SEMPER_TEST_RUN=trap 'echo got' TERM INT HUP; echo ready; while :; do sleep 0.05; done`)
				cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
				var out sink
				cmd.Stdout, cmd.Stderr = &out, &out
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				defer func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); _ = cmd.Wait() }()
				said := func(what string, times int) bool {
					for range 1000 {
						if strings.Count(out.String(), what) >= times {
							return true
						}
						time.Sleep(10 * time.Millisecond)
					}
					return false
				}
				if !said("ready", 1) {
					t.Fatalf("it never began: %q", out.String())
				}
				to := cmd.Process.Pid
				if group {
					to = -to
				}
				for n := 1; n <= 2; n++ { // the second one too
					if err := syscall.Kill(to, sig); err != nil {
						t.Fatal(err)
					}
					if !said("got", n) {
						t.Fatalf("it never got signal %d: %q", n, out.String())
					}
					time.Sleep(3 * toldTime)
					if got := strings.Count(out.String(), "got"); got != n {
						t.Fatalf("after signal %d it got %d", n, got)
					}
				}
			})
		}
	}
}

func TestACommandEndsAsItDoesAlone(t *testing.T) {
	for script, want := range map[string]struct {
		end  Ending
		said string
	}{
		"exit 0":        {Ending{}, "Done in"},
		"exit 9":        {Ending{Code: 9}, "Exit code 9"},
		"kill -TERM $$": {Ending{Code: 143, Signal: syscall.SIGTERM}, "Stopped after"},
		"kill -KILL $$": {Ending{Code: 137, Signal: syscall.SIGKILL}, "Something else ended it"},
	} {
		d := &door{on: open}
		end, err := NewOver(d).Run(context.Background(), RunOptions{Bot: "b", Command: sh(script), Stdout: io.Discard, Stderr: io.Discard, Env: os.Environ()})
		if err != nil || end != want.end || !strings.Contains(d.said(), want.said) {
			t.Errorf("%s: %+v, %v, %q", script, end, err, d.said())
		}
	}
}

// `semper bot run x -- yes | head -1`
func TestNobodyReadsTheOutputAnyMore(t *testing.T) {
	d := &door{on: open}
	r, w := io.Pipe()
	r.Close()
	end, err := NewOver(d).Run(context.Background(), RunOptions{Bot: "b", Command: sh("while echo y; do :; done; kill -PIPE $$"), Stdout: w, Stderr: io.Discard, Env: os.Environ()})
	if err != nil || end.Signal != syscall.SIGPIPE || !strings.Contains(d.said(), "Ended when nothing read its output any more.") {
		t.Errorf("%+v, %v, %q", end, err, d.said())
	}
}

func TestToldToStopBeforeItBegan(t *testing.T) {
	d, mark := &door{on: open}, filepath.Join(t.TempDir(), "ran")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	signals := make(chan os.Signal, 1)
	signals <- syscall.SIGTERM
	end, err := NewOver(d).Run(ctx, RunOptions{Bot: "b", Command: sh("touch " + mark), Stdout: io.Discard, Stderr: io.Discard, Env: os.Environ(), Signals: signals})
	if _, serr := os.Stat(mark); serr == nil || err != nil || end.Signal != syscall.SIGTERM {
		t.Errorf("%+v, %v, ran: %v", end, err, serr == nil)
	}
}

// waiting is what waits in a folder for Semper, oldest first.
func waiting(t *testing.T, dir string) (reps []kept.Report) {
	t.Helper()
	entries, foreign, err := kept.List(dir)
	if err != nil || len(foreign) > 0 {
		t.Fatalf("%v, %v", foreign, err)
	}
	for _, e := range entries {
		r, err := kept.Read(dir, e)
		if err != nil {
			t.Fatal(err)
		}
		reps = append(reps, r)
	}
	return reps
}

func closed(int, string, map[string]any) (any, error) { return nil, errReset }

// Semper is closed: the command does the same as alone, and its run waits in
// the folder with the times it really had.
func TestARunWaitsWhileSemperIsClosed(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		dir := filepath.Join(t.TempDir(), kept.Dir)
		var out, errs sink
		began := time.Now()
		end, err := NewOver(&door{on: closed}).Run(context.Background(), RunOptions{Bot: "Nightly", Job: "Backup", Deadline: "48h", Keep: dir, Terminal: terminal,
			Command: sh("echo line; echo to the log >&2; sleep 0.05; echo disk full; exit 2"), Stdout: &out, Stderr: &errs, Env: os.Environ()})
		if err != nil || end.Code != 2 || out.String() != "line\ndisk full\n" {
			t.Errorf("%+v, %v, %q", end, err, out.String())
		}
		want := "to the log\n"
		if terminal { // a person looks: one line, after its own
			want += "semper: Semper is closed. It gets this run when it opens.\n"
		}
		if errs.String() != want {
			t.Errorf("terminal %v: %q", terminal, errs.String())
		}
		got := waiting(t, dir)
		if len(got) != 1 {
			t.Fatalf("%d reports wait", len(got))
		}
		r := got[0]
		if r.Bot != "Nightly" || r.Job != "Backup" || r.Status != "failed" || r.Summary != "disk full (exit code 2)" || r.Deadline != "48h" || r.ID != r.Run || !kept.ID(r.Run) || r.Chat != "" {
			t.Errorf("%+v", r)
		}
		if r.StartedMS < began.UnixMilli() || r.AtMS < r.StartedMS+50 || r.AtMS > time.Now().UnixMilli() {
			t.Errorf("started %d, ended %d, began %d", r.StartedMS, r.AtMS, began.UnixMilli())
		}
	}
}

// Semper closes while the command runs: the run waits, with the chat it began
// in, and nobody tries for a minute.
func TestSemperClosesWhileTheCommandRuns(t *testing.T) {
	d := &door{on: func(n int, what string, args map[string]any) (any, error) {
		if n > 0 {
			return nil, errReset
		}
		return open(n, what, args)
	}}
	dir := filepath.Join(t.TempDir(), kept.Dir)
	if _, err := NewOver(d).Run(context.Background(), RunOptions{Bot: "b", Keep: dir, Command: sh("echo ok"), Stdout: io.Discard, Stderr: io.Discard, Env: os.Environ()}); err != nil {
		t.Fatal(err)
	}
	if d.said() != "begins\nsays ok" {
		t.Errorf("%q", d.said())
	}
	if got := waiting(t, dir); len(got) != 1 || got[0].Chat != "k3x9ab" || got[0].Run != d.runs[0].Run {
		t.Errorf("%+v, began as %+v", got, d.runs)
	}
}

// It opens while the command runs: Semper hears of the run at the next sign
// of life, and gets how it ended. Nothing waits.
func TestSemperOpensWhileTheCommandRuns(t *testing.T) {
	d := &door{on: func(n int, what string, args map[string]any) (any, error) {
		if n == 0 {
			return nil, errReset
		}
		return open(n, what, args)
	}}
	dir := filepath.Join(t.TempDir(), kept.Dir)
	var errs sink
	ticks := make(chan time.Time, 1)
	ticks <- time.Now()
	if end, err := NewOver(d).Run(context.Background(), RunOptions{Bot: "b", Keep: dir, Command: sh("echo at it; sleep 0.3; echo disk full; exit 2"), Stdout: io.Discard, Stderr: &errs, Env: os.Environ(),
		After: func(time.Duration) <-chan time.Time { return ticks }}); err != nil || end.Code != 2 {
		t.Fatalf("%+v, %v", end, err)
	}
	if got := d.said(); !strings.HasPrefix(got, "begins\nsays Still running after") || !strings.HasSuffix(got, "\nsays disk full (exit code 2)") || errs.String() != "" {
		t.Errorf("%q, %q", got, errs.String())
	}
	run := d.runs[0]
	for _, r := range d.runs[1:] {
		if r.Run != run.Run || r.StartedMS != run.StartedMS || r.ID == "" {
			t.Errorf("%+v is not of %+v", r, run)
		}
	}
	if d.runs[1].ID == d.runs[2].ID || len(waiting(t, dir)) != 0 {
		t.Errorf("%+v", d.runs)
	}
}

// Nothing about Semper may change the command: a home nobody can write to, a
// Semper that hangs, one that refuses, and one from before this command.
func TestSemperNeverHarmsTheCommand(t *testing.T) {
	readOnly := filepath.Join(t.TempDir(), "home")
	if err := os.Mkdir(readOnly, 0o500); err != nil {
		t.Fatal(err)
	}
	refuses := func(status int, words string) http.RoundTripper {
		return roundTrip(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(words)), Request: r}, nil
		})
	}
	for name, c := range map[string]struct {
		semper http.RoundTripper
		dir    string
		says   string // one line, or nothing
		waits  int
	}{
		"closed, read-only home":    {&door{on: closed}, filepath.Join(readOnly, kept.Dir), "This could not be kept for later: permission denied.", 0},
		"closed, no folder":         {&door{on: closed}, "", "this run is not in Semper. Semper is closed.", 0},
		"it hangs":                  {roundTrip(func(r *http.Request) (*http.Response, error) { <-r.Context().Done(); return nil, r.Context().Err() }), "keep", "", 1},
		"it refuses":                {refuses(422, "The person hid this bot."), "keep", "this run is not in Semper. The person hid this bot.", 0},
		"it is from before":         {refuses(404, "404 page not found"), "keep", "", 1},
		"it could not write it now": {refuses(503, "Semper could not save this. Try once more in a minute."), "keep", "", 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if strings.HasPrefix(c.dir, readOnly) && os.Getuid() == 0 {
				t.Skip("root writes everywhere")
			}
			if c.dir == "keep" {
				c.dir = filepath.Join(t.TempDir(), kept.Dir)
			}
			var out, errs sink
			began := time.Now()
			end, err := NewOver(c.semper).Run(context.Background(), RunOptions{Bot: "b", Keep: c.dir, Command: sh("echo ok; exit 3"), Stdout: &out, Stderr: &errs, Env: os.Environ()})
			if err != nil || end.Code != 3 || out.String() != "ok\n" || time.Since(began) > 3*sayTime {
				t.Errorf("%+v, %v, %q after %v", end, err, out.String(), time.Since(began))
			}
			if got := errs.String(); c.says == "" && got != "" || !strings.Contains(got, c.says) || strings.Count(got, "\n") > 1 {
				t.Errorf("it said %q", got)
			}
			if c.dir != "" && c.dir != filepath.Join(readOnly, kept.Dir) {
				if got := waiting(t, c.dir); len(got) != c.waits {
					t.Errorf("%d wait", len(got))
				}
			}
		})
	}
}

// What waits in the folder went through the same cleaning as what Semper gets.
func TestWhatWaitsHasNoKeysInIt(t *testing.T) {
	dir, key := filepath.Join(t.TempDir(), kept.Dir), "sk-ant-api03-"+strings.Repeat("a1B2", 20)
	if _, err := NewOver(&door{on: closed}).Run(context.Background(), RunOptions{Bot: "b", Keep: dir, Command: sh("echo first; echo key=" + key + "; echo last"), Stdout: io.Discard, Stderr: io.Discard, Env: os.Environ()}); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(files) != 1 {
		t.Fatalf("%v", files)
	}
	if b, err := os.ReadFile(files[0]); err != nil || strings.Contains(string(b), key[:30]) || !strings.Contains(string(b), "last") {
		t.Errorf("%s, %v", b, err)
	}
}

// A command that reports by itself says which run it speaks of.
func TestACommandKnowsItsRun(t *testing.T) {
	d := &door{on: open}
	var out sink
	if _, err := NewOver(d).Run(context.Background(), RunOptions{Bot: "b", Job: "Tests", Command: sh("echo $" + EnvRun), Stdout: &out, Stderr: io.Discard, Env: os.Environ()}); err != nil {
		t.Fatal(err)
	}
	var run kept.Report
	if err := json.Unmarshal([]byte(out.String()), &run); err != nil || run.Run != d.runs[0].Run || run.Chat != "k3x9ab" || run.Job != "Tests" || run.StartedMS != d.runs[0].StartedMS {
		t.Errorf("%q, %v", out.String(), err)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAListenerOutlivesAnyMishap(t *testing.T) {
	was := again
	again = []time.Duration{time.Millisecond}
	t.Cleanup(func() { again = was })
	d := &door{}
	d.on = func(n int, what string, _ map[string]any) (any, error) {
		if n == 1 || n == 2 {
			return nil, errReset
		}
		return official.Waits{Known: true}, nil
	}
	var errs sink
	times := 0
	err := NewOver(d).stay(context.Background(), ear{bot: "b"}, &errs, func(official.Waits) (bool, error) {
		switch times++; times {
		case 1:
			return false, nil // it works
		case 2:
			return false, Refused("Semper keeps no such chat")
		case 3:
			return false, errors.New("something odd")
		}
		return true, nil
	})
	if err != nil || times != 4 {
		t.Errorf("%v after %d, %q", err, times, errs.String())
	}
	// What Semper refuses from the start does not get better by itself.
	if err := NewOver(&door{on: open}).stay(context.Background(), ear{bot: "b"}, &errs, func(official.Waits) (bool, error) { return false, Refused("No room.") }); err == nil || err.Error() != "No room." {
		t.Errorf("err = %v", err)
	}
}

func TestWhatWasHandedOverIsNeverDropped(t *testing.T) {
	d := &door{}
	d.on = func(n int, what string, args map[string]any) (any, error) {
		switch {
		case what == "waiting":
			return official.Waits{Known: true, Waiting: []official.WaitingIn{{Chat: "aaaaaa", Waiting: 1}, {Chat: "bbbbbb", Waiting: 1}}}, nil
		case args["chat"] == "bbbbbb":
			return nil, errReset
		}
		return map[string]any{"items": []official.Item{{Kind: "message", Text: "Hi"}}}, nil
	}
	got, err := NewOver(d).WaitFor(context.Background(), "b", "", 0, io.Discard)
	if len(got) != 1 || got[0].Text != "Hi" || err == nil {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestNobodyIsLeftForTheAnswer(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if orphaned(os.Getppid(), w) {
		t.Error("the script still reads")
	}
	if orphaned(-1, w) {
		t.Error("somebody reads still, with or without the program that started it")
	}
	r.Close()
	if !orphaned(os.Getppid(), w) {
		t.Error("the script that reads is gone")
	}
	f, err := os.Create(filepath.Join(t.TempDir(), "answer"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if orphaned(-1, f) {
		t.Error("a file is read later")
	}
	if !orphaned(-1, os.Stderr) && !orphaned(-1, &sink{}) {
		t.Error("the program that started it is gone")
	}
}
