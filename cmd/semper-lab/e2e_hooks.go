package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"net/smtp"
	"slices"
	"strconv"
	"strings"
	"time"

	connectrpc "connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/hook"
)

// The hooks' part of the lab. Both hooks send to the lab's Hermes, and
// their notes say "which", so each run asks a question and stays working
// for Stop all. Nothing here says build, clean, deploy or fail: the lab
// starts no approval and no failure.
const (
	hermesAgent = "hermes:hermes-agent"
	mailFrom    = "reader@example.org"
	mailNote    = "Read it and tell me which reply fits."
	webhookNote = "A delivery came in. Tell me which step is next."
)

// labHooks are the hooks the lab's test makes. It removes them first when
// an earlier run left them: the first matching hook wins, so an old one
// would take the new mail.
var labHooks = []string{"Lab mail", "Lab webhook"}

func (e *e2e) hookSteps(ctx context.Context) {
	r := e.r
	if !r.check("hooks from before", func() (string, error) {
		list, err := e.app.ListHooks(ctx, connectrpc.NewRequest(&semperv1.ListHooksRequest{}))
		if err != nil {
			return "", err
		}
		n := 0
		for _, h := range list.Msg.Hooks {
			if slices.Contains(labHooks, h.Name) {
				if _, err := e.app.RemoveHook(ctx, connectrpc.NewRequest(&semperv1.RemoveHookRequest{HookId: h.Id})); err != nil {
					return "", err
				}
				n++
			}
		}
		if n == 0 {
			return "none left by an earlier run", nil
		}
		return fmt.Sprintf("removed %d left by an earlier run", n), nil
	}) {
		return
	}
	var mailboxID string
	if r.check("mailbox", func() (string, error) {
		res, err := e.app.ConnectMailbox(ctx, connectrpc.NewRequest(&semperv1.ConnectMailboxRequest{Preset: "other", Address: mailAddress,
			Host: imapHost, Port: imapPort, AppPassword: e.sec.MailPassword}))
		if err != nil {
			return "", err
		}
		mailboxID = res.Msg.Mailbox.Id
		return fmt.Sprintf("%s on the lab's mail server (Postfix and Dovecot), IMAP over TLS on %s:%d, its certificate from the lab's root", mailAddress, imapHost, imapPort), nil
	}) {
		e.emailHook(ctx, mailboxID)
	} else {
		r.skipped("email hook", "no mailbox")
	}
	e.webhook(ctx)
}

// emailHook: mail sent by SMTP to the lab's mailbox makes the hook start a
// run on the lab's Hermes.
func (e *e2e) emailHook(ctx context.Context, mailboxID string) {
	r := e.r
	var h *semperv1.Hook
	if !r.check("email hook on", func() (string, error) {
		var err error
		h, err = e.saveHook(ctx, &semperv1.Hook{Name: "Lab mail", Kind: semperv1.HookKind_HOOK_KIND_EMAIL, SourceId: mailboxID,
			Rule: &semperv1.HookRule{From: []string{mailFrom}}, BotKey: hermesAgent, Note: mailNote})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%q: mail from %s goes to %s", h.Name, mailFrom, hermesAgent), nil
	}) {
		return
	}
	subject := "Lab check " + newID()
	var ev *semperv1.HookEvent
	if !r.check("email arrives", func() (string, error) {
		// Semper reads the mailbox once it watches; mail sent before that is
		// older than the hook, and a hook never fires on old mail.
		if err := poll(ctx, 30*time.Second, func() (bool, error) {
			res, err := e.app.ListMailboxes(ctx, connectrpc.NewRequest(&semperv1.ListMailboxesRequest{}))
			if err != nil {
				return false, err
			}
			for _, mb := range res.Msg.Mailboxes {
				if mb.Id == mailboxID {
					if mb.State == "watching" {
						return true, nil
					}
					return false, fmt.Errorf("the mailbox is %s", mb.State)
				}
			}
			return false, errors.New("the mailbox is gone")
		}); err != nil {
			return "", err
		}
		msg := "From: Lab Reader <" + mailFrom + ">\r\nTo: " + mailAddress + "\r\nSubject: " + subject +
			"\r\nDate: " + time.Now().Format(time.RFC1123Z) + "\r\nMessage-ID: <" + newID() + "@example.org>\r\n\r\nTwo replies came in about the review. Lab test mail.\r\n"
		if err := e.sendMail(msg); err != nil {
			return "", fmt.Errorf("SMTP to %s: %w", smtpAddr, err)
		}
		var err error
		ev, err = e.waitEvent(ctx, h.Id, func(ev *semperv1.HookEvent) bool { return ev.Subject == subject }, 60*time.Second)
		if err != nil {
			return "", fmt.Errorf("the mail never reached the hook: %w", err)
		}
		return fmt.Sprintf("SMTP with STARTTLS to %s, IMAP to Semper: %s, %s (%s)", smtpAddr, ev.Decision, orNone(ev.Reason), verified(ev.Verified)), nil
	}) {
		return
	}
	r.check("email hook run", func() (string, error) {
		if ev.RunId == "" {
			// The lab's mail server does not check senders, so the event is
			// held; the person sends it, on the lab's Semper only.
			if _, err := e.app.DecideHookEvents(ctx, connectrpc.NewRequest(&semperv1.DecideHookEventsRequest{HookId: h.Id,
				EventIds: []string{ev.Id}, Decision: semperv1.HookDecision_HOOK_DECISION_SEND})); err != nil {
				return "", err
			}
		}
		done, err := e.waitEvent(ctx, h.Id, func(x *semperv1.HookEvent) bool { return x.Id == ev.Id && (x.RunId != "" || x.Failed != "") }, 30*time.Second)
		if err != nil {
			return "", fmt.Errorf("no run started: %w", err)
		}
		if done.Failed != "" {
			return "", errors.New(done.Failed)
		}
		return fmt.Sprintf("the person's Send it started run %s on %s (fired by %s)", done.RunId, hermesAgent, done.FiredBy), nil
	})
}

// webhook: a signed delivery starts a run, a forged one gets 401. The
// first three matches of a new hook wait for a click; the test drops them
// as the person, and the fourth fires on its own.
func (e *e2e) webhook(ctx context.Context) {
	r := e.r
	var h *semperv1.Hook
	var secret string
	if !r.check("webhook on", func() (string, error) {
		res, err := e.app.SaveHook(ctx, connectrpc.NewRequest(&semperv1.SaveHookRequest{Hook: &semperv1.Hook{Name: "Lab webhook",
			Kind: semperv1.HookKind_HOOK_KIND_WEBHOOK, BotKey: hermesAgent, Note: webhookNote}}))
		if err != nil {
			return "", err
		}
		secret = res.Msg.Secret
		e.secrets = append(e.secrets, secret)
		if secret == "" {
			return "", errors.New("no secret came back")
		}
		h, err = e.turnOn(ctx, res.Msg.Hook.Id)
		if err != nil {
			return "", err
		}
		if !strings.HasPrefix(h.Url, fmt.Sprintf("http://127.0.0.1:%d/hooks/", hooksPort)) {
			return "", fmt.Errorf("the hook's address is %q", h.Url)
		}
		return fmt.Sprintf("%q at %s, its secret shown once (not here)", h.Name, h.Url), nil
	}) {
		return
	}
	r.check("forged webhook", func() (string, error) {
		forged, err := hook.NewWebhookSecret(rand.Reader)
		if err != nil {
			return "", err
		}
		res, err := e.deliver(ctx, h.Url, forged, `{"event":"lab.forged"}`)
		if err != nil {
			return "", err
		}
		if res != http.StatusUnauthorized {
			return "", fmt.Errorf("a delivery signed with another secret answered %d, want 401", res)
		}
		return "a delivery signed with another secret: 401", nil
	})
	if !r.check("webhook confirms", func() (string, error) {
		for i := 1; i <= 3; i++ {
			body := fmt.Sprintf(`{"event":"lab.check","n":%d}`, i)
			code, err := e.deliver(ctx, h.Url, secret, body)
			if err != nil {
				return "", err
			}
			if code != http.StatusOK {
				return "", fmt.Errorf("delivery %d answered %d", i, code)
			}
			ev, err := e.waitEvent(ctx, h.Id, func(ev *semperv1.HookEvent) bool {
				return strings.Contains(ev.Text, body) && ev.Decision == "confirm" && !ev.Dropped
			}, 20*time.Second)
			if err != nil {
				return "", fmt.Errorf("delivery %d did not wait for a click: %w", i, err)
			}
			if _, err := e.app.DecideHookEvents(ctx, connectrpc.NewRequest(&semperv1.DecideHookEventsRequest{HookId: h.Id,
				EventIds: []string{ev.Id}, Decision: semperv1.HookDecision_HOOK_DECISION_DROP})); err != nil {
				return "", err
			}
		}
		return "the first 3 signed deliveries each waited for a click, and the person dropped them", nil
	}) {
		return
	}
	r.check("webhook run", func() (string, error) {
		body := `{"event":"lab.check","n":4}`
		code, err := e.deliver(ctx, h.Url, secret, body)
		if err != nil {
			return "", err
		}
		if code != http.StatusOK {
			return "", fmt.Errorf("the delivery answered %d", code)
		}
		ev, err := e.waitEvent(ctx, h.Id, func(ev *semperv1.HookEvent) bool {
			return strings.Contains(ev.Text, body) && (ev.RunId != "" || ev.Failed != "" || ev.Decision == "held")
		}, 30*time.Second)
		if err != nil {
			return "", fmt.Errorf("the fourth delivery started no run: %w", err)
		}
		if ev.RunId == "" {
			return "", fmt.Errorf("the fourth delivery was %s: %s%s", ev.Decision, ev.Reason, ev.Failed)
		}
		return fmt.Sprintf("the 4th signed delivery fired on its own (by %s): run %s on %s", ev.FiredBy, ev.RunId, hermesAgent), nil
	})
}

// sendMail sends msg the way a sending server does: EHLO with its name,
// STARTTLS checked against the lab's roots, then the message.
func (e *e2e) sendMail(msg string) error {
	c, err := smtp.Dial(smtpAddr)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.Hello("sender.example.org"); err != nil {
		return err
	}
	if ok, _ := c.Extension("STARTTLS"); !ok {
		return errors.New("the mail server offers no STARTTLS")
	}
	if err := c.StartTLS(&tls.Config{ServerName: imapHost, RootCAs: e.mode.Roots, MinVersion: tls.VersionTLS12}); err != nil {
		return err
	}
	if err := c.Mail(mailFrom); err != nil {
		return err
	}
	if err := c.Rcpt(mailAddress); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write([]byte(msg)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

func (e *e2e) saveHook(ctx context.Context, h *semperv1.Hook) (*semperv1.Hook, error) {
	res, err := e.app.SaveHook(ctx, connectrpc.NewRequest(&semperv1.SaveHookRequest{Hook: h}))
	if err != nil {
		return nil, err
	}
	return e.turnOn(ctx, res.Msg.Hook.Id)
}

func (e *e2e) turnOn(ctx context.Context, id string) (*semperv1.Hook, error) {
	if _, err := e.app.SetHookState(ctx, connectrpc.NewRequest(&semperv1.SetHookStateRequest{HookId: id, State: semperv1.HookState_HOOK_STATE_ON})); err != nil {
		return nil, err
	}
	list, err := e.app.ListHooks(ctx, connectrpc.NewRequest(&semperv1.ListHooksRequest{}))
	if err != nil {
		return nil, err
	}
	for _, h := range list.Msg.Hooks {
		if h.Id == id {
			if h.State != semperv1.HookState_HOOK_STATE_ON {
				return nil, fmt.Errorf("the hook is %v: %s", h.State, h.PausedReason)
			}
			return h, nil
		}
	}
	return nil, errors.New("the hook is gone")
}

// deliver posts body to the hooks door the Standard Webhooks way.
func (e *e2e) deliver(ctx context.Context, u, secret, body string) (int, error) {
	id, ts := "msg_"+newID(), strconv.FormatInt(time.Now().Unix(), 10)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("webhook-id", id)
	req.Header.Set("webhook-timestamp", ts)
	req.Header.Set("webhook-signature", hook.SignWebhook(secret, id, ts, []byte(body)))
	res, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return 0, err
	}
	res.Body.Close()
	return res.StatusCode, nil
}

func (e *e2e) waitEvent(ctx context.Context, hookID string, match func(*semperv1.HookEvent) bool, limit time.Duration) (*semperv1.HookEvent, error) {
	var found *semperv1.HookEvent
	err := poll(ctx, limit, func() (bool, error) {
		res, err := e.app.ListHookEvents(ctx, connectrpc.NewRequest(&semperv1.ListHookEventsRequest{HookId: hookID}))
		if err != nil {
			return false, err
		}
		for _, ev := range res.Msg.Events {
			if match(ev) {
				found = ev
				return true, nil
			}
		}
		return false, nil
	})
	return found, err
}

func orNone(s string) string {
	if s == "" {
		return "no reason given"
	}
	return s
}

func verified(v bool) string {
	if v {
		return "sender checked"
	}
	return "sender not checked"
}
