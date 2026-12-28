package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	connectrpc "connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/daemon"
	"github.com/dalton-hq/semper/internal/lab"
)

// report prints one plain line a step: pass, fail or skip, what, and why.
type report struct {
	out              io.Writer
	pass, fail, skip int
}

func (r *report) ok(step, detail string) {
	r.pass++
	fmt.Fprintf(r.out, "pass  %s: %s\n", step, detail)
}

func (r *report) bad(step string, err error) {
	r.fail++
	fmt.Fprintf(r.out, "fail  %s: %v\n", step, err)
}

func (r *report) skipped(step, why string) {
	r.skip++
	fmt.Fprintf(r.out, "skip  %s: %s\n", step, why)
}

// check runs one step and reports it. It returns whether it passed.
func (r *report) check(step string, f func() (string, error)) bool {
	detail, err := f()
	if err != nil {
		r.bad(step, err)
		return false
	}
	r.ok(step, detail)
	return true
}

// e2e is one run of the lab's test: the lab's Semper as the person sees
// it, and the outside parties the lab plays.
type e2e struct {
	l      *labRun
	r      *report
	mode   *lab.Mode
	base   string // the lab Semper's app: http://127.0.0.1:17724
	app    semperv1connect.SemperServiceClient
	socket semperv1connect.SemperServiceClient
	// net is the internet as a platform sees it: every name under
	// relay.localhost leads to the relay on 127.0.0.1:443, and the lab's
	// roots are trusted, as a platform trusts Let's Encrypt's.
	net *http.Client
	sec labSecrets

	// What later steps use.
	connector *connectorRun
	phone     *phoneRun
	// secrets are what no log may hold: the connector's token and code,
	// the webhook's secret, the mailbox's password.
	secrets []string
}

// test runs every step. failed says whether any step failed.
func (l *labRun) test(ctx context.Context) (failed bool, err error) {
	e, err := l.open(ctx)
	if err != nil {
		return true, err
	}
	r := e.r
	l.say("The lab's test, against %s (lab mode). Every outside party here is a stand-in on this computer.", e.base)
	e.connectorSteps(ctx)
	e.hookSteps(ctx)
	e.phoneSteps(ctx)
	e.pushSteps(ctx)
	e.ownBotSteps(ctx)
	e.localBotSteps(ctx)
	e.stopSteps(ctx)
	e.logsHoldNoSecret(ctx)
	l.say("")
	l.say("%d passed, %d failed, %d skipped.", r.pass, r.fail, r.skip)
	return r.fail > 0, nil
}

// open checks the lab is up, in lab mode, and signs in as the person.
func (l *labRun) open(ctx context.Context) (*e2e, error) {
	env := map[string]string{"SEMPER_HOME": l.home, "SEMPER_LAB": l.home}
	m, err := lab.From(lab.Options{Getenv: func(k string) string { return env[k] }, UserHome: l.userHome})
	if err != nil || m == nil {
		return nil, fmt.Errorf("no lab at %s (%v). Run make lab first", l.home, err)
	}
	var sec labSecrets
	b, err := os.ReadFile(l.path(secretsFile))
	if err != nil {
		return nil, fmt.Errorf("the lab's %s: %w. Run make lab again", secretsFile, err)
	}
	if err := json.Unmarshal(b, &sec); err != nil {
		return nil, err
	}
	sock := filepath.Join(l.home, config.Current.Socket)
	socket, err := daemon.SocketClient(sock)
	if err != nil {
		return nil, fmt.Errorf("the lab's Semper is not running. Run make lab first")
	}
	info, err := socket.GetServerInfo(ctx, connectrpc.NewRequest(&semperv1.GetServerInfoRequest{}))
	if err != nil {
		return nil, err
	}
	if info.Msg.Lab == "" {
		return nil, errors.New("the Semper on the lab's socket is not in lab mode: the lab test runs only against a lab")
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", appPort)
	app, err := signIn(ctx, sock, base)
	if err != nil {
		return nil, err
	}
	// Every name under localhost is this computer, as on the internet a
	// platform's name lookup leads to the relay.
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: m.Roots, MinVersion: tls.VersionTLS12}, Proxy: nil,
		ForceAttemptHTTP2: true, MaxIdleConnsPerHost: 4,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if host == "localhost" || strings.HasSuffix(host, ".localhost") {
				addr = net.JoinHostPort("127.0.0.1", port)
			}
			return dialer.DialContext(ctx, "tcp4", addr)
		}}
	e := &e2e{l: l, r: &report{out: l.out}, mode: m, base: base, app: app, socket: socket, sec: sec, secrets: []string{sec.MailPassword},
		net: &http.Client{Transport: tr, Timeout: 20 * time.Second}}
	return e, nil
}

// signIn signs in as the person, the way semper open does: a one-time
// link from the socket, then the cookie and the key a page has.
func signIn(ctx context.Context, sock, base string) (semperv1connect.SemperServiceClient, error) {
	link, err := daemon.RequestSignIn(ctx, sock)
	if err != nil {
		return nil, fmt.Errorf("sign in to the lab's Semper: %w", err)
	}
	page, err := api.OpenPage(ctx, link)
	if err != nil {
		return nil, fmt.Errorf("sign in to the lab's Semper: %w", err)
	}
	return semperv1connect.NewSemperServiceClient(&http.Client{Transport: page, Timeout: 30 * time.Second}, base), nil
}

// logsHoldNoSecret reads the lab Semper's log and every stand-in's: none
// may hold a secret the test handled.
func (e *e2e) logsHoldNoSecret(ctx context.Context) {
	e.r.check("no secret in logs", func() (string, error) {
		semperLog, err := os.ReadFile(e.l.path("semper.log"))
		if err != nil {
			return "", err
		}
		standIns, err := e.l.composeOutput(ctx, "logs", "--no-color")
		if err != nil {
			return "", fmt.Errorf("docker compose logs: %w", err)
		}
		n := 0
		for _, s := range e.secrets {
			if s == "" {
				continue
			}
			n++
			if strings.Contains(string(semperLog), s) {
				return "", errors.New("the lab Semper's log holds a secret")
			}
			if strings.Contains(standIns, s) {
				return "", errors.New("a stand-in's log holds a secret")
			}
		}
		return fmt.Sprintf("%d secrets the test handled, in neither Semper's log nor any stand-in's", n), nil
	})
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// poll calls f until it says done, up to limit.
func poll(ctx context.Context, limit time.Duration, f func() (bool, error)) error {
	deadline := time.Now().Add(limit)
	var last error
	for {
		done, err := f()
		if done {
			return err
		}
		if err != nil {
			last = err
		}
		if time.Now().After(deadline) {
			if last != nil {
				return fmt.Errorf("not within %v: %w", limit, last)
			}
			return fmt.Errorf("not within %v", limit)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// issuer is who signed the certificate a TLS connection showed.
func issuer(state *tls.ConnectionState) string {
	if state == nil || len(state.PeerCertificates) == 0 {
		return ""
	}
	return state.PeerCertificates[0].Issuer.CommonName
}

// rootOf is the root a verified chain ends in.
func rootOf(state *tls.ConnectionState) *x509.Certificate {
	if state == nil || len(state.VerifiedChains) == 0 {
		return nil
	}
	ch := state.VerifiedChains[0]
	return ch[len(ch)-1]
}

func contains(haystack string, needles ...string) []string {
	var found []string
	for _, n := range needles {
		if n != "" && strings.Contains(haystack, n) {
			found = append(found, n)
		}
	}
	return found
}
