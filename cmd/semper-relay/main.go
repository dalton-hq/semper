// Command semper-relay is the Semper relay (DECISIONS 228, 229): it gives
// every Semper a public https address, <id>.<domain>, and forwards the
// encrypted bytes to that Semper's tunnel without reading them. It ends TLS
// only for its own name, connect.<domain>, with a certificate from Let's
// Encrypt (TLS-ALPN-01). deploy/relay/README.md says how to run it.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"

	"github.com/dalton-hq/semper/internal/relay"
	"github.com/dalton-hq/semper/internal/relay/server"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Getenv, os.Stderr)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "semper-relay:", err)
		os.Exit(1)
	}
}

// settings are the relay's flags, each with an environment variable.
type settings struct {
	Domain, Listen, HTTP, Certs, Denylist, Abuse, ACME string
}

func parse(args []string, getenv func(string) string, out io.Writer) (settings, error) {
	env := func(name, def string) string {
		if v := getenv(name); v != "" {
			return v
		}
		return def
	}
	var s settings
	fs := flag.NewFlagSet("semper-relay", flag.ContinueOnError)
	fs.SetOutput(out)
	fs.StringVar(&s.Domain, "domain", env("SEMPER_RELAY_DOMAIN", ""), "the relay's domain: it serves <id>.<domain> and connect.<domain> (SEMPER_RELAY_DOMAIN)")
	fs.StringVar(&s.Listen, "listen", env("SEMPER_RELAY_LISTEN", ":443"), "the public TLS port (SEMPER_RELAY_LISTEN)")
	fs.StringVar(&s.HTTP, "http", env("SEMPER_RELAY_HTTP", ":80"), "the plain port: ACME http-01 and a redirect to https; empty for none (SEMPER_RELAY_HTTP)")
	fs.StringVar(&s.Certs, "certs", env("SEMPER_RELAY_CERTS", "/var/lib/semper-relay/certs"), "where connect.<domain>'s certificate is kept (SEMPER_RELAY_CERTS)")
	fs.StringVar(&s.Denylist, "denylist", env("SEMPER_RELAY_DENYLIST", "/etc/semper-relay/denylist.txt"), "ids the relay refuses, one a line; * refuses all (SEMPER_RELAY_DENYLIST)")
	fs.StringVar(&s.Abuse, "abuse", env("SEMPER_RELAY_ABUSE", ""), "where to report abuse, an email address (SEMPER_RELAY_ABUSE)")
	fs.StringVar(&s.ACME, "acme", env("SEMPER_RELAY_ACME", autocert.DefaultACMEDirectory), "the ACME directory: Let's Encrypt, or its staging one to try (SEMPER_RELAY_ACME)")
	if err := fs.Parse(args); err != nil {
		return settings{}, err
	}
	s.Domain = strings.ToLower(strings.TrimSuffix(s.Domain, "."))
	if err := relay.CheckDomain(s.Domain); err != nil {
		return settings{}, fmt.Errorf("-domain: %w", err)
	}
	if !strings.Contains(s.Abuse, "@") || strings.ContainsAny(s.Abuse, " \n") {
		return settings{}, errors.New("-abuse: give the address that takes abuse reports, like abuse@" + s.Domain)
	}
	if !strings.HasPrefix(s.ACME, "https://") {
		return settings{}, errors.New("-acme: an https address")
	}
	return s, nil
}

func run(ctx context.Context, args []string, getenv func(string) string, stderr io.Writer) error {
	s, err := parse(args, getenv, stderr)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(stderr, nil))
	m := &autocert.Manager{
		Prompt:     autocert.AcceptTOS,
		HostPolicy: autocert.HostWhitelist(relay.ConnectHost(s.Domain)), // its own name only, never an id's
		Cache:      autocert.DirCache(s.Certs),
		Email:      s.Abuse,
		Client:     &acme.Client{DirectoryURL: s.ACME, UserAgent: "semper-relay"},
	}
	srv, err := server.New(server.Options{Domain: s.Domain, TLS: m.TLSConfig(), Denylist: s.Denylist, Abuse: s.Abuse, Logger: log})
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", s.Listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", s.Listen, err)
	}
	if s.HTTP != "" {
		plain := &http.Server{Addr: s.HTTP, Handler: m.HTTPHandler(nil), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute,
			ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelDebug)}
		go func() {
			if err := plain.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Warn("the plain port stopped", "err", err)
			}
		}()
		go func() { <-ctx.Done(); plain.Close() }()
	}
	return srv.Serve(ctx, ln)
}
