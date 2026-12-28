package relay

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestTheIDIsTwentyBase32CharactersOfTheKeysHash(t *testing.T) {
	id, err := NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	got := id.ID()
	if len(got) != IDLen || !ValidID(got) || strings.ToLower(got) != got {
		t.Fatalf("id %q", got)
	}
	if IDOf(id.Public()) != got {
		t.Error("the id is not the public key's")
	}
	again, err := ParseIdentity(id.Encode())
	if err != nil || again.ID() != got || !again.Public().Equal(id.Public()) {
		t.Fatalf("the identity does not survive the keychain: %v", err)
	}
	other, _ := NewIdentity()
	if other.ID() == got {
		t.Error("two keys, one id")
	}
}

func TestAnIdentityNeverPrintsItsKey(t *testing.T) {
	id, _ := NewIdentity()
	for _, s := range []string{fmt.Sprint(id), fmt.Sprintf("%v %+v %s %#v", id, id, id, id)} {
		if strings.Contains(s, id.Encode()) || !strings.Contains(s, id.ID()) {
			t.Errorf("printed %q", s)
		}
	}
}

func TestParseIdentityRefusesJunk(t *testing.T) {
	for _, s := range []string{"", "x", "!!!!", strings.Repeat("A", 40)} {
		if _, err := ParseIdentity(s); err == nil {
			t.Errorf("%q parsed", s)
		}
	}
}

func TestValidID(t *testing.T) {
	cases := map[string]bool{
		"abcdefghijklmnopqrst":  true,
		"a2345672345672345672":  true,
		"abcdefghijklmnopqrs":   false, // 19
		"abcdefghijklmnopqrstu": false, // 21
		"Abcdefghijklmnopqrst":  false, // upper case
		"abcdefghijklmnopqrs1":  false, // 1 is not base32
		"abcdefghijklmnopqrs-":  false,
		"":                      false,
	}
	for id, want := range cases {
		if ValidID(id) != want {
			t.Errorf("ValidID(%q) = %v", id, !want)
		}
	}
}

func TestNames(t *testing.T) {
	// semper.run belongs to someone else: never the default.
	if DefaultDomain == "semper.run" {
		t.Errorf("default domain %q", DefaultDomain)
	}
	if Shown("") != ShownDomain || Shown("relay.example.org") != "relay.example.org" {
		t.Error("shown domain")
	}
	if ConnectHost("relay.example") != "connect.relay.example" || Host("abcdefghijklmnopqrst", "relay.example") != "abcdefghijklmnopqrst.relay.example" {
		t.Error("names")
	}
	cases := []struct {
		host string
		id   string
		ok   bool
	}{
		{"abcdefghijklmnopqrst.relay.example", "abcdefghijklmnopqrst", true},
		{"ABCDEFGHIJKLMNOPQRST.Relay.Example.", "abcdefghijklmnopqrst", true},
		{"connect.relay.example", "", false},
		{"relay.example", "", false},
		{"x.abcdefghijklmnopqrst.relay.example", "", false},
		{"abcdefghijklmnopqrst.relay.example.evil.com", "", false},
		{"abcdefghijklmnopqrst.notrelay.example", "", false},
		{"", "", false},
	}
	for _, c := range cases {
		id, ok := IDFromHost(c.host, "relay.example")
		if id != c.id || ok != c.ok {
			t.Errorf("IDFromHost(%q) = %q %v", c.host, id, ok)
		}
	}
}

func TestDomainRules(t *testing.T) {
	for d, ok := range map[string]bool{"relay.example": true, "relay.example.org": true, "test": true, "": false, "-x.org": false, "a..b": false, "a b": false, "x.org/": false} {
		if err := CheckDomain(d); (err == nil) != ok {
			t.Errorf("CheckDomain(%q) = %v", d, err)
		}
	}
}

func TestAProofVerifiesOnceForItsOwnRelayAndTime(t *testing.T) {
	id, _ := NewIdentity()
	now := time.Unix(1_800_000_000, 0)
	host := ConnectHost("relay.example")
	p, err := id.Prove(host, now)
	if err != nil {
		t.Fatal(err)
	}
	h := http.Header{}
	p.Apply(h)
	got, err := ProofFrom(h).Verify(host, now.Add(time.Minute))
	if err != nil || got != id.ID() {
		t.Fatalf("verify = %q %v", got, err)
	}
	if ProofFrom(h).Nonce == "" || len(ProofFrom(h).Nonce) < 16 {
		t.Errorf("nonce %q", ProofFrom(h).Nonce)
	}
	again, _ := id.Prove(host, now)
	if again.Nonce == p.Nonce {
		t.Error("two proofs share a nonce")
	}

	bad := func(name string, mutate func(*Proof), at time.Time, relayHost string) {
		t.Helper()
		q := p
		if mutate != nil {
			mutate(&q)
		}
		if _, err := q.Verify(relayHost, at); err == nil {
			t.Errorf("%s: verified", name)
		}
	}
	bad("another relay", nil, now, ConnectHost("other.run"))
	bad("stale", nil, now.Add(MaxClockSkew+time.Second), host)
	bad("from the future", nil, now.Add(-MaxClockSkew-time.Second), host)
	bad("another nonce", func(q *Proof) { q.Nonce = again.Nonce }, now, host)
	bad("another time", func(q *Proof) { q.Time = fmt.Sprint(now.Unix() + 1) }, now, host)
	other, _ := NewIdentity()
	bad("another key", func(q *Proof) { q.Key = other.publicString() }, now, host)
	bad("no signature", func(q *Proof) { q.Signature = "" }, now, host)
	bad("junk key", func(q *Proof) { q.Key = "!!" }, now, host)
	bad("short key", func(q *Proof) { q.Key = "AAAA" }, now, host)
	bad("junk time", func(q *Proof) { q.Time = "soon" }, now, host)
	bad("short nonce", func(q *Proof) { q.Nonce = "abc" }, now, host)
}

func TestASignatureCannotBeMadeWithoutTheKey(t *testing.T) {
	id, _ := NewIdentity()
	now := time.Unix(1_800_000_000, 0)
	p, _ := id.Prove("connect.relay.example", now)
	// A stranger signs the same bytes with their own key but names ours.
	_, stranger, _ := ed25519.GenerateKey(nil)
	forged := p
	forged.Signature = encode(ed25519.Sign(stranger, signed("connect.relay.example", p.Time, p.Nonce)))
	if _, err := forged.Verify("connect.relay.example", now); err == nil {
		t.Fatal("a forged signature verified")
	}
}

func TestThePreambleCarriesTheClientsAddress(t *testing.T) {
	for _, a := range []string{"203.0.113.7:51234", "[2001:db8::1]:443"} {
		ap := netip.MustParseAddrPort(a)
		var buf bytes.Buffer
		if err := WritePreamble(&buf, ap); err != nil {
			t.Fatal(err)
		}
		buf.WriteString("\x16\x03\x01rest")
		r := bufio.NewReader(&buf)
		got, err := ReadPreamble(r)
		if err != nil || got != ap {
			t.Fatalf("preamble %v %v", got, err)
		}
		rest, _ := r.ReadString(0)
		if rest != "\x16\x03\x01rest" {
			t.Errorf("after the preamble: %q", rest)
		}
	}
	for _, junk := range []string{"", "hello\n", Proto + " nonsense\n", Proto + " 1.2.3.4\n", strings.Repeat("x", 200) + "\n", Proto + " 1.2.3.4:5"} {
		if _, err := ReadPreamble(bufio.NewReader(strings.NewReader(junk))); err == nil {
			t.Errorf("%q read as a preamble", junk)
		}
	}
}

func TestATokenHasOneShape(t *testing.T) {
	a, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := NewToken()
	if a == b || !ValidToken(a) || !ValidToken(b) {
		t.Errorf("tokens %q and %q", a, b)
	}
	for _, s := range []string{"", "%zz", "a b", "a/b", "..", "a?b", "a+b", "a=", "\n", "é", strings.Repeat("a", 129)} {
		if ValidToken(s) {
			t.Errorf("%q passes for a token", s)
		}
	}
}
