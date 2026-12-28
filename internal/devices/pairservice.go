package devices

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
)

// PairService serves the PairingService on the device door: a device
// claims the open offer, then waits for the person's click on the computer.
type PairService struct {
	Pairing  *Pairing
	Identity *Identity
	// Name is this computer's name, and Addresses where devices find it.
	Name      func() string
	Addresses func() []string
	// Heartbeat while waiting. Default 15 s.
	Heartbeat time.Duration
}

func (s *PairService) heartbeat() time.Duration {
	if s.Heartbeat > 0 {
		return s.Heartbeat
	}
	return 15 * time.Second
}

func pairErr(err error) error {
	switch {
	case errors.Is(err, ErrBadProof), errors.Is(err, ErrNotClaimant):
		return connect.NewError(connect.CodePermissionDenied, err)
	case errors.Is(err, ErrBadClaim):
		return connect.NewError(connect.CodeInvalidArgument, err)
	case errors.Is(err, ErrNoOffer):
		return connect.NewError(connect.CodeNotFound, err)
	}
	return connect.NewError(connect.CodeFailedPrecondition, err)
}

// Claim takes a device's claim. The door put the device's key hash and this
// connection's exporter value in ctx: the proof is checked against them.
func (s *PairService) Claim(ctx context.Context, req *connect.Request[semperv1.ClaimRequest]) (*connect.Response[semperv1.ClaimResponse], error) {
	c := CallerFrom(ctx)
	if c == nil {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("pair through the device door"))
	}
	if c.Device != nil {
		return nil, connect.NewError(connect.CodeAlreadyExists, errors.New("this device is paired already"))
	}
	m := req.Msg
	_, err := s.Pairing.Claim(s.Identity.ID, ClaimRequest{OfferID: m.OfferId, Proof: m.Proof, Exporter: c.Exporter,
		DeviceKeyHash: c.KeyHash, Name: m.Name, Platform: m.Platform, ApprovalKey: m.ApprovalKey, KeyStore: m.KeyStore})
	if err != nil {
		return nil, pairErr(err)
	}
	return connect.NewResponse(&semperv1.ClaimResponse{Name: s.Name()}), nil
}

// AwaitConfirm waits for the person's click. PAIRED carries the device's
// id and its notify key, once per call; the device keeps them.
func (s *PairService) AwaitConfirm(ctx context.Context, req *connect.Request[semperv1.AwaitConfirmRequest], stream *connect.ServerStream[semperv1.AwaitConfirmResponse]) error {
	c := CallerFrom(ctx)
	if c == nil {
		return connect.NewError(connect.CodeUnauthenticated, errors.New("pair through the device door"))
	}
	tick := time.NewTicker(s.heartbeat())
	defer tick.Stop()
	for {
		o, changed, err := s.Pairing.ClaimedBy(req.Msg.OfferId, c.KeyHash)
		if err != nil {
			return pairErr(err)
		}
		var out *semperv1.AwaitConfirmResponse
		switch o.State {
		case StatePaired:
			id := o.Device.ID
			out = &semperv1.AwaitConfirmResponse{State: semperv1.PairingState_PAIRING_STATE_PAIRED, DeviceId: id, Name: s.Name(),
				NotifyKey: s.Identity.NotifyKey(id), Addresses: s.Addresses()}
		case StateCancelled:
			out = &semperv1.AwaitConfirmResponse{State: semperv1.PairingState_PAIRING_STATE_CANCELLED}
		case StateExpired:
			out = &semperv1.AwaitConfirmResponse{State: semperv1.PairingState_PAIRING_STATE_EXPIRED}
		}
		if out != nil {
			return stream.Send(out)
		}
		wait := time.Until(o.Expires)
		if wait < 0 {
			wait = 0
		}
		expiry := time.NewTimer(wait + 10*time.Millisecond)
		select {
		case <-ctx.Done():
			expiry.Stop()
			return ctx.Err()
		case <-changed:
		case <-expiry.C:
		case <-tick.C:
			if err := stream.Send(&semperv1.AwaitConfirmResponse{Heartbeat: true}); err != nil {
				expiry.Stop()
				return err
			}
		}
		expiry.Stop()
	}
}
