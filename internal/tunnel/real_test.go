package tunnel

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// TestTheRealCloudflaredReachesOnlyTheSocket runs the real cloudflared named
// by SEMPER_CLOUDFLARED with Semper's own arguments and configuration, and
// stand-ins on this computer for both of Cloudflare's sides: the service
// that hands out quick tunnels, and the edge that sends calls down one. No
// real tunnel is opened. It proves what TestTheTunnelLeadsToThePrivateSocket
// can only assume: the calls reach the socket, with the public name as their
// Host, and once Semper is closed they reach no one.
//
//	SEMPER_CLOUDFLARED=$(command -v cloudflared) go test ./internal/tunnel -run RealCloudflared -v
func TestTheRealCloudflaredReachesOnlyTheSocket(t *testing.T) {
	bin := os.Getenv("SEMPER_CLOUDFLARED")
	if bin == "" {
		t.Skip("SEMPER_CLOUDFLARED names no cloudflared")
	}
	home, err := os.MkdirTemp("", "smp") // a short path: a socket's name has a limit
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	const public = "brave-otter.trycloudflare.com"

	door := Door{Port: 7725, Socket: filepath.Join(home, "door.sock")}
	ln, err := net.Listen("unix", door.Socket)
	if err != nil {
		t.Fatal(err)
	}
	semper := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "Semper heard %s %s for %s from %q", r.Method, r.URL.Path, r.Host, r.RemoteAddr)
	})}
	go semper.Serve(ln)
	defer semper.Close()

	quick := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"success":true,"result":{"id":"5f0c0a3e-0d5b-4a8e-9f61-2b7b1d2c9a10","name":"x","hostname":%q,"account_tag":"standin","secret":"c3RhbmQtaW4="},"errors":[]}`, public)
	}))
	defer quick.Close()

	// The edge: TLS under a certificate made here, then HTTP/2 the other way
	// around, with cloudflared as the server.
	cert, ca := edgeCert(t, home, "h2.cftunnel.com")
	edge, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer edge.Close()
	conns := make(chan net.Conn, 8)
	go func() {
		for {
			c, err := edge.Accept()
			if err != nil {
				return
			}
			// cloudflared may look at the edge first, and hang up.
			go func() {
				if c.(*tls.Conn).Handshake() == nil {
					conns <- c
				} else {
					c.Close()
				}
			}()
		}
	}()
	// The TLS is done by the listener, and no side names HTTP/2 in it: to the
	// transport this is a plain connection that speaks HTTP/2 from the start.
	down := &http.Transport{Protocols: new(http.Protocols), DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		select {
		case c := <-conns:
			return c, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}}
	down.Protocols.SetUnencryptedHTTP2(true)

	conf, err := writeConfig(home, door)
	if err != nil {
		t.Fatal(err)
	}
	mport, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	args := append(Args(mport, door, conf), "--quick-service", quick.URL, "--edge", edge.Addr().String(), "--cacert", ca, "--protocol", "http2", "--edge-ip-version", "4")
	cmd := exec.Command(bin, args...)
	cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	var out logged
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
		if t.Failed() {
			t.Logf("cloudflared said:\n%s", out.String())
		}
	}()

	dialed, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cc, err := down.NewClientConn(dialed, "http", public+":80")
	if err != nil {
		t.Fatalf("cloudflared did not call the edge: %v", err)
	}
	defer cc.Close()
	call := func() (int, string) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+public+"/mcp/duet", nil)
		res, err := cc.RoundTrip(req)
		if err != nil {
			t.Fatalf("a call down the tunnel: %v", err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if code, body := call(); code != http.StatusOK || body != "Semper heard GET /mcp/duet for "+public+` from "@"` && body != "Semper heard GET /mcp/duet for "+public+` from ""` {
		t.Errorf("through the tunnel: %d %q", code, body)
	}

	// Semper quits, and someone else takes the door's port.
	semper.Close()
	if other, err := net.Listen("tcp", "127.0.0.1:0"); err == nil {
		defer other.Close()
	}
	if code, body := call(); code != http.StatusBadGateway {
		t.Errorf("with Semper closed: %d %q, want no one there", code, body)
	}
}

// edgeCert makes a certificate for name, signed by itself, and the file
// cloudflared trusts it by.
func edgeCert(t *testing.T, dir, name string) (tls.Certificate, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "edge.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, path
}

// logged keeps a program's output, safe to read while it runs.
type logged struct {
	mu sync.Mutex
	b  []byte
}

func (l *logged) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.b = append(l.b, p...)
	return len(p), nil
}

func (l *logged) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return string(l.b)
}
