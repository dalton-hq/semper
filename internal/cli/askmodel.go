package cli

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/askmodel/askmock"
	"github.com/dalton-hq/semper/internal/bots"
	"github.com/dalton-hq/semper/internal/codexapp"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
	"github.com/dalton-hq/semper/internal/secrets"
)

// askModels keeps Ask Semper's model (DECISIONS 159): where it runs in
// config.toml, an Anthropic key in the OS keychain (service "semper", item
// ask-anthropic-api-key), registered for redaction. The daemon asks it for
// GetAskModel, SetAskModel and every AskSemperStream. The Codex on this
// computer brings its own sign-in, and Semper keeps nothing for it
// (DECISIONS 395).
type askModels struct {
	d    Deps
	home string
	kc   *secrets.Keychain

	mu  sync.Mutex
	key string // read from the keychain once, kept in memory only

	looking sync.Mutex // one look for Codex at a time: each starts it
}

var (
	_ api.AskModels = (*askModels)(nil)
	_ bots.Models   = (*askModels)(nil)
)

// setupCheckTime bounds the check a setup makes with its host.
const setupCheckTime = 20 * time.Second

func newAskModels(d Deps) *askModels {
	return &askModels{d: d, home: config.ResolveHome(d.Getenv, d.UserHome), kc: keychainFor(d)}
}

func (a *askModels) Unavailable() string { return "" }

// Current reads the setup from config.toml. A setup that no longer checks
// out is off. An Anthropic setup was saved with its key, so it says the key
// is set without reading the keychain; Open finds out if it was removed.
func (a *askModels) Current() (askmodel.Setup, bool) {
	cfg, err := config.Load(config.File(a.home))
	if err != nil {
		return askmodel.Setup{}, false
	}
	s, err := askmodel.Setup{Where: cfg.Ask.Where, Model: cfg.Ask.Model, BaseURL: cfg.Ask.BaseURL, Effort: cfg.Ask.Effort, Blind: cfg.Ask.Blind}.Check()
	if err != nil {
		return askmodel.Setup{}, false
	}
	return s, s.Where == askmodel.Anthropic
}

// model opens a model. turn bounds one turn; 0 is the default of a question.
func (a *askModels) model(s askmodel.Setup, key string, turn time.Duration) (askmodel.Model, error) {
	switch s.Where {
	case askmodel.Local:
		return askmodel.NewLocal(s, turn)
	case askmodel.Codex:
		return askmodel.NewCodex(a.codex(s)), nil
	}
	return askmodel.NewAnthropic(askmodel.AnthropicOptions{Key: key, Model: s.Model, BaseURL: a.d.AnthropicURL, Policy: a.d.AnthropicPolicy,
		Registry: a.d.Registry, Timeout: turn})
}

// codex is how to reach the Codex on this computer. It stands in a folder of
// Semper's own that stays empty, never in one of the person's.
func (a *askModels) codex(s askmodel.Setup) askmodel.CodexOptions {
	dir := filepath.Join(a.home, "codex")
	launch := codexapp.Launch(func() (codexapp.Pipe, error) { return nil, &codexapp.StateError{State: codexapp.Missing} })
	if a.d.Codex != nil {
		launch = a.d.Codex(dir)
	}
	return askmodel.CodexOptions{Launch: launch, Dir: dir, Version: version, Setup: s}
}

// storedKey is the key in the keychain, read once.
func (a *askModels) storedKey() (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.key != "" {
		return a.key, nil
	}
	k, err := a.kc.Get(config.AskKeyItem)
	if err != nil {
		return "", &askmodel.Error{Kind: askmodel.FailNoKey, Detail: "keychain", Err: err}
	}
	a.key = k
	return k, nil
}

func (a *askModels) Open(ctx context.Context) (askmodel.Model, error) {
	s, _ := a.Current()
	if !s.On() {
		return nil, errors.New("no model is set up")
	}
	key := ""
	if s.Where == askmodel.Anthropic {
		var err error
		if key, err = a.storedKey(); err != nil {
			return nil, err
		}
	}
	return a.model(s, key, 0)
}

// botTurnTime is how long a model may take over one turn of a Semper bot: a
// slow one on this computer writes a long answer in minutes, and Claude gets
// the chat's files first and can think for as long.
const botTurnTime = 10 * time.Minute

// Setup and OpenBot are where Semper's own bots think (DECISIONS 340): the
// same key, the same model on this computer, or the same Codex. A Claude bot
// names its own model.
func (a *askModels) Setup() askmodel.Setup {
	s, _ := a.Current()
	return s
}

func (a *askModels) OpenBot(_ context.Context, claude string) (askmodel.Resumer, error) {
	s := a.Setup()
	var m askmodel.Model
	switch s.Where {
	case askmodel.Anthropic:
		key, err := a.storedKey()
		if err != nil {
			return nil, err
		}
		s.Model = claude
		if m, err = a.model(s, key, botTurnTime); err != nil {
			return nil, err
		}
	case askmodel.Local, askmodel.Codex:
		var err error
		if m, err = a.model(s, "", botTurnTime); err != nil {
			return nil, err
		}
	default:
		return nil, &askmodel.Error{Kind: askmodel.FailNoKey, Detail: "no model is set up"}
	}
	r, ok := m.(askmodel.Resumer)
	if !ok {
		return nil, errors.New("this model cannot run a bot")
	}
	return r, nil
}

// Set checks the setup with its host before it keeps anything: Anthropic
// answers about the model with the key (no tokens spent), a local server
// lists its models, and Codex says that it is signed in and starts a
// conversation in which nothing is said. Off, and a move to another model,
// forget the key.
func (a *askModels) Set(ctx context.Context, s askmodel.Setup, key string) error {
	s, err := s.Check()
	if err != nil {
		return err
	}
	cfg, err := config.Load(config.File(a.home))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, setupCheckTime)
	defer cancel()
	switch s.Where {
	case askmodel.Anthropic:
		if key == "" {
			if key, err = a.storedKey(); err != nil {
				return err
			}
		}
		m, err := a.model(s, key, 0)
		if err != nil {
			return err
		}
		if err := askmodel.CheckKey(ctx, m); err != nil {
			return err
		}
		if err := a.kc.Set(config.AskKeyItem, key); err != nil {
			return err
		}
		a.mu.Lock()
		a.key = key
		a.mu.Unlock()
	case askmodel.Local:
		m, err := a.model(s, "", 0)
		if err != nil {
			return err
		}
		if err := askmodel.CheckLocal(ctx, m); err != nil {
			return err
		}
		a.forgetKey()
	case askmodel.Codex:
		if s, err = askmodel.CheckCodex(ctx, a.codex(s)); err != nil {
			return err
		}
		a.forgetKey()
	default:
		a.forgetKey()
	}
	cfg.Ask = config.Ask{Where: s.Where, Model: s.Model, BaseURL: s.BaseURL, Effort: s.Effort, Blind: s.Blind}
	return config.Save(config.File(a.home), cfg)
}

func (a *askModels) Find(ctx context.Context, extra string) ([]askmodel.LocalServer, error) {
	return askmodel.FindLocal(ctx, extra)
}

// Installed looks for the programs on this computer that Semper can think with.
// The models of one are asked for once the person chose it.
func (a *askModels) Installed(ctx context.Context) ([]askmodel.Installed, error) {
	a.looking.Lock()
	defer a.looking.Unlock()
	ctx, cancel := context.WithTimeout(ctx, setupCheckTime)
	defer cancel()
	s := a.Setup()
	codex, err := askmodel.FindCodex(ctx, a.codex(s), s.Where == askmodel.Codex)
	if err != nil {
		return nil, err
	}
	return []askmodel.Installed{codex}, nil
}

func (a *askModels) forgetKey() {
	a.mu.Lock()
	a.key = ""
	a.mu.Unlock()
	if err := a.kc.Delete(config.AskKeyItem); err != nil && !errors.Is(err, secrets.ErrNotFound) {
		a.d.logger().Warn("ask: could not remove the key from the keychain", "err", err)
	}
}

// demoAskModels is the demo's: no key, no model. Its Ask Semper keeps the
// rules' answers and says that a model answers here once set up.
type demoAskModels struct{}

const demoNoModel = "The demo has no model. In your own Semper, set one up in Settings, Ask Semper, and it answers here in words, from what Semper has read."

func (demoAskModels) Unavailable() string             { return demoNoModel }
func (demoAskModels) Current() (askmodel.Setup, bool) { return askmodel.Setup{}, false }

// errDemoNoModel is never shown: the API checks Unavailable first.
var errDemoNoModel = errors.New("the demo has no model")

func (demoAskModels) Open(context.Context) (askmodel.Model, error) { return nil, errDemoNoModel }

func (demoAskModels) Set(context.Context, askmodel.Setup, string) error { return errDemoNoModel }

func (demoAskModels) Find(context.Context, string) ([]askmodel.LocalServer, error) { return nil, nil }

func (demoAskModels) Installed(context.Context) ([]askmodel.Installed, error) { return nil, nil }

// fakeAskModels points Ask Semper at the fake Messages API (askmock) on
// loopback: `semper serve --provider mock --ask-model-fake`, to see the whole
// path with the demo's agents. No real model and no real key. The loopback
// exception is set here in code, for this fake only, as daemon.NewMock does.
type fakeAskModels struct {
	url string
	reg *secrets.Registry
}

func (fakeAskModels) Unavailable() string {
	return "Semper uses a fake model here (--ask-model-fake): its answers are made up from the demo's data, and nothing leaves this computer."
}

// Current says what the fake is: a model on this computer, at its address,
// so every line about where a question goes stays true.
func (f fakeAskModels) Current() (askmodel.Setup, bool) {
	return askmodel.Setup{Where: askmodel.Local, Model: askmock.FakeModel, BaseURL: f.url}, false
}

func (f fakeAskModels) Open(context.Context) (askmodel.Model, error) {
	return askmodel.NewAnthropic(askmodel.AnthropicOptions{Key: askmock.Key, Model: askmodel.ModelSonnet, BaseURL: f.url,
		Policy: claudeapi.Policy{AllowLoopback: true}, Registry: f.reg})
}

func (fakeAskModels) Find(context.Context, string) ([]askmodel.LocalServer, error) { return nil, nil }

func (fakeAskModels) Installed(context.Context) ([]askmodel.Installed, error) { return nil, nil }

func (fakeAskModels) Set(context.Context, askmodel.Setup, string) error {
	return errors.New("the fake model cannot be changed: restart without --ask-model-fake")
}
