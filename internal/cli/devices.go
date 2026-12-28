package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	connectrpc "connectrpc.com/connect"
	"github.com/spf13/cobra"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/devices"
	"github.com/dalton-hq/semper/internal/engine"
)

// semper pair and semper devices pair a phone and list or unpair devices
// through the running daemon's control socket (DECISIONS 222), for
// a computer with no screen: the same steps as Settings, Devices. The socket
// counts as this computer's own door, so the confirm stays here.

func newPairCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "pair",
		Short: "Pair a phone with this computer",
		Long: "Pair shows a code to scan with the Semper app on your phone. When the phone asks to pair, both screens show " +
			"the same 6-digit check code: type yes here if they match. The phone then reaches this computer over your home " +
			"network or your tailnet. The code works once, for 5 minutes. Unpair a device with semper devices unpair.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := dutyClient(cmd)
			if err != nil {
				return err
			}
			// The wait for the phone lasts as long as the code, up to 5 minutes:
			// the daemon ends that stream, so it has no limit of the client's own.
			watch, err := socketClient(cmd, 0)
			if err != nil {
				return err
			}
			return pair(cmd.Context(), c, watch, cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}
}

// pair makes each call through c and watches the offer through watch.
func pair(ctx context.Context, c, watch semperv1connect.SemperServiceClient, in io.Reader, out io.Writer) error {
	res, err := c.StartPairing(ctx, connectrpc.NewRequest(&semperv1.StartPairingRequest{}))
	if err != nil {
		return fromDaemon(err)
	}
	offer := res.Msg
	if offer.Problem != "" {
		return plain(offer.Problem)
	}
	// Whatever ends this command early ends the offer with it.
	defer func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_, _ = c.CancelPairing(cctx, connectrpc.NewRequest(&semperv1.CancelPairingRequest{OfferId: offer.OfferId}))
	}()
	fmt.Fprintln(out, "Open the Semper app on your phone and scan this code:")
	fmt.Fprintln(out)
	fmt.Fprint(out, devices.QRText(int(offer.QrSize), offer.QrModules))
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Or open this link on the phone:")
	fmt.Fprintln(out, offer.Link)
	fmt.Fprintf(out, "It works once, until %s. Anyone who has it can ask to pair, so keep it to yourself.\n",
		offer.ExpiresAt.AsTime().Local().Format("15:04"))
	fmt.Fprintln(out, "Waiting for your phone...")

	stream, err := watch.WatchPairing(ctx, connectrpc.NewRequest(&semperv1.WatchPairingRequest{OfferId: offer.OfferId}))
	if err != nil {
		return fromDaemon(err)
	}
	defer stream.Close()
	lines := make(chan string, 1)
	go func() {
		r := bufio.NewReader(in)
		for {
			line, err := r.ReadString('\n')
			if line != "" || err == nil {
				lines <- strings.TrimSpace(line)
			}
			if err != nil {
				close(lines)
				return
			}
		}
	}()
	for stream.Receive() {
		m := stream.Msg()
		switch m.State {
		case semperv1.PairingState_PAIRING_STATE_CLAIMED:
			fmt.Fprintf(out, "\n%s (%s) asks to pair.\n", m.DeviceName, platformName(m.Platform))
			fmt.Fprintf(out, "Check code: %s\n", spaced(m.CheckCode))
			fmt.Fprint(out, "If your phone shows the same code, type yes to pair it. Anything else cancels: ")
			answer, ok := <-lines
			if !ok || !strings.EqualFold(answer, "yes") {
				fmt.Fprintln(out)
				return plain("Not paired. Run semper pair again when you are ready.")
			}
			if _, err := c.ConfirmPairing(ctx, connectrpc.NewRequest(&semperv1.ConfirmPairingRequest{OfferId: offer.OfferId, CheckCode: m.CheckCode})); err != nil {
				return fromDaemon(err)
			}
		case semperv1.PairingState_PAIRING_STATE_PAIRED:
			d := m.Device
			fmt.Fprintf(out, "Paired %s. ", d.GetName())
			if d.GetCanApprove() {
				fmt.Fprintln(out, "It can answer asks, each one signed on the phone.")
			} else {
				fmt.Fprintln(out, "It can read and send, but cannot answer asks: it has no approval key.")
			}
			fmt.Fprintln(out, "Unpair it any time with semper devices unpair.")
			return nil
		case semperv1.PairingState_PAIRING_STATE_EXPIRED:
			return plain("The code expired before a phone paired. Run semper pair again.")
		case semperv1.PairingState_PAIRING_STATE_CANCELLED:
			return plain("Pairing was cancelled.")
		}
	}
	if err := stream.Err(); err != nil && !errors.Is(err, context.Canceled) {
		return fromDaemon(err)
	}
	return plain("Pairing stopped. Run semper pair again.")
}

func newDevicesCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "devices",
		Short: "List paired devices, or unpair one",
		Long:  "A paired device is a phone that reaches this computer over your home network or your tailnet. Pair one with semper pair.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := dutyClient(cmd)
			if err != nil {
				return err
			}
			res, err := c.ListDevices(cmd.Context(), connectrpc.NewRequest(&semperv1.ListDevicesRequest{}))
			if err != nil {
				return fromDaemon(err)
			}
			printDevices(cmd.OutOrStdout(), res.Msg.Devices)
			return nil
		},
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "unpair DEVICE",
		Short: "Unpair a device by its name or id: its connections close at once",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := dutyClient(cmd)
			if err != nil {
				return err
			}
			res, err := c.ListDevices(cmd.Context(), connectrpc.NewRequest(&semperv1.ListDevicesRequest{}))
			if err != nil {
				return fromDaemon(err)
			}
			d, err := findDevice(res.Msg.Devices, args[0])
			if err != nil {
				return err
			}
			if _, err := c.RevokeDevice(cmd.Context(), connectrpc.NewRequest(&semperv1.RevokeDeviceRequest{DeviceId: d.Id})); err != nil {
				return fromDaemon(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Unpaired %s. To use it again, pair it with semper pair.\n", d.Name)
			return nil
		},
	})
	return cmd
}

func printDevices(out io.Writer, ds []*semperv1.Device) {
	paired := 0
	for _, d := range ds {
		if d.RevokedAt == nil {
			paired++
		}
	}
	if paired == 0 {
		fmt.Fprintln(out, "No device is paired. Pair a phone with semper pair.")
		return
	}
	for _, d := range ds {
		if d.RevokedAt != nil {
			continue
		}
		state := "not seen since Semper started"
		switch {
		case d.Connected:
			state = "connected over " + routeName(d.LastRoute)
		case d.LastSeenAt != nil:
			state = "last seen " + d.LastSeenAt.AsTime().Local().Format("Jan 2 15:04") + " over " + routeName(d.LastRoute)
		}
		fmt.Fprintf(out, "%s (%s, %s): %s, %s. Paired %s.\n", d.Name, platformName(d.Platform), d.Id, state, approveWords(d),
			d.PairedAt.AsTime().Local().Format("Jan 2 2006"))
	}
}

// approveWords says what a device can do with asks and where its approval
// key lives, as it said when it paired (DECISIONS 271): "degraded" where the
// key is outside a separate chip, "unknown" where it never said.
func approveWords(d *semperv1.Device) string {
	if !d.CanApprove {
		return "cannot answer asks"
	}
	switch d.KeyStore {
	case engine.KeyStoreSecureEnclave:
		return "answers asks with a key in its Secure Enclave"
	case engine.KeyStoreStrongBox:
		return "answers asks with a key in its StrongBox chip"
	case engine.KeyStoreTEE:
		return "answers asks; degraded: no StrongBox chip, so its approval key is in the processor's secure area"
	case engine.KeyStoreSoftware:
		return "answers asks; degraded: no secure hardware for keys, so its approval key is in software"
	}
	return "answers asks; where it keeps its approval key is unknown"
}

// findDevice is the paired device with this id, or this name when only one
// has it.
func findDevice(ds []*semperv1.Device, key string) (*semperv1.Device, error) {
	var named []*semperv1.Device
	for _, d := range ds {
		if d.RevokedAt != nil {
			continue
		}
		if d.Id == key {
			return d, nil
		}
		if strings.EqualFold(d.Name, key) {
			named = append(named, d)
		}
	}
	switch len(named) {
	case 1:
		return named[0], nil
	case 0:
		return nil, plain("No paired device is called " + key + ". See them with semper devices.")
	}
	return nil, plain("More than one device is called " + key + ". Use its id, from semper devices.")
}

var platformNames = map[string]string{"ios": "iPhone", "android": "Android", "macos": "Mac", "windows": "Windows", "linux": "Linux"}

func platformName(p string) string {
	if n := platformNames[p]; n != "" {
		return n
	}
	return p
}

var routeNames = map[string]string{devices.RouteHomeNetwork: "the home network", devices.RouteTailnet: "the tailnet", devices.RouteLoopback: "this computer"}

func routeName(r string) string {
	if n := routeNames[r]; n != "" {
		return n
	}
	return "an unknown route"
}

// spaced writes a 6-digit code as two groups of three, as the phone shows it.
func spaced(code string) string {
	if len(code) == 6 {
		return code[:3] + " " + code[3:]
	}
	return code
}
