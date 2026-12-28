package grokofficial

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

// linkVector is one row of testdata/deeplinks/grokbot.json. The web app's builder
// (web/src/lib/deeplinks.ts) is tested against the same file, so both make
// exactly the same links (DECISIONS 182).
type linkVector struct {
	Name   string `json:"name"`
	ID     string `json:"id"`
	Text   string `json:"text"`
	Link   string `json:"link"`
	Error  string `json:"error"`
	Length int    `json:"length"`
}

var linkErrors = map[string]error{
	"bot-id":        ErrLinkAgentID,
	"empty-text":    ErrLinkEmptyText,
	"text-too-long": ErrLinkTextTooLong,
	"link-too-long": ErrLinkTooLong,
}

func TestPromptLinksAreGrokBotsDocumentedShape(t *testing.T) {
	b, err := os.ReadFile("../../../testdata/deeplinks/grokbot.json")
	if err != nil {
		t.Fatal(err)
	}
	var vs []linkVector
	if err := json.Unmarshal(b, &vs); err != nil {
		t.Fatal(err)
	}
	if len(vs) < 15 {
		t.Fatalf("%d vectors, want the whole table", len(vs))
	}
	for _, v := range vs {
		t.Run(v.Name, func(t *testing.T) {
			got, err := PromptLink(v.ID, v.Text)
			if v.Error != "" {
				want := linkErrors[v.Error]
				if want == nil {
					t.Fatalf("unknown error %q in the vectors", v.Error)
				}
				if !errors.Is(err, want) || got != "" {
					t.Fatalf("PromptLink = %q, %v; want %v", got, err, want)
				}
				return
			}
			if err != nil || got != v.Link {
				t.Fatalf("PromptLink = %q, %v\nwant %q", got, err, v.Link)
			}
			if len(got) != v.Length || len(got) > MaxLinkLength {
				t.Errorf("length %d, want %d and at most %d", len(got), v.Length, MaxLinkLength)
			}
			// Only the documented route and parameters, always with the agent.
			if !strings.HasPrefix(got, "grokbot://app/v1/prompt?id=") {
				t.Errorf("%q is not the documented prompt route with an agent", got)
			}
		})
	}
}

func TestAgentLinkOpensTheChatWithNothingFilledIn(t *testing.T) {
	if got, err := AgentLink("demo-blog"); err != nil || got != "grokbot://app/v1/prompt?id=demo-blog" {
		t.Errorf("AgentLink = %q, %v", got, err)
	}
	if _, err := AgentLink("../x"); !errors.Is(err, ErrLinkAgentID) {
		t.Errorf("a bad id: %v, want ErrLinkAgentID", err)
	}
}

func TestLinkTextIsWhatGrokBotFillsIn(t *testing.T) {
	if got := LinkText("one\ntwo\tthree\u0085four"); got != "one two three four" {
		t.Errorf("LinkText = %q", got)
	}
	if got := LinkText("a\xffb"); got != "a\uFFFDb" {
		t.Errorf("bytes that are not UTF-8: %q", got)
	}
}
