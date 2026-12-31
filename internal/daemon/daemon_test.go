package daemon

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/licenses"
	"github.com/dalton-hq/semper/internal/provider/claude/claudemock"
	"github.com/dalton-hq/semper/internal/store"
	"github.com/dalton-hq/semper/internal/versioncheck"
)

// shortDir is a temp dir with a short path: a Unix socket path must fit in
// 104 bytes on macOS, and t.TempDir() can be longer.
func shortDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "semper")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

type running struct {
	url    string
	sock   string
	db     string
	cancel context.CancelFunc
	errc   chan error
}

// The agents of the Claude mock, which start runs.
const (
	supportBot = "claude:" + claudemock.DemoSupport
	builderBot = "claude:" + claudemock.DemoRelease
)

// claudeSpec is the Claude mock's demo as a provider to run.
func claudeSpec(t *testing.T) (ProviderSpec, *claudemock.Server) {
	t.Helper()
	c, m, err := NewClaudeMock(context.Background(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	m.ReplyAfter = 200 * time.Millisecond
	return ProviderSpec{Provider: c, CredentialSource: "mock"}, m
}

// startLimit is how long a daemon may take to start or stop in a test. Not a
// measure of speed: the demo start alone takes 5 to 8 s with the race detector
// on a busy computer.
const startLimit = 45 * time.Second

// start runs a daemon on the Claude mock's demo and waits until it listens.
func start(t *testing.T, dir string, set func(*Options)) *running {
	t.Helper()
	r, _ := startOn(t, dir, set)
	return r
}

// startOn is start, and returns the fake Claude too, to read what reached it.
func startOn(t *testing.T, dir string, set func(*Options)) (*running, *claudemock.Server) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	spec, mock := claudeSpec(t)
	ready := make(chan string, 1)
	o := Options{
		DBPath: filepath.Join(dir, "semper.db"), SocketPath: filepath.Join(dir, "semper.sock"), Port: 0,
		Providers: []ProviderSpec{spec}, Ready: func(url string) { ready <- url },
	}
	if set != nil {
		set(&o)
	}
	r := &running{sock: o.SocketPath, db: o.DBPath, cancel: cancel, errc: make(chan error, 1)}
	go func() { r.errc <- Run(ctx, o) }()
	select {
	case r.url = <-ready:
	case err := <-r.errc:
		cancel()
		t.Fatalf("daemon stopped: %v", err)
	case <-time.After(startLimit):
		cancel()
		t.Fatal("daemon did not start")
	}
	t.Cleanup(func() {
		cancel()
		select {
		case <-r.errc:
		case <-time.After(startLimit):
			t.Error("daemon did not stop")
		}
	})
	return r, mock
}

// TestATakenPortEndsTheStartAndSaysSo: another program has Semper's port. The
// start ends with the reason, it does not wait forever.
func TestATakenPortEndsTheStartAndSaysSo(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	dir := shortDir(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errc := make(chan error, 1)
	go func() {
		errc <- Run(ctx, Options{DBPath: filepath.Join(dir, "semper.db"), SocketPath: filepath.Join(dir, "semper.sock"), Port: ln.Addr().(*net.TCPAddr).Port})
	}()
	select {
	case err := <-errc:
		if err == nil || !strings.Contains(err.Error(), "is Semper already running") {
			t.Errorf("err = %v, want the taken port", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the start hangs on a taken port")
	}
}

// TestAnOpenPageDoesNotHoldSemperOpen: a page's stream never ends by itself.
// Closing Semper ends it at once, so Restart to update (DECISIONS 406) and
// Quit do not wait for shutTime.
func TestAnOpenPageDoesNotHoldSemperOpen(t *testing.T) {
	r := start(t, shortDir(t), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 2*shutTime)
	defer cancel()
	stream, err := apiClient(r, signIn(t, r)).WatchEvents(ctx, connect.NewRequest(&semperv1.WatchEventsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if !stream.Receive() {
		t.Fatalf("the stream says nothing: %v", stream.Err())
	}
	at := time.Now()
	r.cancel()
	for stream.Receive() { // what was on its way still comes
	}
	if took := time.Since(at); took > shutTime/2 {
		t.Errorf("the stream ended after %v", took)
	}
	select {
	case err := <-r.errc:
		if took := time.Since(at); err != nil || took > shutTime-time.Second {
			t.Errorf("Semper closed after %v (%v), want no wait for the open page", took, err)
		}
		r.errc <- err // for start's cleanup
	case <-time.After(startLimit):
		t.Fatal("Semper did not close")
	}
}

// get reads one address, as the page when it is signed in, else with nothing.
func get(t *testing.T, url string, me *api.PageSession) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if me != nil {
		c.Transport = me
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}

// signIn asks the socket for a link and follows it, as semper open has a
// browser do.
func signIn(t *testing.T, r *running) *api.PageSession {
	t.Helper()
	link, err := RequestSignIn(context.Background(), r.sock)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(link, r.url+"/auth?code=") {
		t.Fatalf("link %q is not on %s", link, r.url)
	}
	me, err := api.OpenPage(context.Background(), link)
	if err != nil {
		t.Fatal(err)
	}
	return me
}

func apiClient(r *running, me *api.PageSession) semperv1connect.SemperServiceClient {
	return semperv1connect.NewSemperServiceClient(&http.Client{Transport: me}, r.url)
}

func TestServeSignsInThroughTheSocketAndShowsTheDemoBots(t *testing.T) {
	spec, mock := claudeSpec(t)
	mock.Start(claudemock.DemoRelease, "Release", "Please clean the build folder.") // it asks before it runs the command
	// The mock moves when it is read. The ask waits before the daemon starts,
	// so the daemon's first read has it, not the next one 15 s later.
	eventually(t, "the ask on the mock", func() bool {
		if _, err := spec.Provider.ListBots(context.Background()); err != nil {
			t.Fatal(err)
		}
		return mock.Waiting(claudemock.DemoRelease) == 1
	})
	r := start(t, shortDir(t), func(o *Options) { o.Providers = []ProviderSpec{spec} })
	if res := get(t, r.url+"/", nil); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("page before sign-in: %d, want 401", res.StatusCode)
	}
	c := signIn(t, r)
	for _, path := range []string{"/", "/agent/" + supportBot, "/run/run_abc"} {
		res := get(t, r.url+path, c)
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK || !strings.Contains(string(body), "<html") && !strings.Contains(string(body), "<!doctype") {
			t.Errorf("%s: %d, want the app's index page", path, res.StatusCode)
		}
	}
	if res := get(t, r.url+"/assets/missing.js", c); res.StatusCode != http.StatusNotFound {
		t.Errorf("missing asset: %d, want 404, not the index page", res.StatusCode)
	}

	client := apiClient(r, c)
	deadline := time.Now().Add(15 * time.Second)
	for {
		snap, err := client.GetSnapshot(context.Background(), connect.NewRequest(&semperv1.GetSnapshotRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.Msg.Bots) == 2 && len(snap.Msg.Interrupts) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after 15 s: %d bots and %d interrupts, want 2 bots and an ask", len(snap.Msg.Bots), len(snap.Msg.Interrupts))
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func TestTheSocketIsPrivateAndOneDaemonRuns(t *testing.T) {
	dir := shortDir(t)
	r := start(t, dir, nil)
	info, err := os.Stat(r.sock)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("socket mode = %v, want 0600", info.Mode().Perm())
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	spec, _ := claudeSpec(t)
	err = Run(ctx, Options{DBPath: filepath.Join(dir, "other.db"), SocketPath: r.sock, Providers: []ProviderSpec{spec}})
	if !errors.Is(err, ErrAlreadyRunning) {
		t.Errorf("second daemon: %v, want ErrAlreadyRunning", err)
	}
}

func TestAStaleSocketIsReplaced(t *testing.T) {
	dir := shortDir(t)
	if err := os.WriteFile(filepath.Join(dir, "semper.sock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r := start(t, dir, nil)
	signIn(t, r)
}

func TestSignInNeedsARunningDaemon(t *testing.T) {
	_, err := RequestSignIn(context.Background(), filepath.Join(shortDir(t), "semper.sock"))
	if !errors.Is(err, ErrNotRunning) {
		t.Errorf("err = %v, want ErrNotRunning", err)
	}
}

func TestDataFromAnOlderNormalizerIsRebuiltOnStart(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, "semper.db")
	db, err := store.Open(context.Background(), path, store.Options{NormalizeVersion: engine.NormalizerVersion})
	if err != nil {
		t.Fatal(err)
	}
	w := engine.NewWriter(engine.WriterOptions{Store: engine.NewSQLStore(db.Writer()), Now: time.Now})
	wctx, stop := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { w.Run(wctx); close(stopped) }()
	const inputs = 1200 // more than two batches
	for i := range inputs {
		if err := w.RecordHealth(wctx, "grokbot", []string{"live", "degraded"}[i%2], "a test"); err != nil {
			t.Fatal(err)
		}
	}
	stop()
	<-stopped
	if err := store.SetMeta(context.Background(), db.Writer(), store.MetaNormalizeVersion, "0"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	var told [][2]int
	start(t, dir, func(o *Options) {
		o.Rebuilding = func(done, of int) { told = append(told, [2]int{done, of}) }
	})
	if want := [][2]int{{0, inputs}, {500, inputs}, {1000, inputs}, {inputs, inputs}}; !slices.Equal(told, want) {
		t.Errorf("the rebuild told %v, want %v", told, want)
	}
	db, err = store.Open(context.Background(), path, store.Options{NormalizeVersion: engine.NormalizerVersion})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v, err := store.GetMeta(context.Background(), db.Reader(), store.MetaNormalizeVersion)
	if want := strconv.Itoa(engine.NormalizerVersion); err != nil || v != want {
		t.Errorf("normalize version after start = %q, %v; want %s", v, err, want)
	}
}

func TestNewerDataIsRefused(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, "semper.db")
	db, err := store.Open(context.Background(), path, store.Options{NormalizeVersion: engine.NormalizerVersion})
	if err != nil {
		t.Fatal(err)
	}
	store.SetMeta(context.Background(), db.Writer(), store.MetaNormalizeVersion, strconv.Itoa(engine.NormalizerVersion+1))
	db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	spec, _ := claudeSpec(t)
	err = Run(ctx, Options{DBPath: path, SocketPath: filepath.Join(dir, "semper.sock"), Providers: []ProviderSpec{spec}})
	if err == nil || !strings.Contains(err.Error(), "newer") {
		t.Errorf("err = %v, want a refusal of newer data", err)
	}
}

func TestDevModeServesPagesFromViteAndTheAPIItself(t *testing.T) {
	vite := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "from vite "+r.URL.Path)
	}))
	defer vite.Close()
	r := start(t, shortDir(t), func(o *Options) { o.DevURL = vite.URL })
	c := signIn(t, r)
	res := get(t, r.url+"/agent/x", c)
	body, _ := io.ReadAll(res.Body)
	if string(body) != "from vite /agent/x" {
		t.Errorf("dev page = %q, want it from Vite", body)
	}
	if res := get(t, r.url+"/", nil); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("dev page without a cookie: %d, want 401 (auth stays on)", res.StatusCode)
	}
	if _, err := apiClient(r, c).GetProviderStatus(context.Background(), connect.NewRequest(&semperv1.GetProviderStatusRequest{})); err != nil {
		t.Errorf("API in dev mode: %v", err)
	}
}

// Settings' Open-source licenses link (DECISIONS 161): the daemon serves the
// embedded file itself, in dev mode too, without a session, so the desktop app
// can hand the link to a browser that never signed in.
func TestTheDaemonServesTheLicenses(t *testing.T) {
	vite := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "from vite "+r.URL.Path)
	}))
	defer vite.Close()
	for _, dev := range []bool{false, true} {
		r := start(t, shortDir(t), func(o *Options) {
			if dev {
				o.DevURL = vite.URL
			}
		})
		res := get(t, r.url+licenses.Path, nil)
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK || !bytes.Equal(body, licenses.Text()) {
			t.Errorf("dev %v: %s = %d, %d bytes; want 200 and the embedded file", dev, licenses.Path, res.StatusCode, len(body))
		}
		if ct := res.Header.Get("Content-Type"); ct != "text/plain; charset=utf-8" {
			t.Errorf("dev %v: Content-Type = %q", dev, ct)
		}
	}
}

func TestASentPromptIsAcceptedAndTheReplyArrives(t *testing.T) {
	r := start(t, shortDir(t), nil)
	client := apiClient(r, signIn(t, r))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Wait for the demo roster.
	var seq uint64
	for {
		snap, err := client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.Msg.Bots) > 0 {
			seq = snap.Msg.Seq
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	stream, err := client.WatchEvents(ctx, connect.NewRequest(&semperv1.WatchEventsRequest{AfterSeq: seq}))
	if err != nil {
		t.Fatal(err)
	}
	// Viewing the agent makes the poller read it every 2 s.
	if _, err := client.SetViewing(ctx, connect.NewRequest(&semperv1.SetViewingRequest{BotKeys: []string{supportBot}})); err != nil {
		t.Fatal(err)
	}
	res, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: supportBot, Text: "ping", ClientRequestId: "req-1"}))
	if err != nil {
		t.Fatal(err)
	}
	var accepted, prompt, reply bool
	for stream.Receive() {
		m := stream.Msg()
		switch {
		case m.Type == "send.accepted" && m.GetSend().GetNonce() == res.Msg.Nonce:
			accepted = true
		case m.GetMessage().GetRole() == semperv1.MessageRole_MESSAGE_ROLE_USER && m.GetMessage().GetText() == "ping":
			prompt = true
		case prompt && m.GetMessage().GetRole() == semperv1.MessageRole_MESSAGE_ROLE_BOT && strings.Contains(m.GetMessage().GetText(), "Mock Claude read: ping"):
			reply = true
		}
		if accepted && prompt && reply {
			return
		}
	}
	t.Fatalf("accepted %v, prompt %v, reply %v: %v", accepted, prompt, reply, stream.Err())
}

func TestDevModeSaysWhenViteIsNotRunning(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	dead := "http://" + ln.Addr().String()
	ln.Close()
	r := start(t, shortDir(t), func(o *Options) { o.DevURL = dead })
	res := get(t, r.url+"/", signIn(t, r))
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusBadGateway || !strings.Contains(string(body), "pnpm dev") {
		t.Errorf("dead Vite: %d %q, want 502 and how to start it", res.StatusCode, body)
	}
}

// hermesAsks runs Hermes's mock and has its agent ask a question with two
// options. It returns the option to add the provider with, and a wait for
// the question, with where the event stream stood.
func hermesAsks(t *testing.T) (add func(*Options), ask func(semperv1connect.SemperServiceClient) (*semperv1.Interrupt, uint64)) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	h, hm, err := NewHermesMock(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(hm.Close)
	hm.ReplyAfter = 200 * time.Millisecond
	add = func(o *Options) {
		o.Providers = append(o.Providers, ProviderSpec{Provider: h, CredentialSource: "mock", Address: hm.URL()})
	}
	return add, func(client semperv1connect.SemperServiceClient) (choice *semperv1.Interrupt, seq uint64) {
		t.Helper()
		const bot = "hermes:hermes-agent"
		waitFor(t, client, "the Hermes agent", func(s *semperv1.GetSnapshotResponse) bool { return hasBot(s, bot) && providerOK(s, "hermes") })
		if _, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: bot, Text: "Which one do we release?", ClientRequestId: "which-1"})); err != nil {
			t.Fatal(err)
		}
		waitFor(t, client, "its question", func(s *semperv1.GetSnapshotResponse) bool {
			for _, in := range s.Interrupts {
				if a := in.GetAsk(); in.BotKey == bot && len(a.GetOptions()) > 0 && slices.Contains(a.Actions, semperv1.AskAction_ASK_ACTION_CHOOSE) {
					choice, seq = in, s.Seq
				}
			}
			return choice != nil
		})
		return choice, seq
	}
}

// TestAnsweringAChoiceOnTheMock: pick an option on Hermes's question; the
// mock takes it, the agent is read again, and the ask resolves as answered.
func TestAnsweringAChoiceOnTheMock(t *testing.T) {
	hermes, asks := hermesAsks(t)
	r := start(t, shortDir(t), hermes)
	client := apiClient(r, signIn(t, r))
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	choice, seq := asks(client)
	stream, err := client.WatchEvents(ctx, connect.NewRequest(&semperv1.WatchEventsRequest{AfterSeq: seq}))
	if err != nil {
		t.Fatal(err)
	}
	value := choice.Ask.Options[0].Value
	if _, err := client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: choice.Id, EntryHash: choice.Ask.EntryHash,
		Action: semperv1.AskAction_ASK_ACTION_CHOOSE, Values: []string{value}, ClientRequestId: "req-1"})); err != nil {
		t.Fatal(err)
	}
	var delivered bool
	for stream.Receive() {
		m := stream.Msg()
		if m.GetAction().GetState() == semperv1.ActionState_ACTION_STATE_DELIVERED {
			delivered = true
		}
		if in := m.GetInterrupt(); in != nil && in.Id == choice.Id && in.State == semperv1.InterruptState_INTERRUPT_STATE_RESOLVED {
			if !delivered || in.Resolution != "answered" {
				t.Errorf("resolved as %q, delivered %v; want answered after delivery", in.Resolution, delivered)
			}
			// A new sign-in after all that still works: no read was left open
			// on an old snapshot of the database.
			for i := 0; i < 3; i++ {
				c := signIn(t, r)
				if res := get(t, r.url+"/", c); res.StatusCode != http.StatusOK {
					t.Fatalf("sign-in %d after answering: GET / = %d, want 200", i, res.StatusCode)
				}
			}
			return
		}
	}
	t.Fatalf("the ask never resolved: %v", stream.Err())
}

// TestTheSocketServesWhatTheCLINeedsOnly: the CLI manages deadlines and
// groups, and asks questions, through the control socket (same user only).
// Nothing else of the API answers there.
func TestTheSocketServesWhatTheCLINeedsOnly(t *testing.T) {
	r := start(t, shortDir(t), nil)
	ctx := context.Background()
	c, err := SocketClient(r.sock)
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		// The demo agents arrive with the first roster read.
		_, err = c.UpsertDuty(ctx, connect.NewRequest(&semperv1.UpsertDutyRequest{CreateOnly: true, Duty: &semperv1.Duty{
			Id: "blog-daily", BotKey: supportBot, Name: "Daily post drafted", Schedule: "0 10 * * *", TimeZone: "UTC"}}))
		if connect.CodeOf(err) != connect.CodeNotFound {
			break
		}
	}
	if err != nil {
		t.Fatalf("UpsertDuty over the socket: %v", err)
	}
	list, err := c.ListDuties(ctx, connect.NewRequest(&semperv1.ListDutiesRequest{}))
	if err != nil || len(list.Msg.Duties) != 1 {
		t.Fatalf("ListDuties over the socket = %v, %v", list, err)
	}
	if _, err := c.PreviewDutySchedule(ctx, connect.NewRequest(&semperv1.PreviewDutyScheduleRequest{Schedule: "0 9 * * *", TimeZone: "UTC"})); err != nil {
		t.Errorf("PreviewDutySchedule over the socket: %v", err)
	}
	if _, err := c.DeleteDuty(ctx, connect.NewRequest(&semperv1.DeleteDutyRequest{DutyId: "blog-daily"})); err != nil {
		t.Errorf("DeleteDuty over the socket: %v", err)
	}
	// Groups too (semper group, DECISIONS 091); sending to them stays in the app.
	g, err := c.SaveGroup(ctx, connect.NewRequest(&semperv1.SaveGroupRequest{Name: "Launch team", MemberBotKeys: []string{supportBot}}))
	if err != nil {
		t.Fatalf("SaveGroup over the socket: %v", err)
	}
	if list, err := c.ListGroups(ctx, connect.NewRequest(&semperv1.ListGroupsRequest{})); err != nil || len(list.Msg.Groups) != 1 {
		t.Errorf("ListGroups over the socket = %v, %v", list, err)
	}
	if _, err := c.ArchiveGroup(ctx, connect.NewRequest(&semperv1.ArchiveGroupRequest{GroupId: g.Msg.Group.Id, Archived: true})); err != nil {
		t.Errorf("ArchiveGroup over the socket: %v", err)
	}
	// And questions (semper ask, DECISIONS 092): a read that sends nothing.
	if a, err := c.AskSemper(ctx, connect.NewRequest(&semperv1.AskSemperRequest{Text: "who is stuck?"})); err != nil || a.Msg.Answer.Kind != "stuck" {
		t.Errorf("AskSemper over the socket = %v, %v", a, err)
	}
	if _, err := c.ListBatches(ctx, connect.NewRequest(&semperv1.ListBatchesRequest{})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("ListBatches over the socket = %v, want refused (HTTP 404)", err)
	}
	if _, err := c.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: supportBot, Text: "hi"})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("SendPrompt over the socket = %v, want refused (HTTP 404)", err)
	}
	if _, err := c.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("GetSnapshot over the socket = %v, want refused (HTTP 404)", err)
	}
	if _, err := SocketClient(filepath.Join(shortDir(t), "semper.sock")); !errors.Is(err, ErrNotRunning) {
		t.Errorf("no daemon: %v, want ErrNotRunning", err)
	}
}

// On Windows a file's mode holds only read-only, and chmod on a Unix socket
// there may fail and stop the daemon: the user's folder keeps it private.
func TestTheSocketIsMadePrivateWhereModesMeanSomething(t *testing.T) {
	for _, tt := range []struct {
		goos string
		want os.FileMode
	}{{"darwin", 0o600}, {"linux", 0o600}, {"windows", 0o644}} {
		t.Run(tt.goos, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "semper.sock")
			if err := os.WriteFile(path, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := makeSocketPrivate(path, tt.goos); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != tt.want {
				t.Errorf("mode = %v, want %v", info.Mode().Perm(), tt.want)
			}
		})
	}
}

// TestTheDaemonRunsTheVersionCheck: the daemon runs the check for a newer
// Semper with its other work (DECISIONS 157), and the socket answers what it
// learned for `semper doctor`. Changing the switch stays in the app.
func TestTheDaemonRunsTheVersionCheck(t *testing.T) {
	asked := make(chan struct{}, 10)
	vc := versioncheck.New(versioncheck.Options{
		Running: "0.1.0", Enabled: true, FirstDelay: time.Millisecond, Tick: time.Millisecond,
		Fetch: func(context.Context) (versioncheck.Release, error) {
			asked <- struct{}{}
			return versioncheck.Release{Tag: "v0.1.1", Version: "0.1.1", Name: "Semper 0.1.1"}, nil
		},
	})
	r := start(t, shortDir(t), func(o *Options) { o.Versions = vc })
	select {
	case <-asked:
	case <-time.After(10 * time.Second):
		t.Fatal("the daemon never ran the check")
	}
	c, err := SocketClient(r.sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var st *semperv1.VersionStatus
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		res, err := c.GetVersionStatus(ctx, connect.NewRequest(&semperv1.GetVersionStatusRequest{}))
		if err != nil {
			t.Fatalf("GetVersionStatus over the socket: %v", err)
		}
		if st = res.Msg.Status; st.Newer != nil {
			break
		}
	}
	if st.Version != "0.1.0" || st.Newer.GetVersion() != "0.1.1" || st.Newer.GetUrl() != versioncheck.ReleasePage {
		t.Errorf("status = %v, want 0.1.1 out", st)
	}
	if _, err := c.SetVersionCheck(ctx, connect.NewRequest(&semperv1.SetVersionCheckRequest{Enabled: false})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("SetVersionCheck over the socket = %v, want refused (HTTP 404)", err)
	}
}
