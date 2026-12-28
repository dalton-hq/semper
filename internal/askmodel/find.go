package askmodel

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/provider/loopback"
)

// The model servers on this computer (DECISIONS 363). Picking a local model
// is one click: Semper asks Ollama and LM Studio at their own addresses which
// models they have, and what each can do. Loopback only, no key, and only
// while the person sets a model up.

const (
	// lmStudioURL is LM Studio's OpenAI-compatible API on this computer.
	lmStudioURL = "http://127.0.0.1:1234/v1"
	findTime    = 4 * time.Second
	// maxShown bounds what Semper asks an older Ollama about its models, one by one.
	maxShown = 60
)

// The servers Semper knows by name.
const (
	ollama   = "Ollama"
	lmStudio = "LM Studio"
)

// LocalServer is a model server that answers on this computer.
type LocalServer struct {
	Name    string // "Ollama", "LM Studio", or "" for one Semper does not know
	BaseURL string // its OpenAI-compatible address, as Setup keeps it
	Models  []LocalModel
}

// LocalModel is a model a server on this computer can run.
type LocalModel struct {
	Name string
	Size int64 // bytes on disk; 0 when the server does not say
	// NoTools: the server says it cannot call tools. Ask Semper and bots both work with tools.
	NoTools bool
	// Room is how many tokens the server lets it read at once. 0 when it does
	// not say, which Ollama does only for a model in memory.
	Room int64
	// Sight: whether it can look at a picture, in the server's own words.
	Sight Sight
	// elsewhere: the server passes it on to another computer (Ollama's cloud models).
	elsewhere bool
}

// FindLocal asks Ollama, LM Studio and the server at extra (may be empty)
// which models they have. A server that does not answer is left out.
func FindLocal(ctx context.Context, extra string) ([]LocalServer, error) {
	urls := []string{DefaultLocalURL, lmStudioURL}
	if strings.TrimSpace(extra) != "" {
		if _, err := loopback.Parse(extra); err != nil {
			return nil, fmt.Errorf("a model server must be on this computer, such as %s", DefaultLocalURL)
		}
		urls = append(urls, extra)
	}
	return findAt(ctx, urls), nil
}

func findAt(ctx context.Context, urls []string) []LocalServer {
	ctx, cancel := context.WithTimeout(ctx, findTime)
	defer cancel()
	found := make([]*LocalServer, len(urls))
	seen := map[string]bool{}
	var wg sync.WaitGroup
	for i, u := range urls {
		ep, err := loopback.Parse(u)
		if err != nil || seen[ep.String()] {
			continue
		}
		seen[ep.String()] = true
		wg.Go(func() {
			if s, err := look(ctx, ep); err == nil {
				s.Models = slices.DeleteFunc(s.Models, func(m LocalModel) bool { return m.elsewhere })
				found[i] = &s
			}
		})
	}
	wg.Wait()
	var out []LocalServer
	for _, s := range found {
		if s != nil {
			out = append(out, *s)
		}
	}
	return out
}

// look asks the server at ep which models it has, in its own words when
// Semper knows them, else as OpenAI's API lists models.
func look(ctx context.Context, ep loopback.Endpoint) (LocalServer, error) {
	c := localCaller{ep: ep, hc: ep.Client(findTime)}
	out := LocalServer{BaseURL: ep.String()}
	own, isOwn := c.own()
	if isOwn {
		models, err := own.ollamaModels(ctx)
		if err != nil && KindOf(err) == FailDown {
			return out, err // nothing answers there
		}
		if err == nil && models != nil {
			out.Name, out.Models = ollama, models
			return out, nil
		}
		if models, err := own.lmStudioModels(ctx); err == nil && models != nil {
			out.Name, out.Models = lmStudio, models
			return out, nil
		}
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := c.call(ctx, http.MethodGet, "/models", nil, &list); err != nil {
		return out, err
	}
	for _, d := range list.Data {
		out.Models = append(out.Models, LocalModel{Name: d.ID})
	}
	return out, nil
}

// own is the server's own API, beside the OpenAI-compatible one under v1.
func (c localCaller) own() (localCaller, bool) {
	ep, ok := c.ep.Without("v1")
	if !ok {
		return localCaller{}, false
	}
	return localCaller{ep: ep, hc: ep.Client(findTime)}, true
}

// ollamaModels is nil, without an error, when the answer is not Ollama's.
func (c localCaller) ollamaModels(ctx context.Context) ([]LocalModel, error) {
	var tags struct {
		Models []struct {
			Name         string   `json:"name"`
			Size         int64    `json:"size"`
			RemoteHost   string   `json:"remote_host"`
			Capabilities []string `json:"capabilities"`
		} `json:"models"`
	}
	if err := c.call(ctx, http.MethodGet, "/api/tags", nil, &tags); err != nil || tags.Models == nil {
		return nil, err
	}
	rooms, _ := c.ollamaRooms(ctx)
	out := []LocalModel{}
	for i, m := range tags.Models {
		can := m.Capabilities
		if can == nil && m.RemoteHost == "" && i < maxShown {
			var show struct {
				Capabilities []string `json:"capabilities"`
			}
			// Without an answer Semper does not know, and lets the person try.
			_ = c.call(ctx, http.MethodPost, "/api/show", map[string]any{"model": m.Name}, &show)
			can = show.Capabilities
		}
		if can != nil && !slices.Contains(can, "completion") {
			continue // it only makes embeddings
		}
		out = append(out, LocalModel{Name: m.Name, Size: m.Size, Room: rooms[m.Name], elsewhere: m.RemoteHost != "",
			NoTools: can != nil && !slices.Contains(can, "tools"), Sight: sight(can != nil, slices.Contains(can, "vision"))})
	}
	return out, nil
}

func sight(says, sees bool) Sight {
	switch {
	case sees:
		return Sees
	case says:
		return Blind
	}
	return Undecided
}

// ollamaRooms is the context length of each model in Ollama's memory.
func (c localCaller) ollamaRooms(ctx context.Context) (map[string]int64, error) {
	var ps struct {
		Models []struct {
			Name          string `json:"name"`
			ContextLength int64  `json:"context_length"`
		} `json:"models"`
	}
	if err := c.call(ctx, http.MethodGet, "/api/ps", nil, &ps); err != nil || ps.Models == nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, m := range ps.Models {
		out[m.Name] = m.ContextLength
	}
	return out, nil
}

// lmStudioModels is nil, without an error, when the answer is not LM Studio's.
func (c localCaller) lmStudioModels(ctx context.Context) ([]LocalModel, error) {
	var list struct {
		Models []struct {
			Type string `json:"type"`
			Key  string `json:"key"`
			Size int64  `json:"size_bytes"`
			Can  struct {
				Vision *bool `json:"vision"`
			} `json:"capabilities"`
			Loaded []struct {
				Config struct {
					ContextLength int64 `json:"context_length"`
				} `json:"config"`
			} `json:"loaded_instances"`
		} `json:"models"`
	}
	if err := c.call(ctx, http.MethodGet, "/api/v1/models", nil, &list); err != nil || list.Models == nil {
		return nil, err
	}
	out := []LocalModel{}
	for _, m := range list.Models {
		if m.Type != "" && m.Type != "llm" {
			continue
		}
		lm := LocalModel{Name: m.Key, Size: m.Size, Sight: sight(m.Can.Vision != nil, m.Can.Vision != nil && *m.Can.Vision)}
		if len(m.Loaded) > 0 {
			lm.Room = m.Loaded[0].Config.ContextLength
		}
		out = append(out, lm)
	}
	return out, nil
}

// room is how many tokens the server lets the model read at once, now that
// it is in memory, and the server's name. 0 when the server does not say.
func (m *localModel) room(ctx context.Context) (int64, string) {
	own, ok := m.own()
	if !ok {
		return 0, ""
	}
	rooms, err := own.ollamaRooms(ctx)
	if err == nil && rooms != nil {
		for name, n := range rooms {
			if sameModel(name, m.model) {
				return n, ollama
			}
		}
		return 0, ollama
	}
	models, err := own.lmStudioModels(ctx)
	if err != nil {
		return 0, ""
	}
	for _, lm := range models {
		if sameModel(lm.Name, m.model) {
			return lm.Room, lmStudio
		}
	}
	return 0, ""
}

// sameModel: Ollama also takes "llama3.1" for its "llama3.1:latest".
func sameModel(listed, asked string) bool { return listed == asked || listed == asked+":latest" }

// CheckLocal asks the server for the model: nil when it answers and has it,
// or lists none at all. A model that cannot call tools, or that the server
// runs on another computer, is refused with its kind.
func CheckLocal(ctx context.Context, m Model) error {
	lm, ok := m.(*localModel)
	if !ok {
		return nil
	}
	s, err := look(ctx, lm.ep)
	if err != nil {
		return err
	}
	if len(s.Models) == 0 {
		return nil
	}
	for _, have := range s.Models {
		switch {
		case !sameModel(have.Name, lm.model):
			continue
		case have.elsewhere:
			return fail(FailElsewhere, lm.model, nil)
		case have.NoTools:
			return fail(FailNoTools, lm.model, nil)
		}
		return nil
	}
	return fail(FailRequest, "the server does not list "+lm.model, nil)
}
