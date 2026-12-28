package hook

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func mail(from, subject, text string) Event {
	return Event{Kind: KindEmail, SourceID: "mbx_1", Key: "<m1@acme.com>", From: from, Subject: subject, Text: text, Folder: "INBOX", Verified: true}
}

func TestMatch(t *testing.T) {
	tests := []struct {
		name string
		kind string
		rule Rule
		ev   Event
		want bool
	}{
		{"domain", KindEmail, Rule{From: []string{"acme.com"}}, mail("dana@acme.com", "Hi", ""), true},
		{"domain with at", KindEmail, Rule{From: []string{"@acme.com"}}, mail("dana@acme.com", "Hi", ""), true},
		{"subdomain", KindEmail, Rule{From: []string{"acme.com"}}, mail("dana@eu.acme.com", "Hi", ""), true},
		{"not a lookalike", KindEmail, Rule{From: []string{"acme.com"}}, mail("dana@notacme.com", "Hi", ""), false},
		{"address", KindEmail, Rule{From: []string{"Dana@Acme.com"}}, mail("dana@acme.com", "Hi", ""), true},
		{"other address", KindEmail, Rule{From: []string{"dana@acme.com"}}, mail("lee@acme.com", "Hi", ""), false},
		{"words in subject", KindEmail, Rule{From: []string{"acme.com"}, Words: []string{"invoice"}}, mail("dana@acme.com", "Invoice question", ""), true},
		{"words in text", KindEmail, Rule{From: []string{"acme.com"}, Words: []string{"refund", "invoice"}}, mail("dana@acme.com", "Hi", "about the invoice."), true},
		{"words are whole", KindEmail, Rule{From: []string{"acme.com"}, Words: []string{"voice"}}, mail("dana@acme.com", "Invoice", ""), false},
		{"no word", KindEmail, Rule{From: []string{"acme.com"}, Words: []string{"refund"}}, mail("dana@acme.com", "Hi", "thanks"), false},
		{"except", KindEmail, Rule{From: []string{"acme.com"}, Except: []string{"billing@acme.com"}}, mail("billing@acme.com", "Hi", ""), false},
		{"other folder", KindEmail, Rule{From: []string{"acme.com"}, Folder: "Customers"}, mail("dana@acme.com", "Hi", ""), false},
		{"folder by label", KindEmail, Rule{Folder: "Customers"}, func() Event { e := mail("x@y.com", "Hi", ""); e.Labels = []string{"Customers"}; return e }(), true},
		{"webhook, every delivery", KindWebhook, Rule{}, Event{Kind: KindWebhook, Text: `{"a":1}`}, true},
		{"webhook words", KindWebhook, Rule{Words: []string{"paid"}}, Event{Kind: KindWebhook, Text: `{"type":"invoice.paid"}`}, true},
		{"webhook no word", KindWebhook, Rule{Words: []string{"failed"}}, Event{Kind: KindWebhook, Text: `{"type":"invoice.paid"}`}, false},
		{"kind mismatch", KindEmail, Rule{From: []string{"acme.com"}}, Event{Kind: KindWebhook, From: "dana@acme.com"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Match(tc.kind, tc.rule, tc.ev); got != tc.want {
				t.Fatalf("Match = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name string
		kind string
		rule Rule
		want string // part of the error, or empty
	}{
		{"domain", KindEmail, Rule{From: []string{"acme.com"}}, ""},
		{"free mail domain", KindEmail, Rule{From: []string{"gmail.com"}}, "Name full addresses"},
		{"free mail address", KindEmail, Rule{From: []string{"dana@gmail.com"}}, ""},
		{"nothing to match", KindEmail, Rule{Words: []string{"invoice"}}, "Say who the email is from"},
		{"folder only", KindEmail, Rule{Folder: "Customers"}, ""},
		{"bad entry", KindEmail, Rule{From: []string{"not an address"}}, "is not an address or a domain"},
		{"webhook", KindWebhook, Rule{}, ""},
		{"webhook from", KindWebhook, Rule{From: []string{"acme.com"}}, "A webhook has no sender"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate(tc.kind, tc.rule)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("Validate = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestDecide(t *testing.T) {
	at := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	on := Gate{State: StateOn, Limits: DefaultLimits()}
	fresh := func(mut func(*Event)) Event {
		e := mail("dana@acme.com", "Invoice", "hi")
		e.ReceivedAt = at.Add(-time.Minute)
		if mut != nil {
			mut(&e)
		}
		return e
	}
	tests := []struct {
		name     string
		gate     Gate
		ev       Event
		counts   Counts
		decision string
		reason   string
	}{
		{"fires", on, fresh(nil), Counts{}, Fire, ""},
		{"paused", Gate{State: StatePaused, Limits: DefaultLimits()}, fresh(nil), Counts{}, Skipped, ReasonPaused},
		{"off", Gate{State: StateOff, Limits: DefaultLimits()}, fresh(nil), Counts{}, Skipped, ReasonOff},
		{"own address", on, fresh(func(e *Event) { e.OwnAddress = true }), Counts{}, Skipped, ReasonOwnAddress},
		{"newsletter", on, fresh(func(e *Event) { e.ListHeader = "List-Id" }), Counts{}, Skipped, ReasonNewsletter},
		{"auto reply", on, fresh(func(e *Event) { e.AutoSubmitted = "auto-replied" }), Counts{}, Skipped, ReasonAutoReply},
		{"auto submitted no", on, fresh(func(e *Event) { e.AutoSubmitted = "no" }), Counts{}, Fire, ""},
		{"bounce", on, fresh(func(e *Event) { e.ReturnPath = "<>" }), Counts{}, Skipped, ReasonBounce},
		{"mailer daemon", on, fresh(func(e *Event) { e.From = "mailer-daemon@acme.com" }), Counts{}, Skipped, ReasonBounce},
		{"bulk", on, fresh(func(e *Event) { e.Precedence = "Bulk" }), Counts{}, Skipped, ReasonBulk},
		{"noreply", on, fresh(func(e *Event) { e.From = "no-reply@acme.com" }), Counts{}, Skipped, ReasonNoReply},
		{"reply", on, fresh(func(e *Event) { e.InReplyTo = "<m0@acme.com>" }), Counts{}, Skipped, ReasonReply},
		{"reply in any thread", Gate{State: StateOn, Limits: DefaultLimits(), AnyThread: true}, fresh(func(e *Event) { e.InReplyTo = "<m0@acme.com>" }), Counts{}, Fire, ""},
		{"not verified", on, fresh(func(e *Event) { e.Verified = false }), Counts{}, Held, ReasonNotVerified},
		{"late", on, fresh(func(e *Event) { e.ReceivedAt = at.Add(-61 * time.Minute) }), Counts{}, Held, ReasonLate},
		{"burst", on, fresh(nil), Counts{Recent: BurstMatches}, Held, ReasonBurst},
		{"hour", on, fresh(nil), Counts{Hour: 10}, Held, ReasonOverLimit},
		{"day", on, fresh(nil), Counts{Day: 50}, Held, ReasonDailyCap},
		{"sender", on, fresh(nil), Counts{SenderHour: 3}, Held, ReasonOverLimit},
		{"all hooks", on, fresh(nil), Counts{AllHour: MaxAllPerHour}, Held, ReasonOverLimit},
		{"confirm first", Gate{State: StateOn, Limits: DefaultLimits(), ConfirmationsLeft: 3}, fresh(nil), Counts{}, Confirm, ""},
		{"webhook never late", on, Event{Kind: KindWebhook, Verified: true, ReceivedAt: at.Add(-3 * time.Hour)}, Counts{}, Fire, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, r := Decide(tc.gate, tc.ev, tc.counts, at)
			if d != tc.decision || r != tc.reason {
				t.Fatalf("Decide = %s %q, want %s %q", d, r, tc.decision, tc.reason)
			}
		})
	}
}

func TestVerifySender(t *testing.T) {
	tests := []struct {
		name    string
		trusted string
		from    string
		headers []string
		want    bool
	}{
		{"dmarc pass", "mx.google.com", "dana@acme.com", []string{"mx.google.com; dkim=pass header.i=@acme.com; spf=pass smtp.mailfrom=acme.com; dmarc=pass (p=NONE) header.from=acme.com"}, true},
		{"dkim aligned", "mx.google.com", "dana@eu.acme.com", []string{"mx.google.com; dkim=pass header.d=acme.com"}, true},
		{"dkim other domain", "mx.google.com", "dana@acme.com", []string{"mx.google.com; dkim=pass header.d=mailer.example"}, false},
		{"dmarc other domain", "mx.google.com", "dana@acme.com", []string{"mx.google.com; dmarc=pass header.from=evil.example"}, false},
		{"dmarc fail", "mx.google.com", "dana@acme.com", []string{"mx.google.com; dmarc=fail header.from=acme.com"}, false},
		{"forged id", "mx.google.com", "dana@acme.com", []string{"evil.example; dmarc=pass header.from=acme.com"}, false},
		{"trusted below a forged one", "mx.google.com", "dana@acme.com", []string{"mx.google.com; dmarc=none header.from=acme.com", "mx.google.com; dmarc=pass header.from=acme.com"}, false},
		{"no trusted id", "", "dana@acme.com", []string{"mx.google.com; dmarc=pass header.from=acme.com"}, false},
		{"version number", "mx.google.com", "dana@acme.com", []string{"mx.google.com 1; dmarc=pass header.from=acme.com"}, true},
		{"comments", "mx.google.com", "dana@acme.com", []string{"mx.google.com (the border); dmarc=pass (p=REJECT) header.from=acme.com"}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := VerifySender(tc.trusted, tc.from, tc.headers); got != tc.want {
				t.Fatalf("VerifySender = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestBoundary(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	a, b := Boundary(key, "hev_1"), Boundary(key, "hev_2")
	if len(a) != 26 || a == b || Boundary(key, "hev_1") != a {
		t.Fatalf("Boundary: %q %q", a, b)
	}
	if Boundary([]byte("other key other key other key 00"), "hev_1") == a {
		t.Fatal("the boundary does not depend on the key")
	}
}

func TestWebhookSignature(t *testing.T) {
	secret := "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"
	now := time.Unix(1614265330, 0)
	body := []byte(`{"test": 2432232314}`)
	// The example from the Standard Webhooks spec.
	sig := "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE="
	if err := VerifyWebhook(secret, "msg_p5jXN8AQM9LWM0D4loKWxJek", "1614265330", sig, body, now); err != nil {
		t.Fatalf("spec example: %v", err)
	}
	if err := VerifyWebhook(secret, "msg_p5jXN8AQM9LWM0D4loKWxJek", "1614265330", "v1,bad v1,"+sig[3:], body, now); err != nil {
		t.Fatalf("second signature: %v", err)
	}
	cases := map[string]error{
		"tampered":  VerifyWebhook(secret, "msg_p5jXN8AQM9LWM0D4loKWxJek", "1614265330", sig, []byte(`{"test": 1}`), now),
		"old":       VerifyWebhook(secret, "msg_p5jXN8AQM9LWM0D4loKWxJek", "1614265330", sig, body, now.Add(6*time.Minute)),
		"no id":     VerifyWebhook(secret, "", "1614265330", sig, body, now),
		"other key": VerifyWebhook("whsec_"+strings.Repeat("A", 32), "msg_p5jXN8AQM9LWM0D4loKWxJek", "1614265330", sig, body, now),
		"v2 only":   VerifyWebhook(secret, "msg_p5jXN8AQM9LWM0D4loKWxJek", "1614265330", "v2,"+sig[3:], body, now),
	}
	for name, err := range cases {
		if !errors.Is(err, ErrBadSignature) {
			t.Errorf("%s: %v, want ErrBadSignature", name, err)
		}
	}
	s, err := NewWebhookSecret(strings.NewReader(strings.Repeat("k", 64)))
	if err != nil || !strings.HasPrefix(s, "whsec_") {
		t.Fatalf("NewWebhookSecret = %q, %v", s, err)
	}
	ts := "1614265330"
	if err := VerifyWebhook(s, "id1", ts, SignWebhook(s, "id1", ts, body), body, now); err != nil {
		t.Fatalf("round trip: %v", err)
	}
}
