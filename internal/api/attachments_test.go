package api

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/attach"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

func tinyPNG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 6, 4))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func fileStore(t *testing.T) *attach.Store {
	t.Helper()
	s, err := attach.Open(filepath.Join(t.TempDir(), "attachments"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

var testLimits = provider.AttachLimits{Name: "Testbot", Types: attach.Types, MaxFiles: 10, MaxImageBytes: attach.MaxBytes, MaxFileBytes: attach.MaxBytes, MaxTotalBytes: attach.MaxTotalBytes}

// filesEnv is sendEnv with an attachments folder and a provider that takes
// what limits says.
func filesEnv(t *testing.T, limits provider.AttachLimits) (*env, *attach.Store) {
	t.Helper()
	files := fileStore(t)
	var e *env
	e = newEnv(t, time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) {
		o.Sender = SenderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
			return e.w.RecordSend(ctx, p, botID, c)
		})
		o.Files = files
		o.Capabilities = func(provider.ID) provider.Capabilities { return provider.Capabilities{Send: true, Attach: limits} }
	})
	*e.clock = time.Date(2026, 11, 13, 8, 0, 0, 0, time.UTC)
	if err := e.w.RecordRoster(context.Background(), "testbot", []provider.Bot{
		{ID: "bot-a", Name: "Helper", Raw: json.RawMessage(`{"id":"bot-a","name":"Helper"}`)},
	}); err != nil {
		t.Fatal(err)
	}
	return e, files
}

func TestUploadAttachmentKeepsAFileAndSaysWhatItIs(t *testing.T) {
	e, files := filesEnv(t, testLimits)
	ctx := context.Background()
	data := tinyPNG(t)
	res, err := e.client.UploadAttachment(ctx, connect.NewRequest(&semperv1.UploadAttachmentRequest{Name: "/tmp/x/Screen Shot.png", MimeType: "image/jpeg", Data: data}))
	if err != nil {
		t.Fatal(err)
	}
	a := res.Msg.Attachment
	if len(a.Id) != 64 || a.Name != "Screen Shot.png" || a.MimeType != "image/png" || a.SizeBytes != int64(len(data)) || a.Width != 6 || a.Height != 4 || !a.Kept {
		t.Fatalf("attachment = %v", a)
	}
	if !files.Has(a.Id) {
		t.Fatal("not kept")
	}
	_, err = e.client.UploadAttachment(ctx, connect.NewRequest(&semperv1.UploadAttachmentRequest{Name: "page.html", Data: []byte("<!doctype html><script>1</script>")}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "Semper cannot send page.html") {
		t.Fatalf("html: %v", err)
	}
	none := newEnv(t, time.Now(), nil)
	if _, err := none.client.UploadAttachment(ctx, connect.NewRequest(&semperv1.UploadAttachmentRequest{Data: data})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Fatalf("without a folder: %v", err)
	}
}

// TestSendPromptCarriesFilesByID: a send names kept files; the command input
// and the outbox row record each by id with the type Semper read, never the
// client's, and never the bytes. A file alone needs no text.
func TestSendPromptCarriesFilesByID(t *testing.T) {
	e, files := filesEnv(t, testLimits)
	ctx := context.Background()
	m, err := files.Put("shot.png", "", tinyPNG(t))
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "testbot:bot-a", ClientRequestId: "r1",
		Attachments: []*semperv1.Attachment{{Id: m.ID, Name: "shot.png", MimeType: "text/html", SizeBytes: 1}}}))
	if err != nil {
		t.Fatal(err)
	}
	var body []byte
	if err := e.db.Reader().QueryRow(`SELECT body FROM outbox`).Scan(&body); err != nil {
		t.Fatal(err)
	}
	var sb engine.SendBody
	if err := json.Unmarshal(body, &sb); err != nil || len(sb.Attachments) != 1 {
		t.Fatalf("body %s: %v", body, err)
	}
	if f := sb.Attachments[0]; f.ID != m.ID || f.MIME != "image/png" || f.Size != m.Size || f.Name != "shot.png" || f.Width != 6 {
		t.Fatalf("file = %+v", f)
	}
	var payload string
	if err := e.db.Reader().QueryRow(`SELECT payload FROM inputs WHERE kind = 'command'`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payload, m.ID) || len(payload) > 2000 {
		t.Fatalf("command input = %d bytes: %.300s", len(payload), payload)
	}
}

func TestSendPromptRefusesFilesItCannotSend(t *testing.T) {
	ctx := context.Background()
	e, files := filesEnv(t, testLimits)
	m, _ := files.Put("a.txt", "", []byte("hello"))
	cases := []struct {
		name  string
		files []*semperv1.Attachment
		code  connect.Code
		words string
	}{
		{"not an id", []*semperv1.Attachment{{Id: "../../etc/passwd"}}, connect.CodeInvalidArgument, "not one Semper made"},
		{"not kept", []*semperv1.Attachment{{Id: strings.Repeat("c", 64), Name: "gone.png"}}, connect.CodeFailedPrecondition, "Semper no longer has gone.png. Attach it again."},
		{"too many", func() []*semperv1.Attachment {
			out := make([]*semperv1.Attachment, 11)
			for i := range out {
				out[i] = &semperv1.Attachment{Id: m.ID}
			}
			return out
		}(), connect.CodeInvalidArgument, "at most 10 files"},
	}
	for _, c := range cases {
		_, err := e.client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "testbot:bot-a", Text: "hi", Attachments: c.files}))
		if connect.CodeOf(err) != c.code || !strings.Contains(err.Error(), c.words) {
			t.Errorf("%s: %v, want %v saying %q", c.name, err, c.code, c.words)
		}
	}

	// A provider that takes text only says so, in its own words.
	text, files2 := filesEnv(t, provider.AttachLimits{Name: "Hermes", WhyNot: "Hermes takes text only through its API, so Semper cannot send it files."})
	m2, _ := files2.Put("a.txt", "", []byte("hello"))
	_, err := text.client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "testbot:bot-a", Text: "hi",
		Attachments: []*semperv1.Attachment{{Id: m2.ID, Name: "a.txt"}}}))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "Hermes takes text only through its API") {
		t.Fatalf("text only: %v", err)
	}
	if n := count(t, text, `SELECT COUNT(*) FROM outbox`); n != 0 {
		t.Fatalf("outbox rows = %d", n)
	}

	// The provider status says what it takes, for the composer.
	res, err := text.client.GetProviderStatus(ctx, connect.NewRequest(&semperv1.GetProviderStatusRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if l := res.Msg.Providers[0].Attachments; l == nil || l.Images || l.Files || !strings.HasPrefix(l.WhyNot, "Hermes takes text only") {
		t.Fatalf("limits = %v", l)
	}
	res, _ = e.client.GetProviderStatus(ctx, connect.NewRequest(&semperv1.GetProviderStatusRequest{}))
	if l := res.Msg.Providers[0].Attachments; !l.Images || !l.Files || l.MaxFiles != 10 || len(l.MimeTypes) != len(attach.Types) {
		t.Fatalf("limits = %v", l)
	}
}

// TestSecurityAttachmentsAreServedInertBehindTheSession: kept files come only
// from Semper's own address, signed in, with the type Semper read and a
// policy that runs nothing (DECISIONS 133).
func TestSecurityAttachmentsAreServedInertBehindTheSession(t *testing.T) {
	files := fileStore(t)
	img, _ := files.Put("shot.png", "", tinyPNG(t))
	txt, err := files.Put("notes.txt", "", []byte("plain words, then <script>alert(1)</script>"))
	if err != nil {
		t.Fatal(err)
	}
	g, _, _, _ := newGuard()
	mux := http.NewServeMux()
	mux.Handle(AttachmentsPath, AttachmentsHandler(files))
	h := g.Wrap(mux, http.NotFoundHandler())

	if w := do(h, "GET", AttachmentsPath+img.ID, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("without a session = %d, want 401", w.Code)
	}
	me := signIn(t, g, h)
	if w := do(h, "GET", AttachmentsPath+img.ID, func(r *http.Request) { r.AddCookie(me.cookie) }); w.Code != http.StatusUnauthorized {
		t.Fatalf("with the cookie alone = %d, want 401 (DECISIONS 373)", w.Code)
	}
	with := me.call(runOf(h))

	w := do(h, "GET", AttachmentsPath+img.ID+"?name=shot.png", with)
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), tinyPNG(t)) {
		t.Fatalf("image = %d, %d bytes", w.Code, w.Body.Len())
	}
	hd := w.Header()
	if hd.Get("Content-Type") != "image/png" || hd.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.HasPrefix(hd.Get("Content-Disposition"), "inline") || !strings.Contains(hd.Get("Content-Disposition"), "shot.png") {
		t.Errorf("image headers = %v", hd)
	}
	csp := hd.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "sandbox"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP lacks %q: %s", want, csp)
		}
	}
	if strings.Contains(csp, "script-src") || strings.Contains(csp, "connect-src 'self'") {
		t.Errorf("CSP lets something run: %s", csp)
	}

	w = do(h, "GET", AttachmentsPath+txt.ID, with)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
		t.Errorf("text = %d %v", w.Code, w.Header())
	}
	for _, p := range []string{AttachmentsPath + "../semper.db", AttachmentsPath + strings.Repeat("d", 64), AttachmentsPath + img.ID + ".json", AttachmentsPath} {
		if w := do(h, "GET", p, with); w.Code == http.StatusOK || w.Body.Len() > 100 {
			t.Errorf("%s = %d with %d bytes, want nothing served", p, w.Code, w.Body.Len())
		}
	}
	if w := do(h, "POST", AttachmentsPath+img.ID, with); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST = %d", w.Code)
	}
	// The app's own policy did not widen: images from itself and data: only.
	if got := do(h, "GET", "/", with).Header().Get("Content-Security-Policy"); got != csp0 {
		t.Errorf("app CSP = %q", got)
	}
}

const csp0 = "default-src 'self'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
