package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/usage"
)

// Phase is where the tunnel stands.
type Phase string

const (
	// Off: no tunnel is wanted.
	Off Phase = "off"
	// Missing: cloudflared is not on this computer. GetBinary downloads it.
	Missing Phase = "missing"
	// Downloading: Semper is getting cloudflared.
	Downloading Phase = "downloading"
	// Busy: Cloudflare answered 429. Semper tries again at RetryAt.
	Busy Phase = "busy"
	// Starting: cloudflared runs, and Cloudflare has not given it an address yet.
	Starting Phase = "starting"
	// Up: the tunnel has its address, Host.
	Up Phase = "up"
	// Reconnecting: cloudflared runs with its address, Host, but holds no
	// connection to Cloudflare, so the address does not answer (a sleep, a
	// lost network). Semper waits for it to come back (DECISIONS 285).
	Reconnecting Phase = "reconnecting"
	// Failed: cloudflared did not give an address for another reason. Semper
	// tries again at RetryAt.
	Failed Phase = "degraded"
)

// The words each phase shows, one sentence each where Semper waits.
const (
	MissingWords     = "Semper needs cloudflared, Cloudflare's free tunnel program, to open your address."
	DownloadingWords = "Getting cloudflared from GitHub..."
	StartingWords    = "Getting your address..."
	// ReconnectingWords: the tunnel lost its connection and may come back
	// with the same address.
	ReconnectingWords = "The tunnel lost its connection. Semper waits for it to come back."
	busyWords         = "Cloudflare is busy."
	exitWords         = "cloudflared stopped before Cloudflare gave it an address."
	startWords        = "Semper could not start cloudflared."
	noAddressWords    = "Cloudflare gave no address in time."
	portWords         = "Semper found no free port on this computer for the tunnel."
)

// State is the tunnel as the setup sheet shows it.
type State struct {
	Phase Phase
	// Words say what happens, with when Semper tries again.
	Words string
	// Host is the tunnel's address while Up, such as
	// brave-otter.trycloudflare.com.
	Host    string
	RetryAt time.Time
	// Binary is cloudflared's path, once found or downloaded.
	Binary string
	// Previous and ChangedAt: the address changed from Previous to Host at
	// ChangedAt, because a tunnel stopped and Semper started a new one. Zero
	// when it never changed since Semper started a tunnel.
	Previous  string
	ChangedAt time.Time
}

// HasAddress reports whether the tunnel holds its address: Up, or
// Reconnecting with the same one.
func (s State) HasAddress() bool { return s.Phase == Up || s.Phase == Reconnecting }

// Proc is one cloudflared Semper started.
type Proc struct {
	Pid int
	// Done is closed once it exited.
	Done <-chan struct{}
}

// Runner starts, watches and stops cloudflared. ExecRunner runs it; tests
// fake it and never run anything.
type Runner interface {
	// Start runs bin with args in its own process group, so it outlives
	// Semper, with its output in the file at log.
	Start(bin string, args []string, log string) (Proc, error)
	// Alive reports whether pid still runs.
	Alive(pid int) bool
	// Stop ends pid's process group.
	Stop(pid int) error
}

// Backoff is the wait after the n-th failure in a row, from 0: 30 s, 1 min,
// 2 min, then every 2 min. Cloudflare's 429 on a new quick tunnel has
// passed within a minute or two.
func Backoff(n int) time.Duration {
	switch n {
	case 0:
		return 30 * time.Second
	case 1:
		return time.Minute
	}
	return 2 * time.Minute
}

// The defaults Options leave to the Manager.
const (
	DefaultPoll         = time.Second
	DefaultWatch        = 15 * time.Second
	DefaultStartTimeout = 90 * time.Second
	// DefaultDeadAfter is how long a running tunnel may go without a
	// connection to Cloudflare, counted in Semper's own time, before Semper
	// starts a new one. Longer than the 12 minutes Cloudflare kept a
	// tunnel on 2026-12-14, so a tunnel that can still come back is
	// not replaced; one Cloudflare deleted says so in its log sooner
	// (DECISIONS 285).
	DefaultDeadAfter = 15 * time.Minute
	metricsTimeout   = 2 * time.Second
	// watchMisses is how many reads of a live tunnel's metrics may fail in a
	// row before Semper stops it and starts another.
	watchMisses = 3
)

// Options configures a Manager. Only Home is needed.
type Options struct {
	// Home is the Semper home: the record, cloudflared's log, and bin.
	Home   string
	Runner Runner
	// Find is where cloudflared is. nil: Find(HereLook(Home)).
	Find func() string
	// Download gets cloudflared. nil: Download with this computer's pinned file.
	Download func(context.Context) (string, error)
	// Version is this Semper's, for the download's User-Agent.
	Version string
	// Client reads the metrics endpoint. nil: one for 127.0.0.1 only.
	Client *http.Client
	Now    func() time.Time
	// Wait waits out a backoff. nil: a timer.
	Wait func(ctx context.Context, d time.Duration) error
	// Poll is how often Semper reads the address while cloudflared starts,
	// Watch how often it checks a running tunnel, StartTimeout how long it
	// waits for an address, DeadAfter how long a running tunnel may hold no
	// connection to Cloudflare before Semper starts a new one.
	Poll, Watch, StartTimeout, DeadAfter time.Duration
	Logger                               *slog.Logger
	// OnChange is called after the state changes, never under a lock.
	OnChange func()
	// Meter counts the metrics reads for Settings, Usage. nil: usage.Default.
	Meter *usage.Meter
}

// Manager keeps one tunnel to the door while one is wanted. Safe for many
// goroutines.
type Manager struct {
	o Options

	mu          sync.Mutex
	st          State
	why         string // what failed, while Failed
	rec         Record
	want        bool
	door        Door
	cancel      context.CancelFunc
	done        chan struct{}
	pid         int // the tunnel Semper started or found, 0 when none
	metrics     int
	downloading bool
	closed      bool
}

// New returns a Manager. It reads the record, so a tunnel from before a
// restart can be found again; it starts nothing.
func New(o Options) *Manager {
	if o.Runner == nil {
		o.Runner = ExecRunner{}
	}
	if o.Find == nil {
		home := o.Home
		o.Find = func() string { return Find(HereLook(home)) }
	}
	if o.Download == nil {
		home, v := o.Home, o.Version
		o.Download = func(ctx context.Context) (string, error) {
			return Download(ctx, DownloadOptions{Home: home, Version: v})
		}
	}
	if o.Client == nil {
		o.Client = &http.Client{Timeout: metricsTimeout, Transport: &http.Transport{Proxy: nil},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Wait == nil {
		o.Wait = func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		}
	}
	if o.Poll <= 0 {
		o.Poll = DefaultPoll
	}
	if o.Watch <= 0 {
		o.Watch = DefaultWatch
	}
	if o.StartTimeout <= 0 {
		o.StartTimeout = DefaultStartTimeout
	}
	if o.DeadAfter <= 0 {
		o.DeadAfter = DefaultDeadAfter
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Meter == nil {
		o.Meter = usage.Default
	}
	m := &Manager{o: o, st: State{Phase: Off}}
	rec, err := loadRecord(o.Home)
	if err != nil {
		o.Logger.Warn("the tunnel's record could not be read: Semper starts a new tunnel when one is wanted", "err", err)
	}
	m.rec = rec
	return m
}

// State is the tunnel now, with the minutes until Semper tries again
// counted from now.
func (m *Manager) State() State {
	m.mu.Lock()
	st, why := m.st, m.why
	m.mu.Unlock()
	again := func() string {
		n := int((st.RetryAt.Sub(m.o.Now()) + time.Minute - 1) / time.Minute)
		return fmt.Sprintf(" Semper tries again in %d min.", max(n, 1))
	}
	switch st.Phase {
	case Busy:
		st.Words = busyWords + again()
	case Failed:
		st.Words = why + again()
	case Starting:
		st.Words = StartingWords
	case Downloading:
		st.Words = DownloadingWords
	case Reconnecting:
		st.Words = ReconnectingWords
	}
	return st
}

func (m *Manager) notify() {
	if m.o.OnChange != nil {
		m.o.OnChange()
	}
}

// set changes the state with f, under the lock, then says so.
func (m *Manager) set(f func(st *State)) {
	m.mu.Lock()
	f(&m.st)
	m.mu.Unlock()
	m.notify()
}

// Ensure wants a tunnel to the door. It returns at once:
// a tunnel that runs is kept, one from before a restart is reused, and
// otherwise a new one starts. ctx bounds the watching, never the tunnel:
// when it ends, cloudflared keeps running.
func (m *Manager) Ensure(ctx context.Context, door Door) {
	m.mu.Lock()
	if m.closed || m.downloading || (m.want && m.door.target() == door.target() && m.done != nil) {
		m.want, m.door = true, door
		m.mu.Unlock()
		return
	}
	other := m.done != nil && m.door.target() != door.target()
	m.mu.Unlock()
	if other {
		m.Stop() // a tunnel to another door is no use
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.done != nil {
		return
	}
	m.want, m.door = true, door
	m.startLocked(ctx)
}

// startLocked starts the loop, the state Starting at once, so no setup read
// between now and the loop's first step says Off.
func (m *Manager) startLocked(ctx context.Context) {
	m.st = State{Phase: Starting, Binary: m.st.Binary}
	lctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	m.cancel, m.done = cancel, done
	go m.run(lctx, m.door, done)
}

// Stop is the person's command: the tunnel stops at once and is forgotten,
// so the next one is new. A tunnel from before a restart is stopped only
// when it still answers as a quick tunnel: a pid alone is never killed.
func (m *Manager) Stop() {
	m.mu.Lock()
	m.want = false
	cancel, done := m.cancel, m.done
	m.cancel, m.done = nil, nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
	m.mu.Lock()
	pid, rec := m.pid, m.rec
	m.mu.Unlock()
	if pid == 0 && rec.Pid != 0 && m.o.Runner.Alive(rec.Pid) {
		if _, err := m.quickTunnel(context.Background(), rec.MetricsPort); err == nil {
			pid = rec.Pid
		} else {
			m.o.Logger.Info("the recorded tunnel's pid runs but is not a quick tunnel: Semper forgets it and leaves that process alone", "pid", rec.Pid)
		}
	}
	if pid != 0 {
		if err := m.o.Runner.Stop(pid); err != nil {
			m.o.Logger.Warn("the tunnel could not be stopped", "pid", pid, "err", err)
		} else {
			m.o.Logger.Info("the tunnel is stopped", "pid", pid)
		}
	}
	if err := removeRecord(m.o.Home); err != nil {
		m.o.Logger.Warn("the tunnel's record stays", "err", err)
	}
	m.mu.Lock()
	m.pid, m.metrics, m.rec, m.why = 0, 0, Record{}, ""
	m.st = State{Phase: Off, Binary: m.st.Binary}
	if m.downloading {
		m.st.Phase = Downloading
	}
	m.mu.Unlock()
	m.notify()
}

// Close is Semper quitting: it stops watching and leaves the tunnel
// running, so the next start reuses it.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	cancel, done := m.cancel, m.done
	m.cancel, m.done = nil, nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// GetBinary downloads cloudflared in the background, then starts the
// tunnel if one is wanted. ctx bounds the download and the tunnel's
// watching, as Ensure's does.
func (m *Manager) GetBinary(ctx context.Context) {
	m.mu.Lock()
	if m.closed || m.downloading || m.done != nil {
		m.mu.Unlock()
		return
	}
	m.downloading = true
	m.st.Phase = Downloading
	m.mu.Unlock()
	m.notify()
	go func() {
		path, err := m.o.Download(ctx)
		m.mu.Lock()
		m.downloading = false
		if err != nil {
			m.st = State{Phase: Missing, Words: wordsOf(err, DownloadWords)}
			m.mu.Unlock()
			m.o.Logger.Warn("cloudflared could not be downloaded", "err", err)
			m.notify()
			return
		}
		m.o.Logger.Info("cloudflared is downloaded and checked", "path", path, "version", Version)
		m.st = State{Phase: Off, Binary: path}
		if m.want && !m.closed && m.done == nil {
			m.startLocked(ctx)
		}
		m.mu.Unlock()
		m.notify()
	}()
}

// tracked is the tunnel being watched.
type tracked struct {
	pid, metrics int
	done         <-chan struct{} // nil for one found from before a restart
}

func (m *Manager) run(ctx context.Context, door Door, done chan struct{}) {
	defer close(done)
	if t, host, ok := m.adopt(ctx, door); ok {
		m.up(host)
		m.watch(ctx, t)
		if ctx.Err() != nil {
			return
		}
		m.o.Logger.Warn("the tunnel stopped: Semper starts a new one, with a new address")
	}
	failures := 0
	for ctx.Err() == nil {
		bin := m.binary()
		if bin == "" {
			m.set(func(st *State) { *st = State{Phase: Missing, Words: MissingWords} })
			m.mu.Lock()
			if m.done == done {
				m.cancel, m.done = nil, nil
			}
			m.mu.Unlock()
			return
		}
		t, host, err := m.startOne(ctx, bin, door)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			wait := Backoff(failures)
			failures++
			busy := errors.Is(err, errBusy)
			m.o.Logger.Warn("the tunnel did not start", "err", err, "busy", busy, "again_in", wait)
			at := m.o.Now().Add(wait)
			m.mu.Lock()
			m.why = wordsOf(err, exitWords)
			m.mu.Unlock()
			m.set(func(st *State) {
				*st = State{Phase: Failed, RetryAt: at, Binary: bin}
				if busy {
					st.Phase = Busy
				}
			})
			if m.o.Wait(ctx, wait) != nil {
				return
			}
			continue
		}
		failures = 0
		m.up(host)
		m.watch(ctx, t)
		if ctx.Err() != nil {
			return
		}
		m.o.Logger.Warn("the tunnel stopped: Semper starts a new one, with a new address")
	}
}

func (m *Manager) binary() string {
	m.mu.Lock()
	b := m.st.Binary
	m.mu.Unlock()
	if b != "" {
		if _, err := os.Stat(b); err == nil {
			return b
		}
	}
	return m.o.Find()
}

// adopt finds the tunnel the record names: alive, answering as a quick
// tunnel, and pointed at this door. One for another door is stopped.
func (m *Manager) adopt(ctx context.Context, door Door) (tracked, string, bool) {
	m.mu.Lock()
	rec := m.rec
	m.mu.Unlock()
	if rec.Pid == 0 || !m.o.Runner.Alive(rec.Pid) {
		return tracked{}, "", false
	}
	host, err := m.quickTunnel(ctx, rec.MetricsPort)
	if err != nil {
		m.o.Logger.Info("the recorded tunnel's pid runs but is not a quick tunnel: Semper leaves that process alone", "pid", rec.Pid)
		return tracked{}, "", false
	}
	stop := ""
	switch {
	case rec.door().target() != door.target():
		stop = "the recorded tunnel points at another door: Semper stops it"
	case tunnelGone(logTail(m.logPath())):
		stop = "Cloudflare deleted the recorded tunnel, its log says Tunnel not found: Semper stops it and starts a new one, with a new address"
	}
	if stop != "" {
		m.o.Logger.Info(stop, "pid", rec.Pid, "door", rec.door().target(), "address", host)
		if err := m.o.Runner.Stop(rec.Pid); err != nil {
			m.o.Logger.Warn("the old tunnel could not be stopped", "pid", rec.Pid, "err", err)
		}
		return tracked{}, "", false
	}
	m.mu.Lock()
	m.pid, m.metrics = rec.Pid, rec.MetricsPort
	m.st.Binary = rec.Binary
	m.mu.Unlock()
	m.o.Logger.Info("Semper reuses the tunnel that runs from before", "pid", rec.Pid, "address", host)
	return tracked{pid: rec.Pid, metrics: rec.MetricsPort}, host, true
}

// errBusy is Cloudflare's 429. Its words are busyWords, which State says
// with when Semper tries again.
var errBusy = errors.New("cloudflare answered 429 too many requests")

// startOne starts cloudflared and waits for its address.
func (m *Manager) startOne(ctx context.Context, bin string, door Door) (tracked, string, error) {
	mport, err := freePort()
	if err != nil {
		return tracked{}, "", wordsErr{words: portWords, err: err}
	}
	logPath := m.logPath()
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return tracked{}, "", wordsErr{words: startWords, err: err}
	}
	conf, err := writeConfig(m.o.Home, door)
	if err != nil {
		return tracked{}, "", wordsErr{words: startWords, err: err}
	}
	m.set(func(st *State) { *st = State{Phase: Starting, Binary: bin} })
	proc, err := m.o.Runner.Start(bin, Args(mport, door, conf), logPath)
	if err != nil {
		return tracked{}, "", wordsErr{words: startWords, err: err}
	}
	m.mu.Lock()
	m.pid, m.metrics = proc.Pid, mport
	rec := m.rec
	rec.Pid, rec.MetricsPort, rec.DoorPort, rec.DoorSocket, rec.Binary, rec.StartedAt = proc.Pid, mport, door.Port, door.Socket, bin, m.o.Now()
	m.rec = rec
	m.mu.Unlock()
	if err := saveRecord(m.o.Home, rec); err != nil {
		m.o.Logger.Warn("the tunnel runs but its record could not be written: a restart of Semper starts another", "err", err)
	}
	m.o.Logger.Info("cloudflared starts a quick tunnel", "pid", proc.Pid, "door", door.target(), "metrics", mport)
	gone := func() {
		m.mu.Lock()
		if m.pid == proc.Pid {
			m.pid, m.metrics = 0, 0
		}
		m.rec.Pid = 0
		rec := m.rec
		m.mu.Unlock()
		if err := saveRecord(m.o.Home, rec); err != nil {
			m.o.Logger.Warn("the tunnel's record could not be written", "err", err)
		}
	}
	timeout := time.NewTimer(m.o.StartTimeout)
	defer timeout.Stop()
	poll := time.NewTicker(m.o.Poll)
	defer poll.Stop()
	for {
		if host, err := m.quickTunnel(ctx, mport); err == nil {
			return tracked{pid: proc.Pid, metrics: mport, done: proc.Done}, host, nil
		}
		select {
		case <-ctx.Done():
			return tracked{}, "", ctx.Err() // Semper quits: the tunnel keeps starting
		case <-proc.Done:
			gone()
			tail := logTail(logPath)
			if quickTunnel429(tail) {
				return tracked{}, "", errBusy
			}
			return tracked{}, "", wordsErr{words: exitWords, err: fmt.Errorf("cloudflared's log ends: %s", lastLine(tail))}
		case <-timeout.C:
			if err := m.o.Runner.Stop(proc.Pid); err != nil {
				m.o.Logger.Warn("cloudflared could not be stopped", "pid", proc.Pid, "err", err)
			}
			gone()
			return tracked{}, "", wordsErr{words: noAddressWords, err: fmt.Errorf("no address in %v", m.o.StartTimeout)}
		case <-poll.C:
		}
	}
}

// wordsOf is the sentence an error carries for the person, else or.
func wordsOf(err error, or string) string {
	var w wordsErr
	if errors.As(err, &w) {
		return w.words
	}
	return or
}

// lastLine is the log's last line that is not empty.
func lastLine(log string) string {
	lines := strings.Split(strings.TrimSpace(log), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// quickTunnel429 reports whether cloudflared's log says Cloudflare refused
// a new quick tunnel with 429 Too Many Requests (Cloudflare's error 1015).
// cloudflared 2026.12.0 says "quick tunnel provisioning failed with status
// 429".
func quickTunnel429(log string) bool {
	return strings.Contains(log, "429 Too Many Requests") || strings.Contains(log, "error code: 1015") ||
		strings.Contains(log, "failed with status 429")
}

// tunnelGone reports whether cloudflared's log says Cloudflare deleted the
// quick tunnel. A quick tunnel that lost its connection for too long is
// deleted, and cloudflared then repeats, forever (seen 2026-12-14):
//
//	ERR Register tunnel error from server side error="Unauthorized: Tunnel not found" connIndex=0 ...
//	INF Retrying connection in up to 32s ...
//
// while /quicktunnel still names the dead address. It never comes back.
func tunnelGone(log string) bool {
	return strings.Contains(log, "Tunnel not found")
}

func (m *Manager) logPath() string { return filepath.Join(m.o.Home, LogFile) }

// logTail is the end of cloudflared's log, at most 4 KiB.
func logTail(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Size() > 4096 {
		if _, err := f.Seek(-4096, io.SeekEnd); err != nil {
			return ""
		}
	}
	b, _ := io.ReadAll(io.LimitReader(f, 4096))
	return string(b)
}

// up writes down the tunnel's address and whether it changed.
func (m *Manager) up(host string) {
	m.mu.Lock()
	rec := m.rec
	if rec.Host != "" && rec.Host != host {
		rec.Previous, rec.ChangedAt = rec.Host, m.o.Now()
		m.o.Logger.Warn("the tunnel's address changed: platforms must be given the new one", "from", rec.Host, "to", host)
	}
	rec.Host = host
	m.rec = rec
	// Written down before the state says Up, so what the record says is
	// never behind what the setup shows.
	if err := saveRecord(m.o.Home, rec); err != nil {
		m.o.Logger.Warn("the tunnel's record could not be written", "err", err)
	}
	m.st = State{Phase: Up, Host: host, Binary: m.st.Binary, Previous: rec.Previous, ChangedAt: rec.ChangedAt}
	if m.st.Binary == "" {
		m.st.Binary = rec.Binary
	}
	m.mu.Unlock()
	m.o.Logger.Info("the tunnel has its address", "address", host)
	m.notify()
}

// watch returns once the tunnel died or was stopped, or ctx ends. It reads
// /ready each Watch: with no connection to Cloudflare the tunnel is
// Reconnecting and keeps its address, until it comes back (a sleep, a lost
// network). It is stopped, so run starts a new one, when its metrics stop
// answering, when its log says Cloudflare deleted it, or after DeadAfter
// with no connection. That time is Semper's own: each read adds at most two
// Watch since the last, so the hours a Mac sleeps never count, and a tunnel
// that reconnects after a wake keeps its address (DECISIONS 285).
func (m *Manager) watch(ctx context.Context, t tracked) {
	tick := time.NewTicker(m.o.Watch)
	defer tick.Stop()
	misses := 0
	var (
		down time.Duration // Semper's own time with no connection
		last time.Time     // the last read with none; zero while connected
	)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.done:
		case <-tick.C:
			if !m.o.Runner.Alive(t.pid) {
				break
			}
			n, err := m.ready(ctx, t.metrics)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				if misses++; misses < watchMisses {
					continue
				}
				m.o.Logger.Warn("the tunnel runs but no longer answers: Semper stops it", "pid", t.pid, "err", err)
				m.stopTracked(t)
				break
			}
			misses = 0
			if n > 0 {
				down, last = 0, time.Time{}
				m.shift(Reconnecting, Up, "the tunnel is connected to Cloudflare again", n)
				continue
			}
			now := m.o.Now()
			if !last.IsZero() {
				down += min(max(now.Sub(last), 0), 2*m.o.Watch)
			}
			last = now
			why := ""
			switch {
			case tunnelGone(logTail(m.logPath())):
				why = "Cloudflare deleted the tunnel, its log says Tunnel not found: Semper stops it and starts a new one, with a new address"
			case down >= m.o.DeadAfter:
				why = "the tunnel had no connection to Cloudflare for " + m.o.DeadAfter.String() + ": Semper stops it and starts a new one, with a new address"
			}
			if why == "" {
				m.shift(Up, Reconnecting, "the tunnel lost its connection to Cloudflare: Semper waits for it to come back", 0)
				continue
			}
			m.o.Logger.Warn(why, "pid", t.pid)
			m.stopTracked(t)
		}
		m.mu.Lock()
		if m.pid == t.pid {
			m.pid, m.metrics = 0, 0
		}
		m.rec.Pid = 0
		m.mu.Unlock()
		m.set(func(st *State) { *st = State{Phase: Starting, Binary: st.Binary} })
		return
	}
}

// stopTracked stops the tunnel being watched.
func (m *Manager) stopTracked(t tracked) {
	if err := m.o.Runner.Stop(t.pid); err != nil {
		m.o.Logger.Warn("the tunnel could not be stopped", "pid", t.pid, "err", err)
	}
}

// shift moves the state from one phase to the other, and says so once;
// any other phase stays.
func (m *Manager) shift(from, to Phase, msg string, conns int) {
	m.mu.Lock()
	if m.st.Phase != from {
		m.mu.Unlock()
		return
	}
	m.st.Phase = to
	host := m.st.Host
	m.mu.Unlock()
	m.o.Logger.Info(msg, "address", host, "connections", conns)
	m.notify()
}

// MetricsCall is the read of the address, as Settings, Usage names it.
const MetricsCall = "GET http://127.0.0.1:<metrics port>/quicktunnel"

// ReadyCall is the read of the tunnel's connections to Cloudflare, as
// Settings, Usage names it.
const ReadyCall = "GET http://127.0.0.1:<metrics port>/ready"

// ready reads how many connections to Cloudflare the tunnel holds, from
// cloudflared's metrics endpoint: 200 with one or more, 503 with none, as
// {"status":503,"readyConnections":0,...}. Any other answer is an error.
// Every cloudflared that serves /quicktunnel serves /ready.
func (m *Manager) ready(ctx context.Context, port int) (int, error) {
	if port <= 0 || port > 65535 {
		return 0, errors.New("no metrics port")
	}
	ctx, cancel := context.WithTimeout(ctx, metricsTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(port)+"/ready", nil)
	if err != nil {
		return 0, err
	}
	m.o.Meter.Count(UsageTool, ReadyCall)
	res, err := m.o.Client.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusServiceUnavailable {
		return 0, fmt.Errorf("the metrics endpoint's /ready answered HTTP %d", res.StatusCode)
	}
	var doc struct {
		Ready *int `json:"readyConnections"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&doc); err != nil {
		return 0, fmt.Errorf("the metrics endpoint's /ready: %w", err)
	}
	if doc.Ready == nil {
		return 0, errors.New("the metrics endpoint's /ready names no connections")
	}
	return max(*doc.Ready, 0), nil
}

// quickTunnel reads the address from cloudflared's metrics endpoint.
func (m *Manager) quickTunnel(ctx context.Context, port int) (string, error) {
	if port <= 0 || port > 65535 {
		return "", errors.New("no metrics port")
	}
	ctx, cancel := context.WithTimeout(ctx, metricsTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(port)+"/quicktunnel", nil)
	if err != nil {
		return "", err
	}
	m.o.Meter.Count(UsageTool, MetricsCall)
	res, err := m.o.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the metrics endpoint answered HTTP %d", res.StatusCode)
	}
	var doc struct {
		Hostname string `json:"hostname"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&doc); err != nil {
		return "", fmt.Errorf("the metrics endpoint's answer: %w", err)
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(doc.Hostname), "https://"), "/"))
	if !hostName(host) {
		return "", errors.New("no quick tunnel address yet")
	}
	return host, nil
}

// hostName reports whether h is a DNS name with at least two labels.
func hostName(h string) bool {
	if len(h) > 253 || !strings.Contains(h, ".") {
		return false
	}
	for _, l := range strings.Split(h, ".") {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for _, r := range l {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

// freePort is a port on 127.0.0.1 nothing listens on now.
func freePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}
