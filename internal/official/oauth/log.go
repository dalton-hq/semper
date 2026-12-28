package oauth

import (
	"context"
	"fmt"
	"time"

	"github.com/dalton-hq/semper/internal/official/connlog"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
)

// What the OAuth server writes to the connection log (DECISIONS 299): each
// request to connect and how it ended, each connection made and revoked.
// Never a page id, a match word, a code or a token.

// Who revoked a connection, for the log's words.
const (
	ByPerson       = "person"   // Revoke or Revoke all in Settings
	ByTurnOff      = "turn_off" // the platform was turned off
	ByCodeReuse    = "code"     // its authorization code was used twice
	ByRefreshReuse = "refresh"  // a refresh token was used twice
)

func platformName(p provider.ID) string {
	if pl, ok := connector.ByID(p); ok {
		return pl.Name
	}
	return string(p)
}

// asked is a request's first words: who asked, and where it sends the person back.
func asked(client, host string) string {
	if client == "" {
		client = "A client"
	}
	if host == "" {
		return client + " asked to connect."
	}
	return client + " asked to connect, back to " + host + "."
}

// outcomeWords are a request's words once it ended.
func outcomeWords(c *connRequest, outcome string) string {
	head := asked(c.auth.client.Name, hostOf(c.auth.redirectURI))
	switch outcome {
	case connlog.OutcomeAllowed:
		return head + " You allowed it."
	case connlog.OutcomeDenied:
		return head + " You denied it."
	case connlog.OutcomeExpired:
		return head + " Nobody allowed it within 10 minutes, so it expired."
	case connlog.OutcomeReplaced:
		return head + " Another request took its place."
	case connlog.OutcomeEnded:
		return head + " It ended when " + platformName(c.auth.p.ID) + " was turned off."
	}
	return head + " It waits for you in Semper."
}

// noteRequest writes a new request.
func (s *Server) noteRequest(c *connRequest) {
	s.opt.Log.Note(connlog.Entry{Provider: c.auth.p.ID, Kind: connlog.KindRequest, Outcome: connlog.OutcomeWaiting, Ref: c.id,
		Client: c.auth.client.Name, Host: hostOf(c.auth.redirectURI), Words: outcomeWords(c, connlog.OutcomeWaiting), At: c.created})
}

// settle writes how requests ended. Never under s.mu.
func (s *Server) settle(ended []*connRequest, outcome string) {
	for _, c := range ended {
		s.opt.Log.Settle(c.auth.p.ID, c.id, outcome, outcomeWords(c, outcome))
	}
}

// connectedWords say a connection was made.
func connectedWords(g Grant) string {
	if g.RedirectHost == "" {
		return g.ClientName + " connected."
	}
	return g.ClientName + " connected, back to " + g.RedirectHost + "."
}

// revokedWords say who revoked a connection, and why.
func revokedWords(g Grant, by string) string {
	whose := g.ClientName + "'s connection"
	if g.RedirectHost != "" {
		whose += " (back to " + g.RedirectHost + ")"
	}
	switch by {
	case ByTurnOff:
		return fmt.Sprintf("%s was revoked when %s was turned off.", whose, platformName(g.Provider))
	case ByCodeReuse:
		return "Semper revoked " + whose + ": its code was used twice, so someone else may have it. Connect again."
	case ByRefreshReuse:
		return "Semper revoked " + whose + ": a refresh token was used twice, so someone else may have it. Connect again."
	}
	return "You revoked " + whose + "."
}

// Why says why a token was refused on platform p's path, in the log's
// terms: one of connlog's Why values, and for a token of another platform,
// that platform. It reads only hashes.
func (s *Server) Why(ctx context.Context, token string, p provider.ID) (string, provider.ID) {
	if token == "" {
		return connlog.WhyNoToken, ""
	}
	t, ok, err := s.opt.Store.Token(ctx, Hash(token))
	if err != nil {
		return connlog.WhyNotSaved, ""
	}
	if !ok || t.Kind != KindAccess {
		// Revoking a connection drops its tokens, and expired ones are
		// pruned: Semper cannot tell those from a token it never made.
		return connlog.WhyUnknownToken, ""
	}
	g, ok, err := s.opt.Store.Grant(ctx, t.GrantID)
	switch {
	case err != nil:
		return connlog.WhyNotSaved, ""
	case !ok:
		return connlog.WhyUnknownToken, ""
	case !g.Live():
		return connlog.WhyRevoked, ""
	case g.Provider != p:
		return connlog.WhyOtherPlatform, g.Provider
	case !s.opt.Now().Before(t.ExpiresAt):
		return connlog.WhyExpiredToken, ""
	}
	return "", ""
}

// LastUsed is when any connection of platform p, revoked ones too, last
// reached Semper: zero when none ever did. Uses are noted at most once a
// minute.
func (s *Server) LastUsed(ctx context.Context, p provider.ID) (time.Time, error) {
	return s.opt.Store.LastUsed(ctx, p)
}

// NoteNextUse makes the next call of every connection noted as a use at
// once, not up to a minute later: after Semper's address changed, the first
// call on the new address is the evidence that the platform has it
// (DECISIONS 301).
func (s *Server) NoteNextUse() {
	s.mu.Lock()
	clear(s.touched)
	s.mu.Unlock()
}
