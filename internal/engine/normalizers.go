package engine

import (
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	claude "github.com/dalton-hq/semper/internal/provider/claude/normalize"
	desktop "github.com/dalton-hq/semper/internal/provider/claudedesktop/normalize"
	officialnorm "github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
	hermes "github.com/dalton-hq/semper/internal/provider/hermes/normalize"
	routines "github.com/dalton-hq/semper/internal/provider/routines/normalize"
	semperbot "github.com/dalton-hq/semper/internal/provider/semperbot/normalize"
)

// normalizers turn each provider's raw entries into facts.
var normalizers = map[provider.ID]fact.Normalizer{
	RetiredGrokBot:    retired,
	"hermes":          hermes.Normalizer,
	"claude":          claude.Normalizer,
	"claude-routines": routines.Normalizer,
	"claude-desktop":  desktop.Normalizer,
	// Official mode: calls Grok Bot's agents made to Semper (DECISIONS 175).
	"grokbot-official": officialnorm.Normalizer,
	// The Semper connector's other platforms write the same calls (DECISIONS 198).
	"claude-duet": officialnorm.Normalizer,
	"openai-dots": officialnorm.Normalizer,
	"meta-muse":   officialnorm.Normalizer,
	"rakazo":      officialnorm.Normalizer,
	"mcp-agent":   officialnorm.Normalizer,
	// The person's own bots on this computer write them too (DECISIONS 353).
	"local": officialnorm.Normalizer,
	// Semper's own bots (DECISIONS 339).
	"semper": semperbot.Normalizer,
}

// SetNormalizer gives a provider a normalizer. Only tests call it, for a
// provider of their own (enginetest), before any writer runs.
func SetNormalizer(p provider.ID, n fact.Normalizer) { normalizers[p] = n }

// NormalizerVersion is what meta.normalize_version stores: the sum of every
// normalizer's version and the reducer's own (RulesVersion). Each version
// only grows, so the sum grows whenever any of them changes, and serve
// rebuilds the history (ARCHITECTURE 6.5).
var NormalizerVersion = func() int {
	sum := RulesVersion
	for _, n := range normalizers {
		sum += n.Version
	}
	return sum
}()

// normalizerFor returns a provider's normalizer, or fact.Unknown, which keeps
// every entry as "other".
func normalizerFor(p provider.ID) fact.Normalizer {
	if n, ok := normalizers[p]; ok {
		return n
	}
	return fact.Unknown
}

// words is how Semper names a provider in what the reducer writes, and what it
// says when the provider stops taking Semper's credentials.
type words struct{ name, authLost string }

func providerWords(p provider.ID) words {
	switch p {
	case RetiredGrokBot:
		return words{"Grok Bot", "Semper no longer connects to Grok Bot this way. Set up official mode in Settings, Connections."}
	case "hermes":
		return words{"Hermes", "Hermes refused Semper's key. Connect Hermes again in Settings."}
	case "claude":
		return words{"Claude", "Claude refused Semper's API key. Connect Claude again in Settings."}
	case "claude-routines":
		return words{"Claude Code", "Claude refused a routine's token. Add the routine again in Settings."}
	case "grokbot-official":
		return words{"Grok Bot", "Grok Bot's agents cannot reach Semper. Look at official mode in Settings."}
	case "claude-duet":
		return words{"Claude Duet", "Claude Duet cannot reach Semper. Look at Claude Duet in Settings, Connections."}
	case "openai-dots":
		return words{"OpenAI dots", "Your dots cannot reach Semper. Look at OpenAI dots in Settings, Connections."}
	case "meta-muse":
		return words{"Meta Muse", "Muse cannot reach Semper. Look at Meta Muse in Settings, Connections."}
	case "rakazo":
		return words{"Rakazo", "Your Rakazo bots cannot reach Semper. Look at Rakazo in Settings, Connections."}
	case "mcp-agent":
		return words{"MCP agent", "Your MCP agents cannot reach Semper. Look at them in Settings, Connections."}
	case "local":
		return words{"Local", "Your own bots cannot reach Semper."}
	case "semper":
		return words{"Semper", "Your Semper bots cannot run. Look at Ask Semper in Settings."}
	case "claude-desktop":
		return words{"Claude Desktop", "Semper cannot read Claude's folder any more. Look at it in Settings."}
	}
	return words{string(p), string(p) + " stopped accepting Semper. Connect it again in Settings."}
}
