package engine

import (
	"testing"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// TestUnknownProviderIsKeptAsOther: entries from a provider this Semper has no
// normalizer for are recorded as "other" and never open a run (CLAUDE.md:
// unknown provider data is kept raw, never dropped).
func TestUnknownProviderIsKeptAsOther(t *testing.T) {
	s := newSim(t)
	in := Input{At: t0, Kind: InputRaw, Provider: "someday", BotID: bot,
		Entry: &RawInput{EntryID: "e1", ContentHash: "h1", JSON: []byte(`{"id":"e1","text":"hello"}`)}}
	s.feed(in)
	msg, ok := s.m.Message("someday", bot, "e1")
	if !ok || msg.Role != fact.RoleOther || msg.RunID != "" {
		t.Fatalf("message = %+v (found %v), want an other message outside any run", msg, ok)
	}
	if _, open := s.m.OpenRun("someday", bot); open {
		t.Error("an unknown entry opened a run")
	}
}

func TestNormalizerFor(t *testing.T) {
	for _, p := range []provider.ID{RetiredGrokBot, "claude", "claude-routines", "hermes", "grokbot-official", "claude-duet"} {
		if normalizerFor(p).Version < 1 {
			t.Errorf("%s entries need their own normalizer", p)
		}
	}
	if normalizerFor("someday").Version != fact.Unknown.Version {
		t.Error("an unknown provider gets the unknown normalizer")
	}
}

// TestNormalizerVersionGrowsWithEveryNormalizer: the stored version is the
// sum of every normalizer's version and the reducer's own. Each only grows,
// so the sum grows whenever one changes, and a rebuild follows (ARCHITECTURE 6.5).
func TestNormalizerVersionGrowsWithEveryNormalizer(t *testing.T) {
	sum := RulesVersion
	for _, n := range normalizers {
		sum += n.Version
	}
	if NormalizerVersion != sum {
		t.Errorf("NormalizerVersion = %d, want the sum %d", NormalizerVersion, sum)
	}
	// A database an older Semper wrote must not look newer than this one:
	// the retired provider's entries count with a version above the last one
	// its own normalizer had, 11.
	if retired.Version <= 11 {
		t.Errorf("the retired normalizer's version is %d: an older database would not be rebuilt", retired.Version)
	}
}

// TestProviderDownNamesTheProvider: a provider_down card says which provider
// and what to do, in that provider's words. Only a lost sign-in raises one:
// a provider that is not answering needs nothing from the person, so it shows
// in the sidebar's footer and in Settings, not in the Inbox (DECISIONS 132).
func TestProviderDownNamesTheProvider(t *testing.T) {
	for _, tt := range []struct {
		p                 provider.ID
		health, wantTitle string
	}{
		{"grokbot-official", "degraded", ""},
		{"grokbot-official", "auth_expired", "Grok Bot's agents cannot reach Semper. Look at official mode in Settings."},
		{"hermes", "degraded", ""},
		{"hermes", "auth_expired", "Hermes refused Semper's key. Connect Hermes again in Settings."},
		{"claude", "degraded", ""},
		{"claude", "auth_expired", "Claude refused Semper's API key. Connect Claude again in Settings."},
		{"claude-routines", "degraded", ""},
	} {
		s := newSim(t)
		s.feed(Input{At: t0, Kind: InputProvider, Provider: tt.p, Health: &HealthInput{Health: tt.health, Reason: "x"}})
		down := s.interrupts(KindProviderDown)
		if tt.wantTitle == "" {
			if len(down) != 0 {
				t.Errorf("%s %s raised %+v, want nothing in the Inbox", tt.p, tt.health, down)
			}
			if p, _ := s.m.Provider(tt.p); p.Health != tt.health {
				t.Errorf("%s %s: provider health = %q, the footer would not show it", tt.p, tt.health, p.Health)
			}
			continue
		}
		if len(down) != 1 || down[0].Title != tt.wantTitle {
			t.Errorf("%s %s: %+v, want %q", tt.p, tt.health, down, tt.wantTitle)
		}
	}
}
