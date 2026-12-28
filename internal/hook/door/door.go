// Package door is the hooks door: one URL per webhook hook that a service
// posts to, signed the Standard Webhooks way with the hook's own secret
// (DECISIONS 220). It serves only POST /hooks/{id}, never the API, so it
// can sit on loopback now and on a public address later without change.
// It never logs a body, a signature or a secret.
package door

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/dalton-hq/semper/internal/hook"
)

// MaxBody is the largest delivery the door reads.
const MaxBody = 256 << 10

// Options wire the door to the daemon.
type Options struct {
	// Hook reports whether id is a webhook hook that is not removed.
	Hook func(id string) bool
	// Secret reads a hook's secret from the keychain.
	Secret func(ctx context.Context, hookID string) (string, error)
	// Record hands a checked delivery to the writer.
	Record func(ctx context.Context, e hook.Event) error
	Now    func() time.Time
	Log    *slog.Logger
	// PerMinute is how many deliveries one hook takes a minute. Default 60.
	PerMinute int
}

type door struct {
	o    Options
	mu   sync.Mutex
	seen map[string][]time.Time
}

// Path is where a hook's URL points, under the door's address.
func Path(hookID string) string { return "/hooks/" + hookID }

// New makes the door's handler.
func New(o Options) http.Handler {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.PerMinute <= 0 {
		o.PerMinute = 60
	}
	d := &door{o: o, seen: map[string][]time.Time{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /hooks/{id}", d.deliver)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/hooks/") && r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "Only POST.", http.StatusMethodNotAllowed)
			return
		}
		http.NotFound(w, r)
	})
	return mux
}

func (d *door) deliver(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !d.o.Hook(id) {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "The body is over 256 KiB.", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "Could not read the body.", http.StatusBadRequest)
		return
	}
	msgID, ts, sig := r.Header.Get("webhook-id"), r.Header.Get("webhook-timestamp"), r.Header.Get("webhook-signature")
	if msgID == "" || ts == "" || sig == "" {
		http.Error(w, "Sign it the Standard Webhooks way: webhook-id, webhook-timestamp and webhook-signature.", http.StatusBadRequest)
		return
	}
	secret, err := d.o.Secret(r.Context(), id)
	if err != nil {
		d.o.Log.Warn("hooks door: no secret for a hook", "hook", id)
		http.Error(w, "The signature did not check.", http.StatusUnauthorized)
		return
	}
	now := d.o.Now()
	if err := hook.VerifyWebhook(secret, msgID, ts, sig, body, now); err != nil {
		d.o.Log.Info("hooks door: refused a delivery", "hook", id, "why", "signature")
		http.Error(w, "The signature did not check.", http.StatusUnauthorized)
		return
	}
	if !d.allow(id, now) {
		w.Header().Set("Retry-After", "60")
		http.Error(w, "Too many deliveries for this hook. Try again in a minute.", http.StatusTooManyRequests)
		return
	}
	sec, _ := strconv.ParseInt(ts, 10, 64)
	text := string(body)
	if !utf8.ValidString(text) {
		text = strings.ToValidUTF8(text, "?")
	}
	text, trimmed := hook.Cap(hook.CleanText(text), hook.WholeChars)
	e := hook.Event{
		Kind: hook.KindWebhook, SourceID: id, Key: hook.OneLine(msgID, 200), HookIDs: []string{id},
		ReceivedAt: time.Unix(sec, 0).UTC(), Text: text, Trimmed: trimmed,
		Verified: true, VerifiedBy: "signature",
	}
	if err := d.o.Record(r.Context(), e); err != nil {
		d.o.Log.Warn("hooks door: could not record a delivery", "hook", id, "err", err)
		http.Error(w, "Semper could not take it now. Send it again later.", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, "Taken.\n")
}

// allow keeps each hook to PerMinute deliveries in any minute.
func (d *door) allow(id string, now time.Time) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	keep := d.seen[id][:0]
	for _, t := range d.seen[id] {
		if now.Sub(t) < time.Minute {
			keep = append(keep, t)
		}
	}
	if len(keep) >= d.o.PerMinute {
		d.seen[id] = keep
		return false
	}
	d.seen[id] = append(keep, now)
	return true
}
