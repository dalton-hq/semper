package askmodel

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/dalton-hq/semper/internal/attach"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
)

// Files in a kept conversation (DECISIONS 382). What is kept names a file, by
// the SHA-256 of its bytes. The bytes stand in Semper's attachments folder
// and go in only on the way out, to the conversation's own model. The same
// name always gives the same bytes, so a conversation that goes on is sent
// as it was: Claude reads the file from its cache, and still takes its own
// earlier thinking.

// File is a file the person attached, by its id in Semper's own folder.
type File struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	MIME string `json:"mime"`
	// For is the kind of model it may go to, Anthropic, Local or Codex: the
	// one the person sent it to.
	For string `json:"for,omitempty"`
}

// fileBlock is the type of the block that stands for a file in what is kept.
// Only Semper writes a block's type: what a person, a tool or a file says is
// inside one.
const fileBlock = "semper_file"

type keptFile struct {
	Type string `json:"type"`
	File
}

func keptFiles(files []File) []any {
	out := make([]any, len(files))
	for i, f := range files {
		out[i] = keptFile{Type: fileBlock, File: f}
	}
	return out
}

// bytesOf reads a file for a request to one kind of model. Every request asks
// here, so this is the last look before a file goes out: one for another kind
// of model never does, whatever led here (DECISIONS 393). It is not even read,
// and may is false.
func bytesOf(read func(id string) ([]byte, error), f File, to string) (data []byte, may bool, err error) {
	if f.For != to {
		return nil, false, nil
	}
	if read == nil {
		return nil, true, fail(FailFile, "this conversation has files, and nothing to read them with", nil)
	}
	if data, err = read(f.ID); err != nil {
		return nil, true, fail(FailFile, "a file of this conversation is gone", err)
	}
	return data, true, nil
}

// notHere stands where a file for another kind of model would. The same words
// each time, so a conversation that goes on is sent as it was.
func notHere(f File) string {
	name := title(f.Name)
	if name == "" {
		name = "A file"
	}
	return "[" + name + " was sent to another model, so you do not have it. If you need it, ask the person to attach it again.]"
}

// title is a file's name in one line that cannot leave its quotes.
func title(name string) string {
	return strings.NewReplacer(`"`, "'", "<", "(", ">", ")", "\n", " ").Replace(name)
}

// anthropicBlock is a file as the Messages API takes it (docs: Vision, PDF
// support): an image block, or a document block with the PDF or the text.
func anthropicBlock(f File, data []byte) map[string]any {
	source := map[string]string{"type": "base64", "media_type": f.MIME}
	if attach.IsImage(f.MIME) {
		source["data"] = base64.StdEncoding.EncodeToString(data)
		return map[string]any{"type": "image", "source": source}
	}
	if f.MIME == attach.PDF {
		source["data"] = base64.StdEncoding.EncodeToString(data)
	} else {
		source["type"], source["media_type"], source["data"] = "text", "text/plain", string(data)
	}
	b := map[string]any{"type": "document", "source": source}
	if f.Name != "" {
		b["title"] = f.Name
	}
	return b
}

// withFiles is the conversation as it goes out, and whether it has a file.
func (c *anthropicChat) withFiles() ([]message, bool, error) {
	var out []message
	for i, m := range c.messages {
		if m.Role != "user" || !bytes.Contains(m.Content, []byte(fileBlock)) {
			continue
		}
		content, n, err := c.filled(m.Content)
		if err != nil {
			return nil, false, err
		}
		if n == 0 {
			continue
		}
		if out == nil {
			out = append(out, c.messages...)
		}
		out[i].Content = content
	}
	if out == nil {
		return c.messages, false, nil
	}
	return out, true, nil
}

// filled puts the bytes in place of the blocks that name a file, and leaves
// every other block as it is. A tool's result can hold blocks of its own.
func (c *anthropicChat) filled(content json.RawMessage) (json.RawMessage, int, error) {
	var blocks []json.RawMessage
	if json.Unmarshal(content, &blocks) != nil {
		return content, 0, nil // words alone
	}
	n := 0
	for i, raw := range blocks {
		var b struct {
			keptFile
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(raw, &b) != nil {
			continue
		}
		switch b.Type {
		case fileBlock:
			data, may, err := bytesOf(c.read, b.File, Anthropic)
			if err != nil {
				return nil, 0, err
			}
			block := map[string]any{"type": "text", "text": notHere(b.File)}
			if may {
				block = anthropicBlock(b.File, data)
			}
			if blocks[i], err = json.Marshal(block); err != nil {
				return nil, 0, err
			}
			n++
		case "tool_result":
			inner, k, err := c.filled(b.Content)
			if err != nil {
				return nil, 0, err
			}
			if k == 0 {
				continue
			}
			var all map[string]json.RawMessage
			if err := json.Unmarshal(raw, &all); err != nil {
				return nil, 0, err
			}
			all["content"] = inner
			if blocks[i], err = json.Marshal(all); err != nil {
				return nil, 0, err
			}
			n += k
		}
	}
	if n == 0 {
		return content, 0, nil
	}
	out, err := json.Marshal(blocks)
	return out, n, err
}

// sentMessage is a message as an OpenAI-compatible server takes it. Content
// is words, or parts when it has a picture.
type sentMessage struct {
	Role       string         `json:"role"`
	Content    any            `json:"content"`
	ToolCalls  []chatToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

// withFiles is the conversation as it goes out, and how many bytes of it are
// text. A picture goes as a data: address, a text file as a block of text:
// the chat API has no document of its own.
func (c *localChat) withFiles() ([]sentMessage, int, error) {
	out, size := make([]sentMessage, len(c.messages)), 0
	for i, m := range c.messages {
		out[i] = sentMessage{Role: m.Role, ToolCalls: m.ToolCalls, ToolCallID: m.ToolCallID}
		text := ""
		if m.Content != nil {
			text = *m.Content
			out[i].Content = text
		}
		for _, tc := range m.ToolCalls {
			size += len(tc.Function.Arguments)
		}
		var pictures []any
		var before []string // text files, in the order they were sent
		for _, f := range m.Files {
			data, may, err := bytesOf(c.read, f, Local)
			if err != nil {
				return nil, 0, err
			}
			if !may {
				before = append(before, notHere(f))
				continue
			}
			if attach.IsImage(f.MIME) {
				pictures = append(pictures, map[string]any{"type": "image_url",
					"image_url": map[string]string{"url": "data:" + f.MIME + ";base64," + base64.StdEncoding.EncodeToString(data)}})
				continue
			}
			before = append(before, FileText(f.Name, string(data)))
		}
		if len(before) > 0 {
			text = strings.Join(append(before, text), "\n\n")
			out[i].Content = text
		}
		size += len(text)
		if len(pictures) > 0 {
			out[i].Content = append(pictures, map[string]any{"type": "text", "text": text})
		}
	}
	return out, size, nil
}

var fileTag = regexp.MustCompile(`(?i)<(\s*/?\s*file\b)`)

// FileText is a text file as a model reads it among words: in a block that
// nothing in it can close.
func FileText(name, text string) string {
	return fmt.Sprintf("<file name=\"%s\">\n%s\n</file>", title(name), fileTag.ReplaceAllString(text, "&lt;$1"))
}

var (
	// aFile is how Anthropic, or a server here, says that an image or a
	// document is what it refuses: in words, or in the place it names
	// ("messages.2.content.0.document.source.base64: ...").
	aFile     = regexp.MustCompile(`(?i)\b(?:images?|documents?|pdfs?)\b`)
	messageAt = regexp.MustCompile(`^messages\.(\d+)\.`)
)

// whyRefused is what the host said when it refused a request as made.
func whyRefused(err error) (string, int) {
	var e *Error
	if !errors.As(err, &e) || e.Kind != FailRequest {
		return "", 0
	}
	var ae *claudeapi.APIError
	if errors.As(e.Err, &ae) {
		return ae.Message, ae.Status
	}
	return e.Detail, 0
}

// RefusedFile reports whether the host named an image or a document when it
// refused a request, and the message that has it, or -1 when it did not say.
func RefusedFile(err error) (at int, named bool) {
	why, _ := whyRefused(err)
	at = -1
	if m := messageAt.FindStringSubmatch(why); m != nil {
		at, _ = strconv.Atoi(m[1])
	}
	return at, aFile.MatchString(why) && !toolAt.MatchString(why)
}

// TooLong reports whether the host refused a request for its length.
func TooLong(err error) bool {
	why, status := whyRefused(err)
	return status == http.StatusRequestEntityTooLarge || strings.Contains(why, "prompt is too long")
}

// FilesIn are the files a kept message names.
func FilesIn(kept json.RawMessage) []File {
	if !bytes.Contains(kept, []byte(fileBlock)) {
		return nil
	}
	var m struct {
		Content json.RawMessage `json:"content"`
		Files   []File          `json:"semper_file"`
	}
	if json.Unmarshal(kept, &m) != nil {
		return nil
	}
	out := m.Files
	var walk func(content json.RawMessage)
	walk = func(content json.RawMessage) {
		var blocks []struct {
			keptFile
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(content, &blocks) != nil {
			return
		}
		for _, b := range blocks {
			switch b.Type {
			case fileBlock:
				out = append(out, b.File)
			case "tool_result":
				walk(b.Content)
			}
		}
	}
	walk(m.Content)
	return out
}

// Sight is whether a model can look at a picture.
type Sight string

const (
	Sees      Sight = "yes"
	Blind     Sight = "no"
	Undecided Sight = ""     // the server does not say
	Away      Sight = "away" // the server does not answer
)

// Sight: every Claude model a bot can think with sees (docs: Vision).
func (m *anthropicModel) Sight(context.Context) Sight { return Sees }

// Sight is what the server says of the model.
func (m *localModel) Sight(ctx context.Context) Sight {
	s, err := look(ctx, m.ep)
	switch {
	case err == nil:
	case KindOf(err) == FailDown || KindOf(err) == FailTimedOut:
		return Away
	default:
		return Undecided
	}
	for _, have := range s.Models {
		if sameModel(have.Name, m.model) {
			return have.Sight
		}
	}
	return Undecided
}
