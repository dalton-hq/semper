package askmodel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// serve is a model server on loopback that answers the paths given and 404s
// the rest. A path's answer may be a func of the request body.
func serve(t *testing.T, answers map[string]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.Path
		if r.URL.Path == "/api/show" {
			var in struct{ Model string }
			_ = json.NewDecoder(r.Body).Decode(&in)
			key += " " + in.Model
		}
		a, ok := answers[key]
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, a)
	}))
	t.Cleanup(srv.Close)
	return srv
}

const ollamaTags = `{"models":[
	{"name":"qwen3.5:9b","size":6594474711,"details":{"parameter_size":"9.7B"},"capabilities":["completion","vision","tools","thinking"]},
	{"name":"llama3:latest","size":4661224676,"capabilities":["completion"]},
	{"name":"nomic-embed-text:latest","size":274302450,"capabilities":["embedding"]},
	{"name":"gpt-oss:120b-cloud","size":384,"remote_model":"gpt-oss:120b","remote_host":"https://ollama.com:443","capabilities":["completion","tools"]}]}`

// Ollama, LM Studio and a server Semper does not know: what each can run here (DECISIONS 363).
func TestFindsTheModelsOnThisComputer(t *testing.T) {
	ollama := serve(t, map[string]string{
		"GET /api/tags": ollamaTags,
		"GET /api/ps":   `{"models":[{"name":"qwen3.5:9b","context_length":4096}]}`,
	})
	// An older Ollama does not say in its list what a model can do.
	older := serve(t, map[string]string{
		"GET /api/tags":                  `{"models":[{"name":"llama3.1:latest","size":4920753328},{"name":"llama3:latest","size":4661224676}]}`,
		"POST /api/show llama3.1:latest": `{"capabilities":["completion","tools"]}`,
		"POST /api/show llama3:latest":   `{"capabilities":["completion"]}`,
	})
	lmstudio := serve(t, map[string]string{
		"GET /api/tags": `{"error":"Unexpected endpoint or method. (GET /api/tags)"}`,
		"GET /api/v1/models": `{"models":[
			{"type":"llm","key":"google/gemma-4-26b-a4b","size_bytes":17990911801,"loaded_instances":[{"id":"x","config":{"context_length":8192}}],"max_context_length":262144,"capabilities":{"trained_for_tool_use":true}},
			{"type":"embedding","key":"text-embedding-nomic","loaded_instances":[],"max_context_length":2048}]}`,
	})
	other := serve(t, map[string]string{"GET /v1/models": `{"object":"list","data":[{"id":"mistral-small"}]}`})
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()

	got := findAt(context.Background(), []string{ollama.URL + "/v1", older.URL + "/v1", lmstudio.URL + "/v1", other.URL + "/v1", gone.URL + "/v1", ollama.URL + "/v1/"})
	want := []LocalServer{
		// The one that runs at ollama.com is not on this computer, so it is not here; nor is one that only embeds.
		{Name: "Ollama", BaseURL: ollama.URL + "/v1", Models: []LocalModel{
			{Name: "qwen3.5:9b", Size: 6594474711, Room: 4096, Sight: Sees}, {Name: "llama3:latest", Size: 4661224676, NoTools: true, Sight: Blind}}},
		{Name: "Ollama", BaseURL: older.URL + "/v1", Models: []LocalModel{
			{Name: "llama3.1:latest", Size: 4920753328, Sight: Blind}, {Name: "llama3:latest", Size: 4661224676, NoTools: true, Sight: Blind}}},
		{Name: "LM Studio", BaseURL: lmstudio.URL + "/v1", Models: []LocalModel{{Name: "google/gemma-4-26b-a4b", Size: 17990911801, Room: 8192}}},
		{BaseURL: other.URL + "/v1", Models: []LocalModel{{Name: "mistral-small"}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("found\n%+v\nwant\n%+v", got, want)
	}

	if _, err := FindLocal(context.Background(), "http://192.168.1.5:11434/v1"); err == nil || !strings.Contains(err.Error(), "on this computer") {
		t.Errorf("an address elsewhere: %v", err)
	}
}

// What Set checks before it keeps a local model.
func TestCheckLocalSaysWhatIsWrongWithAModel(t *testing.T) {
	srv := serve(t, map[string]string{"GET /api/tags": ollamaTags, "GET /api/ps": `{"models":[]}`})
	for model, kind := range map[string]string{
		"qwen3.5:9b":         "",
		"llama3":             FailNoTools, // Ollama's short name for llama3:latest
		"gpt-oss:120b-cloud": FailElsewhere,
		"mistral":            FailRequest,
	} {
		err := CheckLocal(context.Background(), mustLocal(t, Setup{Where: Local, Model: model, BaseURL: srv.URL + "/v1"}))
		if kind == "" && err != nil || kind != "" && (err == nil || KindOf(err) != kind) {
			t.Errorf("%s: %v, want %q", model, err, kind)
		}
	}
}

// Ollama drops what does not fit in a model's context and says nothing, so a
// bot would lose its job or its rules. Semper stops instead (DECISIONS 363).
func TestALocalModelWithoutRoomStops(t *testing.T) {
	answer := func(prompt, out int) string {
		return fmt.Sprintf(`{"choices":[{"message":{"role":"assistant","content":"Done.","tool_calls":[{"id":"c1","type":"function","function":{"name":"close_issue","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":%d,"completion_tokens":%d}}`, prompt, out)
	}
	for _, tc := range []struct {
		name        string
		system      string
		prompt, out int
		room        int
		stops       bool
	}{
		{"it fits", "Close old issues.", 900, 60, 4096, false},
		{"the server does not say", strings.Repeat("a rule. ", 9000), 900, 60, 0, false},
		{"more was sent than fits", strings.Repeat("a rule. ", 9000), 2100, 60, 4096, true},
		{"the answer filled it", "Close old issues.", 3000, 1096, 4096, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ps := `{"models":[]}`
			if tc.room > 0 {
				ps = fmt.Sprintf(`{"models":[{"name":"qwen3.5:9b","context_length":%d}]}`, tc.room)
			}
			srv := serve(t, map[string]string{"POST /v1/chat/completions": answer(tc.prompt, tc.out), "GET /api/ps": ps})
			m := mustLocal(t, Setup{Where: Local, Model: "qwen3.5:9b", BaseURL: srv.URL + "/v1"}).(Resumer)
			k, err := m.Resume(Resume{System: tc.system})
			if err != nil {
				t.Fatal(err)
			}
			k.Say("Do your job now.")
			before := len(k.Messages())
			turn, err := k.Next(context.Background(), nil)
			if !tc.stops {
				if err != nil || len(turn.Calls) != 1 {
					t.Errorf("turn = %+v, %v", turn, err)
				}
				return
			}
			var e *Error
			if !errors.As(err, &e) || e.Kind != FailRoom || e.Room != 4096 || e.Server != "Ollama" {
				t.Fatalf("err = %#v", err)
			}
			if len(turn.Calls) != 0 || len(k.Messages()) != before {
				t.Errorf("the turn was kept: %+v, %d messages", turn, len(k.Messages()))
			}
			s := Setup{Where: Local, Model: "qwen3.5:9b", BaseURL: srv.URL + "/v1"}
			if got := Fallback(err, s, "90 s"); got != "qwen3.5:9b can read only 4,096 tokens at once, which is too few for this question, so this is Semper's own answer. Raise the context length in Ollama's settings: 64,000 suits agents." {
				t.Errorf("fallback = %q", got)
			}
		})
	}
}
