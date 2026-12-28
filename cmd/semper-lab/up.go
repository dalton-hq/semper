package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha512"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	connectrpc "connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/daemon"
	"github.com/dalton-hq/semper/internal/lab"
)

// secretsFile holds the lab's own made-up passwords, for its mail server
// only: never a real one. make lab-down removes it with the home.
const secretsFile = "lab-secrets.json"

type labSecrets struct {
	MailPassword string `json:"mail_password"`
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("make a lab password: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// up makes a fresh lab: the home, the stand-ins, the roots, then the scratch
// Semper in lab mode. A lab from before is removed first.
func (l *labRun) up(ctx context.Context) error {
	if err := lab.CheckHome(l.home, l.userHome); err != nil {
		return err
	}
	if _, err := os.Stat(l.path(lab.FileName)); err == nil {
		l.say("A lab is already here. Removing it first.")
		if err := l.down(ctx); err != nil {
			return err
		}
	} else if entries, err := os.ReadDir(l.home); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s holds files but no %s: it is not a lab, so the lab leaves it alone. Pick another -home", l.home, lab.FileName)
	}
	var err error
	if _, err = os.Stat(l.semper); err != nil {
		return fmt.Errorf("no semper binary at %s: run make build first (make lab does)", l.semper)
	}
	if err := exec.CommandContext(ctx, l.dockerCmd(), "info").Run(); err != nil {
		return errors.New("docker does not answer. Start Docker Desktop, wait until it runs, then run make lab again")
	}

	for _, dir := range []string{l.home, l.path("pebble"), l.path("mail", "config"), l.path("mail", "tls")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("make %s: %w", dir, err)
		}
	}
	var sec labSecrets
	if sec.MailPassword, err = randomHex(16); err != nil {
		return err
	}
	if err := writeJSON(l.path(secretsFile), sec, 0o600); err != nil {
		return err
	}
	now := time.Now()
	ca, err := lab.NewCA("Semper lab root", now)
	if err != nil {
		return err
	}
	cert, err := ca.Issue(now, "localhost", "pebble", "127.0.0.1")
	if err != nil {
		return err
	}
	certPEM, keyPEM, err := lab.PEM(cert)
	if err != nil {
		return err
	}
	// The containers read these as another user: the home itself is 0700.
	for _, f := range []struct {
		path string
		b    []byte
	}{{l.path("ca.pem"), ca.CertPEM()}, {l.path("pebble", "cert.pem"), certPEM}, {l.path("pebble", "key.pem"), keyPEM}} {
		if err := os.WriteFile(f.path, f.b, 0o644); err != nil {
			return err
		}
	}
	if err := writeJSON(l.path("pebble", "pebble-config.json"), pebbleConfig(), 0o644); err != nil {
		return err
	}
	if err := l.writeMail(now, ca, sec); err != nil {
		return err
	}
	cfg := config.Config{
		GrokBotOfficial: config.GrokBotOfficial{Port: doorPort},
		Connector:       config.Connector{RelayDomain: relayDomain},
		Hooks:           config.Hooks{Port: hooksPort},
	}
	if err := config.Save(config.File(l.home), cfg); err != nil {
		return err
	}

	l.say("Starting the stand-ins (lab/compose.yaml): Pebble, its DNS, the Semper relay, a mail server.")
	if err := l.compose(ctx, "up", "-d", "--build", "--remove-orphans"); err != nil {
		return err
	}
	caOnly := x509.NewCertPool()
	caOnly.AddCert(ca.Cert())
	if err := waitFor(ctx, "Pebble's ACME directory", 60*time.Second, func() error { return get(ctx, caOnly, acmeDir, nil) }); err != nil {
		return err
	}
	var pebbleRoot []byte
	if err := waitFor(ctx, "Pebble's root", 30*time.Second, func() error { return get(ctx, caOnly, pebbleRoots, &pebbleRoot) }); err != nil {
		return err
	}
	roots := append(append([]byte{}, ca.CertPEM()...), pebbleRoot...)
	if err := os.WriteFile(l.path(lab.RootsName), roots, 0o600); err != nil {
		return err
	}
	if err := writeJSON(l.path(lab.FileName), lab.File{ACME: acmeDir, Roots: lab.RootsName}, 0o600); err != nil {
		return err
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(roots)
	if err := waitFor(ctx, "the relay's own address, connect."+relayDomain, 90*time.Second, func() error {
		var b []byte
		if err := get(ctx, pool, "https://connect."+relayDomain+"/v1/health", &b); err != nil {
			return err
		}
		if strings.TrimSpace(string(b)) != "ok" {
			return fmt.Errorf("health said %q", b)
		}
		return nil
	}); err != nil {
		return err
	}
	if err := waitFor(ctx, "the mail server's IMAP over TLS", 180*time.Second, func() error {
		c, err := tls.DialWithDialer(&net.Dialer{Timeout: 3 * time.Second}, "tcp", net.JoinHostPort(imapHost, strconv.Itoa(imapPort)), &tls.Config{RootCAs: pool, ServerName: imapHost})
		if err != nil {
			return err
		}
		defer c.Close()
		return greeting(c, "* OK")
	}); err != nil {
		return err
	}
	if err := waitFor(ctx, "the mail server's SMTP", 60*time.Second, func() error {
		c, err := net.DialTimeout("tcp", smtpAddr, 3*time.Second)
		if err != nil {
			return err
		}
		defer c.Close()
		return greeting(c, "220 ")
	}); err != nil {
		return err
	}

	l.say("Starting the lab's Semper in lab mode on 127.0.0.1:%d.", appPort)
	if err := l.startSemper(ctx); err != nil {
		return err
	}
	l.say("")
	l.say("The lab is up.")
	l.say("  Semper (lab mode):  http://127.0.0.1:%d   sign in: SEMPER_HOME=%s %s open", appPort, l.home, l.semper)
	l.say("  Its log:            %s", l.path("semper.log"))
	l.say("  The relay:          https://connect.%s (Pebble's certificate)", relayDomain)
	l.say("  Pebble's ACME:      %s", acmeDir)
	l.say("  Mail:               SMTP %s, IMAP over TLS %s:%d, %s (password in %s)", smtpAddr, imapHost, imapPort, mailAddress, l.path(secretsFile))
	l.say("  The lab's roots:    %s (NODE_EXTRA_CA_CERTS for Claude Code)", l.path(lab.RootsName))
	l.say("Next: make lab-test. When done: make lab-down.")
	return nil
}

// writeMail writes the mail server's account and its TLS certificate,
// from the lab's root, for localhost.
func (l *labRun) writeMail(now time.Time, ca *lab.CA, sec labSecrets) error {
	cert, err := ca.Issue(now, imapHost, "127.0.0.1", "mail.lab.localhost")
	if err != nil {
		return err
	}
	certPEM, keyPEM, err := lab.PEM(cert)
	if err != nil {
		return err
	}
	if err := os.WriteFile(l.path("mail", "tls", "cert.pem"), certPEM, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(l.path("mail", "tls", "key.pem"), keyPEM, 0o644); err != nil {
		return err
	}
	hash, err := ssha512(sec.MailPassword)
	if err != nil {
		return err
	}
	return os.WriteFile(l.path("mail", "config", "postfix-accounts.cf"), []byte(mailAddress+"|"+hash+"\n"), 0o644)
}

// ssha512 is Dovecot's salted SHA-512 of a password: the mail server keeps
// only this.
func ssha512(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	sum := sha512.Sum512(append([]byte(password), salt...))
	return "{SSHA512}" + base64.StdEncoding.EncodeToString(append(sum[:], salt...)), nil
}

// greeting reads a server's first line and checks how it starts.
func greeting(c net.Conn, want string) error {
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		return err
	}
	if !strings.HasPrefix(line, want) {
		return fmt.Errorf("it said %q", strings.TrimSpace(line))
	}
	return nil
}

// pebbleConfig is Pebble's settings: its certificate from the lab's root,
// and the challenge ports a real authority uses, so TLS-ALPN-01 goes to 443
// on the relay like Let's Encrypt's does.
func pebbleConfig() any {
	return map[string]any{"pebble": map[string]any{
		"listenAddress": "0.0.0.0:14000", "managementListenAddress": "0.0.0.0:15000",
		"certificate": "/lab/pebble/cert.pem", "privateKey": "/lab/pebble/key.pem",
		"httpPort": 80, "tlsPort": 443, "ocspResponderURL": "", "externalAccountBindingRequired": false,
		"keyAlgorithm": "ecdsa",
		"profiles":     map[string]any{"default": map[string]any{"description": "The lab's certificates", "validityPeriod": 7 * 24 * 3600}},
	}}
}

func writeJSON(path string, v any, mode os.FileMode) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, append(b, '\n'), mode); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// composeEnv is what lab/compose.yaml reads. The deploy kit's compose file
// needs its two settings set even where the lab replaces them. No secret
// goes to compose: the mail server reads only a hash, from the lab's home.
func (l *labRun) composeEnv() []string {
	return append(os.Environ(),
		"SEMPER_LAB_HOME="+l.home,
		"SEMPER_RELAY_DOMAIN="+relayDomain,
		"SEMPER_RELAY_ABUSE=abuse@"+relayDomain,
	)
}

// dockerCmd is the docker command: tests replace it.
func (l *labRun) dockerCmd() string {
	if l.docker == "" {
		return "docker"
	}
	return l.docker
}

func (l *labRun) compose(ctx context.Context, args ...string) error {
	c := exec.CommandContext(ctx, l.dockerCmd(), append([]string{"compose", "-p", project, "-f", composeFile}, args...)...)
	c.Env = l.composeEnv()
	c.Stdout, c.Stderr = l.out, l.out
	if err := c.Run(); err != nil {
		return fmt.Errorf("docker compose %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

func (l *labRun) composeOutput(ctx context.Context, args ...string) (string, error) {
	c := exec.CommandContext(ctx, l.dockerCmd(), append([]string{"compose", "-p", project, "-f", composeFile}, args...)...)
	c.Env = l.composeEnv()
	b, err := c.CombinedOutput()
	return string(b), err
}

func get(ctx context.Context, pool *x509.CertPool, url string, into *[]byte) error {
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}, Proxy: nil}
	c := &http.Client{Transport: tr, Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer tr.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %d", url, res.StatusCode)
	}
	if into != nil {
		*into = b
	}
	return nil
}

func waitFor(ctx context.Context, what string, limit time.Duration, f func() error) error {
	deadline := time.Now().Add(limit)
	for {
		err := f()
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s did not answer within %v: %w", what, limit, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// semperEnv is the scratch Semper's environment: its home, lab mode, and
// the lab's names never sent through a proxy.
func (l *labRun) semperEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "SEMPER_HOME", "SEMPER_LAB", "SEMPER_ALLOW_SEND", "SEMPER_DEV_SEND_BOTS", "NO_PROXY":
			continue
		}
		env = append(env, kv)
	}
	return append(env, "SEMPER_HOME="+l.home, "SEMPER_LAB="+l.home, "NO_PROXY=localhost,127.0.0.1,::1,."+relayDomain)
}

// startSemper runs the lab's Semper in the background, its output in
// semper.log, and waits until it answers in lab mode.
func (l *labRun) startSemper(ctx context.Context) error {
	logf, err := os.OpenFile(l.path("semper.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	scenario := l.scenario
	if scenario == "" {
		scenario = "lab"
	}
	c := exec.Command(l.semper, "serve", "--provider", "mock", "--scenario", scenario,
		"--port", strconv.Itoa(appPort), "--device-port", strconv.Itoa(devicePort))
	c.Env = l.semperEnv()
	c.Stdout, c.Stderr = logf, logf
	c.SysProcAttr = detached()
	if err := c.Start(); err != nil {
		return fmt.Errorf("start %s: %w", l.semper, err)
	}
	if err := os.WriteFile(l.path("semper.pid"), []byte(strconv.Itoa(c.Process.Pid)), 0o600); err != nil {
		return err
	}
	exited := make(chan error, 1)
	go func() { exited <- c.Wait() }()
	sock := filepath.Join(l.home, config.Current.Socket)
	deadline := time.Now().Add(30 * time.Second)
	for {
		select {
		case err := <-exited:
			return fmt.Errorf("the lab's Semper stopped at once (%v). Its log: %s", err, l.path("semper.log"))
		default:
		}
		if client, err := daemon.SocketClient(sock); err == nil {
			info, err := client.GetServerInfo(ctx, connectrpc.NewRequest(&semperv1.GetServerInfoRequest{}))
			if err == nil {
				if info.Msg.Lab == "" {
					return errors.New("the lab's Semper answers, but not in lab mode")
				}
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the lab's Semper did not answer within 30 s. Its log: %s", l.path("semper.log"))
		}
		time.Sleep(200 * time.Millisecond)
	}
}
