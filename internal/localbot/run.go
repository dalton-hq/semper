package localbot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/dalton-hq/semper/internal/kept"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
)

// What a command started by Run or Listen finds in its environment, so a
// `semper bot` it calls is about the same run.
const (
	EnvBot  = "SEMPER_BOT"
	EnvChat = "SEMPER_CHAT"
	// EnvRun is the run itself, as JSON (kept.Report without a status): a
	// report made in it says which run it is of, also while Semper is closed.
	EnvRun = "SEMPER_RUN"
	// EnvReported names a file that `semper bot report` writes to when the
	// command said itself how it went: Run then adds no report of its own.
	EnvReported = "SEMPER_REPORTED"
)

// stillRunning is how often a long run says that it goes on. Semper takes a
// run that says nothing for an hour as over.
const stillRunning = 25 * time.Minute

// tailKept is how much of a command's output Run keeps for its report.
const tailKept = 64 << 10

// RunOptions is one command to run and report.
type RunOptions struct {
	Bot string
	// Job is the chat its runs are in. Empty: the command's own name.
	Job      string
	Deadline string
	Command  []string
	// NoOutput keeps what the command printed out of Semper, and gives it
	// the terminal itself.
	NoOutput       bool
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	Env            []string
	// Signals are what this program is told (Signals). They go on to the
	// command, and ctx, which ends with the first of them, does not end it.
	// Nil: the end of ctx interrupts the command.
	Signals <-chan os.Signal
	// Keep is the folder where the run waits while Semper is closed. Empty:
	// such a run is not in Semper.
	Keep string
	// Terminal: Stderr is a person's terminal, so Run says there when a run
	// waits. Anywhere else, such as a log or cron's mail, the command's output
	// stays the command's.
	Terminal bool
	// After is time.After: tests make it short.
	After func(time.Duration) <-chan time.Time
}

// Ending is how a command ended.
type Ending struct {
	Code int
	// Signal ended the command, when one did.
	Signal syscall.Signal
}

// toldToStop: it ended of a signal that asks a program to stop.
func (e Ending) toldToStop() bool {
	switch e.Signal {
	case syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT:
		return true
	}
	return false
}

// cutShort: a command that was told to stop did, and not for a reason of its
// own: it can take a signal and go on, and what it says of its end counts.
func (e Ending) cutShort(last string) bool {
	return e.Signal != 0 || e.Code > 128 || e.Code != 0 && last == ""
}

// Run runs a command and tells Semper that it started and how it ended. It
// returns how that was. Nothing about Semper changes what the command does:
// with Semper closed it runs the same, and its run waits in o.Keep.
func (c *Client) Run(ctx context.Context, o RunOptions) (Ending, error) {
	if o.After == nil {
		o.After = time.After
	}
	job := o.Job
	if job == "" {
		if job = commandName(o.Command); job == "" {
			job = o.Bot
		}
	}
	lost := func(err error) {
		fmt.Fprintf(o.Stderr, "semper: this run is not in Semper. %s\n", inWords(err))
	}
	began := time.Now()
	run := kept.Report{V: kept.Version, Run: kept.NewID(), Bot: o.Bot, Job: job, StartedMS: began.UnixMilli()}
	chat, cerr := c.Say(context.WithoutCancel(ctx), run)
	run.Chat = chat
	refused := final(cerr) && !errors.Is(cerr, errOlder)
	// end says how the run ended, once.
	end := func(rep Report) (waits, err error) {
		r := run
		r.ID, r.AtMS = run.Run, time.Now().UnixMilli()
		r.Status, r.Summary, r.Details, r.Deadline, r.Links = rep.Status, rep.Summary, rep.Details, rep.Deadline, rep.Links
		return c.SayOrKeep(ctx, o.Keep, r)
	}
	if ctx.Err() != nil { // told to stop before it began
		if chat != "" {
			_, _ = end(Report{Status: normalize.StatusFailed, Summary: "Stopped before it started."})
		}
		return StoppedBy(o.Signals), nil
	}
	if refused {
		lost(cerr)
	}

	said, cleanUp := reportedFile()
	defer cleanUp()
	out := &tail{max: tailKept}
	cmd := exec.Command(o.Command[0], o.Command[1:]...)
	self, _ := json.Marshal(run)
	cmd.Env = append(append([]string{}, o.Env...), EnvBot+"="+o.Bot, EnvChat+"="+chat, EnvRun+"="+string(self), EnvReported+"="+said)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = o.Stdin, o.Stdout, o.Stderr
	if !o.NoOutput {
		// What it prints is kept first: whoever reads it may be gone.
		cmd.Stdout, cmd.Stderr = io.MultiWriter(out, o.Stdout), io.MultiWriter(out, o.Stderr)
	}
	began = time.Now()
	ending, stopped, rerr := runUntil(ctx, cmd, o.Signals, func(done <-chan struct{}) {
		for !refused {
			select {
			case <-done:
				return
			case <-o.After(stillRunning):
			}
			words := "Still running after " + took(time.Since(began)) + "."
			if l := lastLine(clean(out.String())); l != "" {
				words = clip(words+" "+l, normalize.MaxSummary)
			}
			// Semper may have opened since it began. While it is closed this
			// is no news: how the run ends is what waits.
			r := run
			r.ID, r.AtMS, r.Status, r.Summary = kept.NewID(), time.Now().UnixMilli(), normalize.StatusWorking, words
			_, _ = c.Say(ctx, r)
		}
	})
	if refused {
		return ending, startWords(o.Command, rerr)
	}
	if b, _ := os.ReadFile(said); len(b) > 0 && ending.Code == 0 {
		return ending, nil // it said itself how it went
	}
	text := clean(out.String())
	last := lastLine(text)
	rep := Report{Status: normalize.StatusDone, Summary: last, Details: tailOf(text, normalize.MaxDetails), Deadline: o.Deadline}
	switch {
	case rerr != nil:
		rep.Status, rep.Summary = normalize.StatusFailed, "It did not start: "+startWhy(rerr)
	case stopped && ending.Code == 0 && last == "":
		rep.Summary = "Stopped after " + took(time.Since(began)) + "."
	case stopped && ending.cutShort(last):
		rep.Status, rep.Summary = normalize.StatusFailed, "Stopped after "+took(time.Since(began))+", before it was done."
	case unread(ending.Signal):
		rep.Summary = "Ended when nothing read its output any more."
	case ending.Signal != 0:
		rep.Status, rep.Summary = normalize.StatusFailed, fmt.Sprintf("Something else ended it (signal: %v).", ending.Signal)
	case ending.Code != 0:
		rep.Status, rep.Summary = normalize.StatusFailed, failedLine(last, ending.Code)
	case last == "":
		rep.Summary = "Done in " + took(time.Since(began)) + "."
	}
	rep.Summary = clip(rep.Summary, normalize.MaxSummary)
	if text == last || text == rep.Summary {
		rep.Details = "" // one line: nothing more to say
	}
	waits, err := end(rep)
	switch {
	case err != nil:
		lost(err)
	case waits != nil && o.Terminal:
		fmt.Fprintln(o.Stderr, "semper:", Waits(waits, "this run"))
	}
	return ending, startWords(o.Command, rerr)
}

// Waits says why something waits in the folder, and when Semper gets it.
func Waits(why error, what string) string {
	when := "a little later."
	if errors.Is(why, ErrClosed) {
		when = "when it opens."
	}
	return inWords(why) + " It gets " + what + " " + when
}

// Terminal reports whether a person sees what is written to w, and not a log
// or cron's mail.
func Terminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	in, err := f.Stat()
	return err == nil && in.Mode()&os.ModeCharDevice != 0
}

// tell makes an answer's report, the one the person waits for. While Semper
// is closed or does not answer it tries again, for as long as it takes. Once
// ctx ended, as after Ctrl-C, it tries only once.
func (c *Client) tell(ctx context.Context, bot, chat string, rep Report, stderr io.Writer) error {
	for try := 0; ; try++ {
		err := c.Report(context.WithoutCancel(ctx), bot, chat, rep)
		if err == nil || final(err) || ctx.Err() != nil {
			return err
		}
		if try == 0 {
			fmt.Fprintln(stderr, "semper: Semper does not answer. It gets this one when it opens.")
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(again[min(try, len(again)-1)]):
		}
	}
}

// startWhy is why a command did not start, without the command: it can hold
// a password.
func startWhy(err error) string {
	for {
		in := errors.Unwrap(err)
		if in == nil {
			return line(clean(err.Error())) + "."
		}
		err = in
	}
}

// failedLine is why a command failed, in its own last words. The app says
// "failed" beside it.
func failedLine(last string, code int) string {
	if last == "" {
		return fmt.Sprintf("Exit code %d, and it did not say why.", code)
	}
	exit := fmt.Sprintf(" (exit code %d)", code)
	return clip(last, normalize.MaxSummary-runes(exit)) + exit
}

func startWords(command []string, err error) error {
	if err == nil {
		return nil
	}
	if len(command) == 1 && strings.Contains(command[0], " ") {
		return fmt.Errorf("could not start %q: %w. Leave out the quotes around the whole command, or give it to a shell: sh -c '...'", command[0], err)
	}
	return fmt.Errorf("could not start %s: %w", command[0], err)
}

// reportedFile is an empty file for a command to say that it reported.
func reportedFile() (path string, cleanUp func()) {
	f, err := os.CreateTemp("", "semper-run-")
	if err != nil {
		return "", func() {}
	}
	f.Close()
	return f.Name(), func() { os.Remove(f.Name()) }
}

// exitNotStarted is the shell's own code for a command it cannot run.
const exitNotStarted = 127

// runUntil runs a command until it ends, with beside running next to it. What
// this program is told to do goes on to the command, which decides itself
// what it does about it, as it does without Semper: it is never ended here.
func runUntil(ctx context.Context, cmd *exec.Cmd, signals <-chan os.Signal, beside func(done <-chan struct{})) (end Ending, stopped bool, err error) {
	cmd.WaitDelay = 5 * time.Second // a child of the child may hold its output open
	defer unreadOutput()()
	look := lookOut()
	defer look.stop()
	if err := cmd.Start(); err != nil {
		return Ending{Code: exitNotStarted}, false, err
	}
	done, told := make(chan struct{}), make(chan bool, 1)
	var wg sync.WaitGroup
	if beside != nil {
		wg.Add(1)
		go func() { defer wg.Done(); beside(done) }()
	}
	go func() {
		stop := false
		defer func() { told <- stop }()
		over := ctx.Done()
		if signals != nil {
			over = nil
		}
		for {
			select {
			case <-done:
				select { // told at the very end
				case sig := <-signals:
					stop = stop || asksToStop(sig)
				default:
				}
				return
			case <-over:
				stop, over = true, nil
				_ = cmd.Process.Signal(interruptSignal)
			case sig := <-signals:
				stop = stop || asksToStop(sig)
				if !look.heard(sig) {
					_ = cmd.Process.Signal(sig)
				}
			}
		}
	}()
	werr := cmd.Wait()
	close(done)
	wg.Wait()
	stopped = <-told
	if cmd.ProcessState == nil {
		return Ending{Code: 1}, stopped, werr
	}
	end = endingOf(cmd.ProcessState)
	return end, stopped || end.toldToStop(), nil
}

// StoppedBy is how a program ends that was told to stop.
func StoppedBy(signals <-chan os.Signal) Ending {
	select {
	case sig := <-signals:
		if s, ok := sig.(syscall.Signal); ok {
			return Ending{Code: 128 + int(s), Signal: s}
		}
	default:
	}
	return Ending{Code: 128 + int(syscall.SIGINT), Signal: syscall.SIGINT}
}

// tail keeps the end of what is written to it.
type tail struct {
	mu  sync.Mutex
	b   []byte
	max int
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if n := len(t.b) - t.max; n > t.max { // now and then, not at every write
		t.b = append(t.b[:0], t.b[n:]...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	b := t.b
	if n := len(b) - t.max; n > 0 {
		b = b[n:]
		// The first line is cut, and with it perhaps what says it is a secret.
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		} else if i := bytes.IndexAny(b, " \t"); i >= 0 {
			b = b[i+1:]
		}
	}
	return string(b)
}
