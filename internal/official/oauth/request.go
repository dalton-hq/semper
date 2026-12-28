package oauth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"fmt"
	"slices"
	"time"

	"github.com/dalton-hq/semper/internal/official/connlog"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
)

// A request to connect (DECISIONS 283, 310). When a platform adds the
// connector, Semper's authorize page on the public door shows a match word
// and waits; the person picks that word in Semper's app, on their own
// computer, and allows it, and the page goes on by itself. Nothing allows a
// request on its own (DECISIONS 008).
//
// Anyone who knows the address can open that page, so the app never says
// which word is whose. It offers every waiting page's word among others that
// no page shows: only someone who sees their own page can pick the right one,
// and a stranger's request at the same moment is a word the person does not see.
//
// Requests live in memory only, like a pairing claim (DECISIONS 222): they
// come from the public door before anyone is trusted, so none is written to
// the input log. A few wait per platform at a time, the newest. The page knows
// its request by a random id it polls with; Semper keeps only that id's hash.
const (
	// RequestTTL is how long a request waits for the person's click.
	RequestTTL = 10 * time.Minute
	// PollEvery is how often the page asks for its request's state.
	PollEvery = 2 * time.Second
	// lateAllow is how long after its end an allowed request may still go
	// on: an Allow in the last second must not be lost to the page's poll.
	lateAllow   = time.Minute
	maxRequests = 64 // requests kept at once, waiting or ended
	// maxWaiting is how many pages may wait per platform: with one, a
	// stranger's page took the place of the person's (DECISIONS 310).
	maxWaiting = 4
	// decoys is how many words no page shows are offered beside the real ones.
	decoys = 5
	// lapsedFor is how long the app says that a request ran out.
	lapsedFor = 24 * time.Hour
)

// What the page learns of its request: its state, nothing else.
const (
	StateWaiting  = "waiting"
	StateAllowed  = "allowed"
	StateDenied   = "denied"
	StateExpired  = "expired"
	StateReplaced = "replaced"
)

// Request is what waits on one platform, as the app shows it: never a page's
// id, and never which word is a page's.
type Request struct {
	ID            string // changes when a new page starts to wait
	Provider      provider.ID
	RedirectHosts []string // where the waiting pages send the person back, one of each
	Local         bool     // one of them to a program on the computer the page is open on
	Words         []string // to pick from, in alphabetical order
	CreatedAt     time.Time
	ExpiresAt     time.Time
}

// Lapse is a platform's last request that ended before the person allowed
// it (DECISIONS 330): the app says so, since an item that only leaves the
// Inbox looks as if nothing ever asked.
type Lapse struct {
	ID       string // the request's
	Provider provider.ID
	At       time.Time // when it ended
}

type connRequest struct {
	hash    string // the page id's hash: the id itself is never kept
	id      string // the app's id, made from the hash
	auth    authRequest
	match   string
	seq     int // the order they came in
	created time.Time
	expires time.Time
	state   string // waiting, allowed, denied or replaced; expiry is read from the clock
	used    bool   // the page went on with a code
	// logged: the connection log has how it ended (DECISIONS 299). Expiry
	// is read from the clock, so the log hears of it on the next sweep.
	logged bool
}

// stateAt is what the page sees now.
func (c *connRequest) stateAt(now time.Time) string {
	switch {
	case c.state == StateAllowed && now.Before(c.expires.Add(lateAllow)):
		return StateAllowed
	case !now.Before(c.expires):
		return StateExpired
	}
	return c.state
}

// pickWord is a match word that taken does not have.
func pickWord(taken map[string]bool) (string, error) {
	for {
		b := make([]byte, 1)
		if _, err := rand.Read(b); err != nil {
			return "", fmt.Errorf("pick a match word: %w", err)
		}
		if w := matchWords[b[0]]; !taken[w] {
			return w, nil
		}
	}
}

// waitingLocked are the platform's waiting requests, oldest first. Holds s.mu.
func (s *Server) waitingLocked(p provider.ID, now time.Time) []*connRequest {
	var out []*connRequest
	for _, c := range s.requests {
		if c.auth.p.ID == p && c.stateAt(now) == StateWaiting {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b *connRequest) int { return a.seq - b.seq })
	return out
}

// wordsLocked picks a new request's word, and the platform's words that no
// page shows when nothing waited before. A word never repeats one Semper
// still knows on the platform. Holds s.mu.
func (s *Server) wordsLocked(p provider.ID, now time.Time) (string, error) {
	taken := map[string]bool{}
	for _, c := range s.requests {
		if c.auth.p.ID == p {
			taken[c.match] = true
		}
	}
	if len(s.waitingLocked(p, now)) == 0 {
		var others []string
		for range decoys {
			w, err := pickWord(taken)
			if err != nil {
				return "", err
			}
			taken[w] = true
			others = append(others, w)
		}
		s.decoys[p] = others
	}
	for _, w := range s.decoys[p] {
		taken[w] = true
	}
	return pickWord(taken)
}

// newRequest keeps a checked authorization request, and returns the page's
// id for it. When too many wait on the platform, the oldest is replaced.
func (s *Server) newRequest(req authRequest) (string, *connRequest, error) {
	rid, err := random("smp_req_", 24)
	if err != nil {
		return "", nil, fmt.Errorf("make a request id: %w", err)
	}
	h := Hash(rid)
	now := s.opt.Now()
	c := &connRequest{hash: h, id: "creq_" + h[:20], auth: req, created: now, expires: now.Add(RequestTTL), state: StateWaiting}
	s.mu.Lock()
	expired := s.expiredLocked(now)
	s.pruneRequests(now)
	if c.match, err = s.wordsLocked(req.p.ID, now); err != nil {
		s.mu.Unlock()
		return "", nil, err
	}
	var replaced []*connRequest
	for wait := s.waitingLocked(req.p.ID, now); len(wait) >= maxWaiting; wait = wait[1:] {
		wait[0].state, wait[0].logged = StateReplaced, true
		replaced = append(replaced, wait[0])
	}
	s.seq++
	c.seq = s.seq
	s.requests[h] = c
	delete(s.lapsed, req.p.ID)
	s.mu.Unlock()
	s.settle(expired, connlog.OutcomeExpired)
	s.settle(replaced, connlog.OutcomeReplaced)
	s.noteRequest(c)
	s.changed()
	// The app hears of the end too, so the item leaves on time, and the
	// log hears that it expired.
	time.AfterFunc(RequestTTL, func() {
		s.sweep()
		s.changed()
	})
	return rid, c, nil
}

// expiredLocked marks the requests that waited past their end as logged,
// keeps each platform's last one for the app, and returns them for the log.
// Holds s.mu.
func (s *Server) expiredLocked(now time.Time) []*connRequest {
	var out []*connRequest
	for _, c := range s.requests {
		if !c.logged && c.state == StateWaiting && c.stateAt(now) == StateExpired {
			c.logged = true
			out = append(out, c)
			if p := c.auth.p.ID; c.expires.After(s.lapsed[p].At) {
				s.lapsed[p] = Lapse{ID: c.id, Provider: p, At: c.expires}
			}
		}
	}
	return out
}

// Lapsed are the platforms that are on whose last request ran out within a
// day, while no other page waits. A new page, Allow, Deny (Dismiss, in the
// app) and turning the platform off end it.
func (s *Server) Lapsed() []Lapse {
	s.sweep()
	now := s.opt.Now()
	s.mu.Lock()
	var out []Lapse
	for _, p := range connector.OAuthPlatforms() {
		if r, ok := s.lapsed[p.ID]; ok && now.Before(r.At.Add(lapsedFor)) && len(s.waitingLocked(p.ID, now)) == 0 {
			out = append(out, r)
		}
	}
	s.mu.Unlock()
	return slices.DeleteFunc(out, func(r Lapse) bool { return !s.opt.On(r.Provider) })
}

// sweep tells the log of the requests that expired since the last sweep.
func (s *Server) sweep() {
	s.mu.Lock()
	expired := s.expiredLocked(s.opt.Now())
	s.mu.Unlock()
	s.settle(expired, connlog.OutcomeExpired)
}

// pruneRequests drops ended requests, then the oldest ended ones when too
// many are kept. Unknown ids read as expired, so nothing a page needs is
// lost: one that waits, or that was allowed and has not gone on, stays.
// Holds s.mu.
func (s *Server) pruneRequests(now time.Time) {
	for h, c := range s.requests {
		if !now.Before(c.expires.Add(lateAllow)) {
			delete(s.requests, h)
		}
	}
	for len(s.requests) >= maxRequests {
		var oldest *connRequest
		for _, c := range s.requests {
			if st := c.stateAt(now); st == StateWaiting || (st == StateAllowed && !c.used) {
				continue
			}
			if oldest == nil || c.seq < oldest.seq {
				oldest = c
			}
		}
		if oldest == nil {
			return // at most maxWaiting a platform, and each Allow is the person's
		}
		delete(s.requests, oldest.hash)
	}
}

// Requests are the platforms that are on with a page waiting, one item each,
// the one that waits longest first.
func (s *Server) Requests() []Request {
	s.sweep()
	now := s.opt.Now()
	s.mu.Lock()
	var out []Request
	first := map[provider.ID]time.Time{}
	for _, p := range connector.OAuthPlatforms() {
		wait := s.waitingLocked(p.ID, now)
		if len(wait) == 0 {
			continue
		}
		newest := wait[len(wait)-1]
		r := Request{ID: newest.id, Provider: p.ID, Words: slices.Clone(s.decoys[p.ID]), CreatedAt: newest.created, ExpiresAt: newest.expires}
		for _, c := range wait {
			r.Words = append(r.Words, c.match)
			r.Local = r.Local || isLocal(c.auth.redirectURI)
			if h := hostOf(c.auth.redirectURI); !slices.Contains(r.RedirectHosts, h) {
				r.RedirectHosts = append(r.RedirectHosts, h)
			}
		}
		slices.Sort(r.Words)
		first[p.ID] = wait[0].created
		out = append(out, r)
	}
	s.mu.Unlock()
	out = slices.DeleteFunc(out, func(r Request) bool { return !s.opt.On(r.Provider) })
	slices.SortStableFunc(out, func(a, b Request) int { return first[a.Provider].Compare(first[b.Provider]) })
	return out
}

// Allow is the person's click on Allow with the word they picked: the page
// that shows it goes on with a code, and the platform's other pages end. A
// word no page shows ends them all, so nobody gets in by guessing.
func (s *Server) Allow(p provider.ID, word string) error {
	now := s.opt.Now()
	s.mu.Lock()
	var c *connRequest
	for _, r := range s.requests {
		if r.auth.p.ID == p && subtle.ConstantTimeCompare([]byte(r.match), []byte(word)) == 1 {
			c = r
		}
	}
	wait := s.waitingLocked(p, now)
	end := func(others []*connRequest, state string) {
		for _, o := range others {
			if o != c {
				o.state, o.logged = state, true
			}
		}
	}
	switch {
	case c == nil && len(wait) == 0:
		s.mu.Unlock()
		return provider.Words("No page waits for you now. Add the connector again, then pick the word its page shows.")
	case c == nil:
		end(wait, StateDenied)
		s.mu.Unlock()
		s.opt.Logger.Info("the person picked a word no page shows: nothing was connected", "platform", p)
		s.settle(wait, connlog.OutcomeDenied)
		s.changed()
		return provider.Words("No page shows that word, so nothing was connected. Add the connector again, then pick the word its page shows.")
	case c.state == StateAllowed:
		s.mu.Unlock()
		return nil // a second click
	case c.state == StateReplaced:
		s.mu.Unlock()
		return provider.Words("Newer pages took that one's place. Add the connector again, then pick the word its page shows.")
	case c.state == StateDenied:
		s.mu.Unlock()
		return provider.Words("You denied that request. To connect, add the connector again.")
	case c.stateAt(now) == StateExpired:
		s.mu.Unlock()
		return provider.Words("That request expired. Add the connector again, then allow the new request within 10 minutes.")
	}
	c.state, c.logged = StateAllowed, true
	end(wait, StateReplaced)
	delete(s.lapsed, p)
	client := c.auth.client.Name
	s.mu.Unlock()
	s.opt.Logger.Info("the person allowed a request to connect", "platform", p, "client", client)
	s.settle([]*connRequest{c}, connlog.OutcomeAllowed)
	s.settle(slices.DeleteFunc(wait, func(o *connRequest) bool { return o == c }), connlog.OutcomeReplaced)
	s.changed()
	return nil
}

// Deny is the person's click on Deny: every waiting page of the platform
// says so. Also their click on Dismiss on the line that says one ran out.
func (s *Server) Deny(p provider.ID) error {
	s.mu.Lock()
	wait := s.waitingLocked(p, s.opt.Now())
	for _, c := range wait {
		c.state, c.logged = StateDenied, true
	}
	_, said := s.lapsed[p]
	delete(s.lapsed, p)
	s.mu.Unlock()
	if len(wait) == 0 {
		if said {
			s.changed()
		}
		return nil // Dismiss, a second click, or they ended on their own
	}
	s.opt.Logger.Info("the person denied a request to connect", "platform", p)
	s.settle(wait, connlog.OutcomeDenied)
	s.changed()
	return nil
}

// DropRequests forgets every request of a platform, as turning it off does.
func (s *Server) DropRequests(p provider.ID) {
	now := s.opt.Now()
	s.mu.Lock()
	expired := s.expiredLocked(now)
	var ended []*connRequest
	for h, c := range s.requests {
		if c.auth.p.ID != p {
			continue
		}
		if !c.logged && c.state == StateWaiting {
			c.logged = true
			ended = append(ended, c)
		}
		delete(s.requests, h)
	}
	delete(s.decoys, p)
	delete(s.lapsed, p)
	s.mu.Unlock()
	s.settle(expired, connlog.OutcomeExpired)
	s.settle(ended, connlog.OutcomeEnded)
	s.changed()
}

// Watch signals after each change to the requests and the connections: one
// a page made, one revoked, and a connection's use, noted at most once a
// minute (DECISIONS 287). Until ctx ends. A burst may be one signal.
func (s *Server) Watch(ctx context.Context) <-chan struct{} {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	s.watchers[ch] = true
	s.mu.Unlock()
	go func() {
		<-ctx.Done()
		s.mu.Lock()
		delete(s.watchers, ch)
		s.mu.Unlock()
	}()
	return ch
}

func (s *Server) changed() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.watchers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// requestState is what the status endpoint says for a page id on a
// platform's path: an unknown id, or another platform's, reads as expired.
func (s *Server) requestState(p connector.Platform, rid string) string {
	now := s.opt.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.requests[Hash(rid)]
	if rid == "" || c == nil || c.auth.p.ID != p.ID {
		return StateExpired
	}
	return c.stateAt(now)
}
