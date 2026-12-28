package connmock

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// The fake's authorization server, on a port of its own as most real ones are
// on a host of their own.

type authState struct {
	clients map[string]client    // by id
	codes   map[string]grant     // by code, once each
	access  map[string]time.Time // token -> when it ends
	refresh map[string]string    // token -> client id
	secrets []string             // everything secret it gave out or was shown
	deny    bool
	down    bool
}

type client struct {
	secret    string
	redirects []string
}

type grant struct{ client, redirect, challenge, resource string }

func newAuthState() authState {
	return authState{clients: map[string]client{}, codes: map[string]grant{}, access: map[string]time.Time{}, refresh: map[string]string{}}
}

// Secrets is every token, code, verifier and client secret the fake gave out
// or was shown, so a test can look for them where they must not be.
func (s *Server) Secrets() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.as.secrets)
}

// ExpireTokens ends every access token given so far. Refresh tokens stay.
func (s *Server) ExpireTokens() { s.set(func() { clear(s.as.access) }) }

// RevokeSignIns ends every access and refresh token given so far.
func (s *Server) RevokeSignIns() {
	s.set(func() { clear(s.as.access); clear(s.as.refresh) })
}

// Deny makes the consent page say no.
func (s *Server) Deny(on bool) { s.set(func() { s.as.deny = on }) }

// SignInDown makes the token endpoint answer 503.
func (s *Server) SignInDown(on bool) { s.set(func() { s.as.down = on }) }

func (s *Server) validAccess(token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	end, ok := s.as.access[token]
	return ok && time.Now().Before(end)
}

// Browse opens a page as the person's browser would, follows its redirects,
// and returns the page it ends on.
func Browse(ctx context.Context, page string) (status int, body string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, page, nil)
	if err != nil {
		return 0, "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, string(b), err
}

func (s *Server) resource(w http.ResponseWriter, _ *http.Request) {
	if s.o.Mode != SignIn {
		http.NotFound(w, nil)
		return
	}
	answer(w, http.StatusOK, map[string]any{
		"resource": s.URL(), "authorization_servers": []string{s.auth.URL}, "scopes_supported": []string{"issues"},
		"bearer_methods_supported": []string{"header"}, "resource_name": "Tracker",
	})
}

func (s *Server) authMux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", func(w http.ResponseWriter, _ *http.Request) {
		at := s.auth.URL
		m := map[string]any{
			"issuer": at, "authorization_endpoint": at + "/authorize", "token_endpoint": at + "/token", "registration_endpoint": at + "/register",
			"response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"},
			"code_challenge_methods_supported": []string{"S256"}, "scopes_supported": []string{"issues", "offline_access"},
			"token_endpoint_auth_methods_supported":          []string{"none", "client_secret_post"},
			"authorization_response_iss_parameter_supported": true,
		}
		maps.Copy(m, s.o.Metadata)
		answer(w, http.StatusOK, m)
	})
	mux.HandleFunc("POST /register", s.register)
	mux.HandleFunc("GET /authorize", s.authorize)
	mux.HandleFunc("POST /token", s.token)
	return mux
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RedirectURIs []string `json:"redirect_uris"`
		ClientName   string   `json:"client_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || len(in.RedirectURIs) == 0 {
		answer(w, http.StatusBadRequest, map[string]any{"error": "invalid_client_metadata"})
		return
	}
	id := "client-" + rand.Text()
	out := map[string]any{"client_id": id, "client_name": in.ClientName, "redirect_uris": in.RedirectURIs, "token_endpoint_auth_method": "none"}
	c := client{redirects: in.RedirectURIs}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.o.ClientSecret {
		c.secret = "secret-" + rand.Text()
		s.as.secrets = append(s.as.secrets, c.secret)
		out["client_secret"], out["token_endpoint_auth_method"] = c.secret, "client_secret_post"
	}
	s.as.clients[id] = c
	answer(w, http.StatusCreated, out)
}

// authorize is the consent page. It approves at once.
func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.as.clients[q.Get("client_id")]
	if !ok || !slices.Contains(c.redirects, q.Get("redirect_uri")) {
		http.Error(w, "unknown app or address", http.StatusBadRequest)
		return
	}
	back := url.Values{"state": {q.Get("state")}, "iss": {s.auth.URL}}
	if s.o.Iss != "" {
		back.Set("iss", s.o.Iss)
	}
	switch {
	case s.as.deny:
		back.Set("error", "access_denied")
	case q.Get("response_type") != "code" || q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" || q.Get("resource") != s.URL():
		back.Set("error", "invalid_request")
	default:
		code := "code-" + rand.Text()
		s.as.secrets = append(s.as.secrets, code)
		s.as.codes[code] = grant{client: q.Get("client_id"), redirect: q.Get("redirect_uri"), challenge: q.Get("code_challenge"), resource: q.Get("resource")}
		back.Set("code", code)
	}
	http.Redirect(w, r, q.Get("redirect_uri")+"?"+back.Encode(), http.StatusFound)
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		answer(w, http.StatusBadRequest, map[string]any{"error": "invalid_request"})
		return
	}
	f := r.PostForm
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.as.down {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	no := func(code string) { answer(w, http.StatusBadRequest, map[string]any{"error": code}) }
	id := f.Get("client_id")
	c, ok := s.as.clients[id]
	if !ok || c.secret != f.Get("client_secret") {
		no("invalid_client")
		return
	}
	if f.Get("resource") != s.URL() {
		no("invalid_target")
		return
	}
	switch f.Get("grant_type") {
	case "authorization_code":
		s.as.secrets = append(s.as.secrets, f.Get("code_verifier"))
		g, ok := s.as.codes[f.Get("code")]
		delete(s.as.codes, f.Get("code"))
		sum := sha256.Sum256([]byte(f.Get("code_verifier")))
		if !ok || g.client != id || g.redirect != f.Get("redirect_uri") || g.challenge != base64.RawURLEncoding.EncodeToString(sum[:]) {
			no("invalid_grant")
			return
		}
	case "refresh_token":
		if s.as.refresh[f.Get("refresh_token")] != id {
			no("invalid_grant")
			return
		}
		delete(s.as.refresh, f.Get("refresh_token")) // each works once
	default:
		no("unsupported_grant_type")
		return
	}
	access := "access-" + rand.Text()
	s.as.secrets = append(s.as.secrets, access)
	s.as.access[access] = time.Now().Add(s.o.TokenLife)
	out := map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": int(s.o.TokenLife.Seconds()), "scope": "issues"}
	if !s.o.NoRefresh {
		refresh := "refresh-" + rand.Text()
		s.as.secrets = append(s.as.secrets, refresh)
		s.as.refresh[refresh] = id
		out["refresh_token"] = refresh
	}
	answer(w, http.StatusOK, out)
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// Host is a URL's host and port, for a test that looks for it in words.
func Host(raw string) string {
	_, rest, _ := strings.Cut(raw, "://")
	host, _, _ := strings.Cut(rest, "/")
	return host
}
