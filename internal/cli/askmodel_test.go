package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/askmodel/askmock"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
	"github.com/dalton-hq/semper/internal/secrets"
)

func TestAskModelsKeepTheKeyInTheKeychainOnly(t *testing.T) {
	keyring.MockInit() // in memory: tests never touch the real keychain
	srv := askmock.New()
	defer srv.Close()
	home := shortHome(t)
	reg := secrets.NewRegistry()
	d := Deps{Getenv: func(k string) string {
		if k == "SEMPER_HOME" {
			return home
		}
		return ""
	}, UserHome: "/nonexistent", Registry: reg, AnthropicURL: srv.URL(), AnthropicPolicy: claudeapi.Policy{AllowLoopback: true}}
	a := newAskModels(d)
	ctx := context.Background()
	if s, keySet := a.Current(); s.On() || keySet {
		t.Fatalf("off at first: %+v", s)
	}

	// A refused key keeps nothing.
	if err := a.Set(ctx, askmodel.Setup{Where: askmodel.Anthropic, Model: askmodel.ModelSonnet}, "sk-ant-wrong-0123456789"); askmodel.KindOf(err) != askmodel.FailAuth {
		t.Errorf("a wrong key = %v", err)
	}
	if _, err := keyring.Get(keychainOf(home), config.AskKeyItem); err == nil {
		t.Error("a refused key was kept")
	}

	if err := a.Set(ctx, askmodel.Setup{Where: askmodel.Anthropic, Model: askmodel.ModelHaiku}, askmock.Key); err != nil {
		t.Fatal(err)
	}
	if v, err := keyring.Get(keychainOf(home), config.AskKeyItem); err != nil || v != askmock.Key {
		t.Errorf("keychain = %q, %v", v, err)
	}
	raw, _ := os.ReadFile(config.File(home))
	if strings.Contains(string(raw), askmock.Key) || !strings.Contains(string(raw), `where = "anthropic"`) || !strings.Contains(string(raw), `model = "claude-haiku-5-5"`) {
		t.Errorf("config.toml = %s", raw)
	}
	if reg.Scrub("key "+askmock.Key) != "key "+secrets.Redacted {
		t.Error("the key is not registered for redaction")
	}
	if s, keySet := a.Current(); s.Model != askmodel.ModelHaiku || !keySet {
		t.Errorf("current = %+v, %v", s, keySet)
	}
	m, err := a.Open(ctx)
	if err != nil || m.Name() != askmodel.ModelHaiku {
		t.Fatalf("open = %v, %v", m, err)
	}
	// A Semper bot thinks with the same key and a model of its own (DECISIONS 340).
	if b, err := a.OpenBot(ctx, askmodel.ModelOpus); err != nil || b.Name() != askmodel.ModelOpus || a.Setup().Model != askmodel.ModelHaiku {
		t.Errorf("a bot's model = %v, %v", b, err)
	}
	// A change of model with no key keeps the one set.
	if err := a.Set(ctx, askmodel.Setup{Where: askmodel.Anthropic, Model: askmodel.ModelSonnet}, ""); err != nil {
		t.Fatal(err)
	}

	// A local model forgets the key; so does off.
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"llama3.1"}]}`)
	}))
	defer local.Close()
	if err := a.Set(ctx, askmodel.Setup{Where: askmodel.Local, Model: "llama3.1", BaseURL: local.URL + "/v1"}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := keyring.Get(keychainOf(home), config.AskKeyItem); !errors.Is(err, keyring.ErrNotFound) {
		t.Errorf("the key stayed after moving to a local model: %v", err)
	}
	if b, err := a.OpenBot(ctx, askmodel.ModelOpus); err != nil || b.Name() != "llama3.1" {
		t.Errorf("a bot on this computer = %v, %v", b, err)
	}
	if s, keySet := a.Current(); s.Where != askmodel.Local || s.BaseURL != local.URL+"/v1" || keySet {
		t.Errorf("current = %+v", s)
	}
	if err := a.Set(ctx, askmodel.Setup{}, ""); err != nil {
		t.Fatal(err)
	}
	if s, _ := a.Current(); s.On() {
		t.Errorf("off = %+v", s)
	}
	if _, err := a.OpenBot(ctx, askmodel.ModelOpus); askmodel.KindOf(err) != askmodel.FailNoKey {
		t.Errorf("a bot with no model = %v", err)
	}

	// A key removed from the keychain by hand: the question says so.
	if err := a.Set(ctx, askmodel.Setup{Where: askmodel.Anthropic}, askmock.Key); err != nil {
		t.Fatal(err)
	}
	_ = keyring.Delete(keychainOf(home), config.AskKeyItem)
	a2 := newAskModels(d)
	if _, err := a2.Open(ctx); askmodel.KindOf(err) != askmodel.FailNoKey {
		t.Errorf("no key = %v", err)
	}
}
