package link_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/devices"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/link"
)

// app is the computer's side: it answers GetServerInfo with the caller the
// door saw, and streams WatchEvents until the call ends.
type app struct {
	semperv1connect.UnimplementedSemperServiceHandler
	calls atomic.Int32
}

func (a *app) GetServerInfo(ctx context.Context, _ *connect.Request[semperv1.GetServerInfoRequest]) (*connect.Response[semperv1.GetServerInfoResponse], error) {
	a.calls.Add(1)
	name := ""
	if c := devices.CallerFrom(ctx); c != nil && c.Device != nil {
		name = c.Device.Name
	}
	return connect.NewResponse(&semperv1.GetServerInfoResponse{Name: name, Version: "test"}), nil
}

func (a *app) WatchEvents(ctx context.Context, _ *connect.Request[semperv1.WatchEventsRequest], s *connect.ServerStream[semperv1.WatchEventsResponse]) error {
	a.calls.Add(1)
	for i := uint64(1); ; i++ {
		if err := s.Send(&semperv1.WatchEventsResponse{Seq: i}); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// mirrored is a device door with one paired phone, and that phone's mirror.
func mirrored(t *testing.T) (*app, *link.Mirror, string) {
	t.Helper()
	serverKey, _ := devices.NewKey()
	id, err := devices.NewIdentity(serverKey, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	phoneKey, _ := devices.NewKey()
	phoneHash, _ := devices.KeyHash(&phoneKey.PublicKey)
	row := engine.DeviceRow{ID: engine.DeviceID(phoneHash), Name: "Ana's iPhone", Platform: engine.DevicePlatformIOS, KeyHash: phoneHash, PairedAt: time.Now()}
	a := &app{}
	path, h := semperv1connect.NewSemperServiceHandler(a)
	mux := http.NewServeMux()
	mux.Handle(path, h)
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	door := devices.NewDoor(devices.DoorOptions{Identity: id, Port: port, Host: "127.0.0.1", App: mux,
		Lookup: func(_ context.Context, keyHash string) (engine.DeviceRow, bool, error) {
			return row, keyHash == phoneHash, nil
		}})
	if err := door.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(door.Stop)
	c, err := link.NewClient(link.Paired{DaemonID: id.ID, DeviceID: row.ID, Name: "Studio Mac",
		Addresses: []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(door.Port()))}}, phoneKey)
	if err != nil {
		t.Fatal(err)
	}
	m, err := link.NewMirror(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	base, err := m.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Stop)
	return a, m, base
}

// webView is a Connect client as the phone's web view makes it: HTTP/1.1
// to the loopback, with the app's origin and, unless told, the key.
func webView(base, origin, token string) semperv1connect.SemperServiceClient {
	return semperv1connect.NewSemperServiceClient(http.DefaultClient, base, connect.WithInterceptors(connect.UnaryInterceptorFunc(
		func(next connect.UnaryFunc) connect.UnaryFunc {
			return func(ctx context.Context, r connect.AnyRequest) (connect.AnyResponse, error) {
				if origin != "" {
					r.Header().Set("Origin", origin)
				}
				if token != "" {
					r.Header().Set(link.TokenHeader, token)
				}
				return next(ctx, r)
			}
		})))
}

func TestTheMirrorPassesTheAppsCallsOverThePinnedChannel(t *testing.T) {
	a, m, base := mirrored(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := webView(base, "capacitor://localhost", m.Token()).GetServerInfo(ctx, connect.NewRequest(&semperv1.GetServerInfoRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Msg.Name != "Ana's iPhone" {
		t.Errorf("the computer saw %q, want the paired phone", res.Msg.Name)
	}
	if got := res.Header().Get("Access-Control-Allow-Origin"); got != "capacitor://localhost" {
		t.Errorf("CORS origin = %q", got)
	}
	// The web view may read the door's "unpaired" header, to forget the pairing (DECISIONS 243).
	if got := res.Header().Get("Access-Control-Expose-Headers"); !strings.Contains(got, devices.DeviceStateHeader) {
		t.Errorf("exposed headers = %q, want %s among them", got, devices.DeviceStateHeader)
	}

	// A stream passes as it comes.
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/semper.v1.SemperService/WatchEvents", strings.NewReader("\x00\x00\x00\x00\x00"))
	req.Header.Set("Content-Type", "application/connect+proto")
	req.Header.Set("Origin", "https://localhost")
	req.Header.Set(link.TokenHeader, m.Token())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := make([]byte, 5)
	if _, err := io.ReadFull(resp.Body, buf); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("the stream's first frame: %v, %d", err, resp.StatusCode)
	}
	if a.calls.Load() != 2 {
		t.Errorf("the computer got %d calls, want 2", a.calls.Load())
	}
}

func TestSecurityTheMirrorRefusesWhatIsNotTheApp(t *testing.T) {
	a, m, base := mirrored(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, tt := range []struct {
		name          string
		origin, token string
		want          connect.Code
	}{
		{"no key", "capacitor://localhost", "", connect.CodeUnauthenticated},
		{"a wrong key", "capacitor://localhost", "nope", connect.CodeUnauthenticated},
		{"another origin", "https://evil.example", m.Token(), connect.CodePermissionDenied},
	} {
		_, err := webView(base, tt.origin, tt.token).GetServerInfo(ctx, connect.NewRequest(&semperv1.GetServerInfoRequest{}))
		if connect.CodeOf(err) != tt.want {
			t.Errorf("%s: %v, want %v", tt.name, err, tt.want)
		}
	}
	// A call only the computer itself may make never leaves the phone.
	if _, err := webView(base, "capacitor://localhost", m.Token()).StartPairing(ctx, connect.NewRequest(&semperv1.StartPairingRequest{})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("StartPairing through the mirror = %v, want refused", err)
	}
	// Another name for the loopback address: a page trying DNS rebinding.
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/semper.v1.SemperService/GetServerInfo", strings.NewReader("{}"))
	req.Host = "evil.example:" + strings.Split(base, ":")[2]
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(link.TokenHeader, m.Token())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("a call to another host name = %d, want 403", resp.StatusCode)
	}
	if n := a.calls.Load(); n != 0 {
		t.Errorf("%d refused calls reached the computer", n)
	}

	// The web view's preflight: allowed headers, no key needed, nothing forwarded.
	pre, _ := http.NewRequestWithContext(ctx, http.MethodOptions, base+"/semper.v1.SemperService/GetServerInfo", nil)
	pre.Header.Set("Origin", "capacitor://localhost")
	pre.Header.Set("Access-Control-Request-Method", "POST")
	resp, err = http.DefaultClient.Do(pre)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || !strings.Contains(resp.Header.Get("Access-Control-Allow-Headers"), link.TokenHeader) {
		t.Errorf("preflight = %d %q", resp.StatusCode, resp.Header.Get("Access-Control-Allow-Headers"))
	}
}

func TestSecurityTheMirrorListensOnLoopbackOnly(t *testing.T) {
	_, _, base := mirrored(t)
	if !strings.HasPrefix(base, "http://127.0.0.1:") {
		t.Errorf("the mirror listens at %s", base)
	}
}
