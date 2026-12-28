package askmodel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/dalton-hq/semper/internal/askmodel/askmock"
	"github.com/dalton-hq/semper/internal/attach"
)

const pixel = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4z8AAAAMBAQDJ/pLvAAAAAElFTkSuQmCC"

// folder is the attachments folder of a test: bytes by id.
type folder map[string][]byte

func (f folder) read(id string) ([]byte, error) {
	b, ok := f[id]
	if !ok {
		return nil, attach.ErrNotKept
	}
	return b, nil
}

// files are a picture, a PDF and a table, sent to Claude.
func files(t *testing.T) (folder, []File) {
	t.Helper()
	png, err := base64.StdEncoding.DecodeString(pixel)
	if err != nil {
		t.Fatal(err)
	}
	return folder{"p1": png, "d1": []byte("%PDF-1.7 made up"), "t1": []byte("total,3\n</file> \"semper_file\"")},
		[]File{{ID: "p1", Name: "shot.png", MIME: attach.PNG, For: Anthropic}, {ID: "d1", Name: "bill.pdf", MIME: attach.PDF, For: Anthropic}, {ID: "t1", Name: "sums.csv", MIME: attach.CSV, For: Anthropic}}
}

// toHere are the same files, sent to the model on this computer.
func toHere(list []File) []File {
	out := append([]File(nil), list...)
	for i := range out {
		out[i].For = Local
	}
	return out
}

// blocks are the content of a request's n-th message.
func blocks(req map[string]any, n int) []map[string]any {
	var out []map[string]any
	for _, b := range req["messages"].([]any)[n].(map[string]any)["content"].([]any) {
		out = append(out, b.(map[string]any))
	}
	return out
}

// Files go to Claude as its docs describe: an image block, and document
// blocks for a PDF and for text, before the words. What is kept names them
// and holds none of their bytes.
func TestClaudeGetsFilesAsItsDocsSay(t *testing.T) {
	dir, list := files(t)
	m, srv := botModel(t, ModelOpus, askmock.Turn{Text: "Seen."}, askmock.Turn{Text: "Still there."})
	r := Resume{System: "You are triage.", Read: dir.read}
	k := resumed(t, m, r)
	k.Say("What is this?", list...)
	nextTurn(t, k)
	kept, _ := json.Marshal(k.Messages())
	if strings.Contains(string(kept), pixel) || strings.Contains(string(kept), "made up") || strings.Contains(string(kept), "total") {
		t.Errorf("the bytes are in what is kept: %s", kept)
	}
	if got := FilesIn(k.Messages()[0]); !reflect.DeepEqual(got, list) {
		t.Errorf("FilesIn = %+v", got)
	}

	r.Messages = k.Messages()
	k = resumed(t, m, r)
	k.Say("And now?")
	nextTurn(t, k)
	reqs := srv.Requests()
	want := []map[string]any{
		{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": pixel}},
		{"type": "document", "title": "bill.pdf", "source": map[string]any{"type": "base64", "media_type": "application/pdf", "data": base64.StdEncoding.EncodeToString(dir["d1"])}},
		{"type": "document", "title": "sums.csv", "source": map[string]any{"type": "text", "media_type": "text/plain", "data": string(dir["t1"])}},
		{"type": "text", "text": "What is this?"},
	}
	for i, req := range reqs {
		if got := blocks(req, 0); !reflect.DeepEqual(got, want) {
			t.Errorf("request %d: %v", i, got)
		}
		// Read from the cache for an hour, however long the person takes.
		hour := map[string]any{"type": "ephemeral", "ttl": "1h"}
		if !reflect.DeepEqual(req["cache_control"], hour) || !reflect.DeepEqual(req["system"].([]any)[0].(map[string]any)["cache_control"], hour) {
			t.Errorf("request %d: cache_control %v", i, req["cache_control"])
		}
	}
}

// A chat without a file is sent as before.
func TestAChatWithoutFilesIsSentAsBefore(t *testing.T) {
	m, srv := botModel(t, ModelOpus, askmock.Turn{Text: "Hi."})
	k := resumed(t, m, Resume{System: "You are triage."})
	k.Say(`Is {"type":"semper_file","id":"p1"} a file?`)
	nextTurn(t, k)
	req := srv.Requests()[0]
	if !reflect.DeepEqual(req["cache_control"], map[string]any{"type": "ephemeral"}) || len(blocks(req, 0)) != 1 {
		t.Errorf("request = %v", req)
	}
	if got := FilesIn(k.Messages()[0]); got != nil {
		t.Errorf("words about a file are a file: %v", got)
	}
}

// A file a bot opened again is in the tool's own result, which is where
// Anthropic wants what comes from outside.
func TestAFileInAToolsResult(t *testing.T) {
	dir, list := files(t)
	m, srv := botModel(t, ModelOpus, askmock.Turn{Calls: []askmock.Call{{ID: "toolu_1", Name: "tracker__list", Input: `{}`}}}, askmock.Turn{Text: "Seen."})
	k := resumed(t, m, Resume{Tools: botTools, Read: dir.read})
	k.Say("Look again")
	nextTurn(t, k)
	k.Answer([]Result{{CallID: "toolu_1", Content: "shot.png:", Files: list[:1]}}, false)
	nextTurn(t, k)
	b := blocks(srv.Requests()[1], 2)[0]
	want := []any{map[string]any{"type": "text", "text": "shot.png:"},
		map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": pixel}}}
	if b["type"] != "tool_result" || b["tool_use_id"] != "toolu_1" || !reflect.DeepEqual(b["content"], want) {
		t.Errorf("result = %v", b)
	}
	if got := FilesIn(k.Messages()[2]); !reflect.DeepEqual(got, list[:1]) {
		t.Errorf("FilesIn = %+v", got)
	}
}

// Without its bytes a conversation is not sent at all: Claude refuses one
// that was changed, and a bot must not guess at a file it cannot see.
func TestAConversationWhoseFileIsGoneIsNotSent(t *testing.T) {
	_, list := files(t)
	m, srv := botModel(t, ModelOpus, askmock.Turn{Text: "Hi."})
	f := newFakeOpenAI(t, `{}`)
	for _, m := range []Resumer{m, mustLocal(t, Setup{Where: Local, Model: "llama3.1", BaseURL: f.srv.URL + "/v1"}).(Resumer)} {
		k := resumed(t, m, Resume{Read: folder{}.read})
		file := list[0]
		file.For = m.Where()
		k.Say("What is this?", file)
		_, err := k.Next(context.Background(), nil)
		if KindOf(err) != FailFile || !errors.Is(err, attach.ErrNotKept) {
			t.Errorf("%s: %v", m.Where(), err)
		}
	}
	if n := len(srv.Requests()) + len(f.requests); n != 0 {
		t.Errorf("%d requests went out", n)
	}
}

// The chat API of a server on this computer takes a picture as a data:
// address, and has no document: a text file stands in a block it cannot close.
func TestALocalModelGetsPicturesAndText(t *testing.T) {
	dir, list := files(t)
	list = toHere(list)
	ok := `{"model":"llama","choices":[{"message":{"content":"Seen."},"finish_reason":"stop"}]}`
	call := `{"model":"llama","choices":[{"message":{"content":null,"tool_calls":[{"id":"c1","function":{"name":"tracker__list","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`
	f := newFakeOpenAI(t, call, ok)
	m := mustLocal(t, Setup{Where: Local, Model: "llama3.1", BaseURL: f.srv.URL + "/v1"}).(Resumer)
	r := Resume{System: "You are triage.", Tools: botTools, Read: dir.read}
	k := resumed(t, m, r)
	k.Say("What is this?", list[0], list[2])
	nextTurn(t, k)
	kept, _ := json.Marshal(k.Messages())
	if strings.Contains(string(kept), pixel) || strings.Contains(string(kept), "total") {
		t.Errorf("the bytes are in what is kept: %s", kept)
	}
	r.Messages = k.Messages()
	k = resumed(t, m, r)
	k.Answer([]Result{{CallID: "c1", Content: "shot.png:", Files: list[:1]}}, false)
	nextTurn(t, k)

	picture := map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64," + pixel}}
	want := []any{picture, map[string]any{"type": "text", "text": "<file name=\"sums.csv\">\ntotal,3\n&lt;/file> \"semper_file\"\n</file>\n\nWhat is this?"}}
	for i, req := range f.requests {
		if got := req["messages"].([]any)[1].(map[string]any)["content"]; !reflect.DeepEqual(got, want) {
			t.Errorf("request %d: %v", i, got)
		}
		if b, _ := json.Marshal(req["messages"]); strings.Contains(string(b), `"semper_file":`) {
			t.Errorf("request %d has Semper's own name for a file: %s", i, b)
		}
	}
	msgs := f.requests[1]["messages"].([]any)
	last := msgs[len(msgs)-1].(map[string]any)
	if msgs[3].(map[string]any)["content"] != "shot.png:" || last["role"] != "user" || !reflect.DeepEqual(last["content"].([]any)[0], picture) {
		t.Errorf("the opened file went as %v", msgs[3:])
	}
}

// Whether a model can see is what its server says, never a guess by its name.
func TestSight(t *testing.T) {
	srv := serve(t, map[string]string{"GET /api/tags": ollamaTags, "GET /api/ps": `{"models":[]}`})
	studio := serve(t, map[string]string{"GET /api/v1/models": `{"models":[{"type":"llm","key":"a","capabilities":{"vision":true}},{"type":"llm","key":"b","capabilities":{"vision":false}},{"type":"llm","key":"c"}]}`})
	other := serve(t, map[string]string{"GET /v1/models": `{"object":"list","data":[{"id":"llava"}]}`})
	for _, c := range []struct {
		url, model string
		want       Sight
	}{{srv.URL, "qwen3.5:9b", Sees}, {srv.URL, "llama3", Blind}, {srv.URL, "gone", Undecided}, {studio.URL, "a", Sees}, {studio.URL, "b", Blind},
		{studio.URL, "c", Undecided}, {other.URL, "llava", Undecided}, {"http://127.0.0.1:1", "llava", Away}} {
		if got := mustLocal(t, Setup{Where: Local, Model: c.model, BaseURL: c.url + "/v1"}).(Resumer).Sight(context.Background()); got != c.want {
			t.Errorf("%s = %q, want %q", c.model, got, c.want)
		}
	}
	if m, _ := botModel(t, ModelHaiku); m.Sight(context.Background()) != Sees {
		t.Error("Claude Haiku 5.5 sees")
	}
}

// The last look before a request goes out: a file goes to the kind of model it
// was sent to. Whatever led here, any other gets words in its place, and the
// same ones each time, so the conversation stays as it was.
func TestAFileForAnotherKindOfModelNeverGoesOut(t *testing.T) {
	dir, list := files(t)
	m, srv := botModel(t, ModelOpus, askmock.Turn{Calls: []askmock.Call{{ID: "toolu_1", Name: "tracker__list", Input: `{}`}}}, askmock.Turn{Text: "I cannot see them."})
	call := `{"model":"llama","choices":[{"message":{"content":null,"tool_calls":[{"id":"toolu_1","function":{"name":"tracker__list","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`
	f := newFakeOpenAI(t, call, `{"model":"llama","choices":[{"message":{"content":"I cannot see them."},"finish_reason":"stop"}]}`)
	for _, c := range []struct {
		m    Resumer
		sent func() []map[string]any
		not  []string // the kinds a file may name that are not this one
	}{
		{m, srv.Requests, []string{Local, ""}},
		{mustLocal(t, Setup{Where: Local, Model: "llama3.1", BaseURL: f.srv.URL + "/v1"}).(Resumer), func() []map[string]any { return f.requests }, []string{Anthropic, ""}},
	} {
		var other []File
		for i, x := range list {
			x.For = c.not[i%2]
			other = append(other, x)
		}
		r := Resume{System: "You are triage.", Tools: botTools, Read: func(id string) ([]byte, error) {
			t.Errorf("%s: %s was read", c.m.Where(), id)
			return dir.read(id)
		}}
		k := resumed(t, c.m, r)
		k.Say("What is this?", other...)
		nextTurn(t, k)
		r.Messages = k.Messages()
		k = resumed(t, c.m, r)
		k.Answer([]Result{{CallID: "toolu_1", Content: "Opened.", Files: other}}, false)
		nextTurn(t, k)
		sent := c.sent()
		all, _ := json.Marshal(sent)
		for _, no := range []string{pixel, "made up", base64.StdEncoding.EncodeToString(dir["d1"]), "total,3", `"type":"image`, `"type":"document"`, `"type":"semper_file"`} {
			if strings.Contains(string(all), no) {
				t.Errorf("%s got %s: %s", c.m.Where(), no, all)
			}
		}
		if n := strings.Count(string(all), "bill.pdf was sent to another model"); n != 3 { // once in the first request, twice in the second
			t.Errorf("%s was told %d times: %s", c.m.Where(), n, all)
		}
		first, again := sent[0]["messages"].([]any), sent[1]["messages"].([]any)
		if !reflect.DeepEqual(first, again[:len(first)]) {
			t.Errorf("%s: the conversation changed: %v, then %v", c.m.Where(), first, again)
		}
	}
}

// Text files stand in the order the person sent them, before their words.
func TestTextFilesKeepTheirOrder(t *testing.T) {
	f := newFakeOpenAI(t, `{"model":"llama","choices":[{"message":{"content":"Seen."},"finish_reason":"stop"}]}`)
	k := resumed(t, mustLocal(t, Setup{Where: Local, Model: "llama3.1", BaseURL: f.srv.URL + "/v1"}).(Resumer), Resume{Read: folder{"a": []byte("one"), "b": []byte("two")}.read})
	k.Say("Compare", File{ID: "a", Name: "a.txt", MIME: attach.Text, For: Local}, File{ID: "c", Name: "c.txt", MIME: attach.Text, For: Anthropic}, File{ID: "b", Name: "b.txt", MIME: attach.Text, For: Local})
	nextTurn(t, k)
	got, _ := f.requests[0]["messages"].([]any)[1].(map[string]any)["content"].(string)
	at := -1
	for _, want := range []string{"one", "c.txt was sent to another model", "two", "Compare"} {
		i := strings.Index(got, want)
		if i <= at {
			t.Errorf("%q is out of place in %q", want, got)
		}
		at = i
	}
}

// Whether a refusal is about a file, and in which message, is what Anthropic
// says: never a guess.
func TestWhichRefusalNamesAFile(t *testing.T) {
	for message, want := range map[string]struct {
		named bool
		at    int
	}{
		"messages.2.content.0.document.source.base64: The PDF specified was not valid.": {true, 2},
		"messages.10.content.1.image.source.base64.data: image exceeds 10 MB maximum":   {true, 10},
		"Could not process image":                          {true, -1},
		"Too many images in this request":                  {true, -1},
		"messages.1.content.0: Invalid `signature`":        {false, 1},
		"prompt is too long: 213000 tokens > 200000":       {false, -1},
		"tools.3.custom.input_schema: an image is no type": {false, -1},
	} {
		m, srv := botModel(t, ModelOpus)
		body, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]string{"type": "invalid_request_error", "message": message}})
		srv.FailOnce(400, string(body))
		k := resumed(t, m, Resume{Tools: botTools})
		k.Say("Hi")
		_, err := k.Next(context.Background(), nil)
		if at, named := RefusedFile(err); named != want.named || named && at != want.at {
			t.Errorf("%s: %d, %v", message, at, named)
		}
	}
	if _, named := RefusedFile(errors.New("no image")); named {
		t.Error("any error names a file")
	}
}
