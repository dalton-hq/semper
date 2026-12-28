package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"
)

// Devices: phones and other computers paired with this Semper (DECISIONS
// 222). Pairing and revoking are command inputs, so a replay
// rebuilds the list and every app shows the same one. The pairing's crypto
// runs in the API before the command: the reducer only records a device
// that the person confirmed on this computer.

// Device commands.
const (
	CommandDevicePair   = "device_pair"
	CommandDeviceRevoke = "device_revoke"
)

// Device events.
const (
	EvDevicePaired  = "device.paired"
	EvDeviceRevoked = "device.revoked"
)

// A paired device that is not a phone (DECISIONS 223): another computer.
// The other places a command comes from are beside Command.Client.
const ClientComputer = "computer"

// Device platforms.
const (
	DevicePlatformIOS     = "ios"
	DevicePlatformAndroid = "android"
	DevicePlatformMacOS   = "macos"
	DevicePlatformWindows = "windows"
	DevicePlatformLinux   = "linux"
)

// Where a device's approval key lives, as the device says when it pairs
// (DECISIONS 242, 271). Empty: unknown, because the device paired before
// Semper recorded it or did not say.
const (
	KeyStoreSecureEnclave = "secure_enclave" // iOS and macOS
	KeyStoreStrongBox     = "strongbox"      // an Android phone's separate security chip
	KeyStoreTEE           = "tee"            // Android's processor secure area, with no StrongBox
	KeyStoreSoftware      = "software"       // no secure hardware for keys, such as the Android emulator
)

// DeviceKeyStore says s is a key store a device on platform may say it
// uses, or empty.
func DeviceKeyStore(s, platform string) bool {
	switch s {
	case "", KeyStoreSoftware:
		return true
	case KeyStoreSecureEnclave:
		return platform == DevicePlatformIOS || platform == DevicePlatformMacOS
	case KeyStoreStrongBox, KeyStoreTEE:
		return platform == DevicePlatformAndroid
	}
	return false
}

// MaxDeviceName is the longest name a device may give itself, in characters.
const MaxDeviceName = 60

var (
	// ErrBadDevice refuses a device command that is not one.
	ErrBadDevice = errors.New("not a device command")
	// ErrDeviceKnown refuses pairing a key Semper paired before, revoked or not.
	ErrDeviceKnown = errors.New("this device's key was paired before")
	// ErrDeviceGone refuses revoking a device that is not paired.
	ErrDeviceGone = errors.New("no paired device with this id")
)

// DeviceCommand pairs or revokes a device. A revoke needs only the id.
type DeviceCommand struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Platform    string `json:"platform,omitempty"`
	KeyHash     string `json:"key_hash,omitempty"`     // SHA-256 of its TLS public key, base64url
	ApprovalKey []byte `json:"approval_key,omitempty"` // its P-256 approval key, PKIX DER
	KeyStore    string `json:"key_store,omitempty"`    // where the approval key lives; empty: unknown (DECISIONS 271)
}

// DeviceSignature is a device's signature on an answer, kept with the
// answer's input for the record (DECISIONS 223). Replay never checks it
// again and never delivers anything.
type DeviceSignature struct {
	SignedAtMs int64  `json:"signed_at_ms"`
	Signature  []byte `json:"signature"`
}

// DeviceRow is one paired device.
type DeviceRow struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Platform    string     `json:"platform"`
	KeyHash     string     `json:"key_hash"`
	ApprovalKey []byte     `json:"approval_key,omitempty"`
	KeyStore    string     `json:"key_store,omitempty"` // empty: unknown, or no approval key
	PairedAt    time.Time  `json:"paired_at"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
	InputSeq    int64      `json:"input_seq"`
}

// Paired says the device is paired and not revoked.
func (d DeviceRow) Paired() bool { return d.ID != "" && d.RevokedAt == nil }

// DeviceID is a device's id from the hash of its TLS key.
func DeviceID(keyHash string) string { return ID("dev", keyHash) }

// DevicePlatform says p is a platform Semper pairs.
func DevicePlatform(p string) bool {
	switch p {
	case DevicePlatformIOS, DevicePlatformAndroid, DevicePlatformMacOS, DevicePlatformWindows, DevicePlatformLinux:
		return true
	}
	return false
}

func devicePairValid(d *DeviceCommand) bool {
	if d == nil || d.KeyHash == "" || d.ID != DeviceID(d.KeyHash) || !DevicePlatform(d.Platform) {
		return false
	}
	n := utf8.RuneCountInString(d.Name)
	return n >= 1 && n <= MaxDeviceName
}

func deviceCommandValid(c *CommandInput) bool {
	switch c.Kind {
	case CommandDevicePair:
		return devicePairValid(c.Device)
	case CommandDeviceRevoke:
		return c.Device != nil && c.Device.ID != ""
	}
	return false
}

// deviceCommand records a pairing or a revoke. A key paired before, revoked
// or not, never pairs again; a revoke of a device that is not paired does
// nothing.
func (r *reducer) deviceCommand(c *CommandInput) {
	if !deviceCommandValid(c) {
		return
	}
	d := c.Device
	cur, known := r.m.Device(d.ID)
	switch c.Kind {
	case CommandDevicePair:
		if known {
			return
		}
		row := DeviceRow{ID: d.ID, Name: d.Name, Platform: d.Platform, KeyHash: d.KeyHash, ApprovalKey: d.ApprovalKey,
			PairedAt: r.in.At, InputSeq: r.in.Seq}
		// Only a device that can approve has a key to describe, and only as its platform may.
		if len(d.ApprovalKey) > 0 && DeviceKeyStore(d.KeyStore, d.Platform) {
			row.KeyStore = d.KeyStore
		}
		r.emit(Event{Type: EvDevicePaired, Device: &row})
	case CommandDeviceRevoke:
		if !known || cur.RevokedAt != nil {
			return
		}
		at := r.in.At
		cur.RevokedAt = &at
		r.emit(Event{Type: EvDeviceRevoked, Device: &cur})
	}
}

// RecordDevice records a pairing or a revoke and returns the device as it
// is after the commit. The API checked the pairing's proof and the person's
// confirmation; the writer checks what needs the current devices, so two
// pairings of one key cannot both pass.
func (w *Writer) RecordDevice(ctx context.Context, c CommandInput) (DeviceRow, error) {
	if !deviceCommandValid(&c) {
		return DeviceRow{}, fmt.Errorf("record device: %w", ErrBadDevice)
	}
	d := *c.Device
	c.Device = &d
	var out DeviceRow
	err := w.submit(ctx, job{fn: func(tx Tx, at time.Time, evs *[]Event) error {
		cur, known := tx.Device(d.ID)
		if err := tx.Err(); err != nil {
			return err
		}
		switch {
		case c.Kind == CommandDevicePair && known:
			return ErrDeviceKnown
		case c.Kind == CommandDeviceRevoke && (!known || cur.RevokedAt != nil):
			return ErrDeviceGone
		}
		if err := record(tx, Input{At: at, Kind: InputCommand, Command: &c}, evs); err != nil {
			return fmt.Errorf("record %s: %w", c.Kind, err)
		}
		out, _ = tx.Device(d.ID)
		return tx.Err()
	}})
	return out, err
}

// Device is one device, revoked ones too.
func (m *Model) Device(id string) (DeviceRow, bool) {
	if d, ok := m.devices[id]; ok {
		return d, true
	}
	if m.base != nil {
		return m.base.Device(id)
	}
	return DeviceRow{}, false
}

// Devices lists every device, revoked ones too, by id.
func (m *Model) Devices() []DeviceRow {
	byID := map[string]DeviceRow{}
	if m.base != nil {
		for _, d := range m.base.Devices() {
			byID[d.ID] = d
		}
	}
	for id, d := range m.devices {
		byID[id] = d
	}
	out := make([]DeviceRow, 0, len(byID))
	for _, k := range sortedKeys(byID) {
		out = append(out, byID[k])
	}
	return out
}

// ---- SQLite (migrations 0025 and 0029) ----

const deviceCols = `id, name, platform, key_hash, approval_key, key_store, paired_at, revoked_at, input_seq`

func scanDevice(sc interface{ Scan(...any) error }) (DeviceRow, error) {
	var d DeviceRow
	var paired int64
	var revoked sql.NullInt64
	if err := sc.Scan(&d.ID, &d.Name, &d.Platform, &d.KeyHash, &d.ApprovalKey, &d.KeyStore, &paired, &revoked, &d.InputSeq); err != nil {
		return DeviceRow{}, err
	}
	d.PairedAt = fromMs(paired)
	if revoked.Valid {
		t := fromMs(revoked.Int64)
		d.RevokedAt = &t
	}
	if len(d.ApprovalKey) == 0 {
		d.ApprovalKey = nil
	}
	return d, nil
}

func (t *sqlTx) Device(id string) (DeviceRow, bool) {
	d, err := scanDevice(t.tx.QueryRowContext(t.ctx, `SELECT `+deviceCols+` FROM devices WHERE id = ?`, id))
	return d, t.found(err)
}

func (t *sqlTx) Devices() []DeviceRow {
	rows, err := queryAll(t.ctx, t.tx, `SELECT `+deviceCols+` FROM devices ORDER BY id`, scanDevice)
	if err != nil {
		t.fail(err)
	}
	return rows
}

func (t *sqlTx) applyDevice(d *DeviceRow) error {
	var approval any
	if len(d.ApprovalKey) > 0 {
		approval = d.ApprovalKey
	}
	_, err := t.tx.ExecContext(t.ctx, `INSERT INTO devices (`+deviceCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET name = excluded.name, platform = excluded.platform, key_hash = excluded.key_hash,
		approval_key = excluded.approval_key, key_store = excluded.key_store, paired_at = excluded.paired_at,
		revoked_at = excluded.revoked_at, input_seq = excluded.input_seq`,
		d.ID, d.Name, d.Platform, d.KeyHash, approval, d.KeyStore, ms(d.PairedAt), msPtr(d.RevokedAt), d.InputSeq)
	return err
}

func loadDevices(ctx context.Context, q Queryer, m *Model) error {
	rows, err := queryAll(ctx, q, `SELECT `+deviceCols+` FROM devices`, scanDevice)
	if err != nil {
		return fmt.Errorf("devices: %w", err)
	}
	for i := range rows {
		m.Apply(Event{Device: &rows[i]})
	}
	return nil
}

// DeviceByKeyHash is the device with this TLS key, revoked or not. The
// device door asks it on every connection.
func DeviceByKeyHash(ctx context.Context, q Queryer, keyHash string) (DeviceRow, bool, error) {
	d, err := scanDevice(q.QueryRowContext(ctx, `SELECT `+deviceCols+` FROM devices WHERE key_hash = ?`, keyHash))
	if errors.Is(err, sql.ErrNoRows) {
		return DeviceRow{}, false, nil
	}
	if err != nil {
		return DeviceRow{}, false, fmt.Errorf("device by key: %w", err)
	}
	return d, true, nil
}

// DeviceByID is one device, revoked or not.
func DeviceByID(ctx context.Context, q Queryer, id string) (DeviceRow, bool, error) {
	d, err := scanDevice(q.QueryRowContext(ctx, `SELECT `+deviceCols+` FROM devices WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return DeviceRow{}, false, nil
	}
	if err != nil {
		return DeviceRow{}, false, fmt.Errorf("device %s: %w", id, err)
	}
	return d, true, nil
}

// Devices is every device, paired first and newest first, then revoked.
func Devices(ctx context.Context, q Queryer) ([]DeviceRow, error) {
	rows, err := queryAll(ctx, q, `SELECT `+deviceCols+` FROM devices
		ORDER BY revoked_at IS NOT NULL, COALESCE(revoked_at, paired_at) DESC, id`, scanDevice)
	if err != nil {
		return nil, fmt.Errorf("devices: %w", err)
	}
	return rows, nil
}
