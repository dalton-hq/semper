package relay

import (
	"bytes"
	"crypto/tls"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/relay/relaytest"
)

// helloFrom starts Go's own TLS client on a pipe and returns the server
// side, which records what the client sent.
func helloFrom(t *testing.T, cfg *tls.Config) net.Conn {
	t.Helper()
	server, client := net.Pipe()
	rec := &recorder{Conn: client}
	go func() {
		c := tls.Client(rec, cfg)
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		_ = c.Handshake()
	}()
	t.Cleanup(func() { server.Close(); client.Close() })
	return &pipeTap{Conn: server, rec: rec}
}

type recorder struct {
	net.Conn
	buf bytes.Buffer
}

func (r *recorder) Write(p []byte) (int, error) { r.buf.Write(p); return r.Conn.Write(p) }

type pipeTap struct {
	net.Conn
	rec *recorder
}

func TestPeekHelloReadsTheServerNameAndKeepsEveryByte(t *testing.T) {
	ca := relaytest.NewCA(t)
	conn := helloFrom(t, &tls.Config{ServerName: "abcdefghijklmnopqrst.relay.example", RootCAs: ca.Pool(), MinVersion: tls.VersionTLS12})
	name, read, err := PeekHello(conn, 16<<10, 2*time.Second)
	if err != nil || name != "abcdefghijklmnopqrst.relay.example" {
		t.Fatalf("name %q err %v", name, err)
	}
	if len(read) == 0 || read[0] != 0x16 {
		t.Fatalf("read %x", read[:min(len(read), 8)])
	}
	if sent := conn.(*pipeTap).rec.buf.Bytes(); !bytes.Equal(read, sent) {
		t.Errorf("read %d bytes, the client sent %d: the replay would differ", len(read), len(sent))
	}
}

// What PeekHello read, replayed in front of the connection, completes a
// real handshake: the peek changes nothing the two ends see.
func TestAReplayedHelloCompletesTheHandshake(t *testing.T) {
	ca := relaytest.NewCA(t)
	host := "abcdefghijklmnopqrst.test"
	server, client := net.Pipe()
	t.Cleanup(func() { server.Close(); client.Close() })
	done := make(chan error, 1)
	go func() {
		c := tls.Client(client, &tls.Config{ServerName: host, RootCAs: ca.Pool(), MinVersion: tls.VersionTLS12})
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		err := c.Handshake()
		if err == nil {
			_, err = c.Write([]byte("ping"))
		}
		done <- err
	}()
	name, read, err := PeekHello(server, 16<<10, 2*time.Second)
	if err != nil || name != host {
		t.Fatalf("peek: %q %v", name, err)
	}
	tc := tls.Server(Replay(server, read), ca.ServerConfig(host))
	_ = tc.SetDeadline(time.Now().Add(3 * time.Second))
	if err := tc.Handshake(); err != nil {
		t.Fatalf("handshake after replay: %v", err)
	}
	buf := make([]byte, 4)
	if _, err := tc.Read(buf); err != nil || string(buf) != "ping" {
		t.Fatalf("read %q %v", buf, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestPeekHelloRefusesWhatIsNotAHello(t *testing.T) {
	ca := relaytest.NewCA(t)
	cases := []struct {
		name string
		send func(net.Conn)
	}{
		{"plain http", func(c net.Conn) { c.Write([]byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n")) }},
		{"junk", func(c net.Conn) { c.Write(bytes.Repeat([]byte{0xff}, 64)) }},
		{"a record that is not a handshake", func(c net.Conn) { c.Write([]byte{0x17, 0x03, 0x03, 0x00, 0x05, 1, 2, 3, 4, 5}) }},
		{"a hello cut short", func(c net.Conn) {
			c.Write([]byte{0x16, 0x03, 0x01, 0x02, 0x00, 0x01, 0x00, 0x01, 0xfc, 0x03, 0x03})
			c.Close()
		}},
		{"a malformed hello", func(c net.Conn) {
			body := append([]byte{0x01, 0x00, 0x00, 0x08}, bytes.Repeat([]byte{0x42}, 8)...)
			c.Write(append([]byte{0x16, 0x03, 0x01, 0x00, byte(len(body))}, body...))
		}},
		{"nothing, then closed", func(c net.Conn) { c.Close() }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			server, client := net.Pipe()
			t.Cleanup(func() { server.Close(); client.Close() })
			go c.send(client)
			name, read, err := PeekHello(server, 16<<10, time.Second)
			if err == nil {
				t.Fatalf("peeked %q", name)
			}
			if len(read) > 16<<10 {
				t.Errorf("read %d bytes", len(read))
			}
		})
	}
	t.Run("no server name", func(t *testing.T) {
		conn := helloFrom(t, &tls.Config{InsecureSkipVerify: true}) //nolint:gosec // no name is the point
		if name, _, err := PeekHello(conn, 16<<10, time.Second); !errors.Is(err, ErrNoServerName) {
			t.Fatalf("name %q err %v", name, err)
		}
	})
	_ = ca
}

func TestPeekHelloStopsAtItsSizeAndItsDeadline(t *testing.T) {
	ca := relaytest.NewCA(t)
	// Go's own hello is over 256 bytes.
	conn := helloFrom(t, &tls.Config{ServerName: "abcdefghijklmnopqrst.test", RootCAs: ca.Pool()})
	_, read, err := PeekHello(conn, 256, time.Second)
	if !errors.Is(err, ErrHelloTooLarge) || len(read) > 256 {
		t.Fatalf("err %v after %d bytes", err, len(read))
	}

	// A hello that claims 16 KiB and sends it slowly.
	server, client := net.Pipe()
	t.Cleanup(func() { server.Close(); client.Close() })
	go client.Write([]byte{0x16, 0x03, 0x01, 0x40, 0x00, 0x01, 0x00, 0x3f, 0xfc})
	start := time.Now()
	if _, _, err := PeekHello(server, 16<<10, 200*time.Millisecond); err == nil {
		t.Fatal("a stalled hello peeked")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("gave up after %v", took)
	}
	if !strings.Contains(ErrHelloTooLarge.Error(), "hello") {
		t.Error(ErrHelloTooLarge)
	}
}
