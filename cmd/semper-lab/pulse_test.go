package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dalton-hq/semper/internal/standin"
)

// In the lab every stand-in reaches Semper from one address, so Semper's
// per-address limit refuses a burst that real platforms, each from its
// own, would not hit. The stand-ins wait as Retry-After says and send the
// same request again, body and all, a few times; they never get around
// the limit.
func TestTheStandInsWaitOutTooManyCalls(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		n := len(bodies)
		mu.Unlock()
		if n < 3 {
			w.Header().Set("Retry-After", "0")
			http.Error(w, "Too many calls", http.StatusTooManyRequests)
			return
		}
		w.Write([]byte("ok"))
	}))
	defer srv.Close()
	c := &http.Client{Transport: patient{next: http.DefaultTransport}}
	res, err := c.Post(srv.URL, "text/plain", strings.NewReader("the same body"))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK || len(bodies) != 3 {
		t.Fatalf("status %d after %d tries", res.StatusCode, len(bodies))
	}
	for _, b := range bodies {
		if b != "the same body" {
			t.Errorf("a try sent %q", b)
		}
	}

	mu.Lock()
	bodies = nil
	mu.Unlock()
	always := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		bodies = append(bodies, "x")
		mu.Unlock()
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer always.Close()
	res, err = c.Get(always.URL)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusTooManyRequests || len(bodies) != patientTries {
		t.Errorf("a limit that stays: status %d after %d tries, want 429 after %d", res.StatusCode, len(bodies), patientTries)
	}
}

// The pulse plays Claude Duet, OpenAI dots, Meta Muse and Rakazo from outside, and the lab's
// Semper runs Hermes inside: the platforms the person runs
// agents on (DECISIONS 254). Nothing else is set up.
func TestTheShowcasePlaysOnlyTheFocusPlatforms(t *testing.T) {
	var got []string
	for _, p := range showPlatforms {
		got = append(got, p.provider)
	}
	if !slices.Equal(got, []string{"claude-duet", "openai-dots", "meta-muse", "rakazo"}) {
		t.Errorf("the pulse plays %v, want Claude Duet, OpenAI dots, Meta Muse and Rakazo", got)
	}
	if !slices.Equal(showInside, []string{"hermes"}) {
		t.Errorf("the showcase checks for %v inside the lab's Semper, want Hermes", showInside)
	}
}

// Every agent the pulse plays answers Suggest tasks (DECISIONS 255), with
// titles and reasons the tool takes.
func TestEveryShowcaseStandInHasTasksToSuggest(t *testing.T) {
	all := append([]standin.Agent{}, showOfficial...)
	for _, p := range showPlatforms {
		all = append(all, p.agent)
	}
	for _, a := range all {
		if len(a.Suggests) == 0 || len(a.Suggests) > 5 {
			t.Errorf("%s suggests %d tasks, want 1 to 5", a.Name, len(a.Suggests))
		}
		for _, task := range a.Suggests {
			if task.Title == "" || len([]rune(task.Title)) > 120 || len([]rune(task.Why)) > 280 {
				t.Errorf("%s: %+v does not fit semper_suggest", a.Name, task)
			}
		}
	}
}
