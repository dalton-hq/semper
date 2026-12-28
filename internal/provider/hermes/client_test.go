package hermes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider/endpoint"
	"github.com/dalton-hq/semper/internal/secrets"
)

const testKey = "hk-test-secret-0123456789"

func newTestClient(t *testing.T, h http.HandlerFunc) (*Client, *secrets.Registry) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	ep, err := endpoint.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	reg := secrets.NewRegistry()
	return NewClient(ep, testKey, reg), reg
}

func TestClientSendsTheKeyAsABearer(t *testing.T) {
	var auth, idem, ctype string
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		auth, idem, ctype = r.Header.Get("Authorization"), r.Header.Get("Idempotency-Key"), r.Header.Get("Content-Type")
		io.WriteString(w, `{"ok":true}`)
	})
	var out struct{ OK bool }
	if err := c.do(context.Background(), http.MethodPost, "/v1/runs", nil, map[string]string{"input": "hi"}, "nonce-1", &out); err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer "+testKey || idem != "nonce-1" || ctype != "application/json" || !out.OK {
		t.Errorf("auth %q, idempotency %q, content type %q, out %+v", auth, idem, ctype, out)
	}
}

func TestClientMapsHermesErrors(t *testing.T) {
	for _, tt := range []struct {
		status   int
		body     string
		wantCode string
		wantMsg  string
	}{
		{401, `{"error":{"message":"Invalid API key","type":"invalid_request_error","code":"invalid_api_key"}}`, "invalid_api_key", "Invalid API key"},
		{409, `{"error":{"message":"session is owned by another surface","code":"permission_denied"}}`, "permission_denied", "session is owned by another surface"},
		{429, `{"error":{"message":"Too many concurrent runs (max 10)"}}`, "", "Too many concurrent runs (max 10)"},
		{503, `{"error":"runtime_draining"}`, "", "runtime_draining"},
		{500, `not json`, "", "not json"},
	} {
		t.Run(fmt.Sprint(tt.status), func(t *testing.T) {
			c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				io.WriteString(w, tt.body)
			})
			err := c.do(context.Background(), http.MethodGet, "/v1/models", nil, nil, "", nil)
			var api *APIError
			if !errors.As(err, &api) || api.Status != tt.status || api.Code != tt.wantCode || api.Message != tt.wantMsg {
				t.Fatalf("err = %#v, want status %d code %q message %q", err, tt.status, tt.wantCode, tt.wantMsg)
			}
		})
	}
}

func TestClientRefusesARedirect(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:1/elsewhere", http.StatusTemporaryRedirect)
	})
	err := c.do(context.Background(), http.MethodGet, "/v1/models", nil, nil, "", nil)
	if !errors.Is(err, ErrRedirect) {
		t.Errorf("err = %v, want ErrRedirect", err)
	}
}

func TestClientCapsTheAnswer(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write(bytes.Repeat([]byte("a"), MaxBody+10))
	})
	if err := c.do(context.Background(), http.MethodGet, "/api/sessions", nil, nil, "", nil); !errors.Is(err, ErrTooLarge) {
		t.Errorf("err = %v, want ErrTooLarge", err)
	}
}

// TestSecurityTheKeyNeverLeaks: the key is registered for redaction, and no
// error carries it, even when Hermes echoes it back; a log line that prints
// the request through the redacting handler hides it too.
func TestSecurityTheKeyNeverLeaks(t *testing.T) {
	c, reg := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprintf(w, `{"error":{"message":"bad key %s in %s"}}`, testKey, r.Header.Get("Authorization"))
	})
	err := c.do(context.Background(), http.MethodGet, "/v1/models", nil, nil, "", nil)
	if err == nil {
		t.Fatal("want an error")
	}
	for _, shape := range []string{err.Error(), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err)} {
		if strings.Contains(shape, testKey) {
			t.Errorf("error carries the key: %s", shape)
		}
	}
	if got := reg.Scrub("x " + testKey + " y"); strings.Contains(got, testKey) {
		t.Errorf("the key is not registered for redaction: %q", got)
	}
	var buf bytes.Buffer
	log := slog.New(secrets.Redact(slog.NewTextHandler(&buf, nil), reg))
	req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:8642/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	log.Info("call", "req", req, "key", testKey, "err", err)
	if strings.Contains(buf.String(), testKey) {
		t.Errorf("log carries the key: %s", buf.String())
	}
	if s := fmt.Sprintf("%v %+v %#v", c, c, c); strings.Contains(s, testKey) {
		t.Errorf("printing the client shows the key: %s", s)
	}
}

// collect reads a stream and keeps each frame's seq and data.
func collect(t *testing.T, c *Client, last int64, stop string) ([]int64, []string, bool, error) {
	t.Helper()
	var seqs []int64
	var datas []string
	closed, err := c.stream(context.Background(), "/v1/runs/run_1/events", last, func(seq int64, data []byte) bool {
		seqs, datas = append(seqs, seq), append(datas, string(data))
		return stop != "" && strings.Contains(string(data), stop)
	})
	return seqs, datas, closed, err
}

// TestClientReadsHermesFrames: Hermes's run stream is "id: <seq>" and
// "data: <json>" per frame, with comments (": open", ": keepalive") and a
// last ": stream closed" once the run ended (HERMES_API 5).
func TestClientReadsHermesFrames(t *testing.T) {
	var auth, accept, origin, lastID string
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		auth, accept, origin, lastID = r.Header.Get("Authorization"), r.Header.Get("Accept"), r.Header.Get("Origin"), r.Header.Get("Last-Event-ID")
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, ": open\n\nid: 3\ndata: {\"event\":\"tool.started\"}\n\n: keepalive\n\nid: 4\ndata: {\"event\":\n\n")
		io.WriteString(w, "id: 5\ndata: {\"event\":\"run.completed\"}\n\n: stream closed\n\n")
	})
	seqs, datas, closed, err := collect(t, c, 2, "")
	if err != nil || !closed {
		t.Fatalf("closed %v, err %v", closed, err)
	}
	if fmt.Sprint(seqs) != "[3 4 5]" || datas[0] != `{"event":"tool.started"}` || datas[2] != `{"event":"run.completed"}` {
		t.Errorf("frames = %v %q", seqs, datas)
	}
	if auth != "Bearer "+testKey || accept != "text/event-stream" || origin != "" || lastID != "2" {
		t.Errorf("auth %q accept %q origin %q Last-Event-ID %q", auth, accept, origin, lastID)
	}
	// From the start, no Last-Event-ID is sent; the reader can stop on its own.
	seqs, _, closed, err = collect(t, c, -1, "tool.started")
	if err != nil || !closed || fmt.Sprint(seqs) != "[3]" || lastID != "" {
		t.Errorf("stopping early: %v %v %v, Last-Event-ID %q", seqs, closed, err, lastID)
	}
}

// TestClientStreamEndsWithoutClosing: a connection that ends before ": stream
// closed" is a drop, not the run's end.
func TestClientStreamEndsWithoutClosing(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, ": open\n\nid: 0\ndata: {\"event\":\"approval.request\"}\n\n")
	})
	seqs, _, closed, err := collect(t, c, -1, "")
	if closed || err == nil || fmt.Sprint(seqs) != "[0]" {
		t.Errorf("closed %v err %v seqs %v, want a drop after one frame", closed, err, seqs)
	}
}

func TestClientStreamErrors(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		fmt.Fprintf(w, `{"error":{"message":"Run not found: run_1 %s","code":"run_not_found"}}`, testKey)
	})
	_, _, closed, err := collect(t, c, -1, "")
	var api *APIError
	if closed || !errors.As(err, &api) || api.Status != 404 || api.Code != "run_not_found" || strings.Contains(err.Error(), testKey) {
		t.Errorf("err = %v, want a 404 without the key", err)
	}
	r, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:1/elsewhere", http.StatusTemporaryRedirect)
	})
	if _, err := r.stream(context.Background(), "/v1/runs/run_1/events", -1, func(int64, []byte) bool { return false }); !errors.Is(err, ErrRedirect) {
		t.Errorf("redirect: %v, want ErrRedirect", err)
	}
}

// TestClientStreamGivesUpOnSilence: Hermes sends a keepalive every 10 s; a
// stream silent for longer than streamIdle is dropped.
func TestClientStreamGivesUpOnSilence(t *testing.T) {
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, ": open\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-block:
		case <-r.Context().Done():
		}
	})
	c.idle = 50 * time.Millisecond
	start := time.Now()
	_, _, closed, err := collect(t, c, -1, "")
	if closed || err == nil || time.Since(start) > 3*time.Second {
		t.Errorf("closed %v err %v after %v, want a drop soon after the silence", closed, err, time.Since(start))
	}
}
