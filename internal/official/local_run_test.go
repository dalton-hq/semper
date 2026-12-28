package official

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/kept"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
)

// The door a script's runs come through, live and from the folder (DECISIONS 384).

func localDoor(t *testing.T, h *harness, first func(context.Context)) *Local {
	t.Helper()
	bell := connector.NewBell(func() {})
	a, err := connector.New(connector.Local, nil, connector.Options{Bell: bell})
	if err != nil {
		t.Fatal(err)
	}
	return NewLocal(Options{Recorder: h.w, Roster: func(provider.ID) Roster { return a }, Chats: storeChats{h.store}, Now: h.now, Logger: h.srv.opt.Logger,
		OnNewAgent: func(_ provider.ID, agent string) { h.mu.Lock(); h.newOnes = append(h.newOnes, agent); h.mu.Unlock() }}, LocalOptions{Bell: bell, First: first})
}

// say posts what a program says of a run, as semper bot run does.
func say(t *testing.T, l *Local, body any) (status int, words string) {
	t.Helper()
	b, ok := body.([]byte)
	if !ok {
		var err error
		if b, err = json.Marshal(body); err != nil {
			t.Fatal(err)
		}
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, LocalPath+"run", bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	l.Handler().ServeHTTP(w, r)
	out, _ := io.ReadAll(w.Result().Body)
	return w.Code, strings.TrimSpace(string(out))
}

func (h *harness) runsOf(bot string) (runs []engine.RunRow) {
	seen := map[string]bool{}
	for _, e := range h.store.Events() {
		if e.Run != nil && e.Run.BotID == bot && !seen[e.Run.ID] {
			seen[e.Run.ID] = true
			r, _ := h.store.Model().Run(e.Run.ID)
			runs = append(runs, r)
		}
	}
	return runs
}

func TestARunIsSaidInOneCall(t *testing.T) {
	h := newHarness(t, Limits{})
	order := []string{}
	l := localDoor(t, h, func(context.Context) { order = append(order, "first") })
	h.tick(10 * time.Hour)
	run := kept.Report{V: 1, Run: "nightone01", Bot: "Backup", Job: "Nightly", StartedMS: t0.UnixMilli()}
	code, words := say(t, l, run)
	var begun Began
	if err := json.Unmarshal([]byte(words), &begun); err != nil || code != 200 || begun.Chat == "" || len(order) != 1 {
		t.Fatalf("%d, %q, %v", code, words, order)
	}
	end := run
	end.ID, end.Chat, end.AtMS, end.Status, end.Summary = run.Run, begun.Chat, t0.Add(time.Hour).UnixMilli(), "done", "412 files"
	for range 2 { // the same words twice are one report
		if code, words := say(t, l, end); code != 200 || !strings.Contains(words, begun.Chat) {
			t.Fatalf("%d, %q", code, words)
		}
	}
	runs := h.runsOf("backup")
	if len(runs) != 1 || runs[0].State != engine.RunSucceeded || !runs[0].OpenedAt.Equal(t0) || !runs[0].ClosedAt.Equal(t0.Add(time.Hour)) || runs[0].MessageCount != 2 {
		t.Errorf("runs = %+v", runs)
	}
	if len(h.newOnes) != 1 || h.newOnes[0] != "backup" {
		t.Errorf("new bots: %q", h.newOnes)
	}
}

// A clock can be ahead, or go back in the middle of a run: no time lies in the
// future, and no run ends before it began.
func TestARunsTimesMakeSense(t *testing.T) {
	now := t0.Add(10 * time.Hour)
	for name, c := range map[string]struct{ started, at, wantStart, wantEnd time.Time }{
		"as it was":          {t0, t0.Add(time.Hour), t0, t0.Add(time.Hour)},
		"a clock ahead":      {now.Add(time.Hour), now.Add(2 * time.Hour), now, now},
		"ended before began": {t0.Add(time.Hour), t0, t0, t0},
		"no times":           {time.UnixMilli(0), time.UnixMilli(0), now, now},
	} {
		h := newHarness(t, Limits{})
		h.tick(10 * time.Hour)
		if code, words := say(t, localDoor(t, h, nil), kept.Report{V: 1, ID: "nightone01", Run: "nightone01", Bot: "backup", Job: "Nightly", StartedMS: c.started.UnixMilli(), AtMS: c.at.UnixMilli(), Status: "done", Summary: "ok"}); code != 200 {
			t.Fatalf("%s: %d, %q", name, code, words)
		}
		if runs := h.runsOf("backup"); len(runs) != 1 || !runs[0].OpenedAt.Equal(c.wantStart) || !runs[0].ClosedAt.Equal(c.wantEnd) {
			t.Errorf("%s: %+v", name, runs)
		}
	}
}

// A chat Semper does not know, such as one of a history that is gone, is no
// reason to lose the run: its job has a chat.
func TestARunOfAChatThatIsGone(t *testing.T) {
	h := newHarness(t, Limits{})
	l := localDoor(t, h, nil)
	first := kept.Report{V: 1, ID: "nightone01", Run: "nightone01", Bot: "backup", Job: "Nightly", Status: "done", Summary: "one"}
	second := kept.Report{V: 1, ID: "nighttwo02", Run: "nighttwo02", Bot: "backup", Job: "Nightly", Chat: "zzzzzz", Status: "done", Summary: "two"}
	_, a := say(t, l, first)
	h.tick(time.Minute)
	_, b := say(t, l, second)
	if a != b || !strings.Contains(a, `"chat"`) || len(h.runsOf("backup")) != 2 {
		t.Errorf("%q and %q, runs %+v", a, b, h.runsOf("backup"))
	}
}

func TestWhatIsNoRunIsRefusedInWords(t *testing.T) {
	h := newHarness(t, Limits{})
	l := localDoor(t, h, nil)
	good := kept.Report{V: 1, ID: "nightone01", Run: "nightone01", Bot: "backup", Job: "Nightly", Status: "done", Summary: "ok"}
	with := func(f func(*kept.Report)) kept.Report { r := good; f(&r); return r }
	for want, body := range map[string]any{
		"could not read":     []byte("{"),
		"needs the id":       with(func(r *kept.Report) { r.ID = "" }),
		"one of done":        with(func(r *kept.Report) { r.Status = "great" }),
		"summary is empty":   with(func(r *kept.Report) { r.Summary = " " }),
		"http or https":      with(func(r *kept.Report) { r.Links = []string{"ftp://example.com"} }),
		"deadline must be":   with(func(r *kept.Report) { r.Deadline = "No Id" }),
		"details is longer":  with(func(r *kept.Report) { r.Details = strings.Repeat("x", 6001) }),
		"could not read thi": []byte(`{"details":"` + strings.Repeat("x", kept.MaxReport) + `"}`),
	} {
		if code, words := say(t, l, body); code/100 != 4 || !strings.Contains(words, want) || Passing(words) {
			t.Errorf("%d, %q, want %q", code, words, want)
		}
	}
	if code, words := say(t, l, with(func(r *kept.Report) { r.Bot = "Two Words" })); code != http.StatusUnprocessableEntity {
		t.Errorf("%d, %q", code, words)
	}
	if len(h.runsOf("backup")) != 0 {
		t.Error("a refused run was saved")
	}
}

// What Semper cannot save now is not refused for good: the program keeps it.
func TestARunThatCannotBeSavedNowWaits(t *testing.T) {
	h := newHarness(t, Limits{})
	l := localDoor(t, h, nil)
	run := kept.Report{V: 1, ID: "nightone01", Run: "nightone01", Bot: "backup", Job: "Nightly", Chat: "zzzzzz", Status: "done", Summary: "ok"}
	h.store.FailNextCommit()
	if code, words := say(t, l, run); code != http.StatusServiceUnavailable || !Passing(words) {
		t.Errorf("a full disk: %d, %q", code, words)
	}
	l.s.opt.Chats = brokenChats{}
	if code, words := say(t, l, run); code != http.StatusServiceUnavailable || !Passing(words) {
		t.Errorf("a database that is busy: %d, %q", code, words)
	}
}
