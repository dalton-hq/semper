package claude

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/dalton-hq/semper/internal/attach"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// Files with a message (DECISIONS 135, docs/CLAUDE_API.md 1.10). A
// user.message takes image blocks (PNG, JPEG, GIF, WebP) and document blocks
// (a PDF, or plain text) with their bytes in base64 (Docs: Send Events). Claude
// echoes them back in the event, so the adapter keeps each block's SHA-256 and
// size in the entry in place of its bytes: an entry stays small, and the
// thread shows the image from Semper's own folder when Semper sent it.

// attachLimits: Claude takes images up to 5 MB once in base64 (so 3.75 MiB of
// bytes), and a request up to 32 MB; Semper keeps a message to 20 MiB of
// files and a document to 10 MiB.
var attachLimits = provider.AttachLimits{Name: "Claude", Types: attach.Types, MaxFiles: attach.MaxFiles,
	MaxImageBytes: 3_932_160, MaxFileBytes: 10 << 20, MaxTotalBytes: 20 << 20}

// Fields Semper puts in a block in place of its bytes.
const (
	keptSHA  = "semper_sha256"
	keptSize = "semper_bytes"
)

func fileBlock(f provider.Attachment) map[string]any {
	switch {
	case attach.IsImage(f.MIME):
		return map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": f.MIME, "data": base64.StdEncoding.EncodeToString(f.Data)}}
	case f.MIME == attach.PDF:
		b := map[string]any{"type": "document", "source": map[string]any{"type": "base64", "media_type": attach.PDF, "data": base64.StdEncoding.EncodeToString(f.Data)}}
		if f.Name != "" {
			b["title"] = f.Name
		}
		return b
	}
	// Markdown, CSV and JSON go as plain text, which is what they are.
	b := map[string]any{"type": "document", "source": map[string]any{"type": "text", "media_type": "text/plain", "data": string(f.Data)}}
	if f.Name != "" {
		b["title"] = f.Name
	}
	return b
}

// withoutFileData returns a user.message event with each image's and
// document's bytes replaced by their SHA-256 and size. Every other event, and
// a message without files, is returned as it came.
func withoutFileData(ev json.RawMessage) json.RawMessage {
	var e map[string]json.RawMessage
	if json.Unmarshal(ev, &e) != nil || string(e["type"]) != `"user.message"` {
		return ev
	}
	var blocks []map[string]any
	if json.Unmarshal(e["content"], &blocks) != nil {
		return ev
	}
	changed := false
	for _, b := range blocks {
		src, _ := b["source"].(map[string]any)
		data, ok := src["data"].(string)
		if (b["type"] != "image" && b["type"] != "document") || !ok || data == "" {
			continue
		}
		raw := []byte(data)
		if src["type"] == "base64" {
			d, err := base64.StdEncoding.DecodeString(data)
			if err != nil {
				continue
			}
			raw = d
		}
		sum := sha256.Sum256(raw)
		src["data"], src[keptSHA], src[keptSize] = "", hex.EncodeToString(sum[:]), len(raw)
		changed = true
	}
	if !changed {
		return ev
	}
	c, err := json.Marshal(blocks)
	if err != nil {
		return ev
	}
	e["content"] = c
	out, err := json.Marshal(e)
	if err != nil {
		return ev
	}
	return out
}

// messageKey is what ties a user.message back to a send: its text, then the
// SHA-256 of each file it carries, from the bytes or from the fields
// withoutFileData left.
func messageKey(content json.RawMessage) string {
	var blocks []struct {
		Type   string `json:"type"`
		Text   string `json:"text"`
		Source struct {
			Type string `json:"type"`
			Data string `json:"data"`
			SHA  string `json:"semper_sha256"`
		} `json:"source"`
	}
	json.Unmarshal(content, &blocks)
	var text, ids []string
	for _, b := range blocks {
		switch b.Type {
		case "text":
			text = append(text, b.Text)
		case "image", "document":
			id := b.Source.SHA
			if id == "" && b.Source.Data != "" {
				raw := []byte(b.Source.Data)
				if b.Source.Type == "base64" {
					raw, _ = base64.StdEncoding.DecodeString(b.Source.Data)
				}
				sum := sha256.Sum256(raw)
				id = hex.EncodeToString(sum[:])
			}
			ids = append(ids, id)
		}
	}
	return strings.Join(text, "\n") + filesKey(ids)
}

// sentKey is messageKey for what Semper sends.
func sentKey(text string, files []provider.Attachment) string {
	ids := make([]string, len(files))
	for i, f := range files {
		ids[i] = f.ID
	}
	if strings.TrimSpace(text) == "" {
		text = ""
	}
	return text + filesKey(ids)
}

func filesKey(ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	return "\x00" + strconv.Itoa(len(ids)) + ":" + strings.Join(ids, ",")
}

func factsOf(list []provider.Attachment) []fact.Attachment {
	out := make([]fact.Attachment, len(list))
	for i, f := range list {
		out[i] = f.Attachment
	}
	return out
}
