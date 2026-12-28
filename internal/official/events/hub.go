package events

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/ident"
	"github.com/dalton-hq/semper/internal/official"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
	"github.com/dalton-hq/semper/internal/secrets"
	"github.com/dalton-hq/semper/internal/usage"
)

// EventName is Semper's one event.
const EventName = official.EventAnswersWaiting

// Caps and lifetimes.
const (
	MaxSubscriptions = 20                 // per platform
	DefaultTTL       = 7 * 24 * time.Hour // until the platform must subscribe again
	minTTL           = time.Hour
	maxAnswer        = 4 << 10
)

// Policy is where events may go: https on port 443, on one of the hosts or
// under one. MCP Events names no host, so these are OpenAI's own, and a
// subscription elsewhere is refused (DECISIONS 201): if a real dot's
// address is elsewhere, its first live use shows it, and it is added then.
type Policy struct {
	Domains []string
}

// DefaultPolicy is OpenAI's own domains.
var DefaultPolicy = Policy{Domains: []string{"chatgpt.com", "openai.com"}}

// Check says why Semper will not post to an address, or nil.
func (p Policy) Check(raw string) error {
	u, err := url.Parse(raw)
	switch {
	case err != nil:
		return errors.New("delivery.url is not an address")
	case u.Scheme != "https" || u.User != nil || u.Fragment != "" || (u.Port() != "" && u.Port() != "443"):
		return errors.New("delivery.url must be https on port 443, with no name or password")
	}
	host := strings.ToLower(u.Hostname())
	for _, d := range p.Domains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return nil
		}
	}
	return fmt.Errorf("events go only to %s and names under them, not to %s", strings.Join(p.Domains, " and "), host)
}

// Subscription is one platform's standing request to be woken.
type Subscription struct {
	ID            string
	Provider      provider.ID
	Grant         string
	Agent         string
	Event         string
	URL           string
	CreatedAt     time.Time
	RefreshBefore time.Time
}

// Store keeps subscriptions; never their secrets.
type Store interface {
	Put(ctx context.Context, s Subscription) error
	Delete(ctx context.Context, id string) error
	ByAgent(ctx context.Context, p provider.ID, agent string) ([]Subscription, error)
	All(ctx context.Context, p provider.ID) ([]Subscription, error)
}

// Secrets keeps each subscription's signing secret: the OS keychain.
type Secrets interface {
	Secret(id string) (string, error)  // "" when none
	SetSecret(id, secret string) error // "" forgets it
}

// Options configures a Hub.
type Options struct {
	Platform connector.Platform
	Store    Store
	Secrets  Secrets
	Policy   Policy
	// Live reports whether an OAuth grant is a live connection of the
	// platform: a revoked one has no subscriptions.
	Live     func(ctx context.Context, grant string) bool
	Client   *http.Client // tests pass a TLS test server's
	Registry *secrets.Registry
	Now      func() time.Time
	NewID    func() string // event ids; tests make them fixed
	Logger   *slog.Logger
	Version  string
}

// Hub answers MCP Events' methods for one platform and wakes its agents.
// It is official.Events and connector.Waker.
type Hub struct {
	opt    Options
	client *http.Client
	mu     sync.Mutex // one subscribe at a time
}

var (
	_ official.Events = (*Hub)(nil)
	_ connector.Waker = (*Hub)(nil)
)

// New returns a hub.
func New(o Options) *Hub {
	if len(o.Policy.Domains) == 0 {
		o.Policy = DefaultPolicy
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.NewID == nil {
		o.NewID = func() string {
			b := make([]byte, 12)
			_, _ = rand.Read(b)
			return "evt_" + hex.EncodeToString(b)
		}
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.Registry == nil {
		o.Registry = secrets.Default
	}
	if o.Live == nil {
		o.Live = func(context.Context, string) bool { return true }
	}
	c := &http.Client{Timeout: 10 * time.Second}
	if o.Client != nil {
		cp := *o.Client
		c = &cp
		if c.Timeout == 0 {
			c.Timeout = 10 * time.Second
		}
	}
	c.Jar = nil
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Hub{opt: o, client: c}
}

// Definition is answers_waiting as events/list gives it.
func Definition() map[string]any { return official.AnswersWaiting("webhook") }

// List answers events/list.
func (h *Hub) List(context.Context) (any, *official.RPCError) {
	return map[string]any{"events": []any{Definition()}}, nil
}

type subscribeParams struct {
	Name      string `json:"name"`
	Arguments struct {
		Agent string `json:"agent"`
	} `json:"arguments"`
	Delivery struct {
		Mode   string `json:"mode"`
		URL    string `json:"url"`
		Secret string `json:"secret"`
	} `json:"delivery"`
	TTLMS *int64 `json:"ttlMs"`
}

func invalid(msg string) *official.RPCError {
	return &official.RPCError{Code: official.CodeInvalidParams, Message: msg}
}

// CodeCallback is MCP Events' CallbackEndpointError.
const CodeCallback = -32015

func (h *Hub) read(raw json.RawMessage) (subscribeParams, string, *official.RPCError) {
	var p subscribeParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, "", invalid("params are not the shape events/subscribe takes")
	}
	if p.Name != EventName {
		return p, "", invalid("Semper has one event: " + EventName)
	}
	agent, err := normalize.AgentKey(p.Arguments.Agent)
	if err != nil {
		return p, "", invalid("arguments.agent: " + err.Error())
	}
	if p.Delivery.Mode != "webhook" {
		return p, "", invalid("Semper delivers by webhook only")
	}
	if err := h.opt.Policy.Check(p.Delivery.URL); err != nil {
		return p, "", invalid(err.Error())
	}
	return p, agent, nil
}

// subID is deterministic: one connection, one agent, one address.
func subID(grant, agent, addr string) string {
	sum := sha256.Sum256([]byte(grant + "\x00" + EventName + "\x00" + agent + "\x00" + addr))
	return "sub_" + hex.EncodeToString(sum[:12])
}

// Subscribe answers events/subscribe: checks the request, checks the
// callback answers its challenge, and keeps the subscription.
func (h *Hub) Subscribe(ctx context.Context, grant string, raw json.RawMessage) (any, *official.RPCError) {
	p, agent, rerr := h.read(raw)
	if rerr != nil {
		return nil, rerr
	}
	if _, err := ParseSecret(p.Delivery.Secret); err != nil {
		return nil, invalid(err.Error())
	}
	h.opt.Registry.Add(p.Delivery.Secret)
	if !h.opt.Live(ctx, grant) {
		return nil, &official.RPCError{Code: official.CodeInvalidParams, Message: "this connection was revoked in Semper"}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	id := subID(grant, agent, p.Delivery.URL)
	all, err := h.opt.Store.All(ctx, h.opt.Platform.ID)
	if err != nil {
		return nil, &official.RPCError{Code: official.CodeInternal, Message: "Semper could not read its subscriptions"}
	}
	if !slices.ContainsFunc(all, func(s Subscription) bool { return s.ID == id }) && len(all) >= MaxSubscriptions {
		return nil, invalid(fmt.Sprintf("Semper keeps at most %d subscriptions", MaxSubscriptions))
	}
	if reason := h.verify(ctx, id, p.Delivery.URL, p.Delivery.Secret); reason != "" {
		return nil, &official.RPCError{Code: CodeCallback, Message: "the callback did not answer Semper's challenge", Data: map[string]string{"reason": reason}}
	}
	now := h.opt.Now()
	ttl := DefaultTTL
	if p.TTLMS != nil && *p.TTLMS > 0 {
		ttl = min(max(time.Duration(*p.TTLMS)*time.Millisecond, minTTL), DefaultTTL)
	}
	s := Subscription{ID: id, Provider: h.opt.Platform.ID, Grant: grant, Agent: agent, Event: EventName, URL: p.Delivery.URL, CreatedAt: now, RefreshBefore: now.Add(ttl)}
	if err := h.opt.Secrets.SetSecret(id, p.Delivery.Secret); err != nil {
		h.opt.Logger.Warn("could not keep a subscription's secret", "subscription", id, "err", err)
		return nil, &official.RPCError{Code: official.CodeInternal, Message: "Semper could not keep the secret"}
	}
	if err := h.opt.Store.Put(ctx, s); err != nil {
		return nil, &official.RPCError{Code: official.CodeInternal, Message: "Semper could not keep the subscription"}
	}
	h.opt.Logger.Info("a dot subscribed", "subscription", id, "agent", agent, "host", hostOf(p.Delivery.URL))
	return map[string]any{"id": id, "refreshBefore": s.RefreshBefore.UTC().Format(time.RFC3339), "cursor": nil, "truncated": false}, nil
}

// Unsubscribe answers events/unsubscribe. It is idempotent.
func (h *Hub) Unsubscribe(ctx context.Context, grant string, raw json.RawMessage) (any, *official.RPCError) {
	var p subscribeParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, invalid("params are not the shape events/unsubscribe takes")
	}
	agent, err := normalize.AgentKey(p.Arguments.Agent)
	if err != nil {
		return map[string]any{}, nil
	}
	id := subID(grant, agent, p.Delivery.URL)
	h.drop(ctx, id)
	return map[string]any{}, nil
}

// DropAll forgets every subscription of the platform and its secret: the
// platform was turned off.
func (h *Hub) DropAll(ctx context.Context) {
	all, err := h.opt.Store.All(ctx, h.opt.Platform.ID)
	if err != nil {
		h.opt.Logger.Warn("could not read subscriptions to drop them", "err", err)
		return
	}
	for _, s := range all {
		h.drop(ctx, s.ID)
	}
}

func (h *Hub) drop(ctx context.Context, id string) {
	if err := h.opt.Store.Delete(ctx, id); err != nil {
		h.opt.Logger.Warn("could not drop a subscription", "subscription", id, "err", err)
	}
	if err := h.opt.Secrets.SetSecret(id, ""); err != nil {
		h.opt.Logger.Warn("could not forget a subscription's secret", "subscription", id, "err", err)
	}
}

// post signs and sends one body, once.
func (h *Hub) post(ctx context.Context, subID, addr, secret, msgID string, body []byte, call string) (*http.Response, []byte, error) {
	if err := h.opt.Policy.Check(addr); err != nil {
		return nil, nil, err
	}
	ts := h.opt.Now().Unix()
	sig, err := Sign(secret, msgID, ts, body)
	if err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, addr, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("webhook-id", msgID)
	req.Header.Set("webhook-timestamp", fmt.Sprint(ts))
	req.Header.Set("webhook-signature", sig)
	req.Header.Set("X-MCP-Subscription-Id", subID)
	req.Header.Set("User-Agent", ident.UserAgent(h.opt.Version))
	usage.Counter{Tool: string(h.opt.Platform.ID)}.Call(call)
	res, err := h.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	return res, b, nil
}

// verify posts MCP Events' challenge and checks it comes back: the reason
// it did not, or "".
func (h *Hub) verify(ctx context.Context, id, addr, secret string) string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	challenge := hex.EncodeToString(b)
	body, _ := json.Marshal(map[string]string{"type": "verification", "challenge": challenge})
	res, out, err := h.post(ctx, id, addr, secret, "msg_verification_"+hex.EncodeToString(b[:8]), body, official.VerifyCall)
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return "timeout"
		}
		return "unreachable"
	}
	var echo struct {
		Challenge string `json:"challenge"`
	}
	if res.StatusCode/100 != 2 || json.Unmarshal(out, &echo) != nil || subtle.ConstantTimeCompare([]byte(echo.Challenge), []byte(challenge)) != 1 {
		return "challenge_failed"
	}
	return ""
}

// live is an agent's subscriptions that can be used now.
func (h *Hub) live(ctx context.Context, agent string) []Subscription {
	subs, err := h.opt.Store.ByAgent(ctx, h.opt.Platform.ID, agent)
	if err != nil {
		h.opt.Logger.Warn("could not read subscriptions", "agent", agent, "err", err)
		return nil
	}
	now := h.opt.Now()
	var out []Subscription
	for _, s := range subs {
		switch {
		case !now.Before(s.RefreshBefore):
			continue // ChatGPT did not renew it
		case !h.opt.Live(ctx, s.Grant):
			h.drop(ctx, s.ID) // its connection was revoked
			continue
		}
		out = append(out, s)
	}
	return out
}

// Subscribed reports whether an agent can be woken.
func (h *Hub) Subscribed(agent string) bool {
	return len(h.live(context.Background(), agent)) > 0
}

// Subscriptions is a platform's live subscriptions, for Settings.
func (h *Hub) Subscriptions(ctx context.Context) ([]Subscription, error) {
	all, err := h.opt.Store.All(ctx, h.opt.Platform.ID)
	if err != nil {
		return nil, err
	}
	now := h.opt.Now()
	var out []Subscription
	for _, s := range all {
		if now.Before(s.RefreshBefore) && h.opt.Live(ctx, s.Grant) {
			out = append(out, s)
		}
	}
	return out, nil
}

// Wake posts answers_waiting to an agent's subscriptions, once each. It is
// never sent again when the result is unclear: a second wake could start a
// second run.
func (h *Hub) Wake(ctx context.Context, agent string) connector.WakeResult {
	subs := h.live(ctx, agent)
	if len(subs) == 0 {
		return connector.WakeResult{Words: "Nothing subscribed for " + agent + ": the words wait in Semper."}
	}
	var out connector.WakeResult
	for _, s := range subs {
		secret, err := h.opt.Secrets.Secret(s.ID)
		if err != nil || secret == "" {
			out.Words = "Semper could not read the subscription's secret from the keychain. The words wait in Semper."
			continue
		}
		h.opt.Registry.Add(secret)
		id := h.opt.NewID()
		body, _ := json.Marshal(map[string]any{"eventId": id, "name": EventName, "timestamp": h.opt.Now().UTC().Format(time.RFC3339),
			"data": map[string]string{"agent": agent}, "cursor": nil})
		res, _, err := h.post(ctx, s.ID, s.URL, secret, id, body, official.WakeCall)
		switch {
		case err != nil:
			h.opt.Logger.Warn("an event post ended without an answer", "subscription", s.ID, "err", h.opt.Registry.Scrub(err.Error()))
			out.Words = "ChatGPT did not answer, so Semper cannot tell if the dot woke. Semper does not send it again: the words wait in Semper."
		case res.StatusCode/100 == 2:
			out.Sent, out.Words = true, ""
			h.opt.Logger.Info("woke a dot", "subscription", s.ID, "agent", agent)
		case res.StatusCode == http.StatusGone:
			h.drop(ctx, s.ID)
			out.Words = "ChatGPT ended this subscription. Ask the dot to subscribe to Semper's event again."
		default:
			out.Words = fmt.Sprintf("ChatGPT refused the event (HTTP %d). The words wait in Semper.", res.StatusCode)
		}
		if out.Sent {
			break
		}
	}
	out.At = h.opt.Now()
	return out
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}

// ---------- stores ----------

// MemStore keeps subscriptions in memory: tests and the demo.
type MemStore struct {
	mu   sync.Mutex
	subs map[string]Subscription
}

// NewMemStore returns an empty store.
func NewMemStore() *MemStore { return &MemStore{subs: map[string]Subscription{}} }

func (m *MemStore) Put(_ context.Context, s Subscription) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.subs[s.ID] = s
	return nil
}

func (m *MemStore) Delete(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.subs, id)
	return nil
}

func (m *MemStore) ByAgent(ctx context.Context, p provider.ID, agent string) ([]Subscription, error) {
	all, _ := m.All(ctx, p)
	var out []Subscription
	for _, s := range all {
		if s.Agent == agent {
			out = append(out, s)
		}
	}
	return out, nil
}

func (m *MemStore) All(_ context.Context, p provider.ID) ([]Subscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Subscription
	for _, s := range m.subs {
		if s.Provider == p {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b Subscription) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

// MemSecrets keeps secrets in memory: tests and the demo.
type MemSecrets struct {
	mu sync.Mutex
	m  map[string]string
}

// NewMemSecrets returns an empty keeper.
func NewMemSecrets() *MemSecrets { return &MemSecrets{m: map[string]string{}} }

func (m *MemSecrets) Secret(id string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.m[id], nil
}

func (m *MemSecrets) SetSecret(id, s string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s == "" {
		delete(m.m, id)
	} else {
		m.m[id] = s
	}
	return nil
}

// SQLStore keeps subscriptions in Semper's database (migration 0026).
type SQLStore struct {
	Writer, Reader *sql.DB
}

const subCols = `id, provider, grant_id, agent, event, url, created_at, refresh_before`

func (s SQLStore) Put(ctx context.Context, sub Subscription) error {
	_, err := s.Writer.ExecContext(ctx, `INSERT INTO connector_subscriptions (`+subCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET url = excluded.url, refresh_before = excluded.refresh_before`,
		sub.ID, string(sub.Provider), sub.Grant, sub.Agent, sub.Event, sub.URL, sub.CreatedAt.UnixMilli(), sub.RefreshBefore.UnixMilli())
	if err != nil {
		return fmt.Errorf("keep a subscription: %w", err)
	}
	return nil
}

func (s SQLStore) Delete(ctx context.Context, id string) error {
	_, err := s.Writer.ExecContext(ctx, `DELETE FROM connector_subscriptions WHERE id = ?`, id)
	return err
}

func (s SQLStore) query(ctx context.Context, q string, args ...any) ([]Subscription, error) {
	rows, err := s.Reader.QueryContext(context.WithoutCancel(ctx), q, args...)
	if err != nil {
		return nil, fmt.Errorf("read subscriptions: %w", err)
	}
	defer rows.Close()
	var out []Subscription
	for rows.Next() {
		var sub Subscription
		var p string
		var created, refresh int64
		if err := rows.Scan(&sub.ID, &p, &sub.Grant, &sub.Agent, &sub.Event, &sub.URL, &created, &refresh); err != nil {
			return nil, fmt.Errorf("read subscriptions: %w", err)
		}
		sub.Provider, sub.CreatedAt, sub.RefreshBefore = provider.ID(p), time.UnixMilli(created).UTC(), time.UnixMilli(refresh).UTC()
		out = append(out, sub)
	}
	return out, rows.Err()
}

func (s SQLStore) ByAgent(ctx context.Context, p provider.ID, agent string) ([]Subscription, error) {
	return s.query(ctx, `SELECT `+subCols+` FROM connector_subscriptions WHERE provider = ? AND agent = ? ORDER BY id`, string(p), agent)
}

func (s SQLStore) All(ctx context.Context, p provider.ID) ([]Subscription, error) {
	return s.query(ctx, `SELECT `+subCols+` FROM connector_subscriptions WHERE provider = ? ORDER BY id`, string(p))
}
