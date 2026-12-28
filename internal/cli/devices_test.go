package cli

import (
	"context"
	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/devices"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/link"
)

// serveWithDevices runs the demo with its device door on loopback.
func serveWithDevices(t *testing.T, home string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	server := newCLIRun()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	d := server.deps(home)
	d.devicesOnLoopback = true
	go func() {
		done <- Execute(ctx, []string{"serve", "--provider", "mock", "--port", "0", "--device-port", strconv.Itoa(port)}, d)
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
	})
	deadline := time.Now().Add(startWait)
	for !strings.Contains(server.out.String(), "Semper is running at") {
		if time.Now().After(deadline) {
			t.Fatalf("serve did not start: %q %q", server.out.String(), server.errOut.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// runPair runs semper pair with a stdin the test writes to. A callTimeout
// above zero is the longest one call to the daemon may take.
func runPair(home string, callTimeout time.Duration) (out *syncBuffer, stdin *io.PipeWriter, done chan error) {
	r := newCLIRun()
	in, w := io.Pipe()
	d := r.deps(home)
	d.Stdin = in
	d.socketTimeout = callTimeout
	done = make(chan error, 1)
	go func() { done <- Execute(context.Background(), []string{"pair"}, d) }()
	return r.out, w, done
}

var pairLink = regexp.MustCompile(`semper://pair\?\S+`)

func waitFor(t *testing.T, out *syncBuffer, want string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(out.String(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("waited for %q, got %q", want, out.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	return out.String()
}

func TestPairAPhoneFromTheTerminalThenUnpairIt(t *testing.T) {
	home := shortHome(t)
	serveWithDevices(t, home)

	if out, err := runCLI(t, home, "devices"); err != nil || !strings.Contains(out, "No device is paired. Pair a phone with semper pair.") {
		t.Fatalf("devices = %q, %v", out, err)
	}

	out, stdin, done := runPair(home, 0)
	text := waitFor(t, out, "Waiting for your phone...")
	for _, want := range []string{"scan this code", "▀", "It works once, until"} {
		if !strings.Contains(text, want) {
			t.Errorf("pair printed %q, lacks %q", text, want)
		}
	}
	l, err := devices.ParseLink(pairLink.FindString(text))
	if err != nil {
		t.Fatalf("the link: %v", err)
	}
	key, _ := devices.NewKey()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	type result struct {
		p   link.Paired
		err error
	}
	phone := make(chan result, 1)
	codes := make(chan string, 1)
	go func() {
		p, err := link.Pair(ctx, l, link.Device{Key: key, Name: "Ana's iPhone", Platform: engine.DevicePlatformIOS, ApprovalKey: link.PublicDER(key)},
			func(code string) { codes <- code })
		phone <- result{p, err}
	}()
	code := <-codes
	text = waitFor(t, out, "type yes to pair it")
	if !strings.Contains(text, "Ana's iPhone (iPhone) asks to pair.") || !strings.Contains(text, "Check code: "+code[:3]+" "+code[3:]) {
		t.Fatalf("the terminal showed %q; the phone shows %s", text, code)
	}
	if _, err := io.WriteString(stdin, "yes\n"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("pair: %v", err)
	}
	if !strings.Contains(out.String(), "Paired Ana's iPhone. It can answer asks, each one signed on the phone.") {
		t.Errorf("pair said %q", out.String())
	}
	r := <-phone
	if r.err != nil {
		t.Fatalf("the phone: %v", r.err)
	}

	list, err := runCLI(t, home, "devices")
	if err != nil || !strings.Contains(list, "Ana's iPhone (iPhone, "+r.p.DeviceID+"): not seen since Semper started, answers asks; where it keeps its approval key is unknown.") {
		t.Fatalf("devices = %q, %v", list, err)
	}
	if _, err := runCLI(t, home, "devices", "unpair", "nobody"); err == nil || err.Error() != "No paired device is called nobody. See them with semper devices." {
		t.Errorf("unpair unknown = %v", err)
	}
	if out, err := runCLI(t, home, "devices", "unpair", "ana's iphone"); err != nil || !strings.Contains(out, "Unpaired Ana's iPhone.") {
		t.Fatalf("unpair = %q, %v", out, err)
	}
	if out, _ := runCLI(t, home, "devices"); !strings.Contains(out, "No device is paired.") {
		t.Errorf("after unpair, devices = %q", out)
	}
}

func TestPairEndsWithoutAYes(t *testing.T) {
	home := shortHome(t)
	serveWithDevices(t, home)
	out, stdin, done := runPair(home, 0)
	l, err := devices.ParseLink(pairLink.FindString(waitFor(t, out, "Waiting for your phone...")))
	if err != nil {
		t.Fatal(err)
	}
	key, _ := devices.NewKey()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	phone := make(chan error, 1)
	go func() {
		_, err := link.Pair(ctx, l, link.Device{Key: key, Name: "Pixel", Platform: engine.DevicePlatformAndroid}, func(string) {})
		phone <- err
	}()
	waitFor(t, out, "type yes to pair it")
	if _, err := io.WriteString(stdin, "no\n"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || err.Error() != "Not paired. Run semper pair again when you are ready." {
		t.Fatalf("pair = %v", err)
	}
	if err := <-phone; err == nil {
		t.Error("the phone paired without a yes")
	}
	if out, _ := runCLI(t, home, "devices"); !strings.Contains(out, "No device is paired.") {
		t.Errorf("devices = %q", out)
	}
}

// The phone takes longer to arrive than one call to the daemon may take: the
// wait is bounded by the code's own 5 minutes, not by the call's limit. The
// lab caught this: semper pair gave up 5 seconds in and cancelled the code.
func TestPairWaitsForThePhoneLongerThanOneCall(t *testing.T) {
	home := shortHome(t)
	serveWithDevices(t, home)
	const callTimeout = 3 * time.Second // room for each call on a busy machine
	const longer = callTimeout + callTimeout/2
	out, stdin, done := runPair(home, callTimeout)
	l, err := devices.ParseLink(pairLink.FindString(waitFor(t, out, "Waiting for your phone...")))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		t.Fatalf("pair ended while it waited for the phone: %v, %q", err, out.String())
	case <-time.After(longer):
	}
	key, _ := devices.NewKey()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	phone := make(chan error, 1)
	go func() {
		_, err := link.Pair(ctx, l, link.Device{Key: key, Name: "Pixel", Platform: engine.DevicePlatformAndroid}, func(string) {})
		phone <- err
	}()
	waitFor(t, out, "type yes to pair it")
	time.Sleep(longer) // the owner reads both codes
	if _, err := io.WriteString(stdin, "yes\n"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("pair: %v, %q", err, out.String())
	}
	if err := <-phone; err != nil {
		t.Fatalf("the phone: %v", err)
	}
	if !strings.Contains(out.String(), "Paired Pixel.") {
		t.Errorf("pair said %q", out.String())
	}
}

func runCLI(t *testing.T, home string, args ...string) (string, error) {
	t.Helper()
	r := newCLIRun()
	err := Execute(context.Background(), args, r.deps(home))
	return r.out.String(), err
}

// TestDevicesSayWhereEachKeyLives: semper devices says what each phone can
// do with asks and where its approval key lives, as the phone said, with
// "degraded" where it is weaker and "unknown" where it never said
// (DECISIONS 271).
func TestDevicesSayWhereEachKeyLives(t *testing.T) {
	for _, tt := range []struct {
		approve bool
		store   string
		want    string
	}{
		{true, "secure_enclave", "answers asks with a key in its Secure Enclave"},
		{true, "strongbox", "answers asks with a key in its StrongBox chip"},
		{true, "tee", "answers asks; degraded: no StrongBox chip, so its approval key is in the processor's secure area"},
		{true, "software", "answers asks; degraded: no secure hardware for keys, so its approval key is in software"},
		{true, "", "answers asks; where it keeps its approval key is unknown"},
		{false, "", "cannot answer asks"},
	} {
		if got := approveWords(&semperv1.Device{CanApprove: tt.approve, KeyStore: tt.store}); got != tt.want {
			t.Errorf("%v %q = %q, want %q", tt.approve, tt.store, got, tt.want)
		}
	}
}
