package api

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/licenses"
)

const (
	// sessionCookie is the cookie's name, with the port: a browser keeps one
	// cookie jar for all of 127.0.0.1, and two Sempers must not share a name.
	sessionCookie = "semper_session_%d"
	sessionTTL    = 30 * 24 * time.Hour
	codeTTL       = 60 * time.Second
	apiPrefix     = "/semper.v1.SemperService/"
	// noEscape is what default-src does not cover: no <base>, no form that
	// leaves by itself, no page around Semper's.
	noEscape = "; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	csp      = "default-src 'self'; img-src 'self' data:; connect-src 'self'" + noEscape
	// devCSP lets Vite's inline React refresh script and its HMR socket run.
	// Only `semper serve --dev` uses it.
	devCSP = "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self' ws:" + noEscape

	// SessionPath says whether the page is signed in: 204, or 401. Both name
	// this run of Semper in RunHeader.
	SessionPath = "/session"
	// RunHeader names this run of Semper, a random word made at each start.
	// Not a secret: it is what a page's proof is made for.
	RunHeader = "Semper-Run"
	// ProofHeader carries Proof(key, run) on every call the page makes.
	ProofHeader = "Semper-Proof"
	// AnswerHeader carries Answer(key, run) on what Semper answers a call with
	// a proof, so the page knows it is Semper that has the port.
	AnswerHeader = "Semper-Answer"
	// PassParam carries FilePass(key, run) where the page cannot set a
	// header: an image, a download, a file in a new tab. For GET and HEAD of
	// what is not the API.
	PassParam = "pass"
)

// SessionStore keeps browser sessions by the SHA-256 of their cookie.
type SessionStore interface {
	Create(ctx context.Context, hash string, created, expires time.Time, userAgent string) error
	Valid(ctx context.Context, hash string, now time.Time) (bool, error)
	// Delete ends one session.
	Delete(ctx context.Context, hash string) error
}

// GuardOptions configures a Guard.
type GuardOptions struct {
	Port     int
	Sessions SessionStore
	// Key makes each session's page key from its cookie (LoadSessionKey).
	// nil: a random one, so a sign-in lasts as long as this guard.
	Key    []byte
	Now    func() time.Time
	Logger *slog.Logger
	Dev    bool // pages come from Vite: relax the CSP for its scripts
}

// Guard is the daemon's local web security (ARCHITECTURE 13, DECISIONS 012
// and 373): a Host check against DNS rebinding, an Origin check on the API,
// and a sign-in in two halves, made from a one-time code that only `semper
// open` can get.
//
// The first half is a cookie. A browser sends it to every port on 127.0.0.1,
// so any other server there that the person opens has it too: alone it is
// worth nothing. The second is a key in the page's own origin's storage,
// which no other port can read. The browser signs with it and shows it to no
// page (signin.js, DECISIONS 392): while Semper is closed another program can
// have the origin, and could take along what a page can read. The page sends
// a proof made with it for this run of Semper (RunHeader): a page whose
// Semper stopped asks the port again whoever has it by then, and what it says
// there is worth nothing to the next run. Semper answers with a proof of its
// own (AnswerHeader), so such a program cannot speak for Semper either.
type Guard struct {
	opt    GuardOptions
	cookie string // its name
	run    string
	mu     sync.Mutex
	codes  map[string]oneTime
}

// oneTime is a sign-in code: when it ends, and the session it made.
type oneTime struct {
	expires time.Time
	session string // its hash, "" while the code is unused
}

// NewGuard returns a guard.
func NewGuard(o GuardOptions) *Guard {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if len(o.Key) == 0 {
		o.Key = randomBytes(32)
	}
	return &Guard{opt: o, cookie: fmt.Sprintf(sessionCookie, o.Port), run: encode(randomBytes(16)), codes: map[string]oneTime{}}
}

// Proof is what a page with key says on its calls to the run of Semper that
// RunHeader names. web/src/lib/session.ts makes the same.
func Proof(key, run string) string { return sign(key, "semper proof v1\n"+run) }

// FilePass is Proof for a file's address: it opens files, never the API.
func FilePass(key, run string) string { return sign(key, "semper files v1\n"+run) }

// Answer is what Semper says back, so the page knows who answers.
func Answer(key, run string) string { return sign(key, "semper answer v1\n"+run) }

func sign(key, words string) string {
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte(words))
	return encode(m.Sum(nil))
}

// pageKey is the second half of the session whose cookie is token. It is made
// again from the cookie on each call, so nothing keeps it but the page.
func (g *Guard) pageKey(token string) string {
	return sign(string(g.opt.Key), "semper page key v1\n"+token)
}

// NewCode returns a one-time sign-in code, valid for 60 s. Only the Unix
// socket hands it out.
func (g *Guard) NewCode() (string, error) {
	code := encode(randomBytes(24))
	now := g.opt.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	for c, o := range g.codes {
		if !now.Before(o.expires) {
			delete(g.codes, c)
		}
	}
	g.codes[code] = oneTime{expires: now.Add(codeTTL)}
	return code, nil
}

// URL is the sign-in link for a code.
func (g *Guard) URL(code string) string {
	return fmt.Sprintf("http://127.0.0.1:%d/auth?code=%s", g.opt.Port, code)
}

// useCode takes a code for the session with this hash. It answers whether the
// code was good, and the session an earlier use of it made.
func (g *Guard) useCode(code, session string) (ok bool, earlier string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	o, known := g.codes[code]
	if !known || !g.opt.Now().Before(o.expires) {
		return false, ""
	}
	if o.session != "" {
		return false, o.session
	}
	o.session = session
	g.codes[code] = o
	return true, ""
}

// Wrap puts the checks in front of the daemon's web address. What private
// serves (the API, kept files, site icons, and whatever is added to it) needs
// both halves of a sign-in; pages, the app's own files, hold nothing of the
// person's and need the cookie only.
func (g *Guard) Wrap(private *http.ServeMux, pages http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		if g.opt.Dev {
			h.Set("Content-Security-Policy", devCSP)
		} else {
			h.Set("Content-Security-Policy", csp)
		}
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		// Another port on 127.0.0.1 is the same site to a browser: it gets no
		// handle on Semper's window and loads nothing of Semper's into its own.
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")

		read := r.Method == http.MethodGet || r.Method == http.MethodHead
		if !g.hostOK(r.Host) {
			// localhost may lead to [::1], where another program can listen,
			// and a page's key belongs to one origin: Semper has one address.
			if read && r.Host == fmt.Sprintf("localhost:%d", g.opt.Port) {
				http.Redirect(w, r, g.base()+r.URL.RequestURI(), http.StatusTemporaryRedirect)
				return
			}
			http.Error(w, "This address is not allowed. Open Semper at 127.0.0.1.", http.StatusForbidden)
			return
		}
		switch {
		case r.URL.Path == "/auth":
			g.auth(w, r)
			return
		case r.URL.Path == SessionPath:
			g.session(w, r)
			return
		case read && r.Header.Get("Service-Worker") == "script":
			h.Set("Content-Type", "text/javascript; charset=utf-8")
			h.Set("Cache-Control", "no-store")
			io.WriteString(w, noServiceWorker)
			return
		case read && r.URL.Path == licenses.Path:
			// The open-source licenses (DECISIONS 161) are public text: the
			// desktop app opens them in a browser that may never have signed in.
			private.ServeHTTP(w, r)
			return
		}
		api := strings.HasPrefix(r.URL.Path, apiPrefix)
		if api && r.Header.Get("Origin") != "http://"+r.Host {
			http.Error(w, "Calls must come from the Semper page itself.", http.StatusForbidden)
			return
		}
		tokens := g.signedIn(r)
		if _, route := private.Handler(r); route == "" && !api {
			if len(tokens) == 0 {
				g.refusePage(w, r, "")
				return
			}
			pages.ServeHTTP(w, r)
			return
		}
		pass := ""
		if read && !api {
			pass = r.URL.Query().Get(PassParam)
		}
		if !g.proven(w, tokens, r.Header.Get(ProofHeader), pass) {
			h.Set(RunHeader, g.run)
			if pass != "" {
				g.refusePage(w, r, "<p>This address of a file works until Semper restarts. Open the file from Semper again.</p>")
				return
			}
			http.Error(w, "Sign in first: run semper open.", http.StatusUnauthorized)
			return
		}
		private.ServeHTTP(w, r)
	})
}

func (g *Guard) base() string { return fmt.Sprintf("http://127.0.0.1:%d", g.opt.Port) }

func (g *Guard) hostOK(host string) bool { return "http://"+host == g.base() }

// auth swaps a one-time code for a sign-in: the cookie, and the key in the
// page's body, which only this origin can read. signin.js keeps it and goes on
// to the app. So the key is in no address, header, log or history.
//
// The code was in a command line for a moment, where another user of the
// computer can read it. When it comes a second time, one of the two was not
// the person: the sign-in it made ends, and both must start again.
func (g *Guard) auth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "Only GET.", http.StatusMethodNotAllowed)
		return
	}
	token := encode(randomBytes(32))
	ok, earlier := g.useCode(r.URL.Query().Get("code"), hash(token))
	switch {
	case earlier != "" && slices.ContainsFunc(g.signedIn(r), func(t string) bool { return hash(t) == earlier }):
		http.Redirect(w, r, "/", http.StatusSeeOther) // the same browser, once more
		return
	case earlier != "":
		if err := g.opt.Sessions.Delete(r.Context(), earlier); err != nil {
			g.opt.Logger.Warn("could not end the session of a sign-in link used twice", "err", err)
		}
		g.opt.Logger.Warn("a sign-in link was used twice: the sign-in it made is ended")
		writePage(w, http.StatusUnauthorized, usedTwicePage)
		return
	case !ok:
		writePage(w, http.StatusUnauthorized, expiredPage)
		return
	}
	now := g.opt.Now()
	if err := g.opt.Sessions.Create(r.Context(), hash(token), now, now.Add(sessionTTL), r.UserAgent()); err != nil {
		g.opt.Logger.Warn("could not save a session", "err", err)
		http.Error(w, "Semper could not save the session. Try semper open again.", http.StatusInternalServerError)
		return
	}
	for _, name := range formerSessionCookies {
		if _, err := r.Cookie(name); err == nil {
			http.SetCookie(w, &http.Cookie{Name: name, Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
		}
	}
	http.SetCookie(w, &http.Cookie{Name: g.cookie, Value: token, Path: "/", MaxAge: int(sessionTTL / time.Second),
		HttpOnly: true, SameSite: http.SameSiteStrictMode})
	w.Header().Set("Content-Security-Policy", signedInCSP)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	io.WriteString(w, pageHead+`<body data-key="`+g.pageKey(token)+`">`+signedInWords+`<script>`+signInJS+`</script>`)
}

// session tells the page which run of Semper this is, and whether it is
// signed in to it.
func (g *Guard) session(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(RunHeader, g.run)
	if !g.proven(w, g.signedIn(r), r.Header.Get(ProofHeader), "") {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// formerSessionCookies are the session cookie's names from before the page
// had a key (DECISIONS 373), one of them from before a rename (DECISIONS
// 070). One alone signs nobody in: the sign-in page says why, and signing in
// clears it. The line is marked rename:keep, so tools/rename leaves it as it is.
var formerSessionCookies = []string{"semper_session", "orus_session"} // rename:keep

// maxCookies is how many cookies of Semper's name one request may bring.
// Another program on 127.0.0.1 can plant some beside the real one.
const maxCookies = 8

// signedIn returns the request's cookies that are live sessions. Alone they
// open the app's own files and nothing of the person's (proven).
func (g *Guard) signedIn(r *http.Request) []string {
	var tokens []string
	for i, c := range r.CookiesNamed(g.cookie) {
		if i == maxCookies {
			break
		}
		ok, err := g.opt.Sessions.Valid(r.Context(), hash(c.Value), g.opt.Now())
		if err != nil {
			g.opt.Logger.Warn("could not check a session", "err", err)
		}
		if ok {
			tokens = append(tokens, c.Value)
		}
	}
	return tokens
}

// proven reports whether the request has the other half of one of these
// sessions: the proof its page makes, which Semper answers with its own, or
// the pass on a file's address.
func (g *Guard) proven(w http.ResponseWriter, tokens []string, proof, pass string) bool {
	for _, t := range tokens {
		key := g.pageKey(t)
		if hmac.Equal([]byte(proof), []byte(Proof(key, g.run))) {
			w.Header().Set(AnswerHeader, Answer(key, g.run))
			return true
		}
		if hmac.Equal([]byte(pass), []byte(FilePass(key, g.run))) {
			return true
		}
	}
	return false
}

// refusePage says how to sign in, or words where a file was asked for.
func (g *Guard) refusePage(w http.ResponseWriter, r *http.Request, words string) {
	if words == "" {
		words = signInWords
		for _, name := range formerSessionCookies {
			if _, err := r.Cookie(name); err == nil {
				words = signInAgainWords
			}
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writePage(w, http.StatusUnauthorized, words)
}

func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func encode(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// randomBytes never fails: crypto/rand ends the program when the system has
// no randomness.
func randomBytes(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

// LoadSessionKey reads the key that makes each session's page key, or makes
// it on first use: 32 random bytes, mode 0600, in the Semper home. One that
// is damaged, or that others could read, is replaced: every browser then
// signs in again.
func LoadSessionKey(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err == nil && len(b) == 32 {
		// Windows reports every file as 0666: there the home folder's access
		// list keeps the key private, as it does the database.
		if info, err := os.Stat(path); err == nil && (runtime.GOOS == "windows" || info.Mode().Perm()&0o077 == 0) {
			return b, nil
		}
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read the session key: %w", err)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("replace the session key: %w", err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("keep the session key: %w", err)
	}
	key := randomBytes(32)
	_, err = f.Write(key)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, fmt.Errorf("keep the session key: %w", err)
	}
	return key, nil
}

// noServiceWorker answers a browser that asks for a service worker's script.
// Semper has none. One can be left on its address by another program that had
// the port, and would then stand between the browser and Semper: this
// replaces it, ends it, and loads its pages again.
const noServiceWorker = `self.addEventListener("install", () => self.skipWaiting());
self.addEventListener("activate", (e) => e.waitUntil(self.registration.unregister()
  .then(() => self.clients.matchAll({ type: "window" }))
  .then((all) => Promise.all(all.map((c) => c.navigate(c.url))))));
`

// The guard's own pages, for a browser that is not signed in: the system's
// font and colors, light and dark.
const (
	pageStyle = `:root{color-scheme:light dark}body{margin:20vh auto 0;max-width:26rem;padding:0 1.5rem;font:15px/1.6 system-ui,sans-serif}h1{font-size:1.1rem;font-weight:600}`

	pageHead = `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Semper</title><style>` + pageStyle + `</style>`

	signInWords = `<h1>Sign in to Semper</h1><p>In a terminal, run <code>semper open</code>. This page goes on by itself once you are signed in.</p>`

	signInAgainWords = `<h1>Sign in to Semper once more</h1><p>Semper was updated and signs in a new way. In a terminal, run <code>semper open</code>. Your bots and your history are as you left them.</p>`

	expiredPage = `<h1>This sign-in link is over</h1><p>It works once, for a minute. In a terminal, run <code>semper open</code> again.</p>`

	usedTwicePage = `<h1>This sign-in link was already used</h1><p>To be safe, Semper ended the sign-in it made. In a terminal, run <code>semper open</code> again.</p>`

	// goOn loads the page again once another tab of this browser signed in.
	goOn = `addEventListener("storage",(e)=>{if(e.key==="semper.signedIn"&&e.newValue)location.reload()})`

	signedInWords = `<p id="no" hidden>This browser keeps nothing for Semper, so it cannot stay signed in. Use a window that is not private, allow site data for 127.0.0.1, then run <code>semper open</code> again.</p>` +
		`<noscript><p>Semper needs JavaScript. Turn it on for 127.0.0.1, then run <code>semper open</code> again.</p></noscript>`
)

// signInJS runs in the page of a sign-in. Its hash is in signedInCSP.
//
//go:embed signin.js
var signInJS string

var (
	pageCSP     = ownPageCSP(goOn)
	signedInCSP = ownPageCSP(signInJS)
)

// ownPageCSP lets one of the guard's pages run this script and nothing else.
func ownPageCSP(script string) string {
	return "default-src 'none'; script-src " + cspHash(script) + "; style-src " + cspHash(pageStyle) + "; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
}

func cspHash(inline string) string {
	sum := sha256.Sum256([]byte(inline))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

func writePage(w http.ResponseWriter, code int, body string) {
	w.Header().Set("Content-Security-Policy", pageCSP)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	io.WriteString(w, pageHead+`<body>`+body+`<script>`+goOn+`</script>`)
}

// SQLSessions keeps sessions in the sessions table.
type SQLSessions struct {
	Writer, Reader *sql.DB
}

func (s SQLSessions) Create(ctx context.Context, hash string, created, expires time.Time, userAgent string) error {
	if len(userAgent) > 200 {
		userAgent = userAgent[:200]
	}
	// The ones that ended go, so the table holds what still signs in.
	if _, err := s.Writer.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, created.UnixMilli()); err != nil {
		return err
	}
	_, err := s.Writer.ExecContext(ctx, `INSERT INTO sessions (id_hash, created_at, expires_at, user_agent) VALUES (?, ?, ?, ?)`,
		hash, created.UnixMilli(), expires.UnixMilli(), userAgent)
	return err
}

func (s SQLSessions) Valid(ctx context.Context, hash string, now time.Time) (bool, error) {
	var one int
	// Never interrupted: a cancelled read can pin its connection to an old view,
	// which would hide every later sign-in (see readTx).
	err := s.Reader.QueryRowContext(context.WithoutCancel(ctx), `SELECT 1 FROM sessions WHERE id_hash = ? AND expires_at > ?`, hash, now.UnixMilli()).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

// Delete ends one session.
func (s SQLSessions) Delete(ctx context.Context, hash string) error {
	_, err := s.Writer.ExecContext(ctx, `DELETE FROM sessions WHERE id_hash = ?`, hash)
	return err
}

// Clear ends every session: every browser signs in again.
func (s SQLSessions) Clear(ctx context.Context) error {
	_, err := s.Writer.ExecContext(ctx, `DELETE FROM sessions`)
	return err
}
