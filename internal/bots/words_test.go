package bots

import (
	"testing"

	"github.com/dalton-hq/semper/internal/askmodel"
)

// A model with too little room says how much it has and how to give it more (DECISIONS 363).
func TestWhyNotSaysHowToGiveAModelRoom(t *testing.T) {
	s := askmodel.Setup{Where: askmodel.Local, Model: "qwen3.5:9b", BaseURL: "http://127.0.0.1:11434/v1"}
	for _, tc := range []struct{ server, want string }{
		{"Ollama", "qwen3.5:9b can read only 4,096 tokens at once, and this chat no longer fits. Raise the context length in Ollama's settings: 64,000 suits agents. Then write to the bot to go on."},
		{"", "qwen3.5:9b can read only 4,096 tokens at once, and this chat no longer fits. Raise the context length in the model server's settings: 64,000 suits agents. Then write to the bot to go on."},
	} {
		if got := whyNot(&askmodel.Error{Kind: askmodel.FailRoom, Room: 4096, Server: tc.server}, s); got != tc.want {
			t.Errorf("got  %q\nwant %q", got, tc.want)
		}
	}
}
