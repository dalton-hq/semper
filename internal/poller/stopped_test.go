package poller

import (
	"errors"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// The stop rule (DECISIONS 180): a provider that refused Semper, or that
// Semper was told to stop calling, answers every read with ErrStopped before
// anything leaves. The poller stops reading at once, without a backoff loop
// and without a health input of its own: the stop is its own input, and the
// app shows it. It reads again only after Retry, which the daemon also calls
// when the stops change.

func TestAStoppedProviderIsNotAskedAgainUntilRetry(t *testing.T) {
	w := newWorld("b1")
	w.runFor(time.Minute)
	reads := len(w.prov.rosters) + len(w.prov.fetches)
	healths := len(w.sink.health)

	w.prov.rosterErr = provider.Stopped("Hermes refused Semper's reads. Semper will not try another way.")
	w.prov.fetchErr["b1"] = w.prov.rosterErr
	w.runFor(15 * time.Second) // the next roster read meets the stop
	stoppedAt := len(w.prov.rosters) + len(w.prov.fetches)
	if stoppedAt != reads+1 {
		t.Fatalf("calls when the stop came = %d, want %d", stoppedAt, reads+1)
	}
	w.runFor(3 * time.Hour)
	if got := len(w.prov.rosters) + len(w.prov.fetches); got != stoppedAt {
		t.Errorf("%d calls after the stop, want none", got-stoppedAt)
	}
	if len(w.sink.health) != healths {
		t.Errorf("health inputs after the stop = %v: the stop is its own input", w.sink.health[healths:])
	}

	// Retry while still stopped: one call, refused locally, and no loop.
	w.p.Retry(w.now)
	w.runFor(time.Hour)
	if got := len(w.prov.rosters) + len(w.prov.fetches); got != stoppedAt+1 {
		t.Errorf("calls after a Retry while stopped = %d, want 1", got-stoppedAt)
	}

	// Turned back on: Retry reads again, on the usual cadence.
	w.prov.rosterErr, w.prov.fetchErr["b1"] = nil, nil
	w.p.Retry(w.now)
	w.runFor(time.Minute)
	if got := len(w.prov.rosters); got < stoppedAt-len(w.prov.fetches)+2 {
		t.Errorf("roster reads after turning it back on = %d", got)
	}
	if len(w.sink.health) != healths {
		t.Errorf("health inputs = %v, want none: the provider was answering before", w.sink.health[healths:])
	}
}

func TestStoppedIsRefusedAndStopped(t *testing.T) {
	err := error(provider.Stopped("Hermes refused Semper's sends. Semper will not try another way."))
	if !errorsIs(err, provider.ErrStopped) || !errorsIs(err, provider.ErrRefused) {
		t.Errorf("Stopped is ErrStopped %v, ErrRefused %v", errorsIs(err, provider.ErrStopped), errorsIs(err, provider.ErrRefused))
	}
	if err.Error() != "Hermes refused Semper's sends. Semper will not try another way." {
		t.Errorf("text = %q: one sentence for the person", err.Error())
	}
}

func errorsIs(err, target error) bool { return errors.Is(err, target) }
