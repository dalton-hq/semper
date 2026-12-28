package bots

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/askmodel/askmock"
	"github.com/dalton-hq/semper/internal/attach"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// noKey fails a send at once: Semper does not try it again by itself.
const noKey = `{"type":"error","error":{"type":"authentication_error","message":"no"}}`

// pdf is a document of its own for each n.
func pdf(n int) []byte { return fmt.Appendf(nil, "%%PDF-1.7 number %d\n", n) }

// heavy says that each file is 11 MB: two of them are more than one
// conversation holds.
type heavy struct{ *attach.Store }

func (h heavy) Meta(id string) (attach.Meta, error) {
	m, err := h.Store.Meta(id)
	m.Size = 11 << 20
	return m, err
}

func (r *rig) heavyFiles() {
	r.halt()
	r.opt.Files = heavy{r.files}
	r.start()
}

// The model did not get the message, and the person sends the same thing once
// more. It goes, and the file goes with it once.
func TestAttachingAgainAfterASendThatFailed(t *testing.T) {
	t.Parallel()
	for _, big := range []bool{false, true} {
		r := newRig(t, askmock.Turn{Text: "Hello."}, askmock.Turn{Text: "It says 12 euros."})
		if big {
			r.heavyFiles()
		}
		r.sends("", "Hi")
		bill := r.keep("bill.pdf", pdf(1))
		r.srv.Fail(401, noKey)
		r.sends(r.chat(), "Read this", bill)
		r.srv.Fail(0, "")
		if err := r.send(r.chat(), "Read this, please", bill); err != nil {
			t.Errorf("big %v: %v", big, err)
			continue
		}
		if got := r.kinds(len(r.srv.Requests()) - 1); got != "user: text | assistant: text | user: document text" {
			t.Errorf("big %v: sent %s", big, got)
		}
		if h := r.heard(); !strings.Contains(h, "Read this\\n") || !strings.Contains(h, "Read this, please") {
			t.Errorf("big %v: heard %.600s", big, h)
		}
	}
}

// A file the conversation has is not sent, or paid for, a second time. The bot
// knows which one is meant, also by another name.
func TestAttachingAFileTheChatHas(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "Read it."}, askmock.Turn{Text: "Still 12."}, askmock.Turn{Text: "The same."})
	r.heavyFiles()
	data := pdf(1)
	r.sends("", "Read this", r.keep("bill.pdf", data))
	r.sends(r.chat(), "And again", r.keep("bill.pdf", data))
	if got := r.kinds(1); got != "user: document text | assistant: text | user: text" {
		t.Errorf("sent %s", got)
	}
	if h := r.heard(); !strings.Contains(h, `\"bill.pdf\" is a file you have already`) {
		t.Errorf("heard %.600s", h)
	}
	r.sends(r.chat(), "Under its new name", r.keep("may.pdf", data))
	if h := r.heard(); !strings.Contains(h, `\"may.pdf\" is a file you have already: \"bill.pdf\"`) {
		t.Errorf("heard %.600s", h)
	}
}

func refused(message string) string {
	b, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]string{"type": "invalid_request_error", "message": message}})
	return string(b)
}

// A refusal that names no file is not the file's: the chat goes on in a new
// conversation, and the file goes with it.
func TestAGoodFileIsNotBlamedForAnOldConversation(t *testing.T) {
	t.Parallel()
	for _, why := range []string{"messages.1.content.0: Invalid `signature` in `thinking` block", "prompt is too long: 213000 tokens > 200000 maximum",
		"messages.0.content.0.image.source.base64.data: At least one of the image dimensions exceed max allowed size"} { // that one is an older picture
		r := newRig(t, askmock.Turn{Text: "Hello."}, askmock.Turn{Text: "It says 12 euros."})
		r.sends("", "Hi")
		r.srv.FailOnce(400, refused(why))
		r.sends(r.chat(), "Read this", r.keep("good.pdf", pdf(1)))
		if got := r.kinds(len(r.srv.Requests()) - 1); got != "user: document text" || !strings.HasSuffix(r.story(), "bot: It says 12 euros. END done") {
			t.Errorf("%s: sent %s; the chat is\n%s", why, got, r.story())
		}
	}
}

// Refused once more, with nothing before it: the file does not stay in the
// chat's way. It is not called damaged, since nobody knows.
func TestAFileInARequestNobodyExplains(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "Hello."}, askmock.Turn{Text: "Fine."})
	r.sends("", "Hi")
	r.srv.Fail(400, refused("Something is wrong."))
	r.sends(r.chat(), "Read this", r.keep("good.pdf", pdf(1)))
	r.srv.Fail(0, "")
	if s := r.story(); !strings.HasSuffix(s, "note: Anthropic refused the request, and Semper does not know why. Write to the bot to try again, or start a new chat. The bot has not read good.pdf, so attach it again. END failed") {
		t.Errorf("the chat is\n%s", s)
	}
	if n := len(r.srv.Requests()); n != 3 {
		t.Errorf("%d requests, want the first, the refused one and one anew", n)
	}
	r.sends(r.chat(), "Never mind")
	if got := r.kinds(3); got != "user: text" || !strings.HasSuffix(r.story(), "bot: Fine. END done") {
		t.Errorf("sent %s; the chat is\n%s", got, r.story())
	}
	// Too long by itself is the file's: say what helps.
	r = newRig(t)
	r.srv.Fail(400, refused("prompt is too long: 213000 tokens > 200000 maximum"))
	r.sends("", "Read this", r.keep("long.pdf", pdf(1)))
	if s := r.story(); !strings.Contains(s, "did not take long.pdf") || !strings.Contains(s, "too long") {
		t.Errorf("the chat is\n%s", s)
	}
}

// A small model's chat that is nearly full is no fault of a short file.
func TestAShortFileInAFullChatOfAModelHere(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.models.setup = askmodel.Setup{Where: askmodel.Local, Model: "small:4b", BaseURL: localServer(t, `,"vision"`, func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Messages []json.RawMessage `json:"messages"`
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		used := 900
		if len(body.Messages) > 3 { // with what was said before, it is over
			used = 5000
		}
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":"Fine."},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"completion_tokens":3}}`, used)
	})}
	r.sends("", "Hi")
	r.sends(r.chat(), "Read this", r.keep("a.txt", []byte("short")))
	if s := r.story(); !strings.HasSuffix(s, "bot: Fine. END done") {
		t.Errorf("the chat is\n%s", s)
	}
}

// Files that wait unread leave no room. What to do depends on whether an
// answer is coming.
func TestNoRoomNextToAFileTheBotHasNotRead(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "Hello."}, askmock.Turn{Text: "May: 12."}, askmock.Turn{Text: "June: 13."})
	r.heavyFiles()
	r.sends("", "Hi")
	may, june := r.keep("may.pdf", pdf(1)), r.keep("june.pdf", pdf(2))
	r.srv.Fail(401, noKey)
	r.sends(r.chat(), "Read this", may)
	r.srv.Fail(0, "")
	err := r.send(r.chat(), "And this", june)
	if !errors.Is(err, provider.ErrRefused) || err.Error() != "The bot has not read may.pdf yet, and has no room for more next to it. Write to it without a file, so it reads that first. Then send these." {
		t.Errorf("while nothing runs: %v", err)
	}
	r.sends(r.chat(), "Go on") // as told
	r.sends(r.chat(), "And this", june)
	if got := r.kinds(len(r.srv.Requests()) - 1); !strings.HasSuffix(got, "user: document text") {
		t.Errorf("sent %s", got)
	}

	r = newRig(t, calls(toolAsk, `{"question":"Which one?"}`), calls(toolAsk, `{"question":"Which one?"}`))
	r.heavyFiles()
	free := r.fill()
	defer free()
	if err := r.rt.Say(t.Context(), r.bot.ID, "", "Read this", "", "n8", r.keep("may.pdf", pdf(1))); err != nil {
		t.Fatal(err)
	}
	r.waitsForASlot()
	if err := r.rt.Say(t.Context(), r.bot.ID, r.chat(), "And this", "", "n9", r.keep("june.pdf", pdf(2))); !errors.Is(err, provider.ErrRefused) || !strings.Contains(err.Error(), "Wait for its answer") {
		t.Errorf("while it works: %v", err)
	}
}

// A file that waited for a model on this computer is no reason to leave out
// the same one, attached again for Claude.
func TestAttachingAgainForAnotherModel(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "Seen."})
	small := newHere(t)
	small.fail(true)
	r.models.setup = small.Setup
	shot := r.keep("shot.png", png(1))
	r.sends("", "Look", shot)
	r.models.setup = claude
	r.sends(r.chat(), "Look, then", shot)
	if got := r.kinds(0); got != "user: image text" {
		t.Errorf("sent %s", got)
	}
	s := session{Said: []word{{Files: []fact.Attachment{shot}, For: askmodel.Local}, {Files: []fact.Attachment{shot}, For: askmodel.Anthropic}, {Files: []fact.Attachment{shot}, For: askmodel.Anthropic}}}
	if got := s.newFiles(); len(got) != 2 {
		t.Errorf("counted %+v", got)
	}
}
