// Package mailbox watches one IMAP mailbox for hooks: IDLE
// with polling as the fallback, a cursor by UID, catch-up after sleep, and
// the app password only to the mailbox's own host over TLS. It turns new
// mail into hook events and hands them to a Sink; it never writes the store
// and never decides anything: the reducer does (DECISIONS 218).
package mailbox

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"strings"
	"time"

	"github.com/emersion/go-message"
	"github.com/emersion/go-message/mail"

	"github.com/dalton-hq/semper/internal/hook"
)

// Account is one mailbox: where it is, who it is, and whose mail is never
// hooked.
type Account struct {
	ID      string
	Address string
	Host    string // the one host its password goes to
	Port    int
	// TrustedCheck is the authserv-id of the person's own mail server.
	// Empty: no sender is verified.
	TrustedCheck string
	// Own are the mailbox's address, its aliases and the agents' addresses,
	// lower case.
	Own []string
}

// MaxFetch is how much of a matching message Semper reads.
const MaxFetch = 512 << 10

const maxPart = 256 << 10

// Parse turns a raw message, maybe cut at MaxFetch, into a hook event. It
// keeps what it can of a broken message and never fails.
func Parse(a Account, folder string, uidValidity, uid uint32, arrived time.Time, raw []byte) hook.Event {
	e := hook.Event{
		Kind: hook.KindEmail, SourceID: a.ID, Folder: folder, ReceivedAt: arrived.UTC(),
		Key: fmt.Sprintf("%s:%d:%d", folder, uidValidity, uid),
	}
	ent, err := message.Read(bytes.NewReader(raw))
	if ent == nil || (err != nil && !message.IsUnknownCharset(err) && !message.IsUnknownEncoding(err)) {
		return e
	}
	h := mail.Header{Header: ent.Header}
	if list, err := h.AddressList("From"); err == nil && len(list) > 0 {
		e.From = strings.ToLower(list[0].Address)
		e.FromName = hook.OneLine(list[0].Name, 100)
	} else if v := h.Get("From"); v != "" {
		e.From = strings.ToLower(strings.Trim(strings.TrimSpace(v), "<>"))
	}
	if s, err := h.Subject(); err == nil {
		e.Subject = hook.OneLine(s, hook.MaxSubjectChars)
	} else {
		e.Subject = hook.OneLine(h.Get("Subject"), hook.MaxSubjectChars)
	}
	if id := strings.TrimSpace(h.Get("Message-ID")); id != "" {
		e.MessageID = hook.OneLine(id, 300)
		e.Key = e.MessageID
	}
	e.InReplyTo = hook.OneLine(h.Get("In-Reply-To"), 300)
	e.References = hook.OneLine(h.Get("References"), 1000)
	e.AutoSubmitted = strings.ToLower(strings.TrimSpace(h.Get("Auto-Submitted")))
	e.Precedence = strings.ToLower(strings.TrimSpace(h.Get("Precedence")))
	e.ReturnPath = strings.TrimSpace(h.Get("Return-Path"))
	fields := h.Fields()
	for fields.Next() {
		if k := fields.Key(); strings.HasPrefix(strings.ToLower(k), "list-") {
			e.ListHeader = canonical(k)
			break
		}
	}
	for _, own := range a.Own {
		if e.From != "" && strings.EqualFold(e.From, own) {
			e.OwnAddress = true
		}
	}
	if a.TrustedCheck != "" && hook.VerifySender(a.TrustedCheck, e.From, h.Values("Authentication-Results")) {
		e.Verified, e.VerifiedBy = true, a.TrustedCheck
	}

	plain, html, files := bodies(ent)
	e.Attachments = files
	text := plain
	if text == "" && html != "" {
		text = hook.HTMLText(html)
	}
	text = hook.NewestMessage(hook.CleanText(text))
	e.Text, e.Trimmed = hook.Cap(text, hook.WholeChars)
	return e
}

// bodies walks the parts: the first plain text, the first HTML, and the
// names of the attachments.
func bodies(ent *message.Entity) (plain, html string, files []string) {
	_ = ent.Walk(func(_ []int, part *message.Entity, err error) error {
		if err != nil && !message.IsUnknownCharset(err) && !message.IsUnknownEncoding(err) {
			return err
		}
		ct, _, _ := part.Header.ContentType()
		if strings.HasPrefix(ct, "multipart/") {
			return nil
		}
		disp, params, _ := part.Header.ContentDisposition()
		name := params["filename"]
		if name == "" {
			_, cp, _ := part.Header.ContentType()
			name = cp["name"]
		}
		if disp == "attachment" || (name != "" && !strings.HasPrefix(ct, "text/")) {
			if name == "" {
				name = "unnamed"
			}
			if dec, err := new(mime.WordDecoder).DecodeHeader(name); err == nil {
				name = dec
			}
			files = append(files, hook.OneLine(name, 120))
			return nil
		}
		switch {
		case ct == "text/plain" && plain == "":
			plain = readPart(part.Body)
		case ct == "text/html" && html == "":
			html = readPart(part.Body)
		case ct == "" && plain == "" && part == ent:
			plain = readPart(part.Body)
		}
		return nil
	})
	return plain, html, files
}

func readPart(r io.Reader) string {
	b, err := io.ReadAll(io.LimitReader(r, maxPart))
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && len(b) == 0 {
		return ""
	}
	return string(b)
}

func canonical(k string) string {
	parts := strings.Split(strings.ToLower(k), "-")
	for i, p := range parts {
		if p != "" {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, "-")
}

// Why a watcher was away, for the catch-up line.
const (
	AwaySlept   = "slept"
	AwayOff     = "off"
	AwayOffline = "offline"
)

// CatchUpNote says how many emails a watcher caught up on, and why it had
// to: "Caught up 4 emails from while your Mac slept."
func CatchUpNote(n int, why string) string {
	if n <= 0 {
		return ""
	}
	noun := "emails"
	if n == 1 {
		noun = "email"
	}
	var while string
	switch why {
	case AwaySlept:
		while = "your Mac slept"
	case AwayOff:
		while = "Semper was off"
	default:
		while = "the mailbox was out of reach"
	}
	return fmt.Sprintf("Caught up %d %s from while %s.", n, noun, while)
}
