package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/push"
)

// pushSteps: Semper has no sender yet (internal/push builds what would go
// to Apple and Google, and nothing sends it). The lab builds both for the
// planner's ask, posts them to a sink on this computer, shows what the sink
// got, and opens the sealed blob as the phone would.
func (e *e2e) pushSteps(ctx context.Context) {
	r := e.r
	p := e.phone
	if p == nil || p.ask == nil {
		r.skipped("push", "no paired phone with an ask to notify about")
		r.skipped("apns and fcm", "not local; see docs/LAB.md")
		return
	}
	sink := newSink()
	defer sink.Close()
	var apns []byte
	var sealed string
	r.check("push to the sink", func() (string, error) {
		n := push.NoticeOf(p.ask, labAgent, time.Now(), 10*time.Minute)
		var err error
		if sealed, err = push.Seal(p.paired.NotifyKey, n); err != nil {
			return "", err
		}
		if apns, err = push.APNs(sealed, p.ask.Id); err != nil {
			return "", err
		}
		fcm, err := json.Marshal(map[string]any{"message": map[string]any{"token": "lab-phone", "data": push.FCM(sealed, p.ask.Id),
			"android": map[string]any{"priority": "high", "collapse_key": p.ask.Id}}})
		if err != nil {
			return "", err
		}
		if err := sink.post(ctx, "/3/device/lab-phone", apns, map[string]string{"apns-push-type": "alert", "apns-collapse-id": p.ask.Id}); err != nil {
			return "", err
		}
		if err := sink.post(ctx, "/v1/projects/lab/messages:send", fcm, nil); err != nil {
			return "", err
		}
		got := sink.all()
		if len(got) != 2 {
			return "", fmt.Errorf("the sink got %d bodies", len(got))
		}
		for _, b := range got {
			if found := contains(b, labQuestion, labAgent, "Tuesday", "Thursday", p.ask.Ask.EntryHash); len(found) > 0 {
				return "", fmt.Errorf("what would leave the computer carries %v", found)
			}
		}
		return fmt.Sprintf("APNs and FCM bodies for the planner's ask: %d and %d bytes, no agent, question or choice in either", len(got[0]), len(got[1])), nil
	})
	if len(apns) > 0 {
		show := strings.Replace(string(apns), sealed, fmt.Sprintf("<sealed, %d characters>", len(sealed)), 1)
		r.out.Write([]byte("      what Apple would get: " + show + "\n"))
	}
	r.check("phone opens the push", func() (string, error) {
		n, err := push.Open(p.paired.NotifyKey, sealed)
		if err != nil {
			return "", err
		}
		if n.InterruptID != p.ask.Id || n.Title != p.ask.Ask.Prompt || n.Agent != labAgent {
			return "", fmt.Errorf("the phone opened %+v", n)
		}
		other := make([]byte, 32)
		if _, err := rand.Read(other); err != nil {
			return "", err
		}
		if _, err := push.Open(other, sealed); err == nil {
			return "", fmt.Errorf("another key opened it")
		}
		return fmt.Sprintf("with its notify key the phone reads %q from %s (kind %s); another key cannot", n.Title, n.Agent, n.Kind), nil
	})
	r.skipped("apns and fcm", "not local: Semper has no push sender yet, and Apple's and Google's push services need a push key and a Firebase project. The lab stops at the sink.")
}

// sink stands in for Apple's and Google's push endpoints: it keeps what
// it gets.
type sink struct {
	srv    *httptest.Server
	mu     sync.Mutex
	bodies []string
}

func newSink() *sink {
	s := &sink{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		s.mu.Lock()
		s.bodies = append(s.bodies, string(b))
		s.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	return s
}

func (s *sink) Close() { s.srv.Close() }

func (s *sink) all() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.bodies...)
}

func (s *sink) post(ctx context.Context, path string, body []byte, headers map[string]string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.srv.URL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := s.srv.Client().Do(req)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the sink answered %d", res.StatusCode)
	}
	return nil
}
