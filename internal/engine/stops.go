package engine

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// Stops (DECISIONS 180, 181). A provider that refused Semper itself, and the
// remote switch in Semper's latest release, are provider inputs; the person
// turning a refused kind of call back on is a command. The projection
// provider_stops keeps what is in force, and a replay rebuilds it from the
// inputs. The daemon reads it on start and after each change, and tells the
// adapter what is off.

// CommandAllowAgain turns a refused kind of call back on, after the person
// read why it stopped. Only the same route is tried again.
const CommandAllowAgain = "allow_again"

// Event types.
const (
	EvProviderStopped = "provider.stopped" // a stop came, or the remote one changed its reason
	EvProviderResumed = "provider.resumed" // a stop went: the event's row has Lifted set
)

// StopScopeAll is the scope of a stop of every call: a refused read, or the
// remote switch.
const StopScopeAll = "all"

// StopInput is a stop that started, or a remote stop the latest release
// lifted.
type StopInput struct {
	provider.Stop
	Lifted bool `json:"lifted,omitempty"` // remote only: the latest release no longer says so
}

// AllowAgainCommand names the refused stop the person turned back on.
type AllowAgainCommand struct {
	Scope string `json:"scope"` // "all", or the kind of call: sends, answers...
}

// StopRow is one stop in force: a row of provider_stops.
type StopRow struct {
	Provider provider.ID `json:"provider"`
	Cause    string      `json:"cause"` // provider.StopRefused or provider.StopRemote
	Scope    string      `json:"scope"` // StopScopeAll, or the kind of call
	Method   string      `json:"method,omitempty"`
	What     string      `json:"what,omitempty"`
	Status   int         `json:"status,omitempty"`
	Message  string      `json:"message,omitempty"`
	Since    time.Time   `json:"since"`
	InputSeq int64       `json:"input_seq"`
	// Lifted, in a provider.resumed event, says the row is gone.
	Lifted bool `json:"lifted,omitempty"`
}

// AsStop is the row as the adapter takes it.
func (s StopRow) AsStop() provider.Stop {
	return provider.Stop{Cause: s.Cause, All: s.Scope == StopScopeAll, Method: s.Method, What: s.What, Status: s.Status, Message: s.Message}
}

func stopScope(s provider.Stop) string {
	switch {
	case s.All:
		return StopScopeAll
	case s.What != "":
		return s.What
	}
	return s.Method
}

func stopKey(p provider.ID, cause, scope string) string {
	return string(p) + "\x00" + cause + "\x00" + scope
}

// stop handles a stop input. The first refusal of a kind of call is the
// one kept; a remote stop takes the latest release's reason.
func (r *reducer) stop() {
	in, p := r.in.Stop, r.in.Provider
	if in.Lifted {
		for _, row := range r.m.Stops(p) {
			if row.Cause == in.Cause {
				row.Lifted = true
				r.emit(Event{Type: EvProviderResumed, Stop: &row, Reason: "lifted"})
			}
		}
		return
	}
	if in.Cause != provider.StopRefused && in.Cause != provider.StopRemote {
		return
	}
	scope := stopScope(in.Stop)
	if scope == "" {
		return
	}
	cur, on := r.m.Stop(p, in.Cause, scope)
	if on && (in.Cause == provider.StopRefused || cur.Message == in.Message) {
		return
	}
	row := StopRow{Provider: p, Cause: in.Cause, Scope: scope, Method: in.Method, What: in.What, Status: in.Status,
		Message: in.Message, Since: r.in.At, InputSeq: r.in.Seq}
	if on {
		row.Since = cur.Since // the same stop, in the newest release's words
	}
	r.emit(Event{Type: EvProviderStopped, Stop: &row})
}

// allowAgain turns a refused stop back on. The remote switch is not the
// person's to turn back on: only a release lifts it.
func (r *reducer) allowAgain(c *CommandInput) {
	if c.AllowAgain == nil {
		return
	}
	row, on := r.m.Stop(r.in.Provider, provider.StopRefused, c.AllowAgain.Scope)
	if !on {
		return
	}
	row.Lifted = true
	r.emit(Event{Type: EvProviderResumed, Stop: &row, Reason: "allowed again"})
}

// RecordStop records a stop, or a remote stop lifted, and reports whether
// it changed anything. A stop already in force records nothing.
func (w *Writer) RecordStop(ctx context.Context, p provider.ID, s StopInput) (bool, error) {
	var changed bool
	err := w.submit(ctx, job{fn: func(tx Tx, at time.Time, evs *[]Event) error {
		in := Input{At: at, Kind: InputProvider, Provider: p, Stop: &s}
		if len(Reduce(tx, in)) == 0 {
			return tx.Err()
		}
		changed = true
		if err := record(tx, in, evs); err != nil {
			return fmt.Errorf("record a stop: %w", err)
		}
		return tx.Err()
	}})
	return changed, err
}

// RecordAllowAgain records the person turning a refused kind of call back
// on, and reports whether it was off.
func (w *Writer) RecordAllowAgain(ctx context.Context, p provider.ID, scope string) (bool, error) {
	c := CommandInput{Kind: CommandAllowAgain, AllowAgain: &AllowAgainCommand{Scope: scope}}
	var changed bool
	err := w.submit(ctx, job{fn: func(tx Tx, at time.Time, evs *[]Event) error {
		if _, on := tx.Stop(p, provider.StopRefused, scope); !on {
			return tx.Err()
		}
		changed = true
		if err := record(tx, Input{At: at, Kind: InputCommand, Provider: p, Command: &c}, evs); err != nil {
			return fmt.Errorf("record %s: %w", c.Kind, err)
		}
		return tx.Err()
	}})
	return changed, err
}

// ---- Model ----

func (m *Model) Stop(p provider.ID, cause, scope string) (StopRow, bool) {
	k := stopKey(p, cause, scope)
	if m.goneStops[k] {
		return StopRow{}, false
	}
	if s, ok := m.stops[k]; ok {
		return s, true
	}
	if m.base != nil {
		return m.base.Stop(p, cause, scope)
	}
	return StopRow{}, false
}

// Stops lists a provider's stops in force, by cause and scope.
func (m *Model) Stops(p provider.ID) []StopRow {
	byKey := map[string]StopRow{}
	if m.base != nil {
		for _, s := range m.base.Stops(p) {
			byKey[stopKey(s.Provider, s.Cause, s.Scope)] = s
		}
	}
	for k, s := range m.stops {
		if s.Provider == p {
			byKey[k] = s
		}
	}
	out := make([]StopRow, 0, len(byKey))
	for _, k := range sortedKeys(byKey) {
		if !m.goneStops[k] {
			out = append(out, byKey[k])
		}
	}
	return out
}

func (m *Model) applyStop(s StopRow) {
	k := stopKey(s.Provider, s.Cause, s.Scope)
	if s.Lifted {
		delete(m.stops, k)
		m.goneStops[k] = true
		return
	}
	delete(m.goneStops, k)
	m.stops[k] = s
}

// ---- SQLite (migration 0019) ----

const stopCols = `provider, cause, scope, method, what, status, message, since, input_seq`

func scanStop(sc interface{ Scan(...any) error }) (StopRow, error) {
	var s StopRow
	var since int64
	if err := sc.Scan(&s.Provider, &s.Cause, &s.Scope, &s.Method, &s.What, &s.Status, &s.Message, &since, &s.InputSeq); err != nil {
		return StopRow{}, err
	}
	s.Since = fromMs(since)
	return s, nil
}

func (t *sqlTx) Stop(p provider.ID, cause, scope string) (StopRow, bool) {
	s, err := scanStop(t.tx.QueryRowContext(t.ctx, `SELECT `+stopCols+` FROM provider_stops WHERE provider = ? AND cause = ? AND scope = ?`, p, cause, scope))
	return s, t.found(err)
}

func (t *sqlTx) Stops(p provider.ID) []StopRow {
	out, err := queryAll(t.ctx, t.tx, `SELECT `+stopCols+` FROM provider_stops WHERE provider = ? ORDER BY cause, scope`, scanStop, p)
	t.fail(err)
	return out
}

func (t *sqlTx) applyStop(s *StopRow) error {
	if s.Lifted {
		_, err := t.tx.ExecContext(t.ctx, `DELETE FROM provider_stops WHERE provider = ? AND cause = ? AND scope = ?`, s.Provider, s.Cause, s.Scope)
		return err
	}
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO provider_stops (`+stopCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (provider, cause, scope) DO UPDATE SET method = excluded.method, what = excluded.what, status = excluded.status,
		message = excluded.message, since = excluded.since, input_seq = excluded.input_seq`,
		s.Provider, s.Cause, s.Scope, s.Method, s.What, s.Status, s.Message, ms(s.Since), s.InputSeq)
	return err
}

func loadStops(ctx context.Context, q Queryer, m *Model) error {
	stops, err := queryAll(ctx, q, `SELECT `+stopCols+` FROM provider_stops`, scanStop)
	if err != nil {
		return fmt.Errorf("provider_stops: %w", err)
	}
	for i := range stops {
		m.Apply(Event{Stop: &stops[i]})
	}
	return nil
}

// ProviderStops returns a provider's stops in force, by cause and scope.
func ProviderStops(ctx context.Context, q Queryer, p provider.ID) ([]StopRow, error) {
	out, err := queryAll(ctx, q, `SELECT `+stopCols+` FROM provider_stops WHERE provider = ? ORDER BY cause, scope`, scanStop, p)
	if err != nil {
		return nil, fmt.Errorf("provider_stops: %w", err)
	}
	return out, nil
}

// AllStops returns every stop in force, by provider, cause and scope.
func AllStops(ctx context.Context, q Queryer) ([]StopRow, error) {
	out, err := queryAll(ctx, q, `SELECT `+stopCols+` FROM provider_stops ORDER BY provider, cause, scope`, scanStop)
	if err != nil {
		return nil, fmt.Errorf("provider_stops: %w", err)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Provider < out[j].Provider })
	return out, nil
}
