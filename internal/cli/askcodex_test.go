package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/askmodel/askmock"
	"github.com/dalton-hq/semper/internal/codexapp"
	"github.com/dalton-hq/semper/internal/codexapp/codexmock"
	"github.com/dalton-hq/semper/internal/config"
)

// codexDeps is a Semper with a stand-in for the Codex on this computer. No
// test starts a real one: without Deps.Codex there is none.
func codexDeps(t *testing.T, s *codexmock.Server) (Deps, string) {
	t.Helper()
	keyring.MockInit()
	home := shortHome(t)
	d := Deps{UserHome: "/nonexistent", Getenv: func(k string) string { return map[string]string{"SEMPER_HOME": home}[k] }}
	if s != nil {
		d.Codex = func(dir string) codexapp.Launch {
			if dir != filepath.Join(home, "codex") {
				t.Errorf("Codex stands in %s", dir)
			}
			return s.Launch
		}
	}
	return d, home
}

func TestCodexIsPickedWithNothingToType(t *testing.T) {
	s := codexmock.New(codexmock.Options{Account: codexmock.ChatGPT})
	d, home := codexDeps(t, s)
	a, ctx := newAskModels(d), t.Context()

	// Found by itself: it is asked only if it is signed in.
	found, err := a.Installed(ctx)
	if err != nil || len(found) != 1 || found[0].State != codexapp.Ready || found[0].Where != askmodel.Codex || len(found[0].Models) != 0 || !strings.Contains(found[0].Line, "ChatGPT plan") {
		t.Fatalf("found %+v, %v", found, err)
	}
	if n := len(s.Seen("model/list", "thread/start", "turn/start")); n != 0 {
		t.Fatalf("looking for it asked %d things more", n)
	}
	if a.Setup().On() {
		t.Fatal("finding it turned it on")
	}

	// One click, and an Anthropic key that was set is forgotten.
	if err := keyring.Set(keychainOf(home), config.AskKeyItem, askmock.Key); err != nil {
		t.Fatal(err)
	}
	if err := a.Set(ctx, askmodel.Setup{Where: askmodel.Codex}, ""); err != nil {
		t.Fatal(err)
	}
	want := askmodel.Setup{Where: askmodel.Codex, Model: "stand-in-1", Effort: "medium"}
	if got, keySet := a.Current(); got != want || keySet {
		t.Fatalf("now %+v", got)
	}
	if _, err := keyring.Get(keychainOf(home), config.AskKeyItem); !errors.Is(err, keyring.ErrNotFound) {
		t.Errorf("the Anthropic key stayed: %v", err)
	}
	if n := len(s.Seen("turn/start", "thread/inject_items")); n != 0 {
		t.Fatalf("the check said something to the model, %d times", n)
	}
	raw, _ := os.ReadFile(config.File(home))
	if strings.Contains(string(raw), codexmock.Address) || strings.Contains(string(raw), "plus") {
		t.Errorf("config.toml has something of the account: %s", raw)
	}

	// Now its models are there to pick from. One that sees nothing says so.
	if found, _ = a.Installed(ctx); len(found[0].Models) != 2 || !found[0].Models[0].First {
		t.Fatalf("the models are %+v", found[0].Models)
	}
	if err := a.Set(ctx, askmodel.Setup{Where: askmodel.Codex, Model: "stand-in-1-mini"}, ""); err != nil {
		t.Fatal(err)
	}
	b, err := a.OpenBot(ctx, askmodel.ModelOpus)
	if err != nil || b.Where() != askmodel.Codex || b.Name() != "stand-in-1-mini" || b.Sight(ctx) != askmodel.Blind {
		t.Fatalf("a bot thinks with %+v, %v", b, err)
	}
	if m, err := a.Open(ctx); err != nil || m.Where() != askmodel.Codex {
		t.Fatalf("Ask Semper opens %+v, %v", m, err)
	}
	if err := a.Set(ctx, askmodel.Setup{Where: askmodel.Codex, Model: "gone"}, ""); askmodel.KindOf(err) != askmodel.FailModel {
		t.Fatalf("a model it does not have = %v", err)
	}
	if got, _ := a.Current(); got.Model != "stand-in-1-mini" {
		t.Fatalf("a refused change was kept: %+v", got)
	}
	if s.Running() != 0 {
		t.Errorf("%d still run", s.Running())
	}
}

func TestWhyCodexCannotBePicked(t *testing.T) {
	for name, tc := range map[string]struct {
		s     *codexmock.Server
		state codexapp.State
		line  string
		kind  string
	}{
		"not installed": {nil, codexapp.Missing, "Semper does not find Codex on this computer. Install it and sign in, then look again.", askmodel.FailMissing},
		"signed out":    {codexmock.New(codexmock.Options{}), codexapp.SignedOut, "Codex is signed out on this computer. Run codex login in a terminal, then look again.", askmodel.FailSignedOut},
		"far too old":   {codexmock.New(codexmock.Options{Account: codexmock.ChatGPT, Ancient: true}), codexapp.Old, "The Codex on this computer is too old for Semper. Run codex update in a terminal, then look again.", askmodel.FailOld},
		"other models":  {codexmock.New(codexmock.Options{Account: codexmock.Bedrock}), codexapp.Other, "The Codex on this computer is set up to use another company's models, which Semper does not use.", askmodel.FailOther},
	} {
		t.Run(name, func(t *testing.T) {
			d, _ := codexDeps(t, tc.s)
			a := newAskModels(d)
			found, err := a.Installed(t.Context())
			if err != nil || found[0].State != tc.state || !strings.HasPrefix(found[0].Line, tc.line) {
				t.Errorf("found %+v, %v", found, err)
			}
			if err := a.Set(t.Context(), askmodel.Setup{Where: askmodel.Codex}, ""); askmodel.KindOf(err) != tc.kind || a.Setup().On() {
				t.Errorf("set = %v", err)
			}
		})
	}
	// Signed in, and too old to keep its own tools out: known at the click.
	d, _ := codexDeps(t, codexmock.New(codexmock.Options{Account: codexmock.APIKey, Old: true}))
	a := newAskModels(d)
	if found, _ := a.Installed(t.Context()); found[0].State != codexapp.Ready || !strings.Contains(found[0].Line, "API key") {
		t.Errorf("found %+v", found)
	}
	if err := a.Set(t.Context(), askmodel.Setup{Where: askmodel.Codex}, ""); askmodel.KindOf(err) != askmodel.FailOld || a.Setup().On() {
		t.Errorf("set = %v", err)
	}
}

func TestTheDemosMadeUpCodex(t *testing.T) {
	for want, args := range map[string][]string{
		"works only with --provider mock":             {"--codex-fake"},
		"not both":                                    {"--provider", "mock", "--codex-fake", "--ask-model-fake"},
		"Use ready, signed-out, missing, old, limit.": {"--provider", "mock", "--codex-fake=gone"},
	} {
		r := newCLIRun()
		if err := Execute(t.Context(), append([]string{"serve"}, args...), r.deps(shortHome(t))); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, want %q", args, err, want)
		}
	}
	home := shortHome(t)
	serveMock(t, home, "--codex-fake")
	// Nothing is on until the person turns it on.
	if out, err := runAsk(t, home, "tell me a joke"); err != nil || strings.Contains(out, "Codex") {
		t.Errorf("before it is turned on: %q, %v", out, err)
	}
}
