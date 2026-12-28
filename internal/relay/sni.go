package relay

import (
	"bytes"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"time"
)

// ErrHelloTooLarge: the ClientHello is over the relay's cap.
var ErrHelloTooLarge = errors.New("the TLS hello is too large")

// ErrNoServerName: the ClientHello names no server.
var ErrNoServerName = errors.New("the TLS hello names no server")

// errPeeked stops the handshake once the hello is read.
var errPeeked = errors.New("peeked")

// PeekHello reads a TLS ClientHello from c and returns the server name it
// asks for and every byte it read, which the caller replays in front of the
// connection (Replay). It never writes to c and never ends TLS: Go's own TLS
// server parses the hello, and is stopped right after. It reads at most max
// bytes and gives up after timeout. The read deadline is cleared after.
func PeekHello(c net.Conn, max int, timeout time.Duration) (string, []byte, error) {
	if err := c.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return "", nil, err
	}
	defer c.SetReadDeadline(time.Time{})
	p := &peekConn{Conn: c, max: max}
	var name string
	var saw bool
	err := tls.Server(p, &tls.Config{GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
		name, saw = h.ServerName, true
		return nil, errPeeked
	}}).Handshake()
	switch {
	case p.over:
		return "", p.buf.Bytes(), ErrHelloTooLarge
	case !saw:
		if err == nil {
			err = errors.New("no TLS hello")
		}
		return "", p.buf.Bytes(), err
	case name == "":
		return "", p.buf.Bytes(), ErrNoServerName
	}
	return name, p.buf.Bytes(), nil
}

// peekConn records what it reads, up to max bytes, and writes nothing: the
// stopped handshake's alert never reaches the client.
type peekConn struct {
	net.Conn
	buf  bytes.Buffer
	max  int
	over bool
}

func (p *peekConn) Read(b []byte) (int, error) {
	room := p.max - p.buf.Len()
	if room <= 0 {
		p.over = true
		return 0, ErrHelloTooLarge
	}
	if len(b) > room {
		b = b[:room]
	}
	n, err := p.Conn.Read(b)
	p.buf.Write(b[:n])
	return n, err
}

func (p *peekConn) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
func (p *peekConn) Close() error              { return nil }
func (p *peekConn) SetDeadline(time.Time) error {
	return nil // the caller's read deadline stands
}
func (p *peekConn) SetWriteDeadline(time.Time) error { return nil }

// Replay is c with first read before anything else, so a TLS server sees
// the hello PeekHello took.
func Replay(c net.Conn, first []byte) net.Conn {
	return &replayConn{Conn: c, first: first}
}

type replayConn struct {
	net.Conn
	first []byte
}

func (r *replayConn) Read(b []byte) (int, error) {
	if len(r.first) > 0 {
		n := copy(b, r.first)
		r.first = r.first[n:]
		return n, nil
	}
	return r.Conn.Read(b)
}
