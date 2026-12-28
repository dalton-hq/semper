package main

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	connectrpc "connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/devices"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/link"
)

// phoneRun is the lab's phone: a Go program with internal/link, its TLS
// key, and a software key standing in for the Secure Enclave, which it
// says when it pairs (DECISIONS 271).
type phoneRun struct {
	paired   link.Paired
	tlsKey   *ecdsa.PrivateKey
	approval *ecdsa.PrivateKey
	api      semperv1connect.SemperServiceClient
	ask      *semperv1.Interrupt // the planner's ask, as the phone showed it
}

const phoneName = "Lab phone"

func (e *e2e) phoneSteps(ctx context.Context) {
	r := e.r
	p := &phoneRun{}
	if !r.check("phone pairs", func() (string, error) {
		var err error
		if p.tlsKey, err = devices.NewKey(); err != nil {
			return "", err
		}
		if p.approval, err = devices.NewKey(); err != nil {
			return "", err
		}
		dev := link.Device{Key: p.tlsKey, Name: phoneName, Platform: engine.DevicePlatformIOS, ApprovalKey: link.PublicDER(p.approval),
			KeyStore: engine.KeyStoreSoftware}
		code, err := e.pair(ctx, p, dev)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("from the QR link's text, as %q; both screens showed check code %s, and the person confirmed it", phoneName, code), nil
	}) {
		r.skipped("phone", "not paired, so nothing to do with it")
		return
	}

	if !r.check("pinned mutual TLS", func() (string, error) {
		c, err := link.NewClient(p.paired, p.tlsKey)
		if err != nil {
			return "", err
		}
		p.api = c.API()
		info, err := p.api.GetServerInfo(ctx, connectrpc.NewRequest(&semperv1.GetServerInfoRequest{}))
		if err != nil {
			return "", err
		}
		if !info.Msg.DeviceDoor || info.Msg.DaemonId != p.paired.DaemonID {
			return "", fmt.Errorf("the device door answered as %q, door %v", info.Msg.DaemonId, info.Msg.DeviceDoor)
		}
		stranger, _ := devices.NewKey()
		sc, err := link.NewClient(p.paired, stranger)
		if err == nil {
			if _, err := sc.API().GetServerInfo(ctx, connectrpc.NewRequest(&semperv1.GetServerInfoRequest{})); err == nil {
				return "", errors.New("a stranger's TLS key got in")
			}
		}
		return fmt.Sprintf("the device door at %s knows the phone's key and the phone pins Semper's; a stranger's key is refused", strings.Join(p.paired.Addresses, ", ")), nil
	}) {
		e.unpair(ctx, p)
		return
	}

	e.phone = p
	if e.connector == nil || e.connector.askID == "" {
		r.skipped("phone inbox", "no ask from the connector to answer")
	} else if r.check("phone inbox", func() (string, error) {
		snap, err := p.api.GetSnapshot(ctx, connectrpc.NewRequest(&semperv1.GetSnapshotRequest{}))
		if err != nil {
			return "", err
		}
		for _, in := range snap.Msg.Interrupts {
			if in.Id == e.connector.askID {
				p.ask = in
			}
		}
		if p.ask == nil || p.ask.Ask == nil || len(p.ask.Ask.Options) == 0 || !slices.Contains(p.ask.Ask.Actions, semperv1.AskAction_ASK_ACTION_CHOOSE) {
			return "", errors.New("the planner's ask is not in the phone's Inbox")
		}
		items := fmt.Sprintf("%d items", len(snap.Msg.Interrupts))
		if len(snap.Msg.Interrupts) == 1 {
			items = "1 item"
		}
		return fmt.Sprintf("%s, the planner's %q among them", items, p.ask.Ask.Prompt), nil
	}) {
		r.check("signed answer", func() (string, error) { return e.signedAnswer(ctx, p) })
	}
	e.unpair(ctx, p)
}

// pair claims the offer the way the app does from the QR code: the link's
// text, the check code on both screens, the person's confirmation.
func (e *e2e) pair(ctx context.Context, p *phoneRun, dev link.Device) (string, error) {
	start, err := e.app.StartPairing(ctx, connectrpc.NewRequest(&semperv1.StartPairingRequest{}))
	if err != nil {
		return "", err
	}
	if start.Msg.Problem != "" {
		return "", errors.New(start.Msg.Problem)
	}
	l, err := devices.ParseLink(start.Msg.Link)
	if err != nil {
		return "", fmt.Errorf("the QR link: %w", err)
	}
	wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	watch, err := e.app.WatchPairing(wctx, connectrpc.NewRequest(&semperv1.WatchPairingRequest{OfferId: start.Msg.OfferId}))
	if err != nil {
		return "", err
	}
	defer watch.Close()
	codes := make(chan string, 1)
	type result struct {
		p   link.Paired
		err error
	}
	done := make(chan result, 1)
	go func() {
		pp, err := link.Pair(wctx, l, dev, func(c string) { codes <- c })
		done <- result{pp, err}
	}()
	var shown string
	for shown == "" && watch.Receive() {
		if m := watch.Msg(); m.State == semperv1.PairingState_PAIRING_STATE_CLAIMED {
			if m.DeviceName != dev.Name || !m.CanApprove {
				return "", fmt.Errorf("the claim says %q, can approve %v", m.DeviceName, m.CanApprove)
			}
			shown = m.CheckCode
		}
	}
	if shown == "" {
		return "", fmt.Errorf("the phone never claimed the offer: %v", watch.Err())
	}
	var onPhone string
	select {
	case onPhone = <-codes:
	case r := <-done:
		return "", fmt.Errorf("the phone stopped: %v", r.err)
	case <-wctx.Done():
		return "", wctx.Err()
	}
	if onPhone != shown {
		return "", fmt.Errorf("the computer shows %s, the phone %s", shown, onPhone)
	}
	conf, err := e.app.ConfirmPairing(ctx, connectrpc.NewRequest(&semperv1.ConfirmPairingRequest{OfferId: start.Msg.OfferId, CheckCode: shown}))
	if err != nil {
		return "", err
	}
	res := <-done
	if res.err != nil {
		return "", res.err
	}
	if res.p.DeviceID != conf.Msg.Device.Id {
		return "", fmt.Errorf("the phone has device %q, the computer paired %q", res.p.DeviceID, conf.Msg.Device.Id)
	}
	p.paired = res.p
	return shown, nil
}

// signedAnswer answers the planner's ask from the phone, signed with the
// approval key over exactly what the phone showed. The planner's ask is a
// question with choices, never an approval.
func (e *e2e) signedAnswer(ctx context.Context, p *phoneRun) (string, error) {
	pick := p.ask.Ask.Options[0]
	req := func() *semperv1.AnswerAskRequest {
		return &semperv1.AnswerAskRequest{InterruptId: p.ask.Id, EntryHash: p.ask.Ask.EntryHash, Action: semperv1.AskAction_ASK_ACTION_CHOOSE,
			Values: []string{pick.Value}, ClientRequestId: "lab-" + newID()}
	}
	if _, err := p.api.AnswerAsk(ctx, connectrpc.NewRequest(req())); connectrpc.CodeOf(err) != connectrpc.CodePermissionDenied {
		return "", fmt.Errorf("an unsigned answer from the phone = %v, want refused", err)
	}
	good := req()
	if err := link.SignAnswer(p.paired, good, link.ECDSASigner(p.approval), time.Now()); err != nil {
		return "", err
	}
	res, err := p.api.AnswerAsk(ctx, connectrpc.NewRequest(good))
	if err != nil {
		return "", err
	}
	if st := res.Msg.Status; st.Client != semperv1.Client_CLIENT_PHONE || st.DeviceId != p.paired.DeviceID {
		return "", fmt.Errorf("the answer was recorded from %v", st.Client)
	}
	words := "the planner picks it up"
	if c := e.connector; c != nil && c.session != nil {
		err := poll(ctx, 20*time.Second, func() (bool, error) {
			out, err := e.callTool(ctx, c.session, "semper_answers", map[string]any{"agent": labAgent})
			if err != nil {
				return false, err
			}
			return strings.Contains(fmt.Sprint(out.StructuredContent), pick.Label) || strings.Contains(fmt.Sprint(out.StructuredContent), pick.Value), nil
		})
		if err != nil {
			return "", fmt.Errorf("the planner never got the phone's answer: %w", err)
		}
		words = "semper_answers handed it to the planner through the relay"
	}
	return fmt.Sprintf("an unsigned answer is refused; %q signed with the phone's software approval key is taken, from the phone; %s", pick.Label, words), nil
}

// unpair revokes the phone and checks the door refuses it.
func (e *e2e) unpair(ctx context.Context, p *phoneRun) {
	e.r.check("phone unpaired", func() (string, error) {
		if _, err := e.app.RevokeDevice(ctx, connectrpc.NewRequest(&semperv1.RevokeDeviceRequest{DeviceId: p.paired.DeviceID})); err != nil {
			return "", err
		}
		// A new connection, as the phone makes after a restart.
		c, err := link.NewClient(p.paired, p.tlsKey)
		if err != nil {
			return "the phone cannot even dial", nil
		}
		var last error
		err = poll(ctx, 10*time.Second, func() (bool, error) {
			_, last = c.API().GetSnapshot(ctx, connectrpc.NewRequest(&semperv1.GetSnapshotRequest{}))
			return last != nil, nil
		})
		if err != nil {
			return "", errors.New("the unpaired phone still reads the Inbox")
		}
		return "after Unpair, the device door refuses it: " + firstLine(last.Error()), nil
	})
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	if len(s) > 120 {
		s = s[:119] + "…"
	}
	return s
}
