package door

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/hook"
)

const secret = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"

var now = time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

type recorder struct {
	mu     sync.Mutex
	events []hook.Event
	fail   error
}

func (r *recorder) record(_ context.Context, e hook.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail != nil {
		return r.fail
	}
	r.events = append(r.events, e)
	return nil
}

func newDoor(t *testing.T, rec *recorder, logs io.Writer) http.Handler {
	t.Helper()
	if logs == nil {
		logs = io.Discard
	}
	return New(Options{
		Hook: func(id string) bool { return id == "hook_stripe" },
		Secret: func(_ context.Context, id string) (string, error) {
			if id != "hook_stripe" {
				return "", errors.New("no secret")
			}
			return secret, nil
		},
		Record:    rec.record,
		Now:       func() time.Time { return now },
		Log:       slog.New(slog.NewTextHandler(logs, nil)),
		PerMinute: 3,
	})
}

// send is a fake webhook sender: it signs like Standard Webhooks says.
func send(h http.Handler, path, id string, at time.Time, body string, sign string) *httptest.ResponseRecorder {
	ts := strconv.FormatInt(at.Unix(), 10)
	if sign == "" {
		sign = hook.SignWebhook(secret, id, ts, []byte(body))
	}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("webhook-id", id)
	req.Header.Set("webhook-timestamp", ts)
	req.Header.Set("webhook-signature", sign)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestDoorRecordsASignedDelivery(t *testing.T) {
	rec := &recorder{}
	h := newDoor(t, rec, nil)
	w := send(h, "/hooks/hook_stripe", "msg_1", now.Add(-time.Minute), `{"type":"invoice.paid","amount":42}`, "")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if len(rec.events) != 1 {
		t.Fatalf("events %d", len(rec.events))
	}
	e := rec.events[0]
	if e.Kind != hook.KindWebhook || e.SourceID != "hook_stripe" || e.Key != "msg_1" || !e.Verified ||
		len(e.HookIDs) != 1 || e.HookIDs[0] != "hook_stripe" || !e.ReceivedAt.Equal(now.Add(-time.Minute)) {
		t.Errorf("%+v", e)
	}
	if e.Text != `{"type":"invoice.paid","amount":42}` {
		t.Errorf("text %q", e.Text)
	}
}

func TestDoorRefuses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		path   string
		at     time.Time
		sign   string
		method string
		want   int
	}{
		{"a bad signature", "/hooks/hook_stripe", now, "v1,AAAA", "", http.StatusUnauthorized},
		{"an old delivery", "/hooks/hook_stripe", now.Add(-10 * time.Minute), "", "", http.StatusUnauthorized},
		{"a hook that is not there", "/hooks/hook_nope", now, "", "", http.StatusNotFound},
		{"another path", "/api/anything", now, "", "", http.StatusNotFound},
		{"a GET", "/hooks/hook_stripe", now, "", http.MethodGet, http.StatusMethodNotAllowed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &recorder{}
			h := newDoor(t, rec, nil)
			var w *httptest.ResponseRecorder
			if tc.method == http.MethodGet {
				w = httptest.NewRecorder()
				h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
			} else {
				w = send(h, tc.path, "msg_x", tc.at, `{}`, tc.sign)
			}
			if w.Code != tc.want {
				t.Errorf("status %d, want %d", w.Code, tc.want)
			}
			if len(rec.events) != 0 {
				t.Error("recorded a refused delivery")
			}
		})
	}
}

func TestDoorRefusesABigBody(t *testing.T) {
	rec := &recorder{}
	w := send(newDoor(t, rec, nil), "/hooks/hook_stripe", "msg_big", now, strings.Repeat("a", MaxBody+1), "")
	if w.Code != http.StatusRequestEntityTooLarge || len(rec.events) != 0 {
		t.Errorf("status %d, events %d", w.Code, len(rec.events))
	}
}

func TestDoorLimitsEachHook(t *testing.T) {
	rec := &recorder{}
	h := newDoor(t, rec, nil)
	for i := range 3 {
		if w := send(h, "/hooks/hook_stripe", "msg_"+strconv.Itoa(i), now, `{}`, ""); w.Code != http.StatusOK {
			t.Fatalf("delivery %d: %d", i, w.Code)
		}
	}
	if w := send(h, "/hooks/hook_stripe", "msg_4", now, `{}`, ""); w.Code != http.StatusTooManyRequests {
		t.Errorf("the 4th in a minute: %d, want 429", w.Code)
	}
}

func TestDoorSaysWhenItCannotRecord(t *testing.T) {
	rec := &recorder{fail: errors.New("disk full")}
	w := send(newDoor(t, rec, nil), "/hooks/hook_stripe", "msg_1", now, `{}`, "")
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("status %d, want 503 so the sender retries", w.Code)
	}
}

func TestDoorNeverLogsTheSecretOrTheBody(t *testing.T) {
	var logs bytes.Buffer
	rec := &recorder{}
	h := newDoor(t, rec, &logs)
	send(h, "/hooks/hook_stripe", "msg_1", now, `{"card":"4242 4242"}`, "v1,bad")
	send(h, "/hooks/hook_stripe", "msg_2", now, `{"card":"4242 4242"}`, "")
	out := logs.String()
	for _, bad := range []string{secret, "4242", "v1,"} {
		if strings.Contains(out, bad) {
			t.Errorf("the log has %q:\n%s", bad, out)
		}
	}
}
