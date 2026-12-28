package mobile

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/devices"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/link"
	"github.com/dalton-hq/semper/internal/push"
)

type info struct {
	semperv1connect.UnimplementedSemperServiceHandler
}

func (info) GetServerInfo(context.Context, *connect.Request[semperv1.GetServerInfoRequest]) (*connect.Response[semperv1.GetServerInfoResponse], error) {
	return connect.NewResponse(&semperv1.GetServerInfoResponse{Name: "Studio Mac"}), nil
}

// TestTheAppOpensItsMirrorFromWhatItKeeps: the pairing as JSON and the TLS
// key as bytes, as the Keychain gives them back, open a mirror that reaches
// the computer.
func TestTheAppOpensItsMirrorFromWhatItKeeps(t *testing.T) {
	der, err := NewTLSKey()
	if err != nil {
		t.Fatal(err)
	}
	key, err := tlsKey(der)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := devices.KeyHash(&key.PublicKey)
	serverKey, _ := devices.NewKey()
	id, _ := devices.NewIdentity(serverKey, time.Now())
	path, h := semperv1connect.NewSemperServiceHandler(info{})
	mux := http.NewServeMux()
	mux.Handle(path, h)
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	door := devices.NewDoor(devices.DoorOptions{Identity: id, Port: port, Host: "127.0.0.1", App: mux,
		Lookup: func(_ context.Context, k string) (engine.DeviceRow, bool, error) {
			return engine.DeviceRow{ID: engine.DeviceID(hash), KeyHash: hash, Name: "iPhone", Platform: "ios"}, k == hash, nil
		}})
	if err := door.Start(); err != nil {
		t.Fatal(err)
	}
	defer door.Stop()
	paired, _ := json.Marshal(link.Paired{DaemonID: id.ID, DeviceID: engine.DeviceID(hash), Name: "Studio Mac",
		Addresses: []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}})

	m, err := StartMirror(string(paired), der)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	if !strings.HasPrefix(m.BaseURL(), "http://127.0.0.1:") || m.Token() == "" {
		t.Fatalf("mirror at %q with key %q", m.BaseURL(), m.Token())
	}
	c := semperv1connect.NewSemperServiceClient(http.DefaultClient, m.BaseURL())
	req := connect.NewRequest(&semperv1.GetServerInfoRequest{})
	req.Header().Set(link.TokenHeader, m.Token())
	res, err := c.GetServerInfo(context.Background(), req)
	if err != nil || res.Msg.Name != "Studio Mac" {
		t.Fatalf("through the mirror: %v, %v", res, err)
	}
	if m.Route() == "" {
		t.Error("no route recorded")
	}
	m.Retry()
}

func TestWhatTheAppKeepsIsCheckedAndSaidPlainly(t *testing.T) {
	der, _ := NewTLSKey()
	if _, err := Pair("https://example.com", "iPhone", "ios", der, nil, "", nil, 1); err == nil || !strings.Contains(err.Error(), "not a Semper pairing code") {
		t.Errorf("a web link = %v", err)
	}
	if _, err := StartMirror("{}", der); err == nil {
		t.Error("an empty pairing opened a mirror")
	}
	if _, err := StartMirror(`{"daemon_id":"d","addresses":["127.0.0.1:1"]}`, []byte("junk")); err == nil {
		t.Error("a junk key opened a mirror")
	}
}

// TestThePhoneSaysWhereItsApprovalKeyLives: the app passes where its
// keystore keeps the approval key, and a value Semper does not know, or not
// the phone's platform's, is refused on the phone before anything is sent
// (DECISIONS 271).
func TestThePhoneSaysWhereItsApprovalKeyLives(t *testing.T) {
	der, _ := NewTLSKey()
	qr := devices.Link{DaemonID: strings.Repeat("a", 43), OfferID: "pair_1", Secret: "AAAA", Addresses: []string{"127.0.0.1:1"}, Name: "Mac"}.String()
	for _, store := range []string{"cloud", engine.KeyStoreSecureEnclave} {
		if _, err := Pair(qr, "Pixel", "android", der, []byte{1}, store, nil, 1); err == nil || !strings.Contains(err.Error(), "does not know where") {
			t.Errorf("key store %q = %v, want refused before anything is sent", store, err)
		}
	}
}

func TestTheNotificationExtensionOpensANoticeAndSignsItsAnswer(t *testing.T) {
	key := bytes.Repeat([]byte{3}, 32)
	n := push.Notice{V: push.Version, InterruptID: "int_1", EntryHash: "h1", Agent: "social", Title: "Post it?", Kind: push.KindApprove, Expires: 1}
	sealed, err := push.Seal(key, n)
	if err != nil {
		t.Fatal(err)
	}
	out, err := OpenNotice(key, sealed)
	if err != nil || !strings.Contains(out, `"i":"int_1"`) || !strings.Contains(out, `"k":"approve"`) {
		t.Fatalf("opened %s, %v", out, err)
	}
	if _, err := OpenNotice(bytes.Repeat([]byte{4}, 32), sealed); err == nil {
		t.Error("another key opened the notice")
	}

	paired := `{"daemon_id":"d1","device_id":"dev_x","addresses":["127.0.0.1:1"]}`
	got, err := AnswerBytes(paired, "int_1", "h1", true, "req-1", 1765600000000)
	if err != nil {
		t.Fatal(err)
	}
	want := devices.AnswerBytes(devices.Answer{DaemonID: "d1", DeviceID: "dev_x", InterruptID: "int_1", EntryHash: "h1",
		Action: semperv1.AskAction_ASK_ACTION_APPROVE.String(), ClientRequestID: "req-1", SignedAtMs: 1765600000000})
	if !bytes.Equal(got, want) {
		t.Errorf("lock-screen bytes:\n%s\nwant\n%s", got, want)
	}
	deny, _ := AnswerBytes(paired, "int_1", "h1", false, "req-1", 1765600000000)
	if !bytes.Contains(deny, []byte("ASK_ACTION_DENY")) {
		t.Errorf("Deny signs %s", deny)
	}
}
