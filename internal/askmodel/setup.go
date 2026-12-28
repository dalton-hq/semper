// Package askmodel is Ask Semper with a model (DECISIONS 159, amending 092):
// a model the person chose answers a question in a few sentences, reading
// Semper's own data through read-only tools, and every answer names the rows
// it rests on.
//
// Three places a model can run, off until the person picks one: their own
// Anthropic API key (questions go to api.anthropic.com only, through
// internal/provider/claudeapi), a model server on this computer that speaks
// the OpenAI chat API, such as Ollama or LM Studio (loopback only, through
// internal/provider/loopback), or an agent that is installed and signed in on
// this computer: today Codex, which asks OpenAI on the person's own account
// (internal/codexapp, DECISIONS 395). Nothing here writes to the store, sends
// to an agent or calls a provider: the model's tools only read.
package askmodel

import (
	"fmt"
	"strings"

	"github.com/dalton-hq/semper/internal/provider/claudeapi"
	"github.com/dalton-hq/semper/internal/provider/loopback"
)

// Where a model runs.
const (
	Off       = ""          // Ask Semper answers by rules (DECISIONS 092)
	Anthropic = "anthropic" // the person's own Anthropic API key
	Local     = "local"     // an OpenAI-compatible model server on this computer
	Codex     = "codex"     // the Codex installed and signed in on this computer
)

// The Claude models Semper offers: the better answers, and the cheap one.
const (
	ModelSonnet = "claude-sonnet-5-5"
	ModelHaiku  = "claude-haiku-5-5"
	// ModelOpus and ModelSonnetNow are for Semper bots (BotModels).
	ModelOpus      = "claude-opus-5-6"
	ModelSonnetNow = "claude-sonnet-5-6"
)

// fallsBack reports whether Anthropic can serve a refused turn of the model
// again with another one ("fallbacks").
func fallsBack(model string) bool {
	return model == ModelSonnet || model == ModelSonnetNow || model == ModelOpus
}

// DefaultLocalURL is Ollama's OpenAI-compatible API on this computer.
const DefaultLocalURL = "http://127.0.0.1:11434/v1"

// Setup is where Ask Semper's model runs. It is kept in config.toml; the key
// never is.
type Setup struct {
	Where   string
	Model   string
	BaseURL string // Local only
	// Codex only, as Codex said when the model was picked: how hard it thinks,
	// and whether it takes no images.
	Effort string
	Blind  bool
}

// On reports whether a model is set up.
func (s Setup) On() bool { return s.Where == Anthropic || s.Where == Local || s.Where == Codex }

// Check returns a plain sentence when the setup cannot work, else nil. It
// fills the defaults: Claude Sonnet 5.5, and Ollama's address.
func (s Setup) Check() (Setup, error) {
	switch s.Where {
	case Off:
		return Setup{}, nil
	case Anthropic:
		if s.Model == "" {
			s.Model = ModelSonnet
		}
		if s.Model != ModelSonnet && s.Model != ModelHaiku {
			return s, fmt.Errorf("pick %s or %s", ModelSonnet, ModelHaiku)
		}
		return Setup{Where: Anthropic, Model: s.Model}, nil
	case Codex:
		// Empty is the one Codex offers first, which the setup looks up.
		if s.Model = strings.TrimSpace(s.Model); !modelID(s.Model) || !modelID(s.Effort) {
			return s, fmt.Errorf("that is not a model name")
		}
		return Setup{Where: Codex, Model: s.Model, Effort: s.Effort, Blind: s.Blind}, nil
	case Local:
		s.Model = strings.TrimSpace(s.Model)
		if s.Model == "" {
			return s, fmt.Errorf("name the model, as the model server lists it (such as llama3.1)")
		}
		if !modelID(s.Model) {
			return s, fmt.Errorf("that is not a model name")
		}
		if strings.TrimSpace(s.BaseURL) == "" {
			s.BaseURL = DefaultLocalURL
		}
		ep, err := loopback.Parse(s.BaseURL)
		if err != nil {
			return s, fmt.Errorf("a model server must be on this computer, such as %s", DefaultLocalURL)
		}
		return Setup{Where: Local, Model: s.Model, BaseURL: ep.String()}, nil
	}
	return s, fmt.Errorf("pick where the model runs: anthropic, local or codex")
}

func modelID(s string) bool { return len(s) <= 200 && !strings.ContainsAny(s, "\n\r\t") }

// Name is the model as people say it: "Claude Sonnet 5.5", "llama3.1 on
// this computer", "Codex (gpt-5.6)".
func Name(model, where string) string {
	switch model {
	case ModelSonnet:
		return "Claude Sonnet 5.5"
	case ModelHaiku:
		return "Claude Haiku 5.5"
	case ModelOpus:
		return "Claude Opus 5.6"
	case ModelSonnetNow:
		return "Claude Sonnet 5.6"
	}
	switch {
	case where == Local:
		return model + " on this computer"
	case where == Codex && model == "":
		return "Codex"
	case where == Codex:
		return "Codex (" + model + ")"
	}
	return model
}

// Maker is whose computers a kind of model runs on, for a sentence: "" for
// the person's own.
func Maker(where string) string {
	switch where {
	case Anthropic:
		return "Anthropic"
	case Codex:
		return "OpenAI"
	}
	return ""
}

// Host is where a question goes: api.anthropic.com, the local address, or
// OpenAI, at an address that is Codex's business.
func (s Setup) Host() string {
	switch s.Where {
	case Anthropic:
		return claudeapi.Host
	case Local:
		if ep, err := loopback.Parse(s.BaseURL); err == nil {
			return strings.TrimPrefix(strings.TrimPrefix(ep.String(), "http://"), "https://")
		}
		return s.BaseURL
	case Codex:
		return "OpenAI"
	}
	return ""
}

// Sends says in one sentence what leaves this computer with each question,
// for the sheet before the first question (DESIGN 7.2).
func (s Setup) Sends() string {
	switch s.Where {
	case Anthropic:
		return "Your question and the messages and reports Semper finds for it, sent to " + claudeapi.Host + "."
	case Local:
		return "Nothing leaves this computer: your question and what Semper finds for it go to the model server at " + s.Host() + "."
	case Codex:
		return "Your question and the messages and reports Semper finds for it, sent to OpenAI by the Codex on this computer. It uses the account Codex is signed in with."
	}
	return "Nothing leaves this computer: Semper answers from its own data by rules."
}
