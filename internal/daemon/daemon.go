// Package daemon assembles the running Semper (ARCHITECTURE 3): the store, the
// one writer, the event hub, the timers, the poller, the API behind the local
// guard, the web app and the Unix socket that hands out sign-in links.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"connectrpc.com/connect"

	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/attach"
	"github.com/dalton-hq/semper/internal/devices"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/kept"
	"github.com/dalton-hq/semper/internal/licenses"
	"github.com/dalton-hq/semper/internal/portholder"
	"github.com/dalton-hq/semper/internal/provider"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/provider/grokofficial"
	"github.com/dalton-hq/semper/internal/provider/semperbot"
	"github.com/dalton-hq/semper/internal/reactors"
	"github.com/dalton-hq/semper/internal/secrets"
	"github.com/dalton-hq/semper/internal/siteicon"
	"github.com/dalton-hq/semper/internal/store"
	"github.com/dalton-hq/semper/internal/usage"
	"github.com/dalton-hq/semper/internal/web"
)

// DefaultPort is where the daemon listens unless told otherwise.
const DefaultPort = 7724

// ProviderSpec is one provider the daemon runs.
type ProviderSpec struct {
	Provider         provider.Provider
	CredentialSource string // "keychain" | "mock" | ...
	Address          string // where Semper reaches the provider, shown in Settings; never a secret
	Workspace        string // claude: the workspace Console links open in (DECISIONS 103); never a secret
}

// Connector connects a provider that signs in with a key while Semper runs
// (ConnectProvider): it checks the key, keeps it in the keychain and returns
// the provider to start. Disconnect forgets the key; when something of the
// provider is left (Claude Code routines after one is removed), it returns
// the provider to run instead. The CLI implements it for Hermes Agent, Claude
// Managed Agents and Claude Code routines.
type Connector interface {
	Connect(ctx context.Context, req api.ConnectRequest) (ProviderSpec, error)
	Disconnect(ctx context.Context, p provider.ID, botID string) (*ProviderSpec, error)
}

// Options configures a daemon.
type Options struct {
	DBPath     string
	SocketPath string
	Port       int // 0 picks a free port (tests)
	// PortHolder says who has a port Semper finds taken. nil: ask the system.
	PortHolder func(ctx context.Context, port int) portholder.Holder

	// Providers run side by side, each with its own poller, outbox and status.
	Providers []ProviderSpec
	// Connector, when set, lets Settings connect a local provider while Semper runs.
	Connector Connector

	// SendAllowed is the dev guardrail (DECISIONS 016). nil allows every agent.
	SendAllowed func(p provider.ID, botID string) error

	// AskModels is where Ask Semper's model is set up (DECISIONS 159). nil:
	// Ask Semper answers by rules only.
	AskModels api.AskModels

	// SemperBots runs the bots Semper runs itself (DECISIONS 339 to 344).
	// nil: this Semper has none, and New bot is not offered.
	SemperBots *SemperBotsOptions

	// OwnBots is the semper command as the person's own bots on this
	// computer use it (DECISIONS 353), for the app to show.
	OwnBots api.OwnBots

	// AttachmentsDir is where files attached to messages wait (DECISIONS 133).
	// Default: attachments/ beside the database.
	AttachmentsDir string

	// Rebuilding, when set, hears how far the history's rebuild is, first
	// with 0 done: nothing answers until it ends (DECISIONS 323).
	Rebuilding func(done, of int)

	// DevURL, when set, is the Vite dev server: pages come from it, the API
	// stays here, and the guard stays on (ARCHITECTURE 13).
	DevURL string

	// Versions is the check for a newer Semper (DECISIONS 157): it runs with
	// the daemon, and the API and the socket read what it learned. nil: none.
	Versions Versions
	// SiteIcons fetches and serves links' site icons (DECISIONS 195), at
	// siteicon.Path. nil: no icon is served and Settings has no switch.
	SiteIcons *siteicon.Service
	// Seed, when set, runs once the providers start (--provider mock only).
	Seed Seed
	// Official is Grok Bot's official mode (DECISIONS 175): Semper's MCP
	// server and each agent's way back. nil: Settings cannot turn it on.
	Official *OfficialOptions
	// Hooks turns hooks on (DECISIONS 218): mailboxes, the hooks door and
	// the sends hooks fire. nil: the hooks calls answer unavailable.
	Hooks *HooksOptions

	// Pending are providers an earlier connection saved that could not start
	// now (DECISIONS 319). Each says why in Settings and starts on Retry.
	Pending []PendingSpec
	// Demo says the providers are the mock's fakes (--provider mock), so
	// Settings, Usage says its counts are calls to them (DECISIONS 183).
	Demo bool

	// Devices pairs phones and other computers and runs the device door
	// (DECISIONS 222). nil: Semper pairs no device.
	Devices *DeviceOptions
	// Version is Semper's version, for a paired device to compare.
	Version string
	// Lab is lab mode's words (DECISIONS 235): logged once at start, and
	// shown in the app and on the Usage page. "" outside the local lab.
	Lab string
	// UsageWhere is where this Semper keeps its things, for Settings, Usage
	// to name them (DECISIONS 272): its home, keychain service and Claude
	// folder. The hooks port comes from Hooks. The zero value names the defaults.
	UsageWhere usage.Where

	Logger *slog.Logger
	// Ready is called with the base URL once the daemon listens.
	Ready func(baseURL string)

	// keepGoingGrace replaces how long Keep going waits after the start
	// before it sends (tests). nil: keepGoingGrace.
	keepGoingGrace *time.Duration
}

// Versions is the check for a newer Semper, as the daemon runs it.
type Versions interface {
	api.Versions
	Run(ctx context.Context)
}

// Run runs the daemon until ctx ends.
func Run(ctx context.Context, o Options) error {
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	log := o.Logger
	if o.Lab != "" {
		log.Warn(o.Lab)
	}

	sock, err := listenSocket(o.SocketPath)
	if err != nil {
		return err
	}
	defer sock.Close()

	db, err := store.Open(ctx, o.DBPath, store.Options{NormalizeVersion: engine.NormalizerVersion})
	if err != nil {
		return err
	}
	defer db.Close()
	stale, err := normalizeIsStale(ctx, db)
	if err != nil {
		return err
	}

	first, last, err := engine.EventSeqs(ctx, db.Reader())
	if err != nil {
		return fmt.Errorf("read events: %w", err)
	}
	hub := api.NewHub(api.HubOptions{Head: last, EpochStart: first, Backlog: func(ctx context.Context, after, upTo int64) ([]engine.Event, error) {
		return engine.EventsBetween(ctx, api.Steady(db.Reader()), after, upTo)
	}})

	var w *engine.Writer
	var hk *hooksCtl
	var mine atomic.Pointer[localBots] // set once it is made, after the writer runs
	kg := newKeepGoing(db, log)
	if o.keepGoingGrace != nil {
		kg.grace = *o.keepGoingGrace
	}
	timers := reactors.NewTimers(reactors.TimersOptions{
		Record: func(ctx context.Context, p provider.ID, c engine.ClockInput) error { return w.RecordClock(ctx, p, c) },
		Logger: log,
	})
	defer timers.Stop()
	w = engine.NewWriter(engine.WriterOptions{
		Store: engine.NewSQLStore(db.Writer()), Publish: hub.Publish, OnReset: hub.Reset, Logger: log,
		Notify: func(evs []engine.Event) {
			timers.Notify(evs)
			kg.Notify(evs)
			if hk != nil {
				hk.Notify(evs)
			}
			if l := mine.Load(); l != nil {
				l.Notify(evs)
			}
		},
	})

	// Every goroutine below stops with runCtx; wg waits for them. Stop comes
	// first: a start that fails half way must end and say why, not wait. The
	// writer stops last: a call on its way when Semper closes is still saved,
	// and nobody waits for a writer that is gone (DECISIONS 366).
	runCtx, stop := context.WithCancel(ctx)
	writeCtx, stopWriter := context.WithCancel(context.WithoutCancel(ctx))
	var wg, writes sync.WaitGroup
	defer func() { stop(); wg.Wait(); stopWriter(); writes.Wait() }()
	if o.Hooks != nil && o.Hooks.Store != nil {
		hk = newHooks(runCtx, &wg, *o.Hooks, w, db, log)
	}
	writes.Add(1)
	go func() { defer writes.Done(); w.Run(writeCtx) }()

	if stale {
		log.Info("the normalizer changed: rebuilding the history from the recorded inputs")
		of, err := engine.InputCount(ctx, db.Reader())
		if err != nil {
			return fmt.Errorf("count the inputs: %w", err)
		}
		tell := func(done int) {
			if o.Rebuilding != nil {
				o.Rebuilding(done, of)
			}
		}
		tell(0)
		if err := w.ReplayTelling(ctx, tell); err != nil {
			return fmt.Errorf("rebuild the history: %w", err)
		}
		if err := store.SetMeta(ctx, db.Writer(), store.MetaNormalizeVersion, strconv.Itoa(engine.NormalizerVersion)); err != nil {
			return err
		}
	}

	bots, err := newLocalBots(ctx, w, db, filepath.Join(filepath.Dir(o.DBPath), kept.Dir), o.Version, log.With("provider", mcpconn.LocalID))
	if err != nil {
		return err
	}
	mine.Store(bots)
	// Before the timers: a run that ended while Semper was closed did not go
	// quiet, and met its deadline (DECISIONS 384).
	bots.kept.handIn(ctx)

	runs, err := engine.RunningRuns(ctx, db.Reader())
	if err != nil {
		return fmt.Errorf("read running runs: %w", err)
	}
	ints, err := engine.ActiveInterruptsAll(ctx, db.Reader())
	if err != nil {
		return fmt.Errorf("read interrupts: %w", err)
	}
	timers.Rebuild(runs, ints)
	if err := rebuildDutyTimers(ctx, db, timers); err != nil {
		return err
	}
	notes, err := engine.ActiveNotes(ctx, db.Reader())
	if err != nil {
		return fmt.Errorf("read pinned notes: %w", err)
	}
	timers.RebuildNotes(notes)
	keepGoing, err := engine.KeepGoingRows(ctx, db.Reader())
	if err != nil {
		return fmt.Errorf("read keep going: %w", err)
	}
	timers.RebuildKeepGoing(keepGoing)

	// What a person types into a sign-in or a secret waits here, in memory
	// only, from AnswerAsk to the outbox's one call.
	typed := secrets.NewHandoff(time.Now)
	if o.AttachmentsDir == "" {
		o.AttachmentsDir = filepath.Join(filepath.Dir(o.DBPath), "attachments")
	}
	files, err := attach.Open(o.AttachmentsDir)
	if err != nil {
		return err
	}
	wg.Add(1)
	go func() { defer wg.Done(); sweepFiles(runCtx, db, files, log) }()
	rs := &runners{ctx: runCtx, wg: &wg, w: w, db: db, log: log, typed: typed, files: files, byID: map[provider.ID]*runner{},
		pending: map[provider.ID]PendingSpec{}}
	// What it learns about new versions stays in memory. The remote switch
	// in the latest release is recorded as an input (DECISIONS 181).
	var versions api.Versions
	if o.Versions != nil {
		versions = o.Versions
		if sw, ok := o.Versions.(remoteSwitch); ok {
			rs.remote = sw
			sw.WatchProvidersOff(func(off map[string]string) { rs.remoteOff(runCtx, off) })
			versions = switchedVersions{Versions: o.Versions, after: func() { rs.applyAll(runCtx) }}
		}
		wg.Add(1)
		go func() { defer wg.Done(); o.Versions.Run(runCtx) }()
	}
	sender := api.SenderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
		row, err := w.RecordSend(ctx, p, botID, c)
		if err == nil {
			if r, ok := rs.get(p); ok {
				r.outbox.Wake()
				r.poller.SetViewing([]string{botID}, time.Now()) // read the agent often while it answers
				r.poller.Intent(time.Now())                      // a send wakes sleeping agents
			}
		}
		return row, err
	})
	answer := api.SenderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
		row, err := w.RecordAnswer(ctx, p, botID, c)
		if err == nil {
			if r, ok := rs.get(p); ok {
				r.outbox.Wake()
				r.poller.Intent(time.Now()) // an answer wakes sleeping agents
			}
		}
		return row, err
	})
	act := api.SenderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
		row, err := w.RecordAction(ctx, p, botID, c)
		if err == nil && row.Nonce != "" {
			if r, ok := rs.get(p); ok {
				r.outbox.Wake()
				r.poller.SetViewing([]string{botID}, time.Now()) // read the agent often while it takes effect
				r.poller.Intent(time.Now())                      // so does a verb
			}
		}
		return row, err
	})
	caps := func(p provider.ID) provider.Capabilities {
		if r, ok := rs.get(p); ok {
			return r.spec.Provider.Capabilities()
		}
		return provider.Capabilities{}
	}

	sessions := api.SQLSessions{Writer: db.Writer(), Reader: db.Reader()}
	ln, ln6, ln6Err, err := listenLocal(o.Port)
	if err != nil {
		taken := portHolder(o.PortHolder).whoHas(ctx, o.Port, err)
		if taken.other() {
			// A page of theirs at Semper's address could have read what a
			// browser keeps for it, so nothing kept there works again.
			if err := sessions.Clear(ctx); err != nil {
				log.Warn("could not sign every browser out", "err", err)
			}
		}
		return taken.startError()
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if errors.Is(ln6Err, syscall.EADDRINUSE) {
		log.Warn("another program listens on ::1 at Semper's port, so an address that says localhost may be its page: use 127.0.0.1", "port", port)
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", port)

	var off *officialCtl
	var officialAPI api.Official
	var connectorAPI api.MCPConnector
	if o.Official != nil && o.Official.Store != nil {
		off = newOfficialCtl(*o.Official, rs, w, db, log.With("provider", grokofficial.ID))
		if o.PortHolder != nil {
			off.holder = o.PortHolder
		}
		officialAPI = off
		if off.mcp != nil {
			connectorAPI = off.mcp
		}
	}

	pageKeys, err := api.LoadSessionKey(filepath.Join(filepath.Dir(o.DBPath), "session.key"))
	if err != nil {
		log.Warn("a sign-in lasts until Semper restarts", "err", err)
	}
	guard := api.NewGuard(api.GuardOptions{Port: port, Sessions: sessions, Key: pageKeys, Logger: log, Dev: o.DevURL != ""})
	var devCtl *deviceCtl
	var door api.DeviceDoor
	var pairing *devices.Pairing
	if o.Devices != nil {
		devCtl = newDeviceCtl(*o.Devices, db, log)
		door, pairing = devCtl, devCtl.pairing
	}
	var conn api.Connector
	if o.Connector != nil {
		conn = connector{rs: rs, c: o.Connector}
	}
	var hooksAPI api.Hooks
	if hk != nil {
		hooksAPI = hk
	}
	var own *semperBots
	var ownAPI api.SemperBots
	var ownConns api.BotConnectors
	if o.SemperBots != nil {
		own = newSemperBots(*o.SemperBots, rs, db, files, o.Version, log.With("provider", semperbot.ID))
		defer own.conns.Close()
		ownAPI, ownConns = own, own.conns
	}
	svc := api.NewService(api.ServiceOptions{
		Reader: db.Reader(), Hub: hub, Logger: log,
		Sender: sender, SendAllowed: o.SendAllowed, Answer: answer, Capabilities: caps, Connector: conn, Act: act,
		Local:       api.LocalFunc(w.RecordLocal),
		Duties:      api.DutyRecorderFunc(w.RecordDuty),
		Groups:      api.GroupRecorderFunc(w.RecordGroup),
		Typed:       typed,
		Files:       files,
		Notes:       api.NoteRecorderFunc(w.RecordNote),
		Favorites:   api.FavoriteRecorderFunc(w.RecordFavorite),
		Suggestions: api.SuggestionRecorderFunc(w.RecordSuggestionDismiss),
		KeepGoing:   w,
		Updates:     api.UpdatesRecorderFunc(w.RecordUpdatesSeen),
		Versions:    versions,
		SiteIcons:   siteIconsAPI(o.SiteIcons),
		Stops:       stopControl{rs: rs},
		AskModels:   o.AskModels,
		SemperBots:  ownAPI, BotConnectors: ownConns, OwnBots: o.OwnBots,
		Usage:        &api.UsageSource{Tools: UsageTools(runtime.GOOS, runtime.GOARCH, versionOf(versions), port, officialPort(o.Official), relayDomainOf(o.Official)), Demo: o.Demo, OS: runtime.GOOS, Lab: o.Lab, Where: usageWhere(o)},
		Official:     officialAPI,
		MCPConnector: connectorAPI,
		Version:      o.Version,
		Lab:          o.Lab,
		Door:         door,
		Pairing:      pairing,
		Devices:      api.DeviceRecorderFunc(w.RecordDevice),
		Signatures:   devices.NewVerifier(nil),
		Hooks:        hooksAPI,
	})
	rs.svc = svc
	for _, spec := range o.Providers {
		if err := rs.start(ctx, spec); err != nil {
			ln.Close()
			return err
		}
	}
	for _, ps := range o.Pending {
		rs.wait(ctx, ps)
	}
	if own != nil {
		if err := own.start(runCtx, &wg); err != nil {
			ln.Close()
			return err
		}
	}
	if o.Official != nil && o.Official.Demo {
		if err := seedDemoScript(ctx, w, time.Now()); err != nil {
			log.Warn("the demo's backup is not in it", "err", err)
		}
	}
	// A failure leaves Semper running, without the person's own bots.
	if err := bots.start(ctx, rs, &wg); err != nil {
		log.Warn("this computer's own bots did not start", "err", err)
	}
	// Keep going sends after the providers start, so a step finds its
	// agent's outbox (DECISIONS 288).
	kg.svc = svc
	wg.Add(1)
	go func() { defer wg.Done(); kg.loop(runCtx) }()
	if hk != nil {
		// Hooks come up after the providers, so a fire finds its agent's
		// outbox. A failure leaves Semper running without hooks.
		hk.svc = svc
		if err := hk.start(runCtx); err != nil {
			log.Warn("hooks did not start", "err", err)
		}
	}
	if off != nil {
		// Official mode and the connector's platforms come up when the
		// person turned them on before. A failure leaves Semper running:
		// Settings says what to do.
		if err := off.start(ctx); err != nil {
			log.Warn("official mode or the connector did not start", "err", err)
		}
	}
	if o.Seed != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := o.Seed(runCtx, svc); err != nil && runCtx.Err() == nil {
				log.Warn("the demo's seed did not finish", "err", err)
			}
		}()
	}
	pages, err := pagesHandler(o.DevURL, log)
	if err != nil {
		ln.Close()
		return err
	}
	// What this mux serves needs a page's key, not the cookie alone
	// (DECISIONS 373). The app's own files, pages, are beside it.
	mux := http.NewServeMux()
	mux.Handle(semperv1connect.NewSemperServiceHandler(svc, connect.WithReadMaxBytes(api.MaxUploadBytes)))
	// Kept files come from the daemon itself, in --dev too (DECISIONS 133).
	mux.Handle(api.AttachmentsPath, api.AttachmentsHandler(files))
	// Settings' Open-source licenses link, from the daemon in --dev too (DECISIONS 161).
	mux.Handle(licenses.Path, licenses.Handler())
	// Links' site icons, from the daemon's own fetcher, behind the session (DECISIONS 195).
	if o.SiteIcons != nil {
		mux.Handle(siteicon.Path, o.SiteIcons.Handler())
	}
	if devCtl != nil {
		// A paired device reaches the same service through its own door,
		// which decides which calls (DECISIONS 222).
		var icons http.Handler
		if o.SiteIcons != nil {
			icons = o.SiteIcons.Handler()
		}
		devCtl.app = deviceApp(svc, api.AttachmentsHandler(files), icons)
		devCtl.startIfPaired(ctx)
		defer devCtl.stop()
	}
	closing, hangUp := context.WithCancel(ctx)
	defer hangUp()
	srv := &http.Server{Handler: endWatching(closing, guard.Wrap(mux, pages)), ReadHeaderTimeout: 10 * time.Second}
	ctrl := &http.Server{Handler: controlHandler(guard, svc, bots.handler()), ReadHeaderTimeout: 10 * time.Second}

	wg.Add(2)
	errc := make(chan error, 3)
	go func() { defer wg.Done(); errc <- serve(srv, ln) }()
	if ln6 != nil {
		wg.Add(1)
		go func() { defer wg.Done(); errc <- serve(srv, ln6) }()
	}
	go func() { defer wg.Done(); errc <- serve(ctrl, sock) }()
	if o.Ready != nil {
		o.Ready(base)
	}

	select {
	case <-ctx.Done():
		err = nil
	case err = <-errc:
	}
	if off != nil {
		off.sayWhatStaysOn()
	}
	hangUp()
	shut, cancel := context.WithTimeout(context.Background(), shutTime)
	defer cancel()
	srv.Shutdown(shut)
	ctrl.Shutdown(shut)
	stop()
	return err
}

// shutTime is how long the calls on their way have when Semper closes.
const shutTime = 5 * time.Second

// endWatching ends the calls that only watch (WatchEvents and its like) when
// Semper closes. An open page's never end by themselves, and one alone would
// hold Semper open for all of shutTime. Every other call may finish.
func endWatching(closing context.Context, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(path.Base(r.URL.Path), "Watch") {
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			defer context.AfterFunc(closing, cancel)()
			r = r.WithContext(ctx)
		}
		h.ServeHTTP(w, r)
	})
}

// siteIconsAPI is the switch for the API, nil when there is no fetcher.
func siteIconsAPI(s *siteicon.Service) api.SiteIcons {
	if s == nil {
		return nil
	}
	return s
}

// rebuildDutyTimers sets the duty window timers from the database, catching
// up on windows that came due while Semper was not running (ARCHITECTURE 8.4).
func rebuildDutyTimers(ctx context.Context, db *store.DB, timers *reactors.Timers) error {
	duties, err := engine.AllDuties(ctx, db.Reader())
	if err != nil {
		return fmt.Errorf("read duties: %w", err)
	}
	last, err := engine.LastWindows(ctx, db.Reader())
	if err != nil {
		return fmt.Errorf("read duty windows: %w", err)
	}
	missed, err := engine.WindowsMissedSince(ctx, db.Reader(), time.Now().Add(-24*time.Hour))
	if err != nil {
		return fmt.Errorf("read missed windows: %w", err)
	}
	timers.RebuildDuties(duties, last, missed)
	return nil
}

// sweepFiles removes attached files nobody used for attach.Keep, at start and
// then once a day, keeping every file a send still waiting for delivery names.
func sweepFiles(ctx context.Context, db *store.DB, files *attach.Store, log *slog.Logger) {
	sweep := func() {
		rows, err := engine.PendingOutbox(ctx, db.Reader())
		if err != nil {
			log.Warn("could not read the outbox before sweeping files", "err", err)
			return
		}
		need := map[string]bool{}
		for _, r := range rows {
			var b engine.SendBody
			if r.Kind == engine.CommandSend && json.Unmarshal(r.Body, &b) == nil {
				for _, f := range b.Attachments {
					need[f.ID] = true
				}
			}
		}
		n, err := files.Sweep(func(id string) bool { return need[id] })
		if err != nil {
			log.Warn("could not sweep attached files", "err", err)
		} else if n > 0 {
			log.Info("removed attached files nobody used for 30 days", "files", n)
		}
	}
	sweep()
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			sweep()
		}
	}
}

func serve(s *http.Server, ln net.Listener) error {
	if err := s.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// normalizeIsStale reports whether the projections were built by an older
// normalizer, so the history must be rebuilt from the inputs. Data from a
// newer Semper is refused: this binary cannot read it correctly.
func normalizeIsStale(ctx context.Context, db *store.DB) (bool, error) {
	v, err := store.GetMeta(ctx, db.Reader(), store.MetaNormalizeVersion)
	if err != nil {
		return false, fmt.Errorf("read the normalize version: %w", err)
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return false, fmt.Errorf("normalize version %q: %w", v, err)
	}
	if n > engine.NormalizerVersion {
		return false, fmt.Errorf("this data was written by a newer Semper (normalizer %d, this one is %d): update Semper", n, engine.NormalizerVersion)
	}
	return n < engine.NormalizerVersion, nil
}

// pagesHandler serves the embedded web app, or proxies to Vite in dev mode.
func pagesHandler(devURL string, log *slog.Logger) (http.Handler, error) {
	if devURL != "" {
		u, err := url.Parse(devURL)
		if err != nil {
			return nil, fmt.Errorf("dev URL %q: %w", devURL, err)
		}
		proxy := httputil.NewSingleHostReverseProxy(u)
		proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, err error) {
			log.Warn("the Vite dev server did not answer", "url", devURL, "err", err)
			http.Error(w, "The Vite dev server is not answering at "+devURL+". Start it with: cd web && pnpm dev", http.StatusBadGateway)
		}
		return proxy, nil
	}
	assets, _ := web.Assets()
	return web.SPA(assets), nil
}
