package cli

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/daemon"
	"github.com/dalton-hq/semper/internal/devices"
	"github.com/dalton-hq/semper/internal/lab"
	"github.com/dalton-hq/semper/internal/official"
)

// labMode reads lab mode for serve (DECISIONS 235): nil outside the lab.
// A switch that is set but fails a guard stops serve with the guard's words.
func labMode(d Deps, providerName, scenario string) (*lab.Mode, error) {
	m, err := lab.From(lab.Options{Getenv: d.Getenv, UserHome: d.UserHome, Release: channel == "release"})
	if err != nil {
		return nil, plain(sentence(err.Error()))
	}
	switch {
	case scenario == "lab" && m == nil:
		return nil, plain("--scenario lab runs only in lab mode. Start the lab with make lab (docs/LAB.md).")
	case scenario == "show" && m == nil:
		return nil, plain("--scenario show runs only in lab mode. Start the showcase with make lab-show (docs/LAB.md).")
	case m != nil && (providerName != "mock" || (scenario != "lab" && scenario != "show")):
		return nil, plain("SEMPER_LAB is set, and in lab mode Semper runs only with --provider mock --scenario lab or show. Unset SEMPER_LAB for anything else.")
	}
	return m, nil
}

// sentence starts s with a capital and ends it with a period.
func sentence(s string) string {
	r := []rune(s)
	if len(r) > 0 {
		r[0] = unicode.ToUpper(r[0])
	}
	s = string(r)
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}

// realPorts are the real Semper's ports: the app, the connector's door, the
// device door and the hooks door.
var realPorts = map[int]bool{daemon.DefaultPort: true, official.DefaultPort: true, devices.DefaultPort: true, config.DefaultHooksPort: true}

// labOptions sets o up for the lab: the fake Hermes as the agents' platform,
// the connector with the Semper relay at the lab's domain, its certificate
// from the lab's Pebble, hooks with the lab's mail server trusted, and the
// device door on loopback only. Nothing a real platform reads; no real
// provider can be connected (o.Connector stays nil).
// It returns what to close when serve stops.
func labOptions(ctx context.Context, d Deps, home string, m *lab.Mode, o *daemon.Options, devicePort int, scenario string) (func(), error) {
	cfg, err := config.Load(config.File(home))
	if err != nil {
		return nil, err
	}
	doorPort := cfg.GrokBotOfficial.Port
	if doorPort == 0 {
		doorPort = official.DefaultPort
	}
	if devicePort == 0 {
		devicePort = devices.DefaultPort
	}
	for _, p := range []int{o.Port, doorPort, devicePort, cfg.Hooks.DoorPort()} {
		if realPorts[p] {
			return nil, plain(fmt.Sprintf("The lab never uses the real Semper's ports, 7724 to 7727, and port %d is one of them. Set the lab's own ports (make lab does).", p))
		}
	}
	o.Lab = m.Words()
	o.AskModels = demoAskModels{}
	own, closeOwn, err := daemon.SemperBotsDemo(personZone(d.Getenv, os.Readlink), scenario == "show")
	if err != nil {
		return nil, err
	}
	o.SemperBots = own
	// The phone's door on this computer only: the lab's phone is a program here.
	o.Devices.Port = devicePort
	o.Devices.Host = "127.0.0.1"
	o.Devices.Addresses = func(port int) []string { return []string{fmt.Sprintf("127.0.0.1:%d", port)} }

	h, hm, err := daemon.NewHermesMock(ctx, d.Now())
	if err != nil {
		closeOwn()
		return nil, fmt.Errorf("start the Hermes mock: %w", err)
	}
	o.Providers = append(o.Providers, daemon.ProviderSpec{Provider: h, CredentialSource: "mock", Address: hm.URL()})
	o.Official = &daemon.OfficialOptions{Store: newOfficialStore(d), Version: version,
		Connector: &daemon.MCPConnectorOptions{Store: newConnectorStore(d), DoorClient: m.Client(10 * time.Second),
			Relay: &daemon.RelayOptions{RootCAs: m.Roots, ACME: m.ACME, ACMERoots: m.Roots}}}
	o.Hooks = &daemon.HooksOptions{Store: newHooksStore(d), Port: cfg.Hooks.DoorPort(), TLS: m.TLS()}
	return func() { hm.Close(); closeOwn() }, nil
}
