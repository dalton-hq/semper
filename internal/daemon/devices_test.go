package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"connectrpc.com/connect"
	_ "modernc.org/sqlite"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/devices"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/link"
)

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// withDevices turns pairing on, with the door on 127.0.0.1 for the test.
func withDevices(dir string, port int) func(*Options) {
	return func(o *Options) {
		o.Version = "test"
		o.Devices = &DeviceOptions{KeyPath: filepath.Join(dir, "device-door.key"), Port: port, Host: "127.0.0.1", Name: "Studio Mac",
			Addresses:     func(p int) []string { return []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(p))} },
			UnpairedGrace: 3 * time.Second}
	}
}

// pairPhone pairs a phone the way a person does: Pair a phone on the
// computer, the phone scans and claims, both show the same code, Pair.
func pairPhone(t *testing.T, ctx context.Context, local semperv1connect.SemperServiceClient, dev link.Device) link.Paired {
	t.Helper()
	start, err := local.StartPairing(ctx, connect.NewRequest(&semperv1.StartPairingRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if start.Msg.Problem != "" || start.Msg.QrSize < 21 || len(start.Msg.QrModules) == 0 {
		t.Fatalf("start = %+v", start.Msg)
	}
	l, err := devices.ParseLink(start.Msg.Link)
	if err != nil {
		t.Fatal(err)
	}
	watch, err := local.WatchPairing(ctx, connect.NewRequest(&semperv1.WatchPairingRequest{OfferId: start.Msg.OfferId}))
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Close()
	codes := make(chan string, 1)
	type result struct {
		p   link.Paired
		err error
	}
	done := make(chan result, 1)
	go func() {
		p, err := link.Pair(ctx, l, dev, func(c string) { codes <- c })
		done <- result{p, err}
	}()
	var shown string
	for shown == "" && watch.Receive() {
		m := watch.Msg()
		if m.State == semperv1.PairingState_PAIRING_STATE_CLAIMED {
			if m.DeviceName != dev.Name || m.Platform != dev.Platform || !m.CanApprove || m.KeyStore != dev.KeyStore {
				t.Errorf("claimed = %+v", m)
			}
			shown = m.CheckCode
		}
	}
	if phone := <-codes; phone != shown {
		t.Fatalf("the computer shows %q, the phone %q", shown, phone)
	}
	if _, err := local.ConfirmPairing(ctx, connect.NewRequest(&semperv1.ConfirmPairingRequest{OfferId: start.Msg.OfferId, CheckCode: "000000"})); err == nil && shown != "000000" {
		t.Fatal("a wrong code paired")
	}
	conf, err := local.ConfirmPairing(ctx, connect.NewRequest(&semperv1.ConfirmPairingRequest{OfferId: start.Msg.OfferId, CheckCode: shown}))
	if err != nil {
		t.Fatal(err)
	}
	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	if r.p.DeviceID != conf.Msg.Device.Id {
		t.Fatalf("the phone has %q, the computer paired %q", r.p.DeviceID, conf.Msg.Device.Id)
	}
	return r.p
}

// TestAPhonePairsOpensTheInboxAndApprovesWithItsSignature is the goal of
// this milestone (DECISIONS 222 and 223): a phone pairs
// with the check code, reads the Inbox through the device door, answers an
// ask with its approval key's signature over what it showed, and the record
// says it came from the phone. Unpairing it ends its stream at once.
func TestAPhonePairsOpensTheInboxAndApprovesWithItsSignature(t *testing.T) {
	dir := shortDir(t)
	hermes, asks := hermesAsks(t)
	r := start(t, dir, func(o *Options) { withDevices(dir, freeTCPPort(t))(o); hermes(o) })
	local := apiClient(r, signIn(t, r))
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	info, err := local.GetServerInfo(ctx, connect.NewRequest(&semperv1.GetServerInfoRequest{}))
	if err != nil || info.Msg.DeviceDoor || info.Msg.ApiLevel < 1 {
		t.Fatalf("before pairing: %+v, %v; want the door off", info, err)
	}
	tlsKey, _ := devices.NewKey()
	approval, _ := devices.NewKey()
	dev := link.Device{Key: tlsKey, Name: "iPhone", Platform: engine.DevicePlatformIOS, ApprovalKey: link.PublicDER(approval)}
	paired := pairPhone(t, ctx, local, dev)

	phone, err := link.NewClient(paired, tlsKey)
	if err != nil {
		t.Fatal(err)
	}
	api := phone.API()
	pinfo, err := api.GetServerInfo(ctx, connect.NewRequest(&semperv1.GetServerInfoRequest{}))
	if err != nil || pinfo.Msg.DaemonId != paired.DaemonID || !pinfo.Msg.DeviceDoor || pinfo.Msg.Version != "test" {
		t.Fatalf("server info on the phone = %+v, %v", pinfo, err)
	}

	// The Inbox, on the phone.
	asks(local)
	var choice *semperv1.Interrupt
	for choice == nil {
		snap, err := api.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		for _, in := range snap.Msg.Interrupts {
			if a := in.GetAsk(); a != nil && len(a.Options) > 0 && slices.Contains(a.Actions, semperv1.AskAction_ASK_ACTION_CHOOSE) {
				choice = in
			}
		}
		if choice == nil {
			select {
			case <-ctx.Done():
				t.Fatal("no ask reached the phone")
			case <-time.After(200 * time.Millisecond):
			}
		}
	}
	answer := func() *semperv1.AnswerAskRequest {
		return &semperv1.AnswerAskRequest{InterruptId: choice.Id, EntryHash: choice.Ask.EntryHash, Action: semperv1.AskAction_ASK_ACTION_CHOOSE,
			Values: []string{choice.Ask.Options[0].Value}, ClientRequestId: "phone-req-1"}
	}

	// What a phone may not do: answer unsigned, sign with another key, or
	// reach the local calls.
	if _, err := api.AnswerAsk(ctx, connect.NewRequest(answer())); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("an unsigned answer from the phone = %v, want refused", err)
	}
	stranger, _ := devices.NewKey()
	forged := answer()
	if err := link.SignAnswer(paired, forged, link.ECDSASigner(stranger), time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := api.AnswerAsk(ctx, connect.NewRequest(forged)); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("an answer signed by another key = %v, want refused", err)
	}
	moved := answer()
	if err := link.SignAnswer(paired, moved, link.ECDSASigner(approval), time.Now()); err != nil {
		t.Fatal(err)
	}
	moved.Values = []string{choice.Ask.Options[len(choice.Ask.Options)-1].Value + "x"}
	if _, err := api.AnswerAsk(ctx, connect.NewRequest(moved)); err == nil {
		t.Error("an answer changed after signing went through")
	}
	if _, err := api.StartPairing(ctx, connect.NewRequest(&semperv1.StartPairingRequest{})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("StartPairing from the phone = %v, want refused", err)
	}
	// And this computer's door takes no signature.
	signedHere := answer()
	signedHere.DeviceSignature = &semperv1.DeviceSignature{DeviceId: paired.DeviceID, Signature: []byte{1}}
	if _, err := local.AnswerAsk(ctx, connect.NewRequest(signedHere)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a signed answer on the local door = %v, want refused", err)
	}

	// The answer: signed over exactly what the phone showed, then sent.
	snap, err := local.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	events, err := local.WatchEvents(ctx, connect.NewRequest(&semperv1.WatchEventsRequest{AfterSeq: snap.Msg.Seq}))
	if err != nil {
		t.Fatal(err)
	}
	defer events.Close()
	good := answer()
	if err := link.SignAnswer(paired, good, link.ECDSASigner(approval), time.Now()); err != nil {
		t.Fatal(err)
	}
	res, err := api.AnswerAsk(ctx, connect.NewRequest(good))
	if err != nil {
		t.Fatalf("the signed answer: %v", err)
	}
	if st := res.Msg.Status; st.Client != semperv1.Client_CLIENT_PHONE || st.DeviceId != paired.DeviceID {
		t.Errorf("status = %+v, want from the phone", st)
	}
	if _, err := api.AnswerAsk(ctx, connect.NewRequest(good)); err != nil {
		t.Errorf("the same request again should answer the first result: %v", err)
	}
	var resolved bool
	for !resolved && events.Receive() {
		m := events.Msg()
		if a := m.GetAction(); a != nil && a.InterruptId == choice.Id && a.Client != semperv1.Client_CLIENT_PHONE {
			t.Errorf("the computer saw the action as %+v, want from the phone", a)
		}
		if in := m.GetInterrupt(); in != nil && in.Id == choice.Id && in.State == semperv1.InterruptState_INTERRUPT_STATE_RESOLVED {
			resolved = true
		}
	}
	if !resolved {
		t.Fatalf("the ask never resolved: %v", events.Err())
	}

	// The device list, on both doors.
	list, err := local.ListDevices(ctx, connect.NewRequest(&semperv1.ListDevicesRequest{}))
	if err != nil || len(list.Msg.Devices) != 1 || !list.Msg.Devices[0].Connected || list.Msg.Devices[0].LastRoute != devices.RouteLoopback {
		t.Fatalf("devices = %+v, %v", list, err)
	}
	mine, err := api.ListDevices(ctx, connect.NewRequest(&semperv1.ListDevicesRequest{}))
	if err != nil || mine.Msg.ThisDeviceId != paired.DeviceID {
		t.Fatalf("devices on the phone = %+v, %v", mine, err)
	}

	// Unpair it on the computer: its open stream ends at once, and it is
	// refused after.
	pstream, err := api.WatchEvents(ctx, connect.NewRequest(&semperv1.WatchEventsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if !pstream.Receive() {
		t.Fatalf("the phone's stream did not start: %v", pstream.Err())
	}
	if _, err := local.RevokeDevice(ctx, connect.NewRequest(&semperv1.RevokeDeviceRequest{DeviceId: paired.DeviceID})); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() {
		for pstream.Receive() {
		}
		close(ended)
	}()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the phone's stream kept going after it was unpaired")
	}
	phone.CloseIdle()
	// It was the last device, yet the door stays open a moment: the phone's
	// next call is refused and told it was unpaired, so it forgets the
	// pairing instead of finding nothing there (DECISIONS 243).
	_, err = api.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	var refused *connect.Error
	if !errors.As(err, &refused) || refused.Code() != connect.CodePermissionDenied ||
		refused.Meta().Get(devices.DeviceStateHeader) != devices.DeviceUnpaired {
		t.Errorf("an unpaired phone's next call = %v; want refused, and told it was unpaired", err)
	}
	// Then the door closes: no device is paired and no pairing is open.
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		info, err := local.GetServerInfo(ctx, connect.NewRequest(&semperv1.GetServerInfoRequest{}))
		if err == nil && !info.Msg.DeviceDoor {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the door stayed open with no device paired: %+v, %v", info, err)
		}
	}

	// The record, once Semper has stopped and every write is in the file:
	// the answer's input says the phone, with its signature.
	r.cancel()
	stopErr := <-r.errc
	r.errc <- stopErr
	db, err := sql.Open("sqlite", "file:"+r.db+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var payload string
	if err := db.QueryRowContext(ctx, `SELECT CAST(payload AS TEXT) FROM inputs WHERE kind = 'command' AND CAST(payload AS TEXT) LIKE '%"kind":"answer"%' ORDER BY seq DESC LIMIT 1`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var in engine.Input
	if err := json.Unmarshal([]byte(payload), &in); err != nil {
		t.Fatal(err)
	}
	c := in.Command
	if c == nil || c.Client != engine.ClientPhone || c.DeviceID != paired.DeviceID || c.DeviceSignature == nil ||
		len(c.DeviceSignature.Signature) == 0 || c.DeviceSignature.SignedAtMs != good.DeviceSignature.SignedAtMs {
		t.Fatalf("the answer's input = %s", payload)
	}
}

// TestAPhoneUnpairsItselfOnly: through the device door a phone may revoke
// itself, never another device.
func TestAPhoneUnpairsItselfOnly(t *testing.T) {
	dir := shortDir(t)
	r := start(t, dir, withDevices(dir, freeTCPPort(t)))
	local := apiClient(r, signIn(t, r))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	k1, _ := devices.NewKey()
	k2, _ := devices.NewKey()
	one := pairPhone(t, ctx, local, link.Device{Key: k1, Name: "iPhone", Platform: engine.DevicePlatformIOS, ApprovalKey: link.PublicDER(k1)})
	two := pairPhone(t, ctx, local, link.Device{Key: k2, Name: "Pixel", Platform: engine.DevicePlatformAndroid, ApprovalKey: link.PublicDER(k2)})
	c1, _ := link.NewClient(one, k1)
	if _, err := c1.API().RevokeDevice(ctx, connect.NewRequest(&semperv1.RevokeDeviceRequest{DeviceId: two.DeviceID})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("revoking another device from a phone = %v, want refused", err)
	}
	if _, err := c1.API().RevokeDevice(ctx, connect.NewRequest(&semperv1.RevokeDeviceRequest{DeviceId: one.DeviceID})); err != nil {
		t.Errorf("unpairing itself: %v", err)
	}
	list, err := local.ListDevices(ctx, connect.NewRequest(&semperv1.ListDevicesRequest{}))
	if err != nil || len(list.Msg.Devices) != 2 || list.Msg.Devices[0].Id != two.DeviceID || list.Msg.Devices[1].RevokedAt == nil {
		t.Fatalf("devices = %+v, %v; want the Pixel paired and the iPhone revoked", list, err)
	}
}

// TestDevicesSayWhereEachApprovalKeyLives: what a phone said at pairing
// about its approval key reaches the device list, and a phone that did not
// say (as every phone paired before Semper recorded it) is unknown, never a
// guess (DECISIONS 271).
func TestDevicesSayWhereEachApprovalKeyLives(t *testing.T) {
	dir := shortDir(t)
	r := start(t, dir, withDevices(dir, freeTCPPort(t)))
	local := apiClient(r, signIn(t, r))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	k1, _ := devices.NewKey()
	k2, _ := devices.NewKey()
	k3, _ := devices.NewKey()
	pixel := pairPhone(t, ctx, local, link.Device{Key: k1, Name: "Pixel", Platform: engine.DevicePlatformAndroid, ApprovalKey: link.PublicDER(k1),
		KeyStore: engine.KeyStoreTEE})
	iphone := pairPhone(t, ctx, local, link.Device{Key: k2, Name: "iPhone", Platform: engine.DevicePlatformIOS, ApprovalKey: link.PublicDER(k2),
		KeyStore: engine.KeyStoreSecureEnclave})
	older := pairPhone(t, ctx, local, link.Device{Key: k3, Name: "Older", Platform: engine.DevicePlatformAndroid, ApprovalKey: link.PublicDER(k3)})
	list, err := local.ListDevices(ctx, connect.NewRequest(&semperv1.ListDevicesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, d := range list.Msg.Devices {
		got[d.Id] = d.KeyStore
	}
	want := map[string]string{pixel.DeviceID: engine.KeyStoreTEE, iphone.DeviceID: engine.KeyStoreSecureEnclave, older.DeviceID: ""}
	if !maps.Equal(got, want) {
		t.Errorf("key stores = %v, want %v", got, want)
	}
}
