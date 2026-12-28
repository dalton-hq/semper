// Package codexapp talks to the Codex a person has installed and signed in on
// this computer, through `codex app-server`, OpenAI's documented way to embed
// Codex in another program (https://learn.chatgpt.com/docs/app-server). It
// speaks JSON-RPC over the program's own stdin and stdout, one message a line.
//
// Three rules hold here (DECISIONS 395, 396):
//
//   - The sign-in is Codex's. Semper reads none of its files, hands it no key,
//     and asks only if it is signed in: the account's address and name stand in
//     Codex's answer, and are never read out of it, kept or logged.
//   - A conversation has Semper's tools and nothing else. It is started in
//     Codex's own isolation, and a Codex that does not say so in its answer
//     gets no word of the person's.
//   - A process lives only while something runs. Close ends it, and it ends by
//     itself when Semper does: its stdin closes.
package codexapp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sync"

	calls "github.com/dalton-hq/semper/internal/usage"
)

// Pipe is one app-server: what it writes, what it reads, and its end.
type Pipe interface {
	io.Reader
	io.Writer
	// Close ends it and returns once it is gone.
	Close() error
}

// Launch starts an app-server.
type Launch func() (Pipe, error)

// maxLine is the longest message Semper reads or writes: a conversation with
// the files of one chat fits many times.
const maxLine = 128 << 20

// ErrGone: the app-server ended, or was ended.
var ErrGone = errors.New("codex app-server ended")

// RPCError is a request Codex refused. Message is scrubbed.
type RPCError struct {
	Method  string
	Code    int
	Message string
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("codex refused %s (%d): %s", e.Method, e.Code, e.Message)
}

// Message is something Codex said by itself: a notification, or with an ID a
// request that waits for Reply.
type Message struct {
	ID     json.RawMessage
	Method string
	Params json.RawMessage
}

// Client is one running app-server.
type Client struct {
	p Pipe

	write sync.Mutex // one message at a time

	mu      sync.Mutex
	next    int64
	waiting map[int64]chan wire
	queue   []Message
	more    chan struct{} // something is in queue
	gone    chan struct{}
	closing sync.Once
}

// wire is any message, as it stands on the line. There is no "jsonrpc" field.
type wire struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// unread are the notifications Semper has no use for.
var unread = []string{"item/reasoning/summaryTextDelta", "item/reasoning/summaryPartAdded", "item/reasoning/textDelta", "account/updated"}

// Open starts an app-server and introduces Semper. When ctx ends it is ended.
func Open(ctx context.Context, launch Launch, version string) (*Client, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	p, err := launch()
	if err != nil {
		return nil, err
	}
	c := &Client{p: p, waiting: map[int64]chan wire{}, more: make(chan struct{}, 1), gone: make(chan struct{})}
	go c.listen()
	err = c.Call(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]string{"name": "semper", "title": "Semper", "version": version},
		"capabilities": map[string]any{"experimentalApi": true, "optOutNotificationMethods": unread},
	}, nil)
	if err == nil {
		err = c.send(wire{Method: "initialized"})
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// Close ends the app-server and returns once it is gone.
func (c *Client) Close() {
	c.closing.Do(func() { _ = c.p.Close() })
	<-c.gone
}

func (c *Client) listen() {
	defer close(c.gone)
	r := bufio.NewReaderSize(c.p, 64<<10)
	for {
		line, err := readLine(r)
		if err != nil {
			return
		}
		var m wire
		if len(line) == 0 || json.Unmarshal(line, &m) != nil {
			continue // not a message: Codex's business
		}
		if m.Method == "" {
			var id int64
			if json.Unmarshal(m.ID, &id) != nil {
				continue
			}
			c.mu.Lock()
			if ch := c.waiting[id]; ch != nil {
				delete(c.waiting, id)
				ch <- m
			}
			c.mu.Unlock()
			continue
		}
		c.mu.Lock()
		c.queue = append(c.queue, Message{ID: m.ID, Method: m.Method, Params: m.Params})
		c.mu.Unlock()
		select {
		case c.more <- struct{}{}:
		default:
		}
	}
}

func readLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		part, err := r.ReadSlice('\n')
		line = append(line, part...)
		if len(line) > maxLine {
			return nil, errors.New("a message is too long")
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		return bytes.TrimSpace(line), err
	}
}

func (c *Client) send(m wire) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	c.write.Lock()
	defer c.write.Unlock()
	if _, err := c.p.Write(append(b, '\n')); err != nil {
		return ErrGone
	}
	return nil
}

// Call asks one thing and waits for the answer. When ctx ends first the
// app-server is ended: it may be stuck, and nothing it does then is wanted.
func (c *Client) Call(ctx context.Context, method string, params, out any) error {
	stop := context.AfterFunc(ctx, c.Close)
	defer stop()
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	ch := make(chan wire, 1)
	c.mu.Lock()
	c.next++
	id := c.next
	c.waiting[id] = ch
	c.mu.Unlock()
	calls.Counter{Tool: UsageTool}.Call(method)
	err = c.send(wire{ID: json.RawMessage(fmt.Sprint(id)), Method: method, Params: raw})
	var m wire
	if err == nil {
		select {
		case m = <-ch:
		case <-c.gone:
			select {
			case m = <-ch: // its last word
			default:
				err = ErrGone
			}
		}
	}
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		return err
	case m.Error != nil:
		return &RPCError{Method: method, Code: m.Error.Code, Message: Scrub(m.Error.Message)}
	case out == nil:
		return nil
	}
	if err := json.Unmarshal(m.Result, out); err != nil {
		return fmt.Errorf("codex's answer to %s is not readable: %w", method, err)
	}
	return nil
}

// Reply answers a request of Codex's.
func (c *Client) Reply(id json.RawMessage, result any) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return c.send(wire{ID: id, Result: raw})
}

// Receive is the next thing Codex said by itself. It returns ErrGone once the
// app-server ended and everything it said was received. When ctx ends the
// app-server goes on.
func (c *Client) Receive(ctx context.Context) (Message, error) {
	for {
		if m, ok := c.pop(); ok {
			return m, nil
		}
		select {
		case <-c.more:
		case <-ctx.Done():
			return Message{}, ctx.Err()
		case <-c.gone:
			if m, ok := c.pop(); ok {
				return m, nil
			}
			return Message{}, ErrGone
		}
	}
}

func (c *Client) pop() (Message, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.queue) == 0 {
		return Message{}, false
	}
	m := c.queue[0]
	c.queue = c.queue[1:]
	return m, true
}

var (
	address = regexp.MustCompile(`[^\s@<>"']+@[^\s@<>"']+`)
	secret  = regexp.MustCompile(`(?i)\b(?:sk-|sess-|eyJ|bearer\s+)[\w.\-]{8,}`)
)

// Scrub is a line of Codex's for the log: no address, no key, and short.
func Scrub(s string) string {
	s = secret.ReplaceAllString(address.ReplaceAllString(s, "[address]"), "[secret]")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}
