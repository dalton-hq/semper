package devices

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func answerFixture() Answer {
	return Answer{DaemonID: "d1", DeviceID: "dev_x", InterruptID: "int_1", EntryHash: "h1", Action: "ASK_ACTION_CHOOSE",
		Values: []string{"a", "b\nc"}, Text: "héllo", Steps: []AnswerStep{{Values: []string{"s1"}, Text: "t"}},
		ClientRequestID: "req-1", SignedAtMs: 1765600000000}
}

// TestAnswerBytesGolden: the canonical form is fixed. web/src/lib/device.ts
// builds the same bytes from the same answer and checks this file too.
func TestAnswerBytesGolden(t *testing.T) {
	got := AnswerBytes(answerFixture())
	path := filepath.Join("..", "..", "testdata", "golden", "devices", "answer_bytes.txt")
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("AnswerBytes changed:\n%s\nwant\n%s", got, want)
	}
}

func signed(t *testing.T, k *ecdsa.PrivateKey, a Answer) []byte {
	t.Helper()
	sum := sha256.Sum256(AnswerBytes(a))
	sig, err := ecdsa.SignASN1(rand.Reader, k, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return sig
}

func pubDER(t *testing.T, k *ecdsa.PrivateKey) []byte {
	t.Helper()
	b, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestSecuritySignedApprovalRules: a missing key, the wrong key, a changed
// field, an old or future time, no request id, no version shown and a
// reused request id are each refused.
func TestSecuritySignedApprovalRules(t *testing.T) {
	k, _ := NewKey()
	other, _ := NewKey()
	now := time.UnixMilli(answerFixture().SignedAtMs).Add(5 * time.Second)
	a := answerFixture()
	sig := signed(t, k, a)
	changed := func(f func(*Answer)) Answer { c := a; f(&c); return c }
	for _, tt := range []struct {
		name string
		key  []byte
		a    Answer
		sig  []byte
		want error
	}{
		{"no approval key", nil, a, sig, ErrCannotApprove},
		{"not a key", []byte("nope"), a, sig, ErrCannotApprove},
		{"the wrong key", pubDER(t, other), a, sig, ErrBadSignature},
		{"another ask", pubDER(t, k), changed(func(c *Answer) { c.InterruptID = "int_2" }), sig, ErrBadSignature},
		{"another version", pubDER(t, k), changed(func(c *Answer) { c.EntryHash = "h2" }), sig, ErrBadSignature},
		{"another action", pubDER(t, k), changed(func(c *Answer) { c.Action = "ASK_ACTION_DENY" }), sig, ErrBadSignature},
		{"another pick", pubDER(t, k), changed(func(c *Answer) { c.Values = []string{"a"} }), sig, ErrBadSignature},
		{"another computer", pubDER(t, k), changed(func(c *Answer) { c.DaemonID = "d2" }), sig, ErrBadSignature},
		{"no request id", pubDER(t, k), changed(func(c *Answer) { c.ClientRequestID = "" }), sig, ErrNoRequestID},
		{"no version shown", pubDER(t, k), changed(func(c *Answer) { c.EntryHash = "" }), sig, ErrNoVersionShown},
		{"garbage signature", pubDER(t, k), a, []byte{1, 2, 3}, ErrBadSignature},
	} {
		t.Run(tt.name, func(t *testing.T) {
			v := NewVerifier(func() time.Time { return now })
			if err := v.Verify(tt.key, tt.a, tt.sig); !errors.Is(err, tt.want) {
				t.Errorf("Verify = %v, want %v", err, tt.want)
			}
		})
	}
	t.Run("old and future signatures", func(t *testing.T) {
		for _, at := range []time.Time{now.Add(SignatureMaxAge), now.Add(-time.Minute)} {
			v := NewVerifier(func() time.Time { return at })
			if err := v.Verify(pubDER(t, k), a, sig); !errors.Is(err, ErrOldSignature) {
				t.Errorf("at %v: %v, want ErrOldSignature", at.Sub(now), err)
			}
		}
	})
	t.Run("once", func(t *testing.T) {
		v := NewVerifier(func() time.Time { return now })
		if err := v.Verify(pubDER(t, k), a, sig); err != nil {
			t.Fatalf("a good signature: %v", err)
		}
		if err := v.Verify(pubDER(t, k), a, sig); !errors.Is(err, ErrUsedSignature) {
			t.Errorf("the same again = %v, want ErrUsedSignature", err)
		}
	})
}

func TestParseLink(t *testing.T) {
	good := Link{DaemonID: "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789-_abcde", OfferID: "pair_x", Secret: "c2VjcmV0c2VjcmV0c2VjcmV0",
		Addresses: []string{"192.168.1.20:7726", "100.101.102.103:7726"}, Name: "Studio Mac"}
	got, err := ParseLink(good.String())
	if err != nil || got.DaemonID != good.DaemonID || got.OfferID != good.OfferID || got.Secret != good.Secret ||
		len(got.Addresses) != 2 || got.Name != "Studio Mac" {
		t.Fatalf("round trip = %+v, %v", got, err)
	}
	for _, bad := range []string{
		"https://example.com/pair",
		"semper://pair?v=2&d=x",
		"semper://inbox",
		"semper://pair?v=1&d=short&o=o&s=s&a=1.2.3.4:7726",
		"semper://pair?v=1&d=AbCdEfGhIjKlMnOpQrStUvWxYz0123456789-_abcde&o=o&s=s&a=",
		"semper://pair?v=1&d=AbCdEfGhIjKlMnOpQrStUvWxYz0123456789-_abcde&o=o&s=s&a=evil.example.com:7726",
		"semper://pair?v=1&d=AbCdEfGhIjKlMnOpQrStUvWxYz0123456789-_abcde&o=o&s=s&a=1.2.3.4",
	} {
		if _, err := ParseLink(bad); !errors.Is(err, ErrNotALink) {
			t.Errorf("%q = %v, want ErrNotALink", bad, err)
		}
	}
}

func TestRouteOf(t *testing.T) {
	for _, tt := range []struct{ addr, want string }{
		{"127.0.0.1", RouteLoopback}, {"::1", RouteLoopback},
		{"192.168.1.20", RouteHomeNetwork}, {"10.0.0.5", RouteHomeNetwork}, {"172.16.3.4", RouteHomeNetwork}, {"fd12::1", RouteHomeNetwork},
		{"100.101.102.103", RouteTailnet}, {"fd7a:115c:a1e0::1", RouteTailnet},
		{"8.8.8.8", ""}, {"100.128.0.1", ""}, {"169.254.1.1", ""}, {"0.0.0.0", ""}, {"2001:db8::1", ""}, {"224.0.0.1", ""},
	} {
		if got := RouteOf(netip.MustParseAddr(tt.addr)); got != tt.want {
			t.Errorf("RouteOf(%s) = %q, want %q", tt.addr, got, tt.want)
		}
	}
}

func TestAddressesListHomeThenTailnet(t *testing.T) {
	addrs := []net.Addr{
		&net.IPNet{IP: net.ParseIP("100.101.102.103"), Mask: net.CIDRMask(32, 32)},
		&net.IPNet{IP: net.ParseIP("127.0.0.1"), Mask: net.CIDRMask(8, 32)},
		&net.IPNet{IP: net.ParseIP("192.168.1.20"), Mask: net.CIDRMask(24, 32)},
		&net.IPNet{IP: net.ParseIP("8.8.8.8"), Mask: net.CIDRMask(24, 32)},
		&net.IPNet{IP: net.ParseIP("fe80::1"), Mask: net.CIDRMask(64, 128)},
	}
	got := addressesFrom(addrs, 7726)
	if len(got) != 2 || got[0] != "192.168.1.20:7726" || got[1] != "100.101.102.103:7726" {
		t.Errorf("addresses = %v", got)
	}
}

// fakeConn is a connection with chosen addresses.
type fakeConn struct {
	net.Conn
	local, remote net.Addr
	closed        bool
}

func (c *fakeConn) LocalAddr() net.Addr  { return c.local }
func (c *fakeConn) RemoteAddr() net.Addr { return c.remote }
func (c *fakeConn) Close() error         { c.closed = true; return nil }

type fakeListener struct {
	net.Listener
	conns []*fakeConn
}

func (l *fakeListener) Accept() (net.Conn, error) {
	if len(l.conns) == 0 {
		return nil, net.ErrClosed
	}
	c := l.conns[0]
	l.conns = l.conns[1:]
	return c, nil
}

func tcp(s string) net.Addr { return net.TCPAddrFromAddrPort(netip.MustParseAddrPort(s)) }

// TestSecurityDeviceDoorKeepsOnlyPrivateAndTailnetAddresses: a connection
// from or to a public address is closed before TLS.
func TestSecurityDeviceDoorKeepsOnlyPrivateAndTailnetAddresses(t *testing.T) {
	public := &fakeConn{local: tcp("192.168.1.20:7726"), remote: tcp("8.8.8.8:5000")}
	toPublic := &fakeConn{local: tcp("203.0.113.9:7726"), remote: tcp("192.168.1.30:5000")}
	home := &fakeConn{local: tcp("192.168.1.20:7726"), remote: tcp("192.168.1.30:5000")}
	l := filteredListener{Listener: &fakeListener{conns: []*fakeConn{public, toPublic, home}}, log: nopLog()}
	c, err := l.Accept()
	if err != nil || c != home {
		t.Fatalf("accepted %v, %v; want the home network's", c, err)
	}
	if !public.closed || !toPublic.closed || home.closed {
		t.Errorf("closed: public %v, to public %v, home %v", public.closed, toPublic.closed, home.closed)
	}
}

// TestIdentityIsKeptAndPrivate: the key is made once, 0600, and read back
// as the same id; one others can read is refused.
func TestIdentityIsKeptAndPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "device-door.key")
	a, err := LoadIdentity(path, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, %v; want 0600", info.Mode(), err)
	}
	b, err := LoadIdentity(path, time.Now())
	if err != nil || b.ID != a.ID || len(a.ID) != 43 {
		t.Fatalf("again = %v, %v; want the same id %s", b, err, a.ID)
	}
	if string(a.NotifyKey("dev_1")) != string(b.NotifyKey("dev_1")) || string(a.NotifyKey("dev_1")) == string(a.NotifyKey("dev_2")) {
		t.Error("notify keys are not one per device and stable")
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadIdentity(path, time.Now()); err == nil {
		t.Error("a key others can read was used")
	}
}

func nopLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// TestQRCodeOfALink: a pairing link fits a QR code a phone reads, and the
// terminal's drawing has one line for every two rows.
func TestQRCodeOfALink(t *testing.T) {
	l := Link{DaemonID: "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789-_abcde", OfferID: "pair_AbCdEfGhIjKlMnOp", Secret: "c2VjcmV0c2VjcmV0c2VjcmV0c2VjcmV0c2VjcmV0c2U",
		Addresses: []string{"192.168.100.200:7726", "100.101.102.103:7726"}, Name: "Studio Mac"}
	size, mods, err := QR(l.String())
	if err != nil {
		t.Fatal(err)
	}
	if size < 21 || (size-17)%4 != 0 || len(mods) != (size*size+7)/8 {
		t.Fatalf("size %d with %d bytes", size, len(mods))
	}
	// The three finder patterns: the corners are dark.
	dark := func(x, y int) bool { i := y*size + x; return mods[i/8]&(1<<(7-i%8)) != 0 }
	if !dark(0, 0) || !dark(size-1, 0) || !dark(0, size-1) || dark(7, 7) {
		t.Error("the finder patterns are not where a reader looks")
	}
	lines := strings.Split(strings.TrimRight(QRText(size, mods), "\n"), "\n")
	if want := (size + 4 + 1) / 2; len(lines) != want {
		t.Errorf("%d lines, want %d", len(lines), want)
	}
}
