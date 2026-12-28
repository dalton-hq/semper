package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	semperbot "github.com/dalton-hq/semper/internal/provider/semperbot/normalize"
)

const ownBot = "bot-1"

// own feeds entries of one of Semper's own bots, a minute apart.
func (s *sim) own(from time.Time, entries ...semperbot.Entry) {
	s.t.Helper()
	for i, e := range entries {
		at := from.Add(time.Duration(i) * time.Minute)
		e.AtMS = at.UnixMilli()
		if e.Chat.ID == "" {
			e.Chat = semperbot.Chat{ID: "c1", Title: "What is open?"}
		}
		raw, err := json.Marshal(e)
		if err != nil {
			s.t.Fatal(err)
		}
		sum := sha256.Sum256(raw)
		s.feed(Input{At: at, Kind: InputRaw, Provider: "semper", BotID: ownBot, Entry: &RawInput{EntryID: e.ID, ContentHash: hex.EncodeToString(sum[:]), JSON: raw}})
	}
}

// TestAnOwnBotsLastWordsAreItsReport: Semper runs the bot, so its run did not
// "end without a report", and nothing about it is inferred.
func TestAnOwnBotsLastWordsAreItsReport(t *testing.T) {
	s := newSim(t)
	s.own(t0,
		semperbot.Entry{ID: "s1:1", Kind: semperbot.KindMessage, From: semperbot.FromPerson, Text: "What is open?"},
		semperbot.Entry{ID: "s1:2", Kind: semperbot.KindMessage, From: semperbot.FromBot, Text: "Reading what is open."},
		semperbot.Entry{ID: "s1:3", Kind: semperbot.KindMessage, From: semperbot.FromBot, Text: "Two are open.\nSee https://example.com/2.", End: semperbot.EndDone})
	runs := s.runs()
	if len(runs) != 1 || runs[0].State != RunSucceeded || runs[0].Source != "receipt" || runs[0].Summary != "Two are open." || runs[0].ClosedAt == nil {
		t.Fatalf("runs = %+v, want one that reported", runs)
	}
	if len(s.m.artifacts) != 1 {
		t.Errorf("artifacts = %+v, want the link in its report", s.m.artifacts)
	}
}

// TestAnOwnBotThatWasStoppedReportedNothing: you stopped it, so it says so.
func TestAnOwnBotThatWasStoppedReportedNothing(t *testing.T) {
	s := newSim(t)
	s.own(t0,
		semperbot.Entry{ID: "s1:1", Kind: semperbot.KindMessage, From: semperbot.FromPerson, Text: "What is open?"},
		semperbot.Entry{ID: "s1:2", Kind: semperbot.KindMessage, From: semperbot.FromBot, Text: "Reading what is open."},
		semperbot.Entry{ID: "s1:3", Kind: semperbot.KindNote, Text: "You stopped this run.", End: semperbot.EndStopped})
	if runs := s.runs(); len(runs) != 1 || runs[0].State != RunSettled || runs[0].Source == "receipt" {
		t.Errorf("runs = %+v, want one that just ended", runs)
	}
}

// TestAnOwnBotThatWorksAgainClearsItsFailure: the next report takes the item off.
func TestAnOwnBotThatWorksAgainClearsItsFailure(t *testing.T) {
	s := newSim(t)
	s.own(t0,
		semperbot.Entry{ID: "s1:1", Kind: semperbot.KindMessage, From: semperbot.FromPerson, Text: "What is open?"},
		semperbot.Entry{ID: "s1:2", Kind: semperbot.KindNote, Text: "Anthropic refused the API key.", End: semperbot.EndFailed, Why: "Anthropic refused the API key."})
	if in := s.failing(IntOpen); len(in) != 1 {
		t.Fatalf("items = %+v, want one failure", in)
	}
	s.own(t0.Add(time.Hour),
		semperbot.Entry{ID: "s2:1", Kind: semperbot.KindMessage, From: semperbot.FromPerson, Text: "And now?"},
		semperbot.Entry{ID: "s2:2", Kind: semperbot.KindMessage, From: semperbot.FromBot, Text: "Two are open.", End: semperbot.EndDone})
	if in := s.failing(IntOpen); len(in) != 0 {
		t.Errorf("items = %+v, want none", in)
	}
}
