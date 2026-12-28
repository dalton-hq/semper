package link

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/devices"
)

// TokenHeader carries the mirror's key for this launch on every call.
const TokenHeader = "X-Semper-Link"

// AppOrigins are the origins of the phone app's web view: Capacitor's own
// scheme on iOS, and https://localhost on Android (DECISIONS 225).
var AppOrigins = []string{"capacitor://localhost", "https://localhost"}

const servicePrefix = "/semper.v1.SemperService/"

// Mirror serves the paired computer's app calls on this device's loopback,
// for the web view (DECISIONS 224). The web view cannot hold a
// client certificate or pin a key; the mirror can. It listens on 127.0.0.1
// only, answers only the app's origins, asks for a key made at each launch,
// passes only the calls a device may make, and sends each one over the
// pinned channel. Answers are signed in the web view with the approval key
// (DECISIONS 223), so the mirror holds nothing that can approve.
type Mirror struct {
	client  *Client
	token   string
	origins map[string]bool
	proxy   *httputil.ReverseProxy

	mu  sync.Mutex
	srv *http.Server
	ln  net.Listener
}

// NewMirror makes a mirror for c that answers the given origins
// (AppOrigins when none).
func NewMirror(c *Client, origins []string) (*Mirror, error) {
	if len(origins) == 0 {
		origins = AppOrigins
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	m := &Mirror{client: c, token: base64.RawURLEncoding.EncodeToString(raw), origins: map[string]bool{}}
	for _, o := range origins {
		m.origins[o] = true
	}
	target, _ := url.Parse(BaseURL)
	m.proxy = &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			r.Out.Host = target.Host
			// What the web view sent for the mirror stays here.
			for _, h := range []string{TokenHeader, "Origin", "Referer", "Cookie", "Authorization"} {
				r.Out.Header.Del(h)
			}
		},
		Transport:     c.HTTP().Transport,
		FlushInterval: -1, // streams pass at once
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			msg := "Cannot reach your computer. Check that it is on, and on the same network or tailnet."
			if errors.Is(err, ErrWrongComputer) {
				msg = "This address answered as another computer. Nothing was sent. Pair again."
			}
			connectError(w, http.StatusServiceUnavailable, "unavailable", msg)
		},
	}
	return m, nil
}

// Token is this launch's key, for the web view only.
func (m *Mirror) Token() string { return m.token }

// Start listens on a free loopback port and returns the base URL.
func (m *Mirror) Start() (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ln != nil {
		return m.base(), nil
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	srv := &http.Server{Handler: m, ReadHeaderTimeout: 10 * time.Second}
	m.ln, m.srv = ln, srv
	go func() { _ = srv.Serve(ln) }()
	return m.base(), nil
}

func (m *Mirror) base() string {
	return "http://" + m.ln.Addr().String()
}

// Stop closes the mirror and its calls.
func (m *Mirror) Stop() {
	m.mu.Lock()
	srv := m.srv
	m.srv, m.ln = nil, nil
	m.mu.Unlock()
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			srv.Close()
		}
	}
}

// ServeHTTP checks a call and passes it on.
func (m *Mirror) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	if !loopbackHost(r.Host) {
		// Another name for 127.0.0.1 is a page trying its luck (DNS rebinding).
		connectError(w, http.StatusForbidden, "permission_denied", "This address serves the Semper app only.")
		return
	}
	origin := r.Header.Get("Origin")
	if origin != "" && !m.origins[origin] {
		connectError(w, http.StatusForbidden, "permission_denied", "This address serves the Semper app only.")
		return
	}
	if origin != "" {
		h.Set("Access-Control-Allow-Origin", origin)
		h.Add("Vary", "Origin")
		// devices.DeviceStateHeader tells the app its pairing was undone (DECISIONS 243).
		h.Set("Access-Control-Expose-Headers", "Grpc-Status, Grpc-Message, Grpc-Status-Details-Bin, Connect-Protocol-Version, "+devices.DeviceStateHeader)
	}
	if r.Method == http.MethodOptions {
		h.Set("Access-Control-Allow-Methods", "POST, GET")
		h.Set("Access-Control-Allow-Headers", "Content-Type, Connect-Protocol-Version, Connect-Timeout-Ms, X-User-Agent, "+TokenHeader)
		h.Set("Access-Control-Max-Age", "600")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get(TokenHeader)), []byte(m.token)) != 1 {
		connectError(w, http.StatusUnauthorized, "unauthenticated", "Open Semper again.")
		return
	}
	name, ok := strings.CutPrefix(r.URL.Path, servicePrefix)
	if !ok || r.Method != http.MethodPost && r.Method != http.MethodGet || !devices.DeviceProcedures[name] {
		connectError(w, http.StatusForbidden, "permission_denied", "Do this on the computer that runs Semper.")
		return
	}
	m.proxy.ServeHTTP(w, r)
}

// loopbackHost says the Host header names the loopback address itself.
func loopbackHost(host string) bool {
	h, port, err := net.SplitHostPort(host)
	if err != nil {
		return false
	}
	if _, err := strconv.Atoi(port); err != nil {
		return false
	}
	return h == "127.0.0.1"
}

func connectError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"code":` + strconv.Quote(code) + `,"message":` + strconv.Quote(msg) + `}`))
}
