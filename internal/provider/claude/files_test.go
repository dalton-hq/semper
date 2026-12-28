package claude

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/attach"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	cnorm "github.com/dalton-hq/semper/internal/provider/claude/normalize"
)

// Every test here talks to claudemock. Never to Anthropic.

func file(name, mime string, data []byte) provider.Attachment {
	sum := sha256.Sum256(data)
	return provider.Attachment{Attachment: fact.Attachment{ID: hex.EncodeToString(sum[:]), Name: name, MIME: mime, Size: int64(len(data))}, Data: data}
}

// TestASendWithFilesGoesAsBlocksAndComesBackWithoutBytes: images and
// documents go as Claude's blocks (DECISIONS 135); the entry Semper records
// keeps each block's SHA-256 and size instead of its bytes, and the fact
// names the files by it.
func TestASendWithFilesGoesAsBlocksAndComesBackWithoutBytes(t *testing.T) {
	e := newEnv(t)
	shot := file("shot.png", attach.PNG, bytes.Repeat([]byte("p"), 4000))
	pdf := file("plan.pdf", attach.PDF, []byte("%PDF-1.7 fake"))
	md := file("notes.md", attach.Markdown, []byte("# Notes"))
	d, err := e.a.Send(context.Background(), provider.SendRequest{BotID: agentID, Text: "What is wrong?", Nonce: "n1", Attachments: []provider.Attachment{shot, pdf, md}})
	if err != nil || d != provider.DeliveryAccepted {
		t.Fatalf("send = %v, %v", d, err)
	}
	if len(e.m.Files) != 3 || e.m.Files[0].Type != "image" || !bytes.Equal(e.m.Files[0].Data, shot.Data) ||
		e.m.Files[1].MediaType != "application/pdf" || e.m.Files[1].Title != "plan.pdf" ||
		e.m.Files[2].MediaType != "text/plain" || string(e.m.Files[2].Data) != "# Notes" {
		t.Fatalf("files = %+v", e.m.Files)
	}
	page, err := e.a.Fetch(context.Background(), agentID, provider.Cursor{}, provider.FetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var user *provider.RawEntry
	for i := range page.Entries {
		if strings.Contains(string(page.Entries[i].JSON), `"user.message"`) {
			user = &page.Entries[i]
		}
	}
	if user == nil {
		t.Fatal("no user message read")
	}
	if len(user.JSON) > 2000 || strings.Contains(string(user.JSON), "cHBwcHBw") {
		t.Fatalf("the entry carries the bytes (%d bytes): %.300s", len(user.JSON), user.JSON)
	}
	f := cnormEntry(user.JSON)
	if f.Text != "What is wrong?" || len(f.Attachments) != 3 || f.Attachments[0].ID != shot.ID || f.Attachments[0].Size != 4000 ||
		f.Attachments[1].Name != "plan.pdf" || f.Attachments[2].ID != md.ID {
		t.Fatalf("fact = %q %+v", f.Text, f.Attachments)
	}

	// A file alone needs no text.
	if d, err := e.a.Send(context.Background(), provider.SendRequest{BotID: agentID, Nonce: "n2", Attachments: []provider.Attachment{shot}}); err != nil || d != provider.DeliveryAccepted {
		t.Fatalf("file only = %v, %v", d, err)
	}
}

// TestALostSendWithFilesIsFoundByItsFiles: the same text with other files is
// another message.
func TestALostSendWithFilesIsFoundByItsFiles(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.send("n0", "start")
	a := file("a.png", attach.PNG, []byte("aaaa"))
	b := file("b.png", attach.PNG, []byte("bbbb"))
	if _, err := e.a.Send(ctx, provider.SendRequest{BotID: agentID, Text: "look", Nonce: "n1", Attachments: []provider.Attachment{a}}); err != nil {
		t.Fatal(err)
	}
	e.m.LoseNextAnswer()
	if d, _ := e.a.Send(ctx, provider.SendRequest{BotID: agentID, Text: "look", Nonce: "n2", Attachments: []provider.Attachment{b}}); d == provider.DeliveryAccepted {
		t.Fatal("a lost answer was accepted")
	}
	if d, _ := e.a.SendStatus(ctx, agentID, "n2"); d != provider.DeliveryAccepted {
		t.Errorf("status = %v, want accepted: the message with b.png arrived", d)
	}
}

func TestClaudeRefusesFilesOverItsLimits(t *testing.T) {
	e := newEnv(t)
	big := file("big.png", attach.PNG, make([]byte, 4<<20))
	d, err := e.a.Send(context.Background(), provider.SendRequest{BotID: agentID, Text: "x", Nonce: "n1", Attachments: []provider.Attachment{big}})
	if d != provider.DeliveryRejected || err == nil || err.Error() != "big.png is 4 MB; Claude takes images up to 3.8 MB." {
		t.Fatalf("send = %v, %v", d, err)
	}
	if len(e.m.Messages) != 0 {
		t.Fatal("something was sent")
	}
	if l := e.a.Capabilities().Attach; !l.Images() || !l.Files() || l.MaxImageBytes != 3_932_160 {
		t.Fatalf("limits = %+v", l)
	}
}

func cnormEntry(raw []byte) fact.Fact {
	return cnorm.Entry(raw, time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC))
}
