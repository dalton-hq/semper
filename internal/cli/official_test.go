package cli

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/daemon"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/secrets"
)

// Official mode keeps its choices in config.toml and its keys in the
// keychain only (DECISIONS 175).
func TestOfficialStoreKeepsKeysInTheKeychainOnly(t *testing.T) {
	keyring.MockInit() // in memory: tests never touch the real keychain
	home := shortHome(t)
	d := Deps{Getenv: func(k string) string {
		if k == "SEMPER_HOME" {
			return home
		}
		return ""
	}, UserHome: "/nonexistent", Registry: secrets.NewRegistry()}
	s := newOfficialStore(d)

	if st, err := s.Load(); err != nil || st.On || len(st.Agents) != 0 {
		t.Fatalf("empty = %+v, %v", st, err)
	}
	if k, err := s.Key(); err != nil || k != "" {
		t.Fatalf("no key yet = %q, %v", k, err)
	}
	st := daemon.OfficialSettings{On: true, Port: 7725, Agents: []daemon.OfficialAgentSettings{
		{Key: "blog", AppID: "bot_1", WebhookURL: "https://hooks.cursor.com/r/aut_1"}}}
	if err := s.Save(st); err != nil {
		t.Fatal(err)
	}
	if err := s.SetKey("semper_mcp_secret_value"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetWebhookKey("blog", "rk_secret_value"); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil || !got.On || got.Port != 7725 || len(got.Agents) != 1 || got.Agents[0] != st.Agents[0] {
		t.Errorf("loaded = %+v, %v", got, err)
	}
	if k, _ := s.Key(); k != "semper_mcp_secret_value" {
		t.Errorf("key = %q", k)
	}
	if k, _ := s.WebhookKey("blog"); k != "rk_secret_value" {
		t.Errorf("webhook key = %q", k)
	}
	b, err := os.ReadFile(config.File(home))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "secret_value") || !strings.Contains(string(b), "[grokbot_official]") {
		t.Errorf("config.toml:\n%s", b)
	}
	if err := s.SetKey(""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetWebhookKey("blog", ""); err != nil {
		t.Fatal(err)
	}
	if k, _ := s.Key(); k != "" {
		t.Error("the key stayed")
	}
	if err := s.SetKey(""); err != nil {
		t.Errorf("forgetting twice = %v", err)
	}
}

// The connector keeps its platforms and public name in config.toml and each
// MCP Events secret in the keychain only (DECISIONS 198, 201).
func TestConnectorStoreKeepsSecretsInTheKeychainOnly(t *testing.T) {
	keyring.MockInit()
	home := shortHome(t)
	d := Deps{Getenv: func(k string) string {
		if k == "SEMPER_HOME" {
			return home
		}
		return ""
	}, UserHome: "/nonexistent", Registry: secrets.NewRegistry()}
	s := newConnectorStore(d)
	if st, err := s.Load(); err != nil || len(st.On) != 0 || st.PublicHost != "" {
		t.Fatalf("empty = %+v, %v", st, err)
	}
	// Official mode's own settings stay as they are beside it.
	if err := newOfficialStore(d).Save(daemon.OfficialSettings{On: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(daemon.MCPConnectorSettings{On: []provider.ID{"claude-duet", "openai-dots", "claude-duet"}, PublicHost: "mac.tail1.ts.net"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSecret("sub_1", "whsec_secret_value"); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil || fmt.Sprint(got.On) != "[claude-duet openai-dots]" || got.PublicHost != "mac.tail1.ts.net" {
		t.Fatalf("loaded = %+v, %v", got, err)
	}
	if off, _ := newOfficialStore(d).Load(); !off.On {
		t.Error("saving the connector lost official mode's settings")
	}
	if v, _ := s.Secret("sub_1"); v != "whsec_secret_value" {
		t.Errorf("secret = %q", v)
	}
	b, _ := os.ReadFile(config.File(home))
	if strings.Contains(string(b), "secret_value") || !strings.Contains(string(b), "[connector]") {
		t.Errorf("config.toml:\n%s", b)
	}
	if err := s.SetSecret("sub_1", ""); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.Secret("sub_1"); v != "" {
		t.Error("the secret stayed")
	}
}

// The door and the person's own address are kept in config.toml, so they
// hold across restarts like the relay or Funnel choice (DECISIONS 281).
func TestConnectorStoreKeepsTheDoorAndYourOwnAddress(t *testing.T) {
	keyring.MockInit()
	home := shortHome(t)
	d := Deps{Getenv: func(k string) string {
		if k == "SEMPER_HOME" {
			return home
		}
		return ""
	}, UserHome: "/nonexistent", Registry: secrets.NewRegistry()}
	s := newConnectorStore(d)
	want := daemon.MCPConnectorSettings{On: []provider.ID{"claude-duet"}, Door: "address", Address: "https://brave-otter.trycloudflare.com", RelayDomain: "relay.example"}
	if err := s.Save(want); err != nil {
		t.Fatal(err)
	}
	got, err := newConnectorStore(d).Load()
	if err != nil || got.Door != want.Door || got.Address != want.Address || got.RelayDomain != want.RelayDomain || fmt.Sprint(got.On) != "[claude-duet]" {
		t.Fatalf("loaded = %+v, %v", got, err)
	}
	b, _ := os.ReadFile(config.File(home))
	if !strings.Contains(string(b), `door = "address"`) || !strings.Contains(string(b), `address = "https://brave-otter.trycloudflare.com"`) {
		t.Errorf("config.toml:\n%s", b)
	}
	// Another door keeps the address for later.
	got.Door = "relay"
	if err := s.Save(got); err != nil {
		t.Fatal(err)
	}
	if again, _ := s.Load(); again.Door != "relay" || again.Address != want.Address {
		t.Errorf("after relay = %+v", again)
	}
	// Semper's own Cloudflare tunnel (DECISIONS 282) is written down the same way.
	got.Door = "tunnel"
	if err := s.Save(got); err != nil {
		t.Fatal(err)
	}
	if again, _ := s.Load(); again.Door != "tunnel" || again.Address != want.Address {
		t.Errorf("after tunnel = %+v", again)
	}
}

// The relay's choices are in config.toml; its key and its certificate are
// in the keychain only (DECISIONS 230).
func TestConnectorStoreKeepsTheRelayKeyInTheKeychainOnly(t *testing.T) {
	keyring.MockInit()
	home := shortHome(t)
	d := Deps{Getenv: func(k string) string {
		if k == "SEMPER_HOME" {
			return home
		}
		return ""
	}, UserHome: "/nonexistent", Registry: secrets.NewRegistry()}
	s := newConnectorStore(d)
	if err := s.Save(daemon.MCPConnectorSettings{On: []provider.ID{"claude-duet"}, Door: "funnel", RelayDomain: "relay.example.org", PublicHost: "mac.tail1.ts.net"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil || got.Door != "funnel" || got.RelayDomain != "relay.example.org" || got.PublicHost != "mac.tail1.ts.net" {
		t.Fatalf("loaded = %+v, %v", got, err)
	}
	if err := s.SetRelaySecret(config.RelayKeyItem, "relay_key_seed_value"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRelaySecret(config.RelayCertPrefix+"abc.relay.example#1", "cert_piece_value"); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.RelaySecret(config.RelayKeyItem); v != "relay_key_seed_value" {
		t.Errorf("key = %q", v)
	}
	if v, err := s.RelaySecret(config.RelayCertPrefix + "missing"); v != "" || err != nil {
		t.Errorf("a missing item = %q %v", v, err)
	}
	if d.Registry.Scrub("relay_key_seed_value") == "relay_key_seed_value" {
		t.Error("the relay key is not registered for redaction")
	}
	b, _ := os.ReadFile(config.File(home))
	if strings.Contains(string(b), "seed_value") || strings.Contains(string(b), "piece_value") || !strings.Contains(string(b), `door = "funnel"`) ||
		!strings.Contains(string(b), `relay_domain = "relay.example.org"`) {
		t.Errorf("config.toml:\n%s", b)
	}
	if err := s.SetRelaySecret(config.RelayKeyItem, ""); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.RelaySecret(config.RelayKeyItem); v != "" {
		t.Error("the key stayed")
	}
	if err := s.SetRelaySecret("not-a-relay-item", "x"); err == nil {
		t.Error("the store wrote an item that is not the relay's")
	}
}
