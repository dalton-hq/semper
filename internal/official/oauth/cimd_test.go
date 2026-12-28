package oauth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider/connector"
)

type docs map[string]string

type site struct {
	docs  docs
	asked int
}

func (s *site) RoundTrip(r *http.Request) (*http.Response, error) {
	s.asked++
	b, ok := s.docs[r.URL.String()]
	if !ok {
		return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(b)), Request: r}, nil
}

// Anyone who knows Semper's address can name a client document, and Semper
// then asks the maker's site for it (DECISIONS 312). A stranger must not turn
// that into a stream of requests from the person's computer, nor keep the
// maker's real client out.
func TestStrangersCannotMakeSemperAskAMakersSiteWithoutEnd(t *testing.T) {
	const real = "https://muse.ai/client.json"
	s := &site{docs: docs{real: `{"client_id":"` + real + `","client_name":"Muse","redirect_uris":["https://muse.ai/cb"]}`}}
	f := NewHTTPFetcher("")
	f.client.Transport = s
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	f.now = func() time.Time { return now }
	ctx, p := context.Background(), connector.MuseID

	if c, err := f.Fetch(ctx, p, real); err != nil || c.Name != "Muse" {
		t.Fatalf("%+v %v", c, err)
	}
	for range 5 {
		if _, err := f.Fetch(ctx, p, "https://muse.ai/none"); err == nil {
			t.Fatal("a page that is not there")
		}
	}
	if s.asked != 2 {
		t.Errorf("asked %d times, want once for each address: a failure is remembered", s.asked)
	}
	for i := range 100 {
		f.Fetch(ctx, p, fmt.Sprintf("https://muse.ai/%d", i))
	}
	if s.asked != fetchesPerMinute {
		t.Errorf("asked %d times in a minute, want %d", s.asked, fetchesPerMinute)
	}
	if _, err := f.Fetch(ctx, p, "https://muse.ai/new"); !errors.Is(err, errTooMany) {
		t.Errorf("past the cap: %v", err)
	}
	if _, err := f.Fetch(ctx, connector.DotsID, "https://chatgpt.com/none"); errors.Is(err, errTooMany) {
		t.Error("each platform has its own cap")
	}
	// The real client's details are an hour old, and a stranger keeps the cap
	// used up: Semper goes on with what it read last.
	now = now.Add(2 * time.Hour)
	for i := range 100 {
		f.Fetch(ctx, p, fmt.Sprintf("https://muse.ai/again/%d", i))
	}
	if c, err := f.Fetch(ctx, p, real); err != nil || c.Name != "Muse" {
		t.Errorf("the real client during a flood: %+v %v", c, err)
	}
	now = now.Add(time.Minute)
	before := s.asked
	if _, err := f.Fetch(ctx, p, real); err != nil || s.asked != before+1 {
		t.Errorf("a minute later it reads it again: %v, asked %d", err, s.asked-before)
	}
	if n := len(f.failed); n > 2*fetchesPerMinute {
		t.Errorf("%d failures remembered: they must not pile up", n)
	}
}
