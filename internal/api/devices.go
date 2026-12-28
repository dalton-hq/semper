package api

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/devices"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

// APILevel is the API's level for paired devices (GetServerInfo): it goes up
// when a change would break a device on the level before. Proto changes stay
// additive, so most releases keep it.
const APILevel = 1

// DeviceDoor is the device door as the API needs it (DECISIONS 222). The
// daemon's controller implements it.
type DeviceDoor interface {
	// ID is this Semper's id (the hash of the door's key), and Name this
	// computer's name.
	ID() string
	Name() string
	// Open opens the door when it is closed and returns where devices find
	// it. With no address on the home network or a tailnet, problem says
	// what to do in one sentence.
	Open() (addresses []string, problem string, err error)
	Running() bool
	// Revoked closes a device's open connections at once, and the door when
	// nothing is left to serve.
	Revoked(ctx context.Context, deviceID string)
	Presence(deviceID string) (devices.Presence, bool)
}

// DeviceRecorder records pairings and revokes (the writer's RecordDevice).
type DeviceRecorder interface {
	RecordDevice(ctx context.Context, c engine.CommandInput) (engine.DeviceRow, error)
}

// DeviceRecorderFunc adapts a function to DeviceRecorder.
type DeviceRecorderFunc func(ctx context.Context, c engine.CommandInput) (engine.DeviceRow, error)

// RecordDevice calls f.
func (f DeviceRecorderFunc) RecordDevice(ctx context.Context, c engine.CommandInput) (engine.DeviceRow, error) {
	return f(ctx, c)
}

func errNoDevices() error {
	return connect.NewError(connect.CodeUnimplemented, devices.Refusal("This Semper cannot pair devices."))
}

// localOnly refuses a call made through the device door. The door refuses
// these first; this is the second wall.
func localOnly(ctx context.Context) error {
	if devices.CallerFrom(ctx) != nil {
		return connect.NewError(connect.CodePermissionDenied, devices.Refusal("Do this on the computer that runs Semper."))
	}
	return nil
}

func (s *Service) devicesOn() bool {
	return s.opt.Door != nil && s.opt.Pairing != nil && s.opt.Devices != nil
}

// GetServerInfo says what a device checks first: the version, the API level,
// this Semper's id and name, and whether the door is on.
func (s *Service) GetServerInfo(context.Context, *connect.Request[semperv1.GetServerInfoRequest]) (*connect.Response[semperv1.GetServerInfoResponse], error) {
	out := &semperv1.GetServerInfoResponse{Version: s.opt.Version, ApiLevel: APILevel, Lab: s.opt.Lab}
	if s.opt.Door != nil {
		out.DaemonId, out.Name, out.DeviceDoor = s.opt.Door.ID(), s.opt.Door.Name(), s.opt.Door.Running()
	}
	return connect.NewResponse(out), nil
}

// StartPairing opens the one pairing offer and the door with it.
func (s *Service) StartPairing(ctx context.Context, _ *connect.Request[semperv1.StartPairingRequest]) (*connect.Response[semperv1.StartPairingResponse], error) {
	if err := localOnly(ctx); err != nil {
		return nil, err
	}
	if !s.devicesOn() {
		return nil, errNoDevices()
	}
	addrs, problem, err := s.opt.Door.Open()
	if err != nil {
		return nil, internal("open the device door", err)
	}
	if len(addrs) == 0 {
		return connect.NewResponse(&semperv1.StartPairingResponse{Problem: problem}), nil
	}
	o, err := s.opt.Pairing.Start(s.opt.Door.ID(), s.opt.Door.Name(), addrs)
	if err != nil {
		return nil, internal("start pairing", err)
	}
	link := o.Link.String()
	size, mods, err := devices.QR(link)
	if err != nil {
		return nil, internal("pairing code", err)
	}
	return connect.NewResponse(&semperv1.StartPairingResponse{OfferId: o.ID, Link: link, ExpiresAt: ts(o.Expires),
		QrSize: int32(size), QrModules: mods, Addresses: addrs}), nil
}

func pairingState(st devices.State) semperv1.PairingState {
	switch st {
	case devices.StateWaiting:
		return semperv1.PairingState_PAIRING_STATE_WAITING
	case devices.StateClaimed:
		return semperv1.PairingState_PAIRING_STATE_CLAIMED
	case devices.StatePaired:
		return semperv1.PairingState_PAIRING_STATE_PAIRED
	case devices.StateCancelled:
		return semperv1.PairingState_PAIRING_STATE_CANCELLED
	case devices.StateExpired:
		return semperv1.PairingState_PAIRING_STATE_EXPIRED
	}
	return semperv1.PairingState_PAIRING_STATE_UNSPECIFIED
}

func pairingErr(err error) error {
	switch {
	case errors.Is(err, devices.ErrNoOffer):
		return connect.NewError(connect.CodeNotFound, err)
	case errors.Is(err, devices.ErrWrongCode), errors.Is(err, devices.ErrNotClaimed),
		errors.Is(err, devices.ErrOfferUsed), errors.Is(err, devices.ErrOfferExpired):
		return connect.NewError(connect.CodeFailedPrecondition, err)
	}
	return internal("pairing", err)
}

// WatchPairing streams the offer as it moves, until it is done.
func (s *Service) WatchPairing(ctx context.Context, req *connect.Request[semperv1.WatchPairingRequest], stream *connect.ServerStream[semperv1.WatchPairingResponse]) error {
	if err := localOnly(ctx); err != nil {
		return err
	}
	if !s.devicesOn() {
		return errNoDevices()
	}
	beat := time.NewTicker(s.opt.Heartbeat)
	defer beat.Stop()
	var last semperv1.PairingState
	for {
		o, changed, err := s.opt.Pairing.Get(req.Msg.OfferId)
		if err != nil {
			return pairingErr(err)
		}
		st := pairingState(o.State)
		if st != last {
			last = st
			out := &semperv1.WatchPairingResponse{State: st}
			if c := o.Claim; c != nil && o.State == devices.StateClaimed {
				out.DeviceName, out.Platform, out.CheckCode, out.CanApprove = c.Name, c.Platform, c.CheckCode, len(c.ApprovalKey) > 0
				out.KeyStore = c.KeyStore
			}
			if o.Device != nil && o.State == devices.StatePaired {
				out.Device = s.toDevice(*o.Device)
			}
			if err := stream.Send(out); err != nil {
				return err
			}
		}
		switch o.State {
		case devices.StatePaired, devices.StateCancelled, devices.StateExpired:
			return nil
		}
		expiry := time.NewTimer(time.Until(o.Expires) + 10*time.Millisecond)
		select {
		case <-ctx.Done():
			expiry.Stop()
			return nil
		case <-changed:
		case <-expiry.C:
		case <-beat.C:
			if err := stream.Send(&semperv1.WatchPairingResponse{Heartbeat: true}); err != nil {
				expiry.Stop()
				return err
			}
		}
		expiry.Stop()
	}
}

// ConfirmPairing is the person's click on Pair, with the code they read:
// the device is recorded as a command input. Only this computer's door
// takes it, so a phone alone can never pair itself.
func (s *Service) ConfirmPairing(ctx context.Context, req *connect.Request[semperv1.ConfirmPairingRequest]) (*connect.Response[semperv1.ConfirmPairingResponse], error) {
	if err := localOnly(ctx); err != nil {
		return nil, err
	}
	if !s.devicesOn() {
		return nil, errNoDevices()
	}
	c, err := s.opt.Pairing.Confirming(req.Msg.OfferId, req.Msg.CheckCode)
	if err != nil {
		return nil, pairingErr(err)
	}
	row, err := s.opt.Devices.RecordDevice(ctx, engine.CommandInput{Kind: engine.CommandDevicePair, Device: &engine.DeviceCommand{
		ID: engine.DeviceID(c.KeyHash), Name: c.Name, Platform: c.Platform, KeyHash: c.KeyHash, ApprovalKey: c.ApprovalKey, KeyStore: c.KeyStore}})
	if errors.Is(err, engine.ErrDeviceKnown) {
		return nil, failedPrecondition("This device was paired before. Unpair it on the phone, then pair again.")
	}
	if err != nil {
		return nil, internal("record the device", err)
	}
	s.opt.Pairing.Paired(req.Msg.OfferId, row)
	return connect.NewResponse(&semperv1.ConfirmPairingResponse{Device: s.toDevice(row)}), nil
}

// CancelPairing ends the open offer.
func (s *Service) CancelPairing(ctx context.Context, req *connect.Request[semperv1.CancelPairingRequest]) (*connect.Response[semperv1.CancelPairingResponse], error) {
	if err := localOnly(ctx); err != nil {
		return nil, err
	}
	if !s.devicesOn() {
		return nil, errNoDevices()
	}
	if err := s.opt.Pairing.Cancel(req.Msg.OfferId); err != nil {
		return nil, pairingErr(err)
	}
	return connect.NewResponse(&semperv1.CancelPairingResponse{}), nil
}

// ListDevices lists every device; on the device door, with which one asks.
func (s *Service) ListDevices(ctx context.Context, _ *connect.Request[semperv1.ListDevicesRequest]) (*connect.Response[semperv1.ListDevicesResponse], error) {
	rows, err := engine.Devices(ctx, steady{s.opt.Reader})
	if err != nil {
		return nil, internal("devices", err)
	}
	out := &semperv1.ListDevicesResponse{}
	for _, r := range rows {
		out.Devices = append(out.Devices, s.toDevice(r))
	}
	if c := devices.CallerFrom(ctx); c != nil && c.Device != nil {
		out.ThisDeviceId = c.Device.ID
	}
	return connect.NewResponse(out), nil
}

// RevokeDevice unpairs a device: a command input, then its connections
// close. Through the device door a device may revoke only itself.
func (s *Service) RevokeDevice(ctx context.Context, req *connect.Request[semperv1.RevokeDeviceRequest]) (*connect.Response[semperv1.RevokeDeviceResponse], error) {
	if s.opt.Devices == nil {
		return nil, errNoDevices()
	}
	id := req.Msg.DeviceId
	if c := devices.CallerFrom(ctx); c != nil && (c.Device == nil || c.Device.ID != id) {
		return nil, connect.NewError(connect.CodePermissionDenied, devices.Refusal("Unpair another device on the computer that runs Semper."))
	}
	c := engine.CommandInput{Kind: engine.CommandDeviceRevoke, Device: &engine.DeviceCommand{ID: id}}
	stamp(ctx, &c)
	row, err := s.opt.Devices.RecordDevice(ctx, c)
	switch {
	case errors.Is(err, engine.ErrDeviceGone):
		return nil, connect.NewError(connect.CodeNotFound, devices.Refusal("This device is not paired."))
	case errors.Is(err, engine.ErrBadDevice):
		return nil, invalid("Name the device to unpair.")
	case err != nil:
		return nil, internal("revoke the device", err)
	}
	if s.opt.Door != nil {
		s.opt.Door.Revoked(ctx, row.ID)
	}
	return connect.NewResponse(&semperv1.RevokeDeviceResponse{Device: s.toDevice(row)}), nil
}

func (s *Service) toDevice(d engine.DeviceRow) *semperv1.Device {
	out := &semperv1.Device{Id: d.ID, Name: d.Name, Platform: d.Platform, CanApprove: len(d.ApprovalKey) > 0, KeyStore: d.KeyStore, PairedAt: ts(d.PairedAt)}
	if d.RevokedAt != nil {
		out.RevokedAt = ts(*d.RevokedAt)
	}
	if s.opt.Door != nil && d.RevokedAt == nil {
		if p, ok := s.opt.Door.Presence(d.ID); ok {
			out.LastSeenAt, out.LastRoute, out.Connected = ts(p.LastSeen), p.Route, p.Connected
		}
	}
	return out
}

// stamp records where the person acted, from the device door's caller:
// never from the request, so a device cannot claim to be another
// (DECISIONS 223).
func stamp(ctx context.Context, c *engine.CommandInput) {
	if caller := devices.CallerFrom(ctx); caller != nil && caller.Device != nil {
		c.Client, c.DeviceID = caller.Client(), caller.Device.ID
	}
}

// deviceAnswerShape refuses, before anything is read, an answer whose shape
// does not fit its door: a signature on this computer's door, and on the
// device door a missing version or signature, or what a phone does not send
// yet (a sign-in, a secret, an edited draft: those stay on the computer).
func deviceAnswerShape(caller *devices.Caller, m *semperv1.AnswerAskRequest, action string) error {
	if caller == nil {
		if m.DeviceSignature != nil {
			return invalid("Answers on this computer are not signed.")
		}
		return nil
	}
	if caller.Device == nil {
		return connect.NewError(connect.CodeUnauthenticated, devices.Refusal("Pair this device first."))
	}
	if provider.Typed(action) || m.Draft != nil {
		return failedPrecondition("Give a sign-in or a secret, or edit a draft, on the computer that runs Semper.")
	}
	if m.EntryHash == "" {
		return invalid(devices.ErrNoVersionShown.Error())
	}
	if m.ClientRequestId == "" {
		return invalid(devices.ErrNoRequestID.Error())
	}
	if m.DeviceSignature == nil || len(m.DeviceSignature.Signature) == 0 {
		return connect.NewError(connect.CodePermissionDenied, devices.ErrNoSignature)
	}
	if m.DeviceSignature.DeviceId != caller.Device.ID {
		return connect.NewError(connect.CodePermissionDenied, devices.ErrBadSignature)
	}
	if len(caller.Device.ApprovalKey) == 0 {
		return connect.NewError(connect.CodePermissionDenied, devices.ErrCannotApprove)
	}
	return nil
}

// deviceSigned checks a device's signature over the answer as it sent it,
// with the approval key it gave at pairing (DECISIONS 223), and returns it
// for the record. On this computer's door there is none.
func (s *Service) deviceSigned(caller *devices.Caller, m *semperv1.AnswerAskRequest) (*engine.DeviceSignature, error) {
	if caller == nil {
		return nil, nil
	}
	if s.opt.Signatures == nil || s.opt.Door == nil {
		return nil, connect.NewError(connect.CodePermissionDenied, devices.ErrBadSignature)
	}
	ds := m.DeviceSignature
	a := devices.Answer{DaemonID: s.opt.Door.ID(), DeviceID: caller.Device.ID, InterruptID: m.InterruptId, EntryHash: m.EntryHash,
		Action: m.Action.String(), Values: m.Values, Text: m.Text, ClientRequestID: m.ClientRequestId, SignedAtMs: ds.SignedAtMs}
	for _, st := range m.Steps {
		a.Steps = append(a.Steps, devices.AnswerStep{Values: st.Values, Text: st.Text})
	}
	if err := s.opt.Signatures.Verify(caller.Device.ApprovalKey, a, ds.Signature); err != nil {
		code := connect.CodePermissionDenied
		if errors.Is(err, devices.ErrOldSignature) || errors.Is(err, devices.ErrUsedSignature) {
			code = connect.CodeFailedPrecondition
		}
		return nil, connect.NewError(code, err)
	}
	return &engine.DeviceSignature{SignedAtMs: ds.SignedAtMs, Signature: ds.Signature}, nil
}
