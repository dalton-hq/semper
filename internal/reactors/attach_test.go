package reactors

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/attach"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

func queuedWithFiles(nonce string, files ...fact.Attachment) engine.OutboxRow {
	body, _ := json.Marshal(engine.SendBody{Text: "look", Attachments: files})
	return engine.OutboxRow{Nonce: nonce, Provider: "hermes", BotID: "b1", Kind: engine.CommandSend, Body: body, State: engine.OutboxQueued}
}

func deliverWithFiles(t *testing.T, p *scriptedProvider, files func(string) ([]byte, error), rows ...engine.OutboxRow) *memOutbox {
	t.Helper()
	m := &memOutbox{rows: map[string]engine.OutboxRow{}}
	for _, r := range rows {
		m.rows[r.Nonce] = r
	}
	o := NewOutbox(OutboxOptions{Provider: p, Pending: m.pending, Save: m.save, Name: "Hermes", Files: files,
		Sleep: func(context.Context, time.Duration) error { return nil }})
	if err := o.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	return m
}

// TestASendCarriesItsFilesBytes: the outbox reads each file from the folder
// for the one delivery (DECISIONS 133) and hands it to the provider.
func TestASendCarriesItsFilesBytes(t *testing.T) {
	f := fact.Attachment{ID: strings.Repeat("a", 64), Name: "shot.png", MIME: attach.PNG, Size: 3}
	p := &scriptedProvider{sends: []answer{{provider.DeliveryUnknown, nil}, {provider.DeliveryAccepted, nil}},
		statuses: []answer{{provider.DeliveryNotFound, nil}}}
	reads := 0
	m := deliverWithFiles(t, p, func(id string) ([]byte, error) {
		reads++
		if id != f.ID {
			return nil, attach.ErrNotKept
		}
		return []byte("png"), nil
	}, queuedWithFiles("n1", f))
	if r := m.row("n1"); r.Result != engine.SendAccepted {
		t.Fatalf("row = %+v", r)
	}
	if len(p.sent) != 2 {
		t.Fatalf("sent %d times", len(p.sent))
	}
	for _, req := range p.sent {
		if len(req.Attachments) != 1 || string(req.Attachments[0].Data) != "png" || req.Attachments[0].Name != "shot.png" {
			t.Fatalf("attachments = %+v", req.Attachments)
		}
	}
	if reads != 1 {
		t.Errorf("read the file %d times, want once for both tries", reads)
	}
}

// TestASendWhoseFileIsGoneIsRefusedBeforeAnyCall: nothing goes to the
// provider, and the line says what to do.
func TestASendWhoseFileIsGoneIsRefusedBeforeAnyCall(t *testing.T) {
	f := fact.Attachment{ID: strings.Repeat("b", 64), Name: "plan.pdf", MIME: attach.PDF, Size: 3}
	p := &scriptedProvider{}
	m := deliverWithFiles(t, p, func(string) ([]byte, error) { return nil, attach.ErrNotKept }, queuedWithFiles("n1", f))
	r := m.row("n1")
	if r.Result != engine.SendRejected || r.LastError != "Semper no longer has plan.pdf on this computer, so the message was not sent. Attach it again." {
		t.Fatalf("row = %+v", r)
	}
	if len(p.sent) != 0 {
		t.Fatal("the provider was called")
	}
	m = deliverWithFiles(t, &scriptedProvider{}, nil, queuedWithFiles("n2", f))
	if r := m.row("n2"); r.Result != engine.SendRejected {
		t.Fatalf("without a folder: %+v", r)
	}
}
