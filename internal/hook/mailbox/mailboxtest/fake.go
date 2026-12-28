// Package mailboxtest is a fake mailbox for tests and the demo: go-imap's
// in-memory server behind real TLS, with a certificate only the caller
// trusts. Never a real mailbox.
package mailboxtest

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
)

// Server is a running fake mailbox.
type Server struct {
	Host     string
	Port     int
	Address  string
	Password string
	// Trusted is the authserv-id Deliver writes in Authentication-Results.
	Trusted string

	user  *imapmemserver.User
	srv   *imapserver.Server
	tls   *tls.Config
	seq   atomic.Int64
	conns atomic.Int32
}

// New starts a fake mailbox for address, with password, and folders
// beside INBOX.
func New(address, password string, folders ...string) (*Server, error) {
	cert, pool, err := selfSigned()
	if err != nil {
		return nil, err
	}
	mem := imapmemserver.New()
	user := imapmemserver.NewUser(address, password)
	for _, name := range append([]string{"INBOX"}, folders...) {
		if err := user.Create(name, nil); err != nil {
			return nil, err
		}
	}
	mem.AddUser(user)
	s := &Server{Address: address, Password: password, Trusted: "mx.fake.example", user: user,
		tls: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	s.srv = imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			s.conns.Add(1)
			return session{mem.NewSession()}, nil, nil
		},
		Caps:   imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapIdle: {}},
		Logger: quiet{},
	})
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	if err != nil {
		return nil, err
	}
	go func() { _ = s.srv.Serve(ln) }()
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	s.Host = host
	s.Port, _ = strconv.Atoi(port)
	return s, nil
}

// session is a connection of the fake. go-imap's in-memory server tells an
// idling client only of mail that comes while it idles; a real one also tells
// it of mail that came just before, so this asks again and again.
type session struct{ imapserver.Session }

func (s session) Idle(w *imapserver.UpdateWriter, stop <-chan struct{}) error {
	t := time.NewTicker(10 * time.Millisecond)
	defer t.Stop()
	for {
		if err := s.Poll(w, true); err != nil {
			return err
		}
		select {
		case <-stop:
			return nil
		case <-t.C:
		}
	}
}

// Close stops the server.
func (s *Server) Close() { _ = s.srv.Close() }

// TLS trusts the fake's certificate, and nothing else.
func (s *Server) TLS() *tls.Config { return s.tls.Clone() }

// Connections is how many times a client connected.
func (s *Server) Connections() int { return int(s.conns.Load()) }

// Mail is one email to deliver.
type Mail struct {
	Folder   string // default INBOX
	From     string
	FromName string
	Subject  string
	Body     string
	// Headers are added as they are, e.g. "List-Id: <news.example>".
	Headers []string
	// Unverified leaves out the trusted Authentication-Results header.
	Unverified bool
	At         time.Time // arrival; default now
}

// Deliver puts one email in a folder.
func (s *Server) Deliver(m Mail) error {
	if m.Folder == "" {
		m.Folder = "INBOX"
	}
	if m.At.IsZero() {
		m.At = time.Now()
	}
	var h []string
	if !m.Unverified {
		h = append(h, fmt.Sprintf("Authentication-Results: %s; dmarc=pass header.from=%s", s.Trusted, m.From[strings.LastIndexByte(m.From, '@')+1:]))
	}
	from := m.From
	if m.FromName != "" {
		from = fmt.Sprintf("%q <%s>", m.FromName, m.From)
	}
	h = append(h, "From: "+from, "To: "+s.Address, "Subject: "+m.Subject,
		fmt.Sprintf("Message-ID: <%d.%d@fake.example>", time.Now().UnixNano(), s.seq.Add(1)),
		"Date: "+m.At.Format(time.RFC1123Z))
	h = append(h, m.Headers...)
	msg := strings.Join(append(h, "", m.Body, ""), "\r\n")
	_, err := s.user.Append(m.Folder, literal{bytes.NewReader([]byte(msg))}, &imap.AppendOptions{Time: m.At})
	return err
}

// UIDValidity is a folder's UIDVALIDITY.
func (s *Server) UIDValidity(folder string) (uint32, error) {
	d, err := s.user.Status(folder, &imap.StatusOptions{UIDValidity: true})
	if err != nil {
		return 0, err
	}
	return d.UIDValidity, nil
}

type literal struct{ *bytes.Reader }

func (l literal) Size() int64 { return int64(l.Len()) }

type quiet struct{}

func (quiet) Printf(string, ...any) {}

func selfSigned() (tls.Certificate, *x509.CertPool, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "fake mailbox"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:    x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	pool := x509.NewCertPool()
	pool.AddCert(parsed)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pool, nil
}
