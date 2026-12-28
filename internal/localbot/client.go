// Package localbot is the client side of the person's own bots on this
// computer (DECISIONS 353): what `semper bot` does. It talks to the running
// Semper over its control socket, which only the person's own user can open,
// so a bot needs no key, no sign-in and no public address.
//
//   - Run reports a command: that it started, and how it ended.
//   - Listen hands the person's words to a command and its answer back.
//   - Ask asks the person and waits for the answer.
//   - ServeMCP is Semper's connector over stdin and stdout, for any agent
//     that speaks MCP.
//
// A bot's own work never depends on Semper: with Semper closed, Run still
// runs its command and gives its exit code back.
package localbot

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/kept"
	"github.com/dalton-hq/semper/internal/official"
)

// ErrClosed means that no Semper answers on this computer.
var ErrClosed = errors.New("no Semper is running on this computer")

// ErrSlow means that Semper is there and did not answer in time.
var ErrSlow = errors.New("no answer from Semper in time")

// inWords is what went wrong, for the person at the terminal.
func inWords(err error) string {
	var lost NotKept
	switch {
	case errors.As(err, &lost):
		return lost.Error()
	case errors.Is(err, ErrClosed):
		return "Semper is closed."
	case errors.Is(err, ErrSlow):
		return "Semper did not answer in time."
	}
	return strings.TrimSuffix(err.Error(), ".") + "."
}

// Refused is what Semper said when it did not take a call: one sentence.
type Refused string

func (r Refused) Error() string { return string(r) }

// final reports whether Semper refused a call for good: the same call again
// gets the same words.
func final(err error) bool {
	var no Refused
	return errors.As(err, &no) && !official.Passing(string(no))
}

// errOlder means that the Semper that runs is from before this command, as in
// the middle of an update: it has no door for this call.
const errOlder = Refused("This Semper is older than this command. Update Semper, or quit it and open it again.")

// callTime is the longest a call takes, beside the time it was asked to wait.
const callTime = 15 * time.Second

// Client calls the running Semper.
type Client struct {
	hc *http.Client
	// noWords: what calls reads nothing the person writes.
	noWords bool
}

// Script is the client for a program that reports and asks, and reads
// nothing else the person writes. Semper then offers no box to write to it.
func (c *Client) Script() *Client {
	s := *c
	s.noWords = true
	return &s
}

// New returns a client over Semper's control socket.
func New(socket string) *Client {
	return NewOver(&http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	}})
}

// NewOver returns a client over a transport: tests use one of their own.
func NewOver(rt http.RoundTripper) *Client { return &Client{hc: &http.Client{Transport: rt}} }

// Result is what a tool answered: a text for an agent, and the same as data.
type Result struct {
	Text string
	Data json.RawMessage
}

func (c *Client) do(ctx context.Context, method, path string, q url.Values, body []byte) (*http.Response, error) {
	u := "http://semper" + official.LocalPath + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.noWords {
		req.Header.Set(official.NoWordsHeader, "1")
	}
	res, err := c.hc.Do(req)
	switch {
	case err == nil:
	case ctx.Err() == nil: // nobody there, or it closed in the middle of the call
		return nil, ErrClosed
	case errors.Is(err, context.DeadlineExceeded):
		return nil, ErrSlow
	default:
		return nil, fmt.Errorf("ask Semper: %w", err)
	}
	if res.StatusCode/100 != 2 {
		defer res.Body.Close()
		words, _ := io.ReadAll(io.LimitReader(res.Body, 2048))
		if res.StatusCode == http.StatusNotFound && !strings.HasPrefix(string(words), "Semper ") { // no such door
			return nil, errOlder
		}
		if s := strings.TrimSpace(string(words)); s != "" {
			return nil, Refused(s)
		}
		return nil, fmt.Errorf("ask Semper: HTTP %d", res.StatusCode)
	}
	return res, nil
}

func (c *Client) read(ctx context.Context, method, path string, q url.Values, body []byte, into any) error {
	res, err := c.do(ctx, method, path, q, body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if into == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(into); err != nil {
		return fmt.Errorf("read Semper's answer: %w", err)
	}
	return nil
}

// Call calls one of Semper's tools. What Semper refuses is a Refused.
func (c *Client) Call(ctx context.Context, tool string, args map[string]any) (Result, error) {
	limit := callTime
	switch n := args["wait"].(type) {
	case int:
		limit += time.Duration(n) * time.Second
	case float64: // from an agent's own JSON
		limit += time.Duration(n) * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
	if err != nil {
		return Result{}, err
	}
	var out struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			Structured json.RawMessage `json:"structuredContent"`
			IsError    bool            `json:"isError"`
		} `json:"result"`
	}
	if err := c.read(ctx, http.MethodPost, "mcp", nil, body, &out); err != nil {
		return Result{}, err
	}
	if out.Error != nil {
		return Result{}, Refused(out.Error.Message)
	}
	var text []string
	for _, p := range out.Result.Content {
		text = append(text, p.Text)
	}
	r := Result{Text: strings.Join(text, "\n"), Data: out.Result.Structured}
	if out.Result.IsError {
		return Result{}, Refused(r.Text)
	}
	return r, nil
}

// CheckIn starts a run and returns its chat.
func (c *Client) CheckIn(ctx context.Context, bot string, in map[string]any) (chat string, err error) {
	args := map[string]any{"agent": bot}
	for k, v := range in {
		if v != "" {
			args[k] = v
		}
	}
	res, err := c.Call(ctx, "semper_checkin", args)
	if err != nil {
		return "", err
	}
	var out struct {
		Chat string `json:"chat"`
	}
	if err := json.Unmarshal(res.Data, &out); err != nil || out.Chat == "" {
		return "", fmt.Errorf("read Semper's answer: no chat in it")
	}
	return out.Chat, nil
}

// Report says how a run went. Status is done, failed, blocked or working.
type Report struct {
	Status, Summary, Details, Deadline string
	Links                              []string
}

// Report reports on a run in a chat.
func (c *Client) Report(ctx context.Context, bot, chat string, r Report) error {
	args := map[string]any{"agent": bot, "chat": chat, "status": r.Status, "summary": r.Summary}
	if r.Details != "" {
		args["details"] = r.Details
	}
	if r.Deadline != "" {
		args["deadline"] = r.Deadline
	}
	if len(r.Links) > 0 {
		links := make([]map[string]string, len(r.Links))
		for i, l := range r.Links {
			links[i] = map[string]string{"url": l}
		}
		args["links"] = links
	}
	_, err := c.Call(ctx, "semper_report", args)
	return err
}

// sayTime is the longest a program waits for Semper to take what it says of a
// run. It has work of its own, and the folder takes the rest.
const sayTime = 2 * time.Second

// Say tells Semper of a run (kept.Report): that it began, or how it goes. It
// returns the run's chat.
func (c *Client) Say(ctx context.Context, r kept.Report) (chat string, err error) {
	ctx, cancel := context.WithTimeout(ctx, sayTime)
	defer cancel()
	body, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	var out official.Began
	if err := c.read(ctx, http.MethodPost, "run", nil, body, &out); err != nil {
		return "", err
	}
	return out.Chat, nil
}

// SayOrKeep is Say that leaves the report in a folder when Semper does not
// take it now, for its next start (DECISIONS 384). waits is why it is there.
// An error means that Semper will never have it. ctx may have ended.
func (c *Client) SayOrKeep(ctx context.Context, dir string, r kept.Report) (waits, err error) {
	r.Summary, r.Details = clean(r.Summary), clean(r.Details)
	if err := official.CheckRun(r); err != nil {
		return nil, Refused(err.Error())
	}
	_, err = c.Say(context.WithoutCancel(ctx), r)
	if err == nil || final(err) && !errors.Is(err, errOlder) || dir == "" {
		return nil, err
	}
	if kerr := kept.Write(dir, r); kerr != nil {
		return nil, NotKept{err, kerr}
	}
	return err, nil
}

// NotKept: Semper did not take a report, and the folder did not either.
type NotKept struct{ semper, folder error }

func (e NotKept) Error() string {
	return inWords(e.semper) + " This could not be kept for later: " + startWhy(e.folder)
}

func (e NotKept) Unwrap() error { return e.semper }

// Item is one answer or message from the person.
type Item struct {
	official.Item
	Chat string `json:"chat"`
}

// Take hands over what waits in a chat, once. ctx may end while it asks: what
// was handed over still comes back.
func (c *Client) Take(ctx context.Context, bot, chat string) ([]Item, error) {
	ctx = context.WithoutCancel(ctx)
	args := map[string]any{"agent": bot}
	if chat != "" {
		args["chat"] = chat
	}
	res, err := c.Call(ctx, "semper_answers", args)
	if err != nil {
		return nil, err
	}
	var out struct {
		Items []Item `json:"items"`
	}
	if err := json.Unmarshal(res.Data, &out); err != nil {
		return nil, fmt.Errorf("read Semper's answer: %w", err)
	}
	for i := range out.Items {
		out.Items[i].Chat = chat
	}
	return out.Items, nil
}

// Waits is what waits for a bot now.
func (c *Client) Waits(ctx context.Context, bot string) (official.Waits, error) {
	ctx, cancel := context.WithTimeout(ctx, callTime)
	defer cancel()
	var out official.Waits
	return out, c.read(ctx, http.MethodGet, "waiting", url.Values{"bot": {bot}}, nil, &out)
}

// Answer is how one question stands. The person's answer is handed over with
// it, once. ctx may end while it asks: what was handed over still comes back.
func (c *Client) Answer(ctx context.Context, bot, ask string) (official.Answer, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), callTime)
	defer cancel()
	var out official.Answer
	return out, c.read(ctx, http.MethodPost, "answer", url.Values{"bot": {bot}, "ask": {ask}}, nil, &out)
}

// History is a chat so far, oldest first.
func (c *Client) History(ctx context.Context, bot, chat string) ([]official.Line, error) {
	ctx, cancel := context.WithTimeout(ctx, callTime)
	defer cancel()
	var out []official.Line
	return out, c.read(ctx, http.MethodGet, "chat", url.Values{"bot": {bot}, "chat": {chat}}, nil, &out)
}

// Close takes a question back.
func (c *Client) Close(ctx context.Context, bot, ask string) error {
	ctx, cancel := context.WithTimeout(ctx, callTime)
	defer cancel()
	return c.read(ctx, http.MethodPost, "close", url.Values{"bot": {bot}, "ask": {ask}}, nil, nil)
}

// quiet is how long a connection may say nothing before it counts as lost:
// Semper writes every 15 seconds.
const quiet = 45 * time.Second

// ear is how a program hears of a bot's words.
type ear struct {
	bot string
	// once: only for one answer, so Semper does not say that the bot listens.
	once bool
	// id: it is the bot's one listener, and Semper refuses a second.
	id string
}

// hear calls on with what waits for a bot: at the start, and each time words
// come. It returns when on is done, ctx ends, or the connection is lost.
func (c *Client) hear(ctx context.Context, e ear, on func(official.Waits) (done bool, err error)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	q := url.Values{"bot": {e.bot}}
	if e.once {
		q.Set("once", "1")
	}
	if e.id != "" {
		q.Set("id", e.id)
	}
	late := time.AfterFunc(quiet, cancel) // it took the call and says nothing
	res, err := c.do(ctx, http.MethodGet, "listen", q, nil)
	if !late.Stop() && err != nil {
		return ErrSlow
	}
	if err != nil {
		return err
	}
	defer res.Body.Close()
	lines, broke := make(chan official.Waits, 1), make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(res.Body)
		sc.Buffer(make([]byte, 0, 4096), 1<<20)
		for sc.Scan() {
			var w official.Waits
			if json.Unmarshal(sc.Bytes(), &w) != nil {
				continue
			}
			select { // only the newest matters
			case <-lines:
			default:
			}
			lines <- w
		}
		err := sc.Err()
		if err == nil {
			err = ErrClosed
		}
		broke <- err
	}()
	lost := time.NewTimer(quiet)
	defer lost.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-lost.C:
			return ErrClosed
		case err := <-broke:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, ErrClosed) {
				return err
			}
			return fmt.Errorf("%w: %v", ErrClosed, err)
		case w := <-lines:
			lost.Reset(quiet)
			if done, err := on(w); done || err != nil {
				return err
			}
			lost.Reset(quiet) // on may have run a command for an hour
		}
	}
}
