package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	connectrpc "connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/devices"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/lab"
	"github.com/dalton-hq/semper/internal/link"
	"github.com/dalton-hq/semper/internal/standin"
)

// The pulse's pace and names (DECISIONS 250).
const (
	pulseBeat  = 45 * time.Second
	hooksEvery = 4 // beats between a mail and a webhook delivery: about 3 minutes
	// showPhone says how strong its key is in its own name too. It pairs
	// saying its key is in software, so Devices shows it degraded
	// (DECISIONS 271); a showcase paired before that shows it as unknown.
	showPhone    = "Lab phone (software key)"
	showMailFrom = "news@example.org"
	showMail     = "Show mail"
	showWebhook  = "Show webhook"
	showMailNote = "Read it and tell me what to do."
	officialPath = "/mcp"
)

// showPlatform is one platform the pulse plays from outside, through the
// relay, as its own OAuth client: never the real platform.
type showPlatform struct {
	provider, slug, name string
	client               string // how it names itself when it registers
	redirect             string // where Semper sends the person back; never followed
	agent                standin.Agent
}

// showInside is what the lab's Semper runs inside for the showcase. With
// showPlatforms and Grok Bot official mode, these are the platforms the person
// runs agents on (DECISIONS 254).
var showInside = []string{"hermes"}

var showPlatforms = []showPlatform{
	{provider: "claude-duet", slug: "duet", name: "Claude Duet", client: "Claude Duet (lab stand-in)",
		redirect: "https://claude.ai/api/mcp/auth_callback", agent: standin.Agent{Name: "planner",
			Questions: []standin.Question{
				{Text: "Which day suits the review?", Options: []string{"Tuesday", "Thursday"}},
				{Text: "Should the plan cover the launch week too?", Options: []string{"Yes", "No"}},
				{Text: "Who should read the draft plan first?"}},
			Works: []standin.Work{
				{Title: "Plan the week", Summary: "Planned the week: moved 4 meetings and kept 2 focus blocks."},
				{Title: "Draft the review agenda", Summary: "Drafted the review agenda.", Link: "https://docs.example.com/review-agenda"}},
			Suggests: []standin.Task{
				{Title: "Write up the review notes", Why: "The notes in the shared folder have no summary yet."},
				{Title: "Book the review room", Why: "Thursday has one room free."},
				{Title: "Move Friday's focus block", Why: "Two meetings now overlap it."}}}},
	{provider: "openai-dots", slug: "dots", name: "OpenAI dots", client: "ChatGPT (lab stand-in)",
		redirect: "https://chatgpt.com/connector_platform_oauth_redirect", agent: standin.Agent{Name: "travel",
			Questions: []standin.Question{
				{Text: "Which flight should I hold for Berlin?", Options: []string{"08:10, direct", "11:45, one stop"}},
				{Text: "A hotel near the venue or near the old town?", Options: []string{"Near the venue", "Old town"}}},
			Works: []standin.Work{
				{Title: "Compare flights", Summary: "Compared 6 flights to Berlin. Two fit your calendar."},
				{Title: "Check the hotel", Summary: "The hotel holds the room until Friday."}},
			Suggests: []standin.Task{
				{Title: "Book the Berlin train to the venue", Why: "The 08:10 flight lands an hour before the first talk."},
				{Title: "Ask for a late checkout", Why: "Your return flight leaves at 19:00."}}}},
	{provider: "meta-muse", slug: "muse", name: "Meta Muse", client: "Muse (lab stand-in)",
		redirect: "https://agent.meta.ai/api/hatch/oauth/callback", agent: standin.Agent{Name: "studio",
			Questions: []standin.Question{
				{Text: "Which cover should the spring post use?", Options: []string{"The workshop", "The lake"}},
				{Text: "Post the reel in the morning or in the evening?", Options: []string{"Morning", "Evening"}}},
			Works: []standin.Work{
				{Title: "Sort the week's comments", Summary: "Read 48 comments. Three ask about opening hours."},
				{Title: "Draft the spring post", Summary: "Drafted the spring post with two covers to pick from."}},
			Suggests: []standin.Task{
				{Title: "Answer the three opening hours questions", Why: "They are two days old."},
				{Title: "Cut a short version of the workshop reel", Why: "Most people stop at 12 seconds."}}}},
	// A Rakazo on this computer, at the address its docs give (DECISIONS 336).
	{provider: "rakazo", slug: "rakazo", name: "Rakazo", client: "Rakazo (lab stand-in)",
		redirect: "http://127.0.0.1:5173/mcp/oauth/callback", agent: standin.Agent{Name: "mailroom",
			Questions: []standin.Question{
				{Text: "The venue wants a yes by Friday. What should I tell them?", Options: []string{"Yes", "Ask for a week more"}},
				{Text: "Should I archive newsletters nobody opened this month?", Options: []string{"Yes", "No"}}},
			Works: []standin.Work{
				{Title: "Sort the night's mail", Summary: "Sorted 64 emails. Five need you."},
				{Title: "Find last week's receipts", Summary: "Found 12 receipts and put them in one folder."}},
			Suggests: []standin.Task{
				{Title: "Unsubscribe from the six newsletters you never open", Why: "They are a third of the night's mail."},
				{Title: "Draft an answer to the venue", Why: "They asked twice."}}}},
}

// The Grok Bot agents in official mode: they call Semper's door with the
// installation's key, as Grok Bot's custom connector does.
var showOfficial = []standin.Agent{
	{Name: "scout",
		Questions: []standin.Question{{Text: "Which source should I read first tomorrow?", Options: []string{"Hacker News", "GitHub releases", "Lobsters"}}},
		Works: []standin.Work{{Title: "Morning scan of release notes", Summary: "Read 14 release notes. Two change how your agents sign in.",
			Link: "https://github.com/example/agent-kit/releases"}},
		Suggests: []standin.Task{
			{Title: "Update the sign-in docs for agent-kit 3", Why: "Two release notes change how agents sign in."},
			{Title: "Watch the Hermes release feed", Why: "You read it by hand twice this week."}}},
	// social always has an approval waiting and works most of the time, so Stop
	// all has something to stop.
	{Name: "social",
		Questions: []standin.Question{
			{Text: "Publish this week's customer story to the company page?", Options: []string{"Approve", "Skip"},
				Then: "Finish the customer story", After: "The customer story: %s. Noted.", Beats: 2}},
		Works: []standin.Work{{Title: "Draft next week's posts", Summary: "Drafted 5 posts for next week. None is out yet.", Beats: 13}},
		Suggests: []standin.Task{
			{Title: "Ask two more customers for a story", Why: "This month has one story left after this week's."}}},
	{Name: "ledger",
		Works: []standin.Work{
			{Title: "Reconcile expenses", Summary: "Matched 31 expenses to receipts. Two still need one."},
			{Title: "Weekly totals", Summary: "Posted the weekly totals."}},
		Suggests: []standin.Task{
			{Title: "Chase the two missing receipts", Why: "Both are from the Berlin trip and due Friday."}}},
}

// pulseRun is the pulse: the showcase's outside parties, played from here
// against the lab's Semper only. It holds every token, key and code in
// memory, and acts as the person only to set up: it turns platforms on,
// reads the one-time code, confirms the phone's check code and makes the
// hooks. It never answers an ask or an approval, and never clicks Send.
type pulseRun struct {
	l       *labRun
	e       *e2e
	st      pulseState
	agents  []*standin.Agent
	planner string // the Duet stand-in's bot key, where the mail hook sends
	hook    struct {
		url, secret string
		ok          bool
	}
	beats int
}

// pulse runs until make lab-down stops it.
func (l *labRun) pulse(ctx context.Context) error {
	if err := lab.CheckHome(l.home, l.userHome); err != nil {
		return err
	}
	p := &pulseRun{l: l, st: pulseState{PID: os.Getpid(), State: "starting"}}
	p.save()
	if err := p.setUp(ctx); err != nil {
		p.st.State = "failed"
		p.line("Could not set the showcase up: %v", err)
		p.save()
		return err
	}
	p.st.State = "ready"
	p.save()
	t := time.NewTicker(pulseBeat)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			l.say("%s The pulse stops.", stamp())
			return nil
		case <-t.C:
		}
		p.beat(ctx)
	}
}

func stamp() string { return time.Now().Format("15:04:05") }

// line says one thing the pulse set up, in its log and in pulse.json.
func (p *pulseRun) line(format string, a ...any) {
	s := fmt.Sprintf(format, a...)
	p.st.Lines = append(p.st.Lines, s)
	p.l.say("%s %s", stamp(), s)
}

func (p *pulseRun) save() {
	p.st.At = time.Now()
	_ = writeJSON(p.l.path(pulseStatus), p.st, 0o600)
}

// setUp turns every platform on, as the person would in Settings, and
// starts each stand-in.
func (p *pulseRun) setUp(ctx context.Context) error {
	e, err := p.l.open(ctx)
	if err != nil {
		return err
	}
	e.r = &report{out: p.l.out}
	// Every stand-in waits out the door's limits (patient, DECISIONS 253).
	e.net = &http.Client{Transport: patient{next: e.net.Transport}, Timeout: 3 * time.Minute}
	p.e = e
	if err := p.showScenario(ctx); err != nil {
		return err
	}
	if err := p.official(ctx); err != nil {
		return fmt.Errorf("official mode for Grok Bot: %w", err)
	}
	for _, pl := range showPlatforms {
		if err := p.connector(ctx, pl); err != nil {
			return fmt.Errorf("%s: %w", pl.name, err)
		}
	}
	if err := p.phone(ctx); err != nil {
		return fmt.Errorf("the phone: %w", err)
	}
	// One beat first, so every stand-in has checked in before a hook sends to it.
	p.beat(ctx)
	if err := p.person(ctx); err != nil {
		return fmt.Errorf("the person's side: %w", err)
	}
	if err := p.hooks(ctx); err != nil {
		return fmt.Errorf("hooks: %w", err)
	}
	p.noSecretInLogs()
	return nil
}

// showScenario checks the lab's Semper runs the showcase's stand-ins.
func (p *pulseRun) showScenario(ctx context.Context) error {
	st, err := p.e.app.GetProviderStatus(ctx, connectrpc.NewRequest(&semperv1.GetProviderStatusRequest{}))
	if err != nil {
		return err
	}
	var on []string
	for _, s := range st.Msg.Providers {
		if s.CredentialSource == "mock" {
			on = append(on, s.Provider)
		}
	}
	for _, want := range showInside {
		if !slices.Contains(on, want) {
			return fmt.Errorf("the lab's Semper runs no %s stand-in: it is not the showcase. Run make lab-show", want)
		}
	}
	p.line("Hermes: on, as a stand-in inside the lab's Semper")
	return nil
}

// official turns Grok Bot's official mode on with a new key, adds its
// agents, and has them call Semper's door with the key.
func (p *pulseRun) official(ctx context.Context) error {
	e := p.e
	up, err := e.app.SetUpOfficial(ctx, connectrpc.NewRequest(&semperv1.SetUpOfficialRequest{NewKey: true}))
	if err != nil {
		return err
	}
	key := up.Msg.Key
	if key == "" {
		return errors.New("no key came back")
	}
	e.secrets = append(e.secrets, key)
	for _, a := range showOfficial {
		if _, err := e.app.SetOfficialAgent(ctx, connectrpc.NewRequest(&semperv1.SetOfficialAgentRequest{Key: a.Name})); err != nil {
			return err
		}
	}
	setup, err := e.app.GetOfficialSetup(ctx, connectrpc.NewRequest(&semperv1.GetOfficialSetupRequest{}))
	if err != nil {
		return err
	}
	if !setup.Msg.Setup.On || setup.Msg.Setup.ListenError != "" {
		return fmt.Errorf("it is not on: %s", setup.Msg.Setup.ListenError)
	}
	door := fmt.Sprintf("http://127.0.0.1:%d%s", setup.Msg.Setup.Port, officialPath)
	tr := bearer{next: e.net.Transport, token: key}
	for i := range showOfficial {
		a := showOfficial[i]
		a.BotKey = "grokbot-official:" + a.Name
		a.Call = standin.Session("semper-lab-show", door, tr)
		p.agents = append(p.agents, &a)
	}
	p.line("Grok Bot official mode: on with a new key (not shown); scout, social and ledger call Semper's door at %s with it", door)
	return nil
}

// connector turns a platform on, waits for its relay address, revokes the
// stand-in's connection from an earlier pulse, signs in as the platform
// with the person's one-time code, and starts its stand-in.
func (p *pulseRun) connector(ctx context.Context, pl showPlatform) error {
	e := p.e
	if _, err := e.app.TurnOnConnector(ctx, connectrpc.NewRequest(&semperv1.TurnOnConnectorRequest{Provider: pl.provider})); err != nil {
		return err
	}
	var st *semperv1.ConnectorSetup
	err := poll(ctx, 4*time.Minute, func() (bool, error) {
		res, err := e.app.GetConnectorSetup(ctx, connectrpc.NewRequest(&semperv1.GetConnectorSetupRequest{Provider: pl.provider}))
		if err != nil {
			return false, err
		}
		st = res.Msg.Setup
		if st.Relay != nil && st.Relay.State == "ready" && st.ConnectorUrl != "" {
			return true, nil
		}
		if st.Relay != nil && st.Relay.Words != "" {
			return false, errors.New(st.Relay.State + ": " + st.Relay.Words)
		}
		return false, nil
	})
	if err != nil {
		return fmt.Errorf("the address is not ready: %w", err)
	}
	revoked := 0
	for _, c := range st.Connections {
		if c.ClientName == pl.client {
			if _, err := e.app.RevokeConnectorConnection(ctx, connectrpc.NewRequest(&semperv1.RevokeConnectorConnectionRequest{Provider: pl.provider, ConnectionId: c.Id})); err != nil {
				return err
			}
			revoked++
		}
	}
	base := strings.TrimSuffix(st.ConnectorUrl, "/mcp/"+pl.slug)
	token, err := p.signIn(ctx, pl, base)
	if err != nil {
		return err
	}
	a := pl.agent
	a.BotKey = pl.provider + ":" + a.Name
	a.Chats = true // the connector keeps each conversation apart (DECISIONS 334)
	a.Call = standin.Session("semper-lab-show", st.ConnectorUrl, bearer{next: e.net.Transport, token: token})
	p.agents = append(p.agents, &a)
	if pl.provider == "claude-duet" {
		p.planner = a.BotKey
	}
	again := ""
	if revoked > 0 {
		again = fmt.Sprintf(" (revoked %d from an earlier pulse)", revoked)
	}
	p.line("%s: on at %s, %s; the stand-in's connection approved with the one-time code%s; %s reports through the relay",
		pl.name, st.ConnectorUrl, strings.TrimSuffix(relayWords(st), "."), again, a.Name)
	return nil
}

func relayWords(st *semperv1.ConnectorSetup) string {
	if st.Relay == nil {
		return "no relay"
	}
	if st.Relay.Words != "" {
		return st.Relay.Words
	}
	return "the relay's address is " + st.Relay.State
}

// signIn is the platform's OAuth, as lab-test plays Claude Duet's: the 401
// that names the metadata, dynamic registration, the authorize page with
// the person's one-time code read in the lab's Semper, and the token with
// PKCE. The code and the tokens stay in memory.
func (p *pulseRun) signIn(ctx context.Context, pl showPlatform, base string) (string, error) {
	e := p.e
	resource := base + "/mcp/" + pl.slug
	res, _, err := e.do(ctx, http.MethodPost, resource, "application/json", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		map[string]string{"Accept": "application/json, text/event-stream"})
	if err != nil {
		return "", err
	}
	_, prmURL, ok := strings.Cut(res.Header.Get("WWW-Authenticate"), `resource_metadata="`)
	prmURL, _, _ = strings.Cut(prmURL, `"`)
	if res.StatusCode != http.StatusUnauthorized || !ok {
		return "", fmt.Errorf("an unsigned call answered %d, want 401 naming the resource metadata", res.StatusCode)
	}
	var prm struct {
		Servers []string `json:"authorization_servers"`
	}
	if err := e.getJSON(ctx, prmURL, &prm); err != nil {
		return "", err
	}
	if len(prm.Servers) != 1 {
		return "", fmt.Errorf("the resource metadata names %v", prm.Servers)
	}
	iss, err := url.Parse(prm.Servers[0])
	if err != nil {
		return "", err
	}
	var as struct {
		Authorize string `json:"authorization_endpoint"`
		Token     string `json:"token_endpoint"`
		Register  string `json:"registration_endpoint"`
	}
	if err := e.getJSON(ctx, base+"/.well-known/oauth-authorization-server"+iss.Path, &as); err != nil {
		return "", err
	}
	reg, _ := json.Marshal(map[string]any{"client_name": pl.client, "redirect_uris": []string{pl.redirect}, "token_endpoint_auth_method": "none",
		"grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}})
	res, body, err := e.do(ctx, http.MethodPost, as.Register, "application/json", string(reg), nil)
	if err != nil {
		return "", err
	}
	var client struct {
		ID string `json:"client_id"`
	}
	_ = json.Unmarshal([]byte(body), &client)
	if res.StatusCode != http.StatusCreated || client.ID == "" {
		return "", fmt.Errorf("registration answered %d", res.StatusCode)
	}
	verifier := newID() + newID() + newID() + newID()
	sum := sha256.Sum256([]byte(verifier))
	state := newID()
	q := url.Values{"response_type": {"code"}, "client_id": {client.ID}, "redirect_uri": {pl.redirect}, "state": {state}, "resource": {resource},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}
	res, page, err := e.do(ctx, http.MethodGet, as.Authorize+"?"+q.Encode(), "", "", nil)
	if err != nil || res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the sign-in page: %v", errOr(err, res))
	}
	// The person allows the request with the page's match word in the lab's Semper.
	next, _, err := e.allowOnPage(ctx, pl.provider, as.Authorize, page)
	if err != nil {
		return "", err
	}
	res, _, err = e.do(ctx, http.MethodGet, next, "", "", nil)
	if err != nil {
		return "", err
	}
	back, _ := url.Parse(res.Header.Get("Location"))
	if res.StatusCode != http.StatusSeeOther || back == nil || back.Query().Get("state") != state || back.Query().Get("code") == "" {
		return "", fmt.Errorf("authorize answered %d", res.StatusCode)
	}
	tv := url.Values{"grant_type": {"authorization_code"}, "code": {back.Query().Get("code")}, "client_id": {client.ID},
		"redirect_uri": {pl.redirect}, "code_verifier": {verifier}, "resource": {resource}}
	res, body, err = e.do(ctx, http.MethodPost, as.Token, "application/x-www-form-urlencoded", tv.Encode(), nil)
	if err != nil {
		return "", err
	}
	var tok struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
	}
	_ = json.Unmarshal([]byte(body), &tok)
	if res.StatusCode != http.StatusOK || tok.Access == "" {
		return "", fmt.Errorf("token answered %d", res.StatusCode)
	}
	e.secrets = append(e.secrets, tok.Access, tok.Refresh)
	return tok.Access, nil
}

func errOr(err error, res *http.Response) any {
	if err != nil {
		return err
	}
	return fmt.Sprintf("answered %d", res.StatusCode)
}

// phone pairs the lab's phone and keeps it connected, reading the Inbox and
// answering nothing. A phone an earlier pulse paired is unpaired first.
func (p *pulseRun) phone(ctx context.Context) error {
	e := p.e
	list, err := e.app.ListDevices(ctx, connectrpc.NewRequest(&semperv1.ListDevicesRequest{}))
	if err != nil {
		return err
	}
	for _, d := range list.Msg.Devices {
		if d.Name == showPhone && d.RevokedAt == nil {
			if _, err := e.app.RevokeDevice(ctx, connectrpc.NewRequest(&semperv1.RevokeDeviceRequest{DeviceId: d.Id})); err != nil {
				return err
			}
		}
	}
	ph := &phoneRun{}
	if ph.tlsKey, err = devices.NewKey(); err != nil {
		return err
	}
	if ph.approval, err = devices.NewKey(); err != nil {
		return err
	}
	code, err := e.pair(ctx, ph, link.Device{Key: ph.tlsKey, Name: showPhone, Platform: engine.DevicePlatformIOS, ApprovalKey: link.PublicDER(ph.approval),
		KeyStore: engine.KeyStoreSoftware})
	if err != nil {
		return err
	}
	go keepPhone(ctx, ph)
	p.line("The phone: paired as %q from the QR link's text, check code %s confirmed; it stays connected, reads the Inbox and answers nothing", showPhone, code)
	return nil
}

// keepPhone holds the phone's connection to the device door open, the way
// the app watches the Inbox, so Devices shows it connected.
func keepPhone(ctx context.Context, ph *phoneRun) {
	for ctx.Err() == nil {
		if c, err := link.NewClient(ph.paired, ph.tlsKey); err == nil {
			if stream, err := c.API().WatchEvents(ctx, connectrpc.NewRequest(&semperv1.WatchEventsRequest{})); err == nil {
				for stream.Receive() {
				}
				_ = stream.Close()
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
		}
	}
}

// The showcase's saved group and deadline.
const (
	showGroup = "Launch team"
	showDuty  = "weekly-totals"
)

// person makes what a person would have made in Semper: a saved group across
// three platforms, a star, and a deadline. An earlier pulse's stay as they are.
func (p *pulseRun) person(ctx context.Context) error {
	e := p.e
	groups, err := e.app.ListGroups(ctx, connectrpc.NewRequest(&semperv1.ListGroupsRequest{}))
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(groups.Msg.Groups, func(g *semperv1.Group) bool { return g.Name == showGroup }) {
		if _, err := e.app.SaveGroup(ctx, connectrpc.NewRequest(&semperv1.SaveGroupRequest{Name: showGroup,
			MemberBotKeys: []string{"claude-duet:planner", "meta-muse:studio", "grokbot-official:social"},
			Note:          "You are working on the v2 launch. Answer in one paragraph."})); err != nil {
			return err
		}
	}
	if _, err := e.app.SetFavorite(ctx, connectrpc.NewRequest(&semperv1.SetFavoriteRequest{BotKey: "claude-duet:planner", Starred: true})); err != nil {
		return err
	}
	if _, err := e.app.UpsertDuty(ctx, connectrpc.NewRequest(&semperv1.UpsertDutyRequest{Duty: &semperv1.Duty{Id: showDuty,
		BotKey: "grokbot-official:ledger", Name: "Weekly totals", Schedule: "0 9 * * 1-5", TimeZone: "UTC",
		Expect: semperv1.DutyExpect_DUTY_EXPECT_RECEIPT_OK}})); err != nil {
		return err
	}
	p.line("The person's side: the group %q, planner starred, and a deadline for ledger", showGroup)
	return nil
}

// hooks makes the showcase's two hooks, removing an earlier pulse's: mail
// from the lab's mail server to the Duet stand-in, held until the person's
// Send since the lab's server checks no sender, and a webhook to the Hermes
// mock, whose first three deliveries wait for a click.
func (p *pulseRun) hooks(ctx context.Context) error {
	e := p.e
	list, err := e.app.ListHooks(ctx, connectrpc.NewRequest(&semperv1.ListHooksRequest{}))
	if err != nil {
		return err
	}
	for _, h := range list.Msg.Hooks {
		if h.Name == showMail || h.Name == showWebhook {
			if _, err := e.app.RemoveHook(ctx, connectrpc.NewRequest(&semperv1.RemoveHookRequest{HookId: h.Id})); err != nil {
				return err
			}
		}
	}
	var mailboxID string
	boxes, err := e.app.ListMailboxes(ctx, connectrpc.NewRequest(&semperv1.ListMailboxesRequest{}))
	if err != nil {
		return err
	}
	for _, mb := range boxes.Msg.Mailboxes {
		if mb.Address == mailAddress {
			mailboxID = mb.Id
		}
	}
	if mailboxID == "" {
		res, err := e.app.ConnectMailbox(ctx, connectrpc.NewRequest(&semperv1.ConnectMailboxRequest{Preset: "other", Address: mailAddress,
			Host: imapHost, Port: imapPort, AppPassword: e.sec.MailPassword}))
		if err != nil {
			return err
		}
		mailboxID = res.Msg.Mailbox.Id
	}
	target := p.planner
	if target == "" {
		target = hermesAgent
	}
	if _, err := e.saveHook(ctx, &semperv1.Hook{Name: showMail, Kind: semperv1.HookKind_HOOK_KIND_EMAIL, SourceId: mailboxID,
		Rule: &semperv1.HookRule{From: []string{showMailFrom}}, BotKey: target, Note: showMailNote}); err != nil {
		return err
	}
	res, err := e.app.SaveHook(ctx, connectrpc.NewRequest(&semperv1.SaveHookRequest{Hook: &semperv1.Hook{Name: showWebhook,
		Kind: semperv1.HookKind_HOOK_KIND_WEBHOOK, BotKey: hermesAgent, Note: webhookNote}}))
	if err != nil {
		return err
	}
	p.hook.secret = res.Msg.Secret
	e.secrets = append(e.secrets, p.hook.secret)
	h, err := e.turnOn(ctx, res.Msg.Hook.Id)
	if err != nil {
		return err
	}
	p.hook.url, p.hook.ok = h.Url, true
	p.line("Hooks: %q (mail from %s on the lab's mail server, to %s) and %q (a signed webhook at %s, to %s); each fires every %d beats",
		showMail, showMailFrom, target, showWebhook, h.Url, hermesAgent, hooksEvery)
	p.fireHooks(ctx)
	return nil
}

// fireHooks sends one mail and one webhook delivery.
func (p *pulseRun) fireHooks(ctx context.Context) {
	if !p.hook.ok {
		return
	}
	e := p.e
	n := p.beats/hooksEvery + 1
	subject := fmt.Sprintf("Weekly numbers, issue %d", n)
	msg := "From: Lab News <" + showMailFrom + ">\r\nTo: " + mailAddress + "\r\nSubject: " + subject +
		"\r\nDate: " + time.Now().Format(time.RFC1123Z) + "\r\nMessage-ID: <" + newID() + "@example.org>\r\n\r\nSign-ups rose 4% this week. The lab's showcase sent this.\r\n"
	if err := e.sendMail(msg); err != nil {
		p.l.say("%s The mail hook: SMTP to %s: %v", stamp(), smtpAddr, err)
	} else {
		p.l.say("%s Sent %q to %s: the mail hook holds it until you click Send", stamp(), subject, mailAddress)
	}
	body := fmt.Sprintf(`{"event":"deploy.finished","n":%d}`, n)
	if code, err := e.deliver(ctx, p.hook.url, p.hook.secret, body); err != nil || code != http.StatusOK {
		p.l.say("%s The webhook: %v (%d)", stamp(), err, code)
	} else {
		p.l.say("%s Delivered %s to the webhook", stamp(), body)
	}
}

// beat is one pulse: every stand-in picks up what waits for it and reports
// back, one of them works, and each asks when no question of its waits.
// Every few beats the hooks fire.
func (p *pulseRun) beat(ctx context.Context) {
	asked := map[string]bool{}
	if snap, err := p.e.app.GetSnapshot(ctx, connectrpc.NewRequest(&semperv1.GetSnapshotRequest{})); err == nil {
		for _, in := range snap.Msg.Interrupts {
			if in.GetAsk() != nil {
				asked[in.BotKey] = true
			}
		}
	} else {
		p.l.say("%s Could not read the Inbox: %v", stamp(), err)
	}
	for i, a := range p.agents {
		did, err := a.Beat(ctx, i == p.beats%len(p.agents), asked[a.BotKey])
		for _, d := range did {
			p.l.say("%s %s", stamp(), d)
		}
		if err != nil {
			p.l.say("%s %s: %v", stamp(), a.Name, err)
		}
	}
	if p.beats > 0 && p.beats%hooksEvery == 0 {
		p.fireHooks(ctx)
		p.noSecretInLogs()
	}
	p.beats++
	p.st.Beats = p.beats
	p.save()
}

// noSecretInLogs checks the lab Semper's log and the pulse's own for every
// secret the pulse holds.
func (p *pulseRun) noSecretInLogs() {
	semperLog, _ := os.ReadFile(p.l.path("semper.log"))
	own, _ := os.ReadFile(p.l.path(pulseLog))
	n := 0
	for _, s := range p.e.secrets {
		if s == "" {
			continue
		}
		n++
		if strings.Contains(string(semperLog), s) || strings.Contains(string(own), s) {
			p.l.say("%s A log holds one of the pulse's secrets. Stop the lab with make lab-down.", stamp())
			return
		}
	}
	if p.st.State != "ready" {
		p.line("No secret in the logs: the %d secrets the pulse holds are in neither Semper's log nor its own", n)
	}
}

// patientTries is how many times a stand-in sends one request that Semper
// refuses with 429.
const patientTries = 8

// patient waits out Semper's 429, as Retry-After says (10 s from Semper's
// door), then sends the same request again, up to patientTries times. The
// pulse signs three platforms in at once, a burst real platforms spread
// over days, and meets the door's shared OAuth bucket; the limit stays as
// it is (DECISIONS 253).
type patient struct{ next http.RoundTripper }

func (p patient) RoundTrip(r *http.Request) (*http.Response, error) {
	for try := 1; ; try++ {
		res, err := p.next.RoundTrip(r)
		if err != nil || res.StatusCode != http.StatusTooManyRequests || try >= patientTries || (r.Body != nil && r.GetBody == nil) {
			return res, err
		}
		wait := 10 * time.Second
		if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && s >= 0 && s <= 60 {
			wait = time.Duration(s) * time.Second
		}
		res.Body.Close()
		select {
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-time.After(wait):
		}
		if r.GetBody != nil {
			body, err := r.GetBody()
			if err != nil {
				return nil, err
			}
			r = r.Clone(r.Context())
			r.Body = body
		}
	}
}
