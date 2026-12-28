package daemon

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
)

// TestAScreenshotGoesToTheAgentAndShowsInTheThread is the whole path against
// the fake Claude (DECISIONS 133, 135): the app keeps a pasted screenshot,
// sends it with a message, the outbox sends both to the agent, the person's
// message in the thread shows it, and the daemon serves it from its own
// address.
func TestAScreenshotGoesToTheAgentAndShowsInTheThread(t *testing.T) {
	dir := shortDir(t)
	r, mock := startOn(t, dir, nil)
	cookie := signIn(t, r)
	client := apiClient(r, cookie)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var shot bytes.Buffer
	png.Encode(&shot, image.NewRGBA(image.Rect(0, 0, 40, 30)))
	up, err := client.UploadAttachment(ctx, connect.NewRequest(&semperv1.UploadAttachmentRequest{Name: "Screenshot 2026-11-16 at 09.12.png", MimeType: "image/png", Data: shot.Bytes()}))
	if err != nil {
		t.Fatal(err)
	}
	a := up.Msg.Attachment
	if st, err := os.Stat(filepath.Join(dir, "attachments", a.Id)); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("kept file: %v %v", st, err)
	}

	for {
		snap, err := client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.Msg.Bots) > 0 {
			if l := snap.Msg.Providers[0].Attachments; !l.GetImages() {
				t.Fatalf("the mock takes no images: %v", l)
			}
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	client.SetViewing(ctx, connect.NewRequest(&semperv1.SetViewingRequest{BotKeys: []string{supportBot}}))
	res, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: supportBot, Text: "What is wrong here?",
		ClientRequestId: "req-shot", Attachments: []*semperv1.Attachment{{Id: a.Id, Name: a.Name}}}))
	if err != nil {
		t.Fatal(err)
	}

	// The message lands and shows the file, kept.
	var runID string
	deadline := time.Now().Add(15 * time.Second)
	for runID == "" {
		if time.Now().After(deadline) {
			t.Fatalf("the send never landed (nonce %s): %s", res.Msg.Nonce, outboxRow(t, r.db, res.Msg.Nonce))
		}
		runID = sendRun(t, r.db, res.Msg.Nonce)
		time.Sleep(200 * time.Millisecond)
	}
	got, err := client.GetRun(ctx, connect.NewRequest(&semperv1.GetRunRequest{RunId: runID}))
	if err != nil {
		t.Fatal(err)
	}
	var files []*semperv1.Attachment
	for _, m := range got.Msg.Messages {
		if m.Role == semperv1.MessageRole_MESSAGE_ROLE_USER {
			files = m.Attachments
		}
	}
	if len(files) != 1 || files[0].Id != a.Id || files[0].Name != a.Name || !files[0].Kept || files[0].MimeType != "image/png" {
		t.Fatalf("the message's files = %v", files)
	}
	if ups := mock.Files; len(ups) != 1 || !bytes.Equal(ups[0].Data, shot.Bytes()) || ups[0].MediaType != "image/png" {
		t.Fatalf("Claude got %d files", len(ups))
	}

	// The daemon serves it, signed in only.
	res2 := get(t, r.url+"/attachments/"+a.Id, cookie)
	body, _ := io.ReadAll(res2.Body)
	if res2.StatusCode != http.StatusOK || !bytes.Equal(body, shot.Bytes()) || res2.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("served %d %s, %d bytes", res2.StatusCode, res2.Header.Get("Content-Type"), len(body))
	}
	if res3 := get(t, r.url+"/attachments/"+a.Id, nil); res3.StatusCode != http.StatusUnauthorized {
		t.Fatalf("without a session = %d", res3.StatusCode)
	}
}

// outboxRow says where a delivery stands, for a failure's message.
func outboxRow(t *testing.T, db, nonce string) string {
	t.Helper()
	d, err := sql.Open("sqlite", "file:"+db+"?mode=ro")
	if err != nil {
		return err.Error()
	}
	defer d.Close()
	var state, result, last sql.NullString
	err = d.QueryRow(`SELECT state, result, last_error FROM outbox WHERE nonce = ?`, nonce).Scan(&state, &result, &last)
	return fmt.Sprintf("state %s result %s error %q (%v)", state.String, result.String, last.String, err)
}

// sendRun is the run a send landed in, once the thread showed it.
func sendRun(t *testing.T, db, nonce string) string {
	t.Helper()
	d, err := sql.Open("sqlite", "file:"+db+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var run sql.NullString
	d.QueryRow(`SELECT run_id FROM sends WHERE nonce = ?`, nonce).Scan(&run)
	return run.String
}
