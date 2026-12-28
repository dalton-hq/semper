package engine

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

func pairCmd(keyHash, name, platform string, approval []byte) CommandInput {
	return CommandInput{Kind: CommandDevicePair, Device: &DeviceCommand{ID: DeviceID(keyHash), Name: name, Platform: platform,
		KeyHash: keyHash, ApprovalKey: approval}}
}

func revokeCmd(id string) CommandInput {
	return CommandInput{Kind: CommandDeviceRevoke, Device: &DeviceCommand{ID: id}}
}

// TestPairingAndRevokingADeviceAreCommands: a pairing is one row with its
// time, a revoke stamps it, and neither repeats (DECISIONS 222).
func TestPairingAndRevokingADeviceAreCommands(t *testing.T) {
	s := newSim(t)
	approval := []byte{1, 2, 3}
	evs := s.command(t0, pairCmd("hash-a", "iPhone", DevicePlatformIOS, approval))
	if len(evs) != 1 || evs[0].Type != EvDevicePaired || evs[0].Device == nil {
		t.Fatalf("pair events = %v, want %s with its row", types(evs), EvDevicePaired)
	}
	id := DeviceID("hash-a")
	row, ok := s.m.Device(id)
	if !ok || row.Name != "iPhone" || row.Platform != DevicePlatformIOS || row.KeyHash != "hash-a" ||
		!bytes.Equal(row.ApprovalKey, approval) || !row.PairedAt.Equal(t0) || row.RevokedAt != nil {
		t.Fatalf("row = %+v (%v)", row, ok)
	}
	if evs := s.command(t0.Add(time.Minute), pairCmd("hash-a", "Other name", DevicePlatformIOS, nil)); len(evs) != 0 {
		t.Errorf("pairing a known key again made %v", types(evs))
	}
	at := t0.Add(time.Hour)
	evs = s.command(at, revokeCmd(id))
	if len(evs) != 1 || evs[0].Type != EvDeviceRevoked || evs[0].Device == nil || evs[0].Device.RevokedAt == nil || !evs[0].Device.RevokedAt.Equal(at) {
		t.Fatalf("revoke events = %+v", evs)
	}
	if evs := s.command(at.Add(time.Minute), revokeCmd(id)); len(evs) != 0 {
		t.Errorf("a second revoke made %v", types(evs))
	}
	// A revoked key never pairs again: the device makes new keys.
	if evs := s.command(at.Add(2*time.Minute), pairCmd("hash-a", "iPhone", DevicePlatformIOS, nil)); len(evs) != 0 {
		t.Errorf("pairing a revoked key made %v", types(evs))
	}
	if row, _ := s.m.Device(id); row.RevokedAt == nil {
		t.Error("the device came back")
	}
}

// TestADeviceCommandThatIsNotOneChangesNothing: the reducer keeps only a
// whole pairing, so a stricter API never drops a device on replay.
func TestADeviceCommandThatIsNotOneChangesNothing(t *testing.T) {
	s := newSim(t)
	for _, c := range []CommandInput{
		{Kind: CommandDevicePair},
		{Kind: CommandDevicePair, Device: &DeviceCommand{ID: "dev_wrong", Name: "x", Platform: DevicePlatformIOS, KeyHash: "h"}},
		pairCmd("h", "", DevicePlatformIOS, nil),
		pairCmd("h", "x", "windows phone", nil),
		pairCmd("", "x", DevicePlatformIOS, nil),
		revokeCmd("dev_nobody"),
		{Kind: CommandDeviceRevoke},
	} {
		if evs := s.command(t0, c); len(evs) != 0 {
			t.Errorf("%+v made %v", c.Device, types(evs))
		}
	}
	if got := s.m.Devices(); len(got) != 0 {
		t.Errorf("devices = %+v, want none", got)
	}
}

// TestAnAnswerFromADeviceSaysWhereItCameFrom: the action row carries the
// client and the device, so the approval history shows a phone's answer
// (DECISIONS 223).
func TestAnAnswerFromADeviceSaysWhereItCameFrom(t *testing.T) {
	s := newSim(t)
	evs := s.command(t0, CommandInput{Kind: CommandAnswer, Nonce: "n1", InterruptID: "int_x", Action: "approve",
		Client: ClientPhone, DeviceID: "dev_abc", DeviceSignature: &DeviceSignature{SignedAtMs: 1, Signature: []byte{9}}})
	var found bool
	for _, e := range evs {
		if e.Type == EvActionRequested && e.Action != nil {
			found = true
			if e.Action.Client != ClientPhone || e.Action.DeviceID != "dev_abc" {
				t.Errorf("action = %+v, want the phone and its device", e.Action)
			}
		}
	}
	if !found {
		t.Fatalf("events = %v, want %s", types(evs), EvActionRequested)
	}
}

// TestDevicesOnSQLiteReplayToTheSameRows: pairing and revoking are inputs,
// so a replay rebuilds the list; the writer refuses what is not a device.
func TestDevicesOnSQLiteReplayToTheSameRows(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	ctx := context.Background()
	*now = t0
	first, err := w.RecordDevice(ctx, pairCmd("hash-a", "iPhone", DevicePlatformIOS, []byte{4, 5}))
	if err != nil || first.ID != DeviceID("hash-a") || !first.PairedAt.Equal(t0) || first.InputSeq == 0 {
		t.Fatalf("pair = %+v, %v", first, err)
	}
	*now = t0.Add(time.Minute)
	if _, err := w.RecordDevice(ctx, pairCmd("hash-a", "iPhone", DevicePlatformIOS, nil)); !errors.Is(err, ErrDeviceKnown) {
		t.Errorf("the same key again = %v, want ErrDeviceKnown", err)
	}
	if _, err := w.RecordDevice(ctx, pairCmd("hash-b", "Pixel", DevicePlatformAndroid, nil)); err != nil {
		t.Fatal(err)
	}
	*now = t0.Add(2 * time.Minute)
	revoked, err := w.RecordDevice(ctx, revokeCmd(DeviceID("hash-b")))
	if err != nil || revoked.RevokedAt == nil || !revoked.RevokedAt.Equal(t0.Add(2*time.Minute)) {
		t.Fatalf("revoke = %+v, %v", revoked, err)
	}
	if _, err := w.RecordDevice(ctx, revokeCmd(DeviceID("hash-b"))); !errors.Is(err, ErrDeviceGone) {
		t.Errorf("a second revoke = %v, want ErrDeviceGone", err)
	}
	if _, err := w.RecordDevice(ctx, revokeCmd("dev_nobody")); !errors.Is(err, ErrDeviceGone) {
		t.Errorf("revoking nobody = %v, want ErrDeviceGone", err)
	}
	for _, bad := range []CommandInput{pairCmd("h", "", DevicePlatformIOS, nil), {Kind: CommandSend}, {Kind: CommandDevicePair}} {
		if _, err := w.RecordDevice(ctx, bad); !errors.Is(err, ErrBadDevice) {
			t.Errorf("%+v = %v, want ErrBadDevice", bad.Device, err)
		}
	}
	got, ok, err := DeviceByKeyHash(ctx, db.Reader(), "hash-a")
	if err != nil || !ok || got.Name != "iPhone" || !bytes.Equal(got.ApprovalKey, []byte{4, 5}) || got.RevokedAt != nil {
		t.Fatalf("by key = %+v, %v, %v", got, ok, err)
	}
	all, err := Devices(ctx, db.Reader())
	if err != nil || len(all) != 2 || all[0].ID != DeviceID("hash-b") && all[1].ID != DeviceID("hash-b") {
		t.Fatalf("all = %+v, %v", all, err)
	}
	before := dumpSQL(t, db)
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if after := dumpSQL(t, db); !bytes.Equal(before, after) {
		t.Errorf("replay changed the devices:\nbefore %s\nafter  %s", before, after)
	}
}

// TestADeviceKeepsWhereItsApprovalKeyLives: the pairing records what the
// phone said about its approval key, a replay keeps it, and a pairing from
// before Semper recorded it says nothing, never a guess (DECISIONS 271).
func TestADeviceKeepsWhereItsApprovalKeyLives(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	ctx := context.Background()
	*now = t0
	pixel := pairCmd("hash-p", "Pixel", DevicePlatformAndroid, []byte{1})
	pixel.Device.KeyStore = KeyStoreTEE
	got, err := w.RecordDevice(ctx, pixel)
	if err != nil || got.KeyStore != KeyStoreTEE {
		t.Fatalf("pair = %+v, %v; want the TEE recorded", got, err)
	}
	// Paired before Semper recorded it: the command has no key store.
	if old, err := w.RecordDevice(ctx, pairCmd("hash-o", "Old iPhone", DevicePlatformIOS, []byte{2})); err != nil || old.KeyStore != "" {
		t.Fatalf("an old pairing = %+v, %v; want no key store", old, err)
	}
	// One that cannot approve has no key to describe, whatever it says.
	none := pairCmd("hash-n", "No lock", DevicePlatformAndroid, nil)
	none.Device.KeyStore = KeyStoreStrongBox
	if got, err := w.RecordDevice(ctx, none); err != nil || got.KeyStore != "" {
		t.Fatalf("no approval key = %+v, %v; want no key store", got, err)
	}
	before := dumpSQL(t, db)
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if after := dumpSQL(t, db); !bytes.Equal(before, after) {
		t.Errorf("replay changed the devices:\nbefore %s\nafter  %s", before, after)
	}
	if d, ok, err := DeviceByKeyHash(ctx, db.Reader(), "hash-p"); err != nil || !ok || d.KeyStore != KeyStoreTEE {
		t.Fatalf("after replay = %+v, %v, %v", d, ok, err)
	}
}

// TestKeyStoresAreTheOnesAPhoneSays: the values the phone apps send, and
// which platform each belongs to (DECISIONS 242, 271).
func TestKeyStoresAreTheOnesAPhoneSays(t *testing.T) {
	for _, tt := range []struct {
		store, platform string
		ok              bool
	}{
		{KeyStoreSecureEnclave, DevicePlatformIOS, true},
		{KeyStoreSecureEnclave, DevicePlatformMacOS, true},
		{KeyStoreSecureEnclave, DevicePlatformAndroid, false},
		{KeyStoreStrongBox, DevicePlatformAndroid, true},
		{KeyStoreTEE, DevicePlatformAndroid, true},
		{KeyStoreTEE, DevicePlatformIOS, false},
		{KeyStoreSoftware, DevicePlatformAndroid, true},
		{KeyStoreSoftware, DevicePlatformLinux, true},
		{"", DevicePlatformIOS, true},
		{"cloud", DevicePlatformAndroid, false},
	} {
		if got := DeviceKeyStore(tt.store, tt.platform); got != tt.ok {
			t.Errorf("DeviceKeyStore(%q, %q) = %v, want %v", tt.store, tt.platform, got, tt.ok)
		}
	}
}
