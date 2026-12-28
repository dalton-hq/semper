package askmodel

import (
	"context"
	"time"
)

// Lookups are Ask Semper's read-only tools for a Semper bot whose person let
// it see what the other agents did (DECISIONS 341). They only read the
// projections, and never write, send or wake anyone.
type Lookups struct {
	tb *toolbox
	// names are the tools', to tell them from a bot's others.
	names map[string]bool
}

// LookupTools are the tools as the model sees them.
func LookupTools() []Tool { return toolDefs() }

// NewLookups answers those tools' calls. Refs (run3, msg7) are numbered from
// first on: a conversation that goes on after a restart gets new ones that
// mean nothing older.
func NewLookups(read Reader, loc *time.Location, first int) *Lookups {
	l := &Lookups{tb: &toolbox{read: read, loc: loc, refs: newRefs()}, names: map[string]bool{}}
	for _, k := range []string{refRun, refMsg, refAsk, refOutput, refDue, refAgent} {
		l.tb.refs.n[k] = first
	}
	for _, t := range toolDefs() {
		l.names[t.Name] = true
	}
	return l
}

// Has reports whether a tool is one of them.
func (l *Lookups) Has(name string) bool { return l.names[name] }

// Call answers one call, as of now. The roster is read again each time.
func (l *Lookups) Call(ctx context.Context, c Call, now time.Time) Result {
	l.tb.now, l.tb.bots, l.tb.byKey = now, nil, nil
	return l.tb.call(ctx, c)
}
