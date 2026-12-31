package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	connectrpc "connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
)

// The connector's part of the lab: Claude Duet's side played from here.
const (
	duet        = "claude-duet"
	duetSlug    = "duet"
	duetBack    = "https://claude.ai/api/mcp/auth_callback" // never followed: the test reads the code from the redirect
	labAgent    = "planner"
	labBotKey   = duet + ":" + labAgent
	labQuestion = "Which day suits the review?"
	heldWords   = "The review notes are in the shared folder."
)

// connectorRun is what the connector's steps leave for the phone's.
type connectorRun struct {
	base    string // https://<id>.relay.localhost
	token   string // the access token: never printed
	pageID  string // the sign-in page's request id: never printed
	session *mcp.ClientSession
	askID   string // the planner's ask, for the phone to answer
}

func (e *e2e) connectorSteps(ctx context.Context) {
	r := e.r
	if !r.check("relay", func() (string, error) {
		res, body, err := e.do(ctx, http.MethodGet, "https://connect."+relayDomain+"/v1/health", "", "", nil)
		if err != nil {
			return "", err
		}
		if res.StatusCode != http.StatusOK || strings.TrimSpace(body) != "ok" {
			return "", fmt.Errorf("connect.%s/v1/health answered %d", relayDomain, res.StatusCode)
		}
		return fmt.Sprintf("the relay built from deploy/relay answers on 127.0.0.1:443 as connect.%s, its certificate from %s", relayDomain, issuer(res.TLS)), nil
	}) {
		r.skipped("connector", "the relay is down, so nothing reaches the connector")
		return
	}

	c := &connectorRun{}
	if !r.check("duet on", func() (string, error) {
		if _, err := e.app.TurnOnConnector(ctx, connectrpc.NewRequest(&semperv1.TurnOnConnectorRequest{Provider: duet})); err != nil {
			return "", err
		}
		var st *semperv1.ConnectorSetup
		err := poll(ctx, 3*time.Minute, func() (bool, error) {
			res, err := e.app.GetConnectorSetup(ctx, connectrpc.NewRequest(&semperv1.GetConnectorSetupRequest{Provider: duet}))
			if err != nil {
				return false, err
			}
			st = res.Msg.Setup
			if st.Relay != nil && st.Relay.State == "ready" {
				return true, nil
			}
			if st.Relay != nil && st.Relay.Words != "" {
				return false, errors.New(st.Relay.State + ": " + st.Relay.Words)
			}
			return false, nil
		})
		if err != nil {
			return "", fmt.Errorf("the address is not ready: %w", err)
		}
		if st.PublicDoor != "relay" || !strings.HasSuffix(st.Relay.Host, "."+relayDomain) {
			return "", fmt.Errorf("the door is %q at %q, want the relay", st.PublicDoor, st.Relay.Host)
		}
		c.base = "https://" + st.Relay.Host
		if st.ConnectorUrl != c.base+"/mcp/"+duetSlug {
			return "", fmt.Errorf("the connector's address is %q", st.ConnectorUrl)
		}
		return "Duet is on. Your address is ready: " + st.ConnectorUrl, nil
	}) {
		r.skipped("connector", "Duet's address never got ready, so the steps that use it cannot run")
		return
	}

	if !r.check("certificate", func() (string, error) {
		res, _, err := e.do(ctx, http.MethodGet, c.base+"/.well-known/oauth-protected-resource/mcp/"+duetSlug, "", "", nil)
		if err != nil {
			return "", err
		}
		root := rootOf(res.TLS)
		if root == nil || !strings.Contains(issuer(res.TLS), "Pebble") {
			return "", fmt.Errorf("the address's certificate is from %q, want the lab's Pebble", issuer(res.TLS))
		}
		return fmt.Sprintf("%s has a certificate from %s (ACME, TLS-ALPN-01 through the relay), ending at %s", strings.TrimPrefix(c.base, "https://"), issuer(res.TLS), root.Subject.CommonName), nil
	}) {
		return
	}

	r.check("door check", func() (string, error) {
		res, err := e.app.GetConnectorSetup(ctx, connectrpc.NewRequest(&semperv1.GetConnectorSetupRequest{Provider: duet, CheckDoor: true}))
		if err != nil {
			return "", err
		}
		d := res.Msg.Setup.Door
		if d == nil || !d.Ok {
			return "", fmt.Errorf("the door check failed: %v", d)
		}
		return d.Words, nil
	})

	if !e.connectorOAuth(ctx, c) {
		r.skipped("mcp", "no token, so no MCP call")
		return
	}
	if !e.connectorMCP(ctx, c) {
		return
	}
	e.connector = c
	e.relayLog(ctx, c)
	r.skipped("funnel", "Tailscale Funnel needs a tailnet and a Tailscale sign-in; the lab has no stand-in for it. Its Go tests cover the commands Semper shows (internal/official).")
	e.otherOn(ctx)
}

// otherOn turns on "Another MCP agent", the door real MCP clients use in
// the lab (docs/LAB.md): Claude Code, MCP Inspector.
func (e *e2e) otherOn(ctx context.Context) {
	var u string
	if e.r.check("another mcp agent", func() (string, error) {
		res, err := e.app.TurnOnConnector(ctx, connectrpc.NewRequest(&semperv1.TurnOnConnectorRequest{Provider: "mcp-agent"}))
		if err != nil {
			return "", err
		}
		u = res.Msg.Setup.ConnectorUrl
		if !strings.HasSuffix(u, "/mcp/other") {
			return "", fmt.Errorf("its address is %q", u)
		}
		_, _, err = e.do(ctx, http.MethodGet, strings.Replace(u, "/mcp/", "/.well-known/oauth-protected-resource/mcp/", 1), "", "", nil)
		if err != nil {
			return "", err
		}
		return "on at " + u + ", for real MCP clients (docs/LAB.md)", nil
	}) {
		fmt.Fprintf(e.r.out, "      claude mcp add --transport http semper-lab %s   (with NODE_EXTRA_CA_CERTS=%s)\n", u, e.l.path("roots.pem"))
	}
}

// connectorOAuth signs in the way Claude Duet does: discovery from the
// 401, the two metadata documents, dynamic registration, authorization with
// PKCE and the person's one-time code, and the token.
func (e *e2e) connectorOAuth(ctx context.Context, c *connectorRun) bool {
	r := e.r
	resource := c.base + "/mcp/" + duetSlug
	var as struct {
		Issuer    string   `json:"issuer"`
		Authorize string   `json:"authorization_endpoint"`
		Token     string   `json:"token_endpoint"`
		Register  string   `json:"registration_endpoint"`
		PKCE      []string `json:"code_challenge_methods_supported"`
	}
	if !r.check("oauth discovery", func() (string, error) {
		res, _, err := e.do(ctx, http.MethodPost, resource, "application/json", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
			map[string]string{"Accept": "application/json, text/event-stream"})
		if err != nil {
			return "", err
		}
		challenge := res.Header.Get("WWW-Authenticate")
		_, prmURL, ok := strings.Cut(challenge, `resource_metadata="`)
		prmURL, _, _ = strings.Cut(prmURL, `"`)
		if res.StatusCode != http.StatusUnauthorized || !ok || !strings.HasPrefix(prmURL, c.base+"/") {
			return "", fmt.Errorf("an unsigned call answered %d with %q, want 401 naming the resource metadata", res.StatusCode, challenge)
		}
		var prm struct {
			Resource string   `json:"resource"`
			Servers  []string `json:"authorization_servers"`
		}
		if err := e.getJSON(ctx, prmURL, &prm); err != nil {
			return "", err
		}
		if prm.Resource != resource || len(prm.Servers) != 1 {
			return "", fmt.Errorf("the resource metadata names %q and %v", prm.Resource, prm.Servers)
		}
		iss, _ := url.Parse(prm.Servers[0])
		asURL := c.base + "/.well-known/oauth-authorization-server" + iss.Path
		if err := e.getJSON(ctx, asURL, &as); err != nil {
			return "", err
		}
		if as.Issuer != prm.Servers[0] || !slices.Contains(as.PKCE, "S256") || as.Register == "" {
			return "", fmt.Errorf("the server metadata = issuer %q, PKCE %v, registration %q", as.Issuer, as.PKCE, as.Register)
		}
		return "401 from " + strings.TrimPrefix(resource, c.base) + ", then the resource metadata (RFC 9728) and the server metadata (RFC 8414), with S256 PKCE", nil
	}) {
		return false
	}

	var clientID string
	if !r.check("dynamic registration", func() (string, error) {
		reg, _ := json.Marshal(map[string]any{"client_name": "Claude Duet", "redirect_uris": []string{duetBack}, "token_endpoint_auth_method": "none",
			"grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}})
		res, body, err := e.do(ctx, http.MethodPost, as.Register, "application/json", string(reg), nil)
		if err != nil {
			return "", err
		}
		var out struct {
			ID string `json:"client_id"`
		}
		_ = json.Unmarshal([]byte(body), &out)
		if res.StatusCode != http.StatusCreated || out.ID == "" {
			return "", fmt.Errorf("registration answered %d", res.StatusCode)
		}
		clientID = out.ID
		return "registered as Claude Duet with claude.ai's callback (RFC 7591)", nil
	}) {
		return false
	}

	verifier := newID() + newID() + newID() + newID() // 64 characters
	sum := sha256.Sum256([]byte(verifier))
	state := newID()
	q := url.Values{"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {duetBack}, "state": {state}, "resource": {resource},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}
	var code string
	if !r.check("authorization", func() (string, error) {
		res, body, err := e.do(ctx, http.MethodGet, as.Authorize+"?"+q.Encode(), "", "", nil)
		if err != nil {
			return "", err
		}
		if res.StatusCode != http.StatusOK {
			return "", fmt.Errorf("the sign-in page answered %d", res.StatusCode)
		}
		// The person allows the request in the lab's Semper, beside the
		// same match word. Only the lab's scratch Semper; the real one is
		// never asked (docs/LAB.md).
		next, pageID, err := e.allowOnPage(ctx, duet, as.Authorize, body)
		if err != nil {
			return "", err
		}
		c.pageID = pageID
		res, _, err = e.do(ctx, http.MethodGet, next, "", "", nil)
		if err != nil {
			return "", err
		}
		back, _ := url.Parse(res.Header.Get("Location"))
		if res.StatusCode != http.StatusSeeOther || back == nil || !strings.HasPrefix(back.String(), duetBack) || back.Query().Get("state") != state {
			return "", fmt.Errorf("authorize answered %d", res.StatusCode)
		}
		code = back.Query().Get("code")
		if code == "" {
			return "", errors.New("the redirect carries no code")
		}
		return "the sign-in page waits with a match word, the person picks that word in the lab's Semper and allows it, and the page goes on; the redirect to claude.ai carries the code and is not followed", nil
	}) {
		return false
	}

	return r.check("token", func() (string, error) {
		// One exchange: a code is spent by its first use, right or wrong,
		// and a second use revokes the connection (OAuth 2.1, 4.1.3).
		tv := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {clientID},
			"redirect_uri": {duetBack}, "code_verifier": {verifier}, "resource": {resource}}
		res, body, err := e.do(ctx, http.MethodPost, as.Token, "application/x-www-form-urlencoded", tv.Encode(), nil)
		if err != nil {
			return "", err
		}
		var tok struct {
			Access  string `json:"access_token"`
			Type    string `json:"token_type"`
			Refresh string `json:"refresh_token"`
			Problem string `json:"error_description"`
		}
		_ = json.Unmarshal([]byte(body), &tok)
		if res.StatusCode != http.StatusOK || tok.Access == "" {
			return "", fmt.Errorf("token answered %d: %s", res.StatusCode, tok.Problem)
		}
		c.token = tok.Access
		e.secrets = append(e.secrets, tok.Access, tok.Refresh)
		refresh := "no refresh token"
		if tok.Refresh != "" {
			refresh = "a refresh token"
		}
		return fmt.Sprintf("the code and its PKCE verifier got a %s access token and %s (neither shown)", tok.Type, refresh), nil
	})
}

// connectorMCP calls the tools the way Duet does, and picks up a message
// the person sent while the agent was away.
func (e *e2e) connectorMCP(ctx context.Context, c *connectorRun) bool {
	r := e.r
	if !r.check("tools/list", func() (string, error) {
		cl := mcp.NewClient(&mcp.Implementation{Name: "semper-lab-duet", Version: "1"}, nil)
		s, err := cl.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: c.base + "/mcp/" + duetSlug,
			HTTPClient: &http.Client{Transport: bearer{next: e.net.Transport, token: c.token}, Timeout: 30 * time.Second}, MaxRetries: -1}, nil)
		if err != nil {
			return "", err
		}
		c.session = s
		list, err := s.ListTools(ctx, &mcp.ListToolsParams{})
		if err != nil {
			return "", err
		}
		var names []string
		for _, t := range list.Tools {
			names = append(names, t.Name)
		}
		for _, want := range []string{"semper_checkin", "semper_ask", "semper_ask_approval", "semper_answers", "semper_report", "semper_suggest"} {
			if !slices.Contains(names, want) {
				return "", fmt.Errorf("the tools are %v, without %s", names, want)
			}
		}
		return strings.Join(names, ", "), nil
	}) {
		return false
	}

	before := map[string]bool{}
	if snap, err := e.app.GetSnapshot(ctx, connectrpc.NewRequest(&semperv1.GetSnapshotRequest{})); err == nil {
		for _, in := range snap.Msg.Interrupts {
			before[in.Id] = true
		}
	}
	if !r.check("tool call", func() (string, error) {
		if _, err := e.callTool(ctx, c.session, "semper_checkin", map[string]any{"agent": labAgent, "run_title": "Lab review"}); err != nil {
			return "", err
		}
		if _, err := e.callTool(ctx, c.session, "semper_ask", map[string]any{"agent": labAgent, "question": labQuestion, "options": []string{"Tuesday", "Thursday"}}); err != nil {
			return "", err
		}
		err := poll(ctx, 20*time.Second, func() (bool, error) {
			snap, err := e.app.GetSnapshot(ctx, connectrpc.NewRequest(&semperv1.GetSnapshotRequest{}))
			if err != nil {
				return false, err
			}
			for _, in := range snap.Msg.Interrupts {
				if in.BotKey == labBotKey && !before[in.Id] && in.GetAsk() != nil {
					c.askID = in.Id
					return true, nil
				}
			}
			return false, nil
		})
		if err != nil {
			return "", fmt.Errorf("the ask never reached the Inbox: %w", err)
		}
		return fmt.Sprintf("semper_checkin, then semper_ask %q: in the lab's Inbox as %s", labQuestion, labBotKey), nil
	}) {
		return false
	}

	if !r.check("held answer", func() (string, error) {
		send, err := e.app.SendPrompt(ctx, connectrpc.NewRequest(&semperv1.SendPromptRequest{BotKey: labBotKey, Text: heldWords,
			ClientRequestId: newID(), Client: semperv1.Client_CLIENT_BROWSER}))
		if err != nil {
			return "", err
		}
		if send.Msg.Error != "" {
			return "", errors.New(send.Msg.Error)
		}
		err = poll(ctx, 20*time.Second, func() (bool, error) {
			res, err := e.callTool(ctx, c.session, "semper_answers", map[string]any{"agent": labAgent})
			if err != nil {
				return false, err
			}
			b, _ := json.Marshal(res.StructuredContent)
			return strings.Contains(string(b), heldWords), nil
		})
		if err != nil {
			return "", fmt.Errorf("semper_answers never handed the message over: %w", err)
		}
		return "the person's message waited in Semper and semper_answers handed it over", nil
	}) {
		return false
	}
	return e.suggested(ctx, c)
}

// relayLog reads the relay's own log: it carries hosts and byte counts,
// never a path, tool, code or token.
func (e *e2e) relayLog(ctx context.Context, c *connectorRun) {
	e.r.check("relay log", func() (string, error) {
		out, err := e.l.composeOutput(ctx, "logs", "--no-color", "relay")
		if err != nil {
			return "", fmt.Errorf("docker compose logs relay: %w", err)
		}
		lines := strings.Count(strings.TrimSpace(out), "\n") + 1
		if strings.TrimSpace(out) == "" {
			return "", errors.New("the relay logged nothing")
		}
		if found := contains(out, "/mcp/", "/oauth/", "semper_", "Bearer", "smp_req_", "code_verifier", labQuestion, heldWords, c.token, c.pageID); len(found) > 0 {
			for i := range found {
				if found[i] == c.token || found[i] == c.pageID {
					found[i] = "a secret"
				}
			}
			return "", fmt.Errorf("the relay's log carries %v", found)
		}
		return fmt.Sprintf("%d lines, none with a path, tool name, code or token", lines), nil
	})
}

var (
	pageIDRe    = regexp.MustCompile(`request=(smp_req_[A-Za-z0-9_-]+)`)
	pageMatchRe = regexp.MustCompile(`class="match">([a-z]+)<`)
)

// allowOnPage is the person at the sign-in page and at Semper (DECISIONS
// 283, 310): it reads the page's request id and match word, picks that word
// in the lab's Semper, and clicks Allow. It returns where the
// page goes on, and the page's id, which is kept with the secrets.
func (e *e2e) allowOnPage(ctx context.Context, platform, authorize, page string) (string, string, error) {
	id, match := pageIDRe.FindStringSubmatch(page), pageMatchRe.FindStringSubmatch(page)
	if id == nil || match == nil {
		return "", "", errors.New("the sign-in page shows no request to allow")
	}
	e.secrets = append(e.secrets, id[1])
	list, err := e.app.ListConnectionRequests(ctx, connectrpc.NewRequest(&semperv1.ListConnectionRequestsRequest{}))
	if err != nil {
		return "", "", err
	}
	for _, q := range list.Msg.Requests {
		if q.Provider == platform && slices.Contains(q.Words, match[1]) {
			if _, err := e.app.AllowConnection(ctx, connectrpc.NewRequest(&semperv1.AllowConnectionRequest{Provider: platform, Match: match[1]})); err != nil {
				return "", "", err
			}
			return strings.TrimSuffix(authorize, "/authorize") + "/continue?request=" + id[1], id[1], nil
		}
	}
	return "", "", errors.New("the lab's Semper offers no word like the page's")
}

func (e *e2e) callTool(ctx context.Context, s *mcp.ClientSession, name string, args map[string]any) (*mcp.CallToolResult, error) {
	res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if res.IsError {
		var words []string
		for _, ct := range res.Content {
			if t, ok := ct.(*mcp.TextContent); ok {
				words = append(words, t.Text)
			}
		}
		return nil, fmt.Errorf("%s: %s", name, strings.Join(words, " "))
	}
	return res, nil
}

// do is one request from outside, never following a redirect.
func (e *e2e) do(ctx context.Context, method, u, ctype, body string, headers map[string]string) (*http.Response, string, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, strings.NewReader(body))
	if err != nil {
		return nil, "", err
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	hc := &http.Client{Transport: e.net.Transport, Timeout: e.net.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := hc.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	return res, string(b), err
}

func (e *e2e) getJSON(ctx context.Context, u string, into any) error {
	res, body, err := e.do(ctx, http.MethodGet, u, "", "", nil)
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %d", u, res.StatusCode)
	}
	return json.Unmarshal([]byte(body), into)
}

type bearer struct {
	next  http.RoundTripper
	token string
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.next.RoundTrip(r)
}
