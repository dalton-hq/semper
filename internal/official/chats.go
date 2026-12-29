package official

import (
	"context"
	"crypto/rand"
	"fmt"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/official/connlog"
	"github.com/dalton-hq/semper/internal/official/quietlog"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
)

// An agent that names itself can be in several conversations at once, and
// none of them knows of the others (DECISIONS 334). The first check-in in a
// conversation gives it a short chat id, which it names in every later call
// from there. Semper never guesses: a call that names no chat, or one Semper
// does not know, is kept in no chat, and the answer says so.

// Chats looks an agent's chats up.
type Chats interface {
	Chat(ctx context.Context, p provider.ID, agent, id string) (engine.ChatRow, bool, error)
	// Job finds the chat of a job the agent repeats, by the job's name.
	Job(ctx context.Context, p provider.ID, agent, name string) (engine.ChatRow, bool, error)
	// Waiting counts what Semper holds for an agent, by chat.
	Waiting(ctx context.Context, p provider.ID, agent string) ([]engine.Waiting, error)
	// Newest is the last message Semper took in that it still holds for an
	// agent: its entry id and when.
	Newest(ctx context.Context, p provider.ID, agent string) (entryID string, at time.Time, ok bool, err error)
}

type noChats struct{}

func (noChats) Chat(context.Context, provider.ID, string, string) (engine.ChatRow, bool, error) {
	return engine.ChatRow{}, false, nil
}
func (noChats) Job(context.Context, provider.ID, string, string) (engine.ChatRow, bool, error) {
	return engine.ChatRow{}, false, nil
}
func (noChats) Waiting(context.Context, provider.ID, string) ([]engine.Waiting, error) {
	return nil, nil
}
func (noChats) Newest(context.Context, provider.ID, string) (string, time.Time, bool, error) {
	return "", time.Time{}, false, nil
}

// What chat is, on semper_checkin and on the other tools.
const (
	chatFirst = "the chat id Semper gave you earlier in this conversation. Leave it out on the conversation's first check-in: Semper gives you one"
	chatAgain = "the chat id semper_checkin gave you in this conversation. Give it in every call: it keeps your conversations apart"
)

const (
	chatIDLen = 6
	chatChars = "abcdefghijkmnpqrstuvwxyz23456789" // 32, without the ones that look alike
	maxListed = 5                                  // other chats an answer names
)

// newChatID makes a chat's id: short, so an agent copies it right.
func newChatID() string {
	b := make([]byte, chatIDLen)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = chatChars[int(b[i])%len(chatChars)]
	}
	return string(b)
}

// checkinOut is semper_checkin's answer as data.
type checkinOut struct {
	Chat      string      `json:"chat"`
	Elsewhere []elsewhere `json:"elsewhere,omitempty"`
}

// elsewhere is another chat of the agent with something waiting in it.
type elsewhere struct {
	Chat    string `json:"chat" jsonschema:"the other chat's id"`
	Title   string `json:"title,omitempty" jsonschema:"what that chat is about"`
	Waiting int    `json:"waiting" jsonschema:"how many answers and messages wait there"`
}

var errChatRead = provider.Words("Semper could not read this conversation's chat. Try once more in a minute")

// findChat reads the chat an agent named. The name is the connection's before
// anything of the agent's chats is said (DECISIONS 313).
func (t *tools) findChat(ctx context.Context, key, raw string) (engine.ChatRow, bool, error) {
	id := strings.ToLower(strings.TrimSpace(raw))
	if !normalize.ChatID(id) {
		return engine.ChatRow{}, false, nil
	}
	if err := t.hold(ctx, key); err != nil {
		return engine.ChatRow{}, false, err
	}
	c, ok, err := t.s.opt.Chats.Chat(ctx, t.p.ID, key, id)
	if err != nil {
		t.s.opt.Logger.Warn("could not read a chat", "platform", t.p.ID, "agent", key, "err", err)
		return engine.ChatRow{}, false, refuseFor(connlog.WhyNotSaved, errChatRead)
	}
	return c, ok, nil
}

// startChat puts a check-in in its chat: the one the agent names, its job's,
// or a new one. about is what the answer says of it.
func (t *tools) startChat(ctx context.Context, key string, in checkinIn, c *normalize.Call) (about string, err error) {
	if !t.w.selfNamed {
		return "", nil
	}
	c.Asked = in.Asked
	chat, ok, err := t.findChat(ctx, key, in.Chat)
	if err != nil {
		return "", err
	}
	if ok {
		c.Chat = chat.ChatID
		return " This is chat " + c.Chat + " again.", nil
	}
	lost := ""
	if s := strings.TrimSpace(in.Chat); s != "" {
		lost = fmt.Sprintf(" Semper knows no chat %q of yours, so it made one.", quietlog.Clip(s, 24))
	}
	job := titleOf(in.Job)
	if job != "" {
		if err := t.hold(ctx, key); err != nil {
			return "", err
		}
		chat, ok, err := t.s.opt.Chats.Job(ctx, t.p.ID, key, job)
		if err != nil {
			t.s.opt.Logger.Warn("could not read a job's chat", "platform", t.p.ID, "agent", key, "err", err)
			return "", refuseFor(connlog.WhyNotSaved, errChatRead)
		}
		if ok {
			c.Chat = chat.ChatID
			return fmt.Sprintf(" %s is chat %s: give chat %s in every Semper call from this run.", job, c.Chat, c.Chat), nil
		}
	}
	if c.Chat, err = t.freeChatID(ctx, key); err != nil {
		return "", err
	}
	if c.Job = job != ""; c.Job {
		c.ChatTitle = job
		return fmt.Sprintf("%s %s is chat %s: give chat %s in every Semper call from this run, and job %q each time it runs.", lost, job, c.Chat, c.Chat, job), nil
	}
	if c.ChatTitle = titleOf(in.RunTitle); c.ChatTitle == "" {
		first, _, _ := strings.Cut(strings.TrimSpace(in.Asked), "\n")
		c.ChatTitle = titleOf(first)
	}
	return fmt.Sprintf("%s This conversation is chat %s: give chat %s in every Semper call from here, and never in another conversation.", lost, c.Chat, c.Chat), nil
}

// titleOf is a chat's title: one line, however the agent wrote it, so a job's
// name is found again.
func titleOf(s string) string {
	return normalize.Text(strings.Join(strings.Fields(s), " "), normalize.MaxRunTitle)
}

// freeChatID makes an id the agent has no chat under.
func (t *tools) freeChatID(ctx context.Context, key string) (string, error) {
	for range 5 {
		id := t.s.opt.NewChat()
		_, taken, err := t.findChat(ctx, key, id)
		if err != nil {
			return "", err
		}
		if !taken {
			return id, nil
		}
	}
	return "", refuseFor(connlog.WhyNotSaved, errChatRead)
}

// chatOf is the chat a call belongs to, "" for none. other is what the answer
// adds when Semper keeps the call in no chat.
func (t *tools) chatOf(ctx context.Context, key, raw string) (chat, other string, err error) {
	if !t.w.selfNamed {
		return "", "", nil
	}
	c, ok, err := t.findChat(ctx, key, raw)
	switch {
	case err != nil:
		return "", "", err
	case ok:
		return c.ChatID, "", nil
	case strings.TrimSpace(raw) == "":
		return "", " This call named no chat, so Semper keeps it under Other. Give chat in every call from this conversation: the id semper_checkin gave you here.", nil
	}
	return "", fmt.Sprintf(" Semper knows no chat %q of yours, so it keeps this under Other. Give the id semper_checkin gave you in this conversation, or check in again for a new one.",
		quietlog.Clip(strings.TrimSpace(raw), 24)), nil
}

// waiting counts what waits for this chat, those for no chat in particular
// among them, and lists the agent's other chats with something waiting. An
// answer a script comes back for is no news to anyone else (DECISIONS 357).
func (t *tools) waiting(ctx context.Context, key, chat string) (mine int, others []elsewhere, counted bool) {
	all, err := t.s.opt.Chats.Waiting(ctx, t.p.ID, key)
	if err != nil {
		t.s.opt.Logger.Warn("could not count what waits", "platform", t.p.ID, "agent", key, "err", err)
		return 0, nil, false
	}
	for _, w := range all {
		switch {
		case w.ChatID == chat, w.ChatID == "" && !noWords(ctx):
			mine += w.N
		case w.ChatID != "" && !w.Script:
			others = append(others, elsewhere{Chat: w.ChatID, Title: w.Title, Waiting: w.N})
		}
	}
	return mine, others, true
}

// elsewhereWords tells an agent of its other chats with something waiting. A
// conversation the person starts to say "check Semper" knows no id: this is
// how it finds the chat they mean.
func elsewhereWords(others []elsewhere) string {
	if len(others) == 0 {
		return ""
	}
	n, names := 0, []string{}
	for i, o := range others {
		n += o.Waiting
		if i >= maxListed {
			continue
		}
		name := o.Chat
		if o.Title != "" {
			name += " (" + o.Title + ")"
		}
		names = append(names, name)
	}
	if more := len(others) - len(names); more > 0 {
		names = append(names, fmt.Sprintf("%d more", more))
	}
	waits, in := "1 answer or message waits", "another chat of yours: "
	if n > 1 {
		waits = fmt.Sprintf("%d answers or messages wait", n)
	}
	if len(others) > 1 {
		in = "other chats of yours: "
	}
	return fmt.Sprintf(" %s in %s%s. Only if this conversation is about it: call semper_answers with that chat, and give that chat from then on.", waits, in, strings.Join(names, ", "))
}
