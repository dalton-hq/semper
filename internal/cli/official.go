package cli

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/daemon"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/secrets"
)

// officialStore keeps Grok Bot's official mode (DECISIONS 175): choices in
// config.toml under [grokbot_official], keys in the OS keychain only.
type officialStore struct {
	home string
	kc   *secrets.Keychain
}

func newOfficialStore(d Deps) officialStore {
	return officialStore{home: config.ResolveHome(d.Getenv, d.UserHome), kc: keychainFor(d)}
}

var _ daemon.OfficialStore = officialStore{}

func (s officialStore) Load() (daemon.OfficialSettings, error) {
	c, err := config.Load(config.File(s.home))
	if err != nil {
		return daemon.OfficialSettings{}, err
	}
	o := c.GrokBotOfficial
	st := daemon.OfficialSettings{On: o.On, Port: o.Port}
	for _, a := range o.Agents {
		st.Agents = append(st.Agents, daemon.OfficialAgentSettings{Key: a.Key, AppID: a.AppID, WebhookURL: a.WebhookURL})
	}
	return st, nil
}

func (s officialStore) Save(st daemon.OfficialSettings) error {
	path := config.File(s.home)
	c, err := config.Load(path)
	if err != nil {
		return err
	}
	o := config.GrokBotOfficial{On: st.On, Port: st.Port}
	for _, a := range st.Agents {
		o.Agents = append(o.Agents, config.GrokBotOfficialAgent{Key: a.Key, AppID: a.AppID, WebhookURL: a.WebhookURL})
	}
	c.GrokBotOfficial = o
	return config.Save(path, c)
}

func (s officialStore) get(item string) (string, error) {
	v, err := s.kc.Get(item)
	if errors.Is(err, secrets.ErrNotFound) {
		return "", nil
	}
	return v, err
}

func (s officialStore) set(item, value string) error {
	if value == "" {
		if err := s.kc.Delete(item); err != nil && !errors.Is(err, secrets.ErrNotFound) {
			return err
		}
		return nil
	}
	return s.kc.Set(item, value)
}

func (s officialStore) Key() (string, error)    { return s.get(config.OfficialKeyItem) }
func (s officialStore) SetKey(key string) error { return s.set(config.OfficialKeyItem, key) }

func (s officialStore) WebhookKey(agent string) (string, error) {
	return s.get(config.OfficialWebhookKeyPrefix + agent)
}

func (s officialStore) SetWebhookKey(agent, key string) error {
	return s.set(config.OfficialWebhookKeyPrefix+agent, key)
}

// connectorStore keeps the Semper connector (DECISIONS 198): choices in
// config.toml under [connector], each MCP Events secret in the OS keychain.
type connectorStore struct{ officialStore }

func newConnectorStore(d Deps) connectorStore { return connectorStore{newOfficialStore(d)} }

var _ daemon.MCPConnectorStore = connectorStore{}

func (s connectorStore) Load() (daemon.MCPConnectorSettings, error) {
	c, err := config.Load(config.File(s.home))
	if err != nil {
		return daemon.MCPConnectorSettings{}, err
	}
	st := daemon.MCPConnectorSettings{PublicHost: c.Connector.PublicHost, Door: c.Connector.Door, Address: c.Connector.Address,
		RelayDomain: c.Connector.RelayDomain}
	for _, p := range c.Connector.On {
		st.On = append(st.On, provider.ID(p))
	}
	return st, nil
}

func (s connectorStore) Save(st daemon.MCPConnectorSettings) error {
	path := config.File(s.home)
	c, err := config.Load(path)
	if err != nil {
		return err
	}
	c.Connector = config.Connector{PublicHost: st.PublicHost, Door: st.Door, Address: st.Address, RelayDomain: st.RelayDomain}
	for _, p := range st.On {
		if !slices.Contains(c.Connector.On, string(p)) {
			c.Connector.On = append(c.Connector.On, string(p))
		}
	}
	return config.Save(path, c)
}

func (s connectorStore) Secret(id string) (string, error) {
	return s.get(config.ConnectorEventSecretPrefix + id)
}

func (s connectorStore) SetSecret(id, secret string) error {
	return s.set(config.ConnectorEventSecretPrefix+id, secret)
}

// RelaySecret reads the relay's key or a piece of its certificate from the
// keychain (DECISIONS 230). "" when there is none.
func (s connectorStore) RelaySecret(item string) (string, error) {
	if err := relayItem(item); err != nil {
		return "", err
	}
	return s.get(item)
}

// SetRelaySecret keeps one in the keychain; "" forgets it.
func (s connectorStore) SetRelaySecret(item, value string) error {
	if err := relayItem(item); err != nil {
		return err
	}
	return s.set(item, value)
}

func relayItem(item string) error {
	if item == config.RelayKeyItem || strings.HasPrefix(item, config.RelayCertPrefix) {
		return nil
	}
	return fmt.Errorf("%q is not one of the relay's keychain items", item)
}
