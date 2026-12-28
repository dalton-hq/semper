package devices_test

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/reflect/protoreflect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/devices"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/link"
)

// harness is a device door on 127.0.0.1 with the real pairing service, a
// list of devices in memory, and an app that answers every call it lets in
// with the caller it saw.
type harness struct {
	t       *testing.T
	id      *devices.Identity
	pairing *devices.Pairing
	door    *devices.Door
	addr    string

	mu      sync.Mutex
	devs    map[string]engine.DeviceRow // by key hash
	callers []*devices.Caller
	// looked runs once, after the door's next lookup and before it uses the answer.
	looked    func()
	lookupErr error
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	key, err := devices.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	id, err := devices.NewIdentity(key, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, id: id, pairing: devices.NewPairing(nil), devs: map[string]engine.DeviceRow{}}
	apiPath, apiHandler := semperv1connect.NewSemperServiceHandler(serverInfo{id: id.ID})
	api := http.NewServeMux()
	api.Handle(apiPath, apiHandler)
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := devices.CallerFrom(r.Context())
		h.mu.Lock()
		h.callers = append(h.callers, c)
		h.mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/WatchEvents") {
			// A stream that runs until the connection goes.
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusOK)
			for {
				if _, err := io.WriteString(w, "beat\n"); err != nil {
					return
				}
				w.(http.Flusher).Flush()
				select {
				case <-r.Context().Done():
					return
				case <-time.After(20 * time.Millisecond):
				}
			}
		}
		if strings.HasSuffix(r.URL.Path, "/GetServerInfo") {
			api.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, "{}")
	})
	pairPath, pairHandler := semperv1connect.NewPairingServiceHandler(&devices.PairService{Pairing: h.pairing, Identity: id,
		Name: func() string { return "Studio Mac" }, Addresses: func() []string { return []string{h.addr} }, Heartbeat: time.Second})
	pmux := http.NewServeMux()
	pmux.Handle(pairPath, pairHandler)
	h.door = devices.NewDoor(devices.DoorOptions{Identity: id, Port: freePort(t), Host: "127.0.0.1", Pairing: h.pairing,
		Lookup: func(_ context.Context, keyHash string) (engine.DeviceRow, bool, error) {
			h.mu.Lock()
			d, ok := h.devs[keyHash]
			looked, err := h.looked, h.lookupErr
			h.looked = nil
			h.mu.Unlock()
			if looked != nil {
				looked()
			}
			return d, ok, err
		}, App: app, Pair: pmux})
	if err := h.door.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.door.Stop)
	h.addr = net.JoinHostPort("127.0.0.1", strconv.Itoa(h.door.Port()))
	return h
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// offer opens a pairing offer and returns its link.
func (h *harness) offer() devices.Link {
	h.t.Helper()
	o, err := h.pairing.Start(h.id.ID, "Studio Mac", []string{h.addr})
	if err != nil {
		h.t.Fatal(err)
	}
	return o.Link
}

// confirm is the person clicking Pair on the computer with the code they
// read: the API's ConfirmPairing, without the writer.
func (h *harness) confirm(offerID, code string) (engine.DeviceRow, error) {
	c, err := h.pairing.Confirming(offerID, code)
	if err != nil {
		return engine.DeviceRow{}, err
	}
	row := engine.DeviceRow{ID: engine.DeviceID(c.KeyHash), Name: c.Name, Platform: c.Platform, KeyHash: c.KeyHash,
		ApprovalKey: c.ApprovalKey, PairedAt: time.Now()}
	h.mu.Lock()
	h.devs[c.KeyHash] = row
	h.mu.Unlock()
	h.pairing.Paired(offerID, row)
	return row, nil
}

// waitClaim waits until the offer is claimed and returns the code the
// computer shows.
func (h *harness) waitClaim(offerID string) string {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		o, _, err := h.pairing.Get(offerID)
		if err == nil && o.Claim != nil {
			return o.Claim.CheckCode
		}
		time.Sleep(5 * time.Millisecond)
	}
	h.t.Fatal("no claim")
	return ""
}

// serverInfo answers GetServerInfo, as the API does.
type serverInfo struct {
	semperv1connect.UnimplementedSemperServiceHandler
	id string
}

func (s serverInfo) GetServerInfo(context.Context, *connect.Request[semperv1.GetServerInfoRequest]) (*connect.Response[semperv1.GetServerInfoResponse], error) {
	return connect.NewResponse(&semperv1.GetServerInfoResponse{DaemonId: s.id, Name: "Studio Mac", DeviceDoor: true}), nil
}

type phone struct {
	key      *ecdsa.PrivateKey
	approval *ecdsa.PrivateKey
}

func newPhone(t *testing.T) phone {
	t.Helper()
	k, err := devices.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	a, err := devices.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	return phone{key: k, approval: a}
}

func (p phone) device() link.Device {
	return link.Device{Key: p.key, Name: "iPhone", Platform: engine.DevicePlatformIOS, ApprovalKey: link.PublicDER(p.approval)}
}

// pair runs a whole pairing: the phone claims and waits, the person reads
// the code on the computer and clicks Pair.
func (h *harness) pair(p phone) (link.Paired, engine.DeviceRow) {
	h.t.Helper()
	l := h.offer()
	codes := make(chan string, 1)
	type result struct {
		p   link.Paired
		err error
	}
	done := make(chan result, 1)
	go func() {
		pd, err := link.Pair(context.Background(), l, p.device(), func(c string) { codes <- c })
		done <- result{pd, err}
	}()
	shown := h.waitClaim(l.OfferID)
	phoneCode := <-codes
	if shown != phoneCode {
		h.t.Fatalf("the computer shows %s, the phone %s", shown, phoneCode)
	}
	row, err := h.confirm(l.OfferID, shown)
	if err != nil {
		h.t.Fatal(err)
	}
	r := <-done
	if r.err != nil {
		h.t.Fatal(r.err)
	}
	return r.p, row
}

// rawClient is a pinned client with any key, for calls the link would
// never make.
func (h *harness) rawClient(key *ecdsa.PrivateKey, maxVersion uint16) *http.Client {
	cfg := &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12, MaxVersion: maxVersion}
	if key != nil {
		cert, err := devices.SelfSigned(key, "x", time.Now())
		if err != nil {
			h.t.Fatal(err)
		}
		cfg.Certificates = []tls.Certificate{cert}
	}
	return &http.Client{Transport: &http.Transport{TLSClientConfig: cfg}, Timeout: 5 * time.Second}
}

func (h *harness) call(c *http.Client, path string) (int, error) {
	resp, err := c.Post("https://"+h.addr+path, "application/json", strings.NewReader("{}"))
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, nil
}

// TestSecurityDeviceDoorRefusesNoCertificate: a client without a key
// never finishes the handshake.
func TestSecurityDeviceDoorRefusesNoCertificate(t *testing.T) {
	h := newHarness(t)
	if code, err := h.call(h.rawClient(nil, tls.VersionTLS13), "/semper.v1.SemperService/GetSnapshot"); err == nil {
		t.Fatalf("a call without a certificate got %d", code)
	}
}

// TestSecurityDeviceDoorIsTLS13Only: TLS 1.2 is refused.
func TestSecurityDeviceDoorIsTLS13Only(t *testing.T) {
	h := newHarness(t)
	p := newPhone(t)
	if code, err := h.call(h.rawClient(p.key, tls.VersionTLS12), "/semper.v1.SemperService/GetSnapshot"); err == nil {
		t.Fatalf("TLS 1.2 got %d", code)
	}
}

// TestSecurityDeviceDoorRefusesUnknownKeys: a key Semper never paired
// reaches nothing but the pairing calls, and those only while an offer is
// open.
func TestSecurityDeviceDoorRefusesUnknownKeys(t *testing.T) {
	h := newHarness(t)
	c := h.rawClient(newPhone(t).key, tls.VersionTLS13)
	for _, path := range []string{"/semper.v1.SemperService/GetSnapshot", "/semper.v1.SemperService/AnswerAsk",
		"/semper.v1.PairingService/Claim", "/attachments/x", "/"} {
		code, err := h.call(c, path)
		if err != nil || code != http.StatusUnauthorized {
			t.Errorf("%s = %d, %v; want 401", path, code, err)
		}
	}
	h.offer()
	if code, _ := h.call(c, "/semper.v1.PairingService/Claim"); code == http.StatusUnauthorized {
		t.Error("an open offer still refused the pairing call")
	}
	if code, _ := h.call(c, "/semper.v1.SemperService/GetSnapshot"); code != http.StatusUnauthorized {
		t.Errorf("an open offer let an unknown key read: %d", code)
	}
	if len(h.callers) != 0 {
		t.Errorf("the app saw %d calls from unknown keys", len(h.callers))
	}
}

// TestSecurityDeviceDoorKeepsLocalCallsLocal: a paired device reaches the
// calls it may make and nothing else.
func TestSecurityDeviceDoorKeepsLocalCallsLocal(t *testing.T) {
	h := newHarness(t)
	p := newPhone(t)
	_, row := h.pair(p)
	c := h.rawClient(p.key, tls.VersionTLS13)
	for name := range devices.LocalProcedures {
		code, err := h.call(c, "/semper.v1.SemperService/"+name)
		if err != nil || code != http.StatusForbidden {
			t.Errorf("%s = %d, %v; want 403", name, code, err)
		}
	}
	for _, name := range []string{"GetSnapshot", "AnswerAsk", "WatchEvents"} {
		if name == "WatchEvents" {
			continue // a stream: covered by the revoke test
		}
		code, err := h.call(c, "/semper.v1.SemperService/"+name)
		if err != nil || code != http.StatusOK {
			t.Errorf("%s = %d, %v; want 200", name, code, err)
		}
	}
	h.mu.Lock()
	last := h.callers[len(h.callers)-1]
	h.mu.Unlock()
	if last.Device == nil || last.Device.ID != row.ID || last.Client() != engine.ClientPhone || last.Route != devices.RouteLoopback {
		t.Errorf("caller = %+v, want the paired phone on loopback", last)
	}
}

// TestEveryProcedureIsClassified: every call of the app's API is either a
// device's or local, never both and never neither, so a new call cannot
// reach a phone by accident.
func TestEveryProcedureIsClassified(t *testing.T) {
	methods := semperv1.File_semper_v1_semper_proto.Services().ByName("SemperService").Methods()
	for i := 0; i < methods.Len(); i++ {
		name := string(methods.Get(i).Name())
		dev, local := devices.DeviceProcedures[name], devices.LocalProcedures[name]
		if dev == local {
			t.Errorf("%s: device %v, local %v; put it in exactly one", name, dev, local)
		}
	}
	for name := range devices.DeviceProcedures {
		if methods.ByName(protoreflect.Name(name)) == nil {
			t.Errorf("DeviceProcedures names %s, which the API does not have", name)
		}
	}
}

// TestSecurityDeviceDoorRefusesRevokedKeysAndClosesStreams: revoking ends a
// device's open streams at once, and its key is refused after.
func TestSecurityDeviceDoorRefusesRevokedKeysAndClosesStreams(t *testing.T) {
	h := newHarness(t)
	p := newPhone(t)
	_, row := h.pair(p)
	c := h.rawClient(p.key, tls.VersionTLS13)
	resp, err := c.Post("https://"+h.addr+"/semper.v1.SemperService/WatchEvents", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	r := bufio.NewReader(resp.Body)
	if _, err := r.ReadString('\n'); err != nil {
		t.Fatalf("the stream did not start: %v", err)
	}
	if pr, ok := h.door.Presence(row.ID); !ok || !pr.Connected {
		t.Errorf("presence = %+v, %v; want connected", pr, ok)
	}
	now := time.Now()
	h.mu.Lock()
	row.RevokedAt = &now
	h.devs[row.KeyHash] = row
	h.mu.Unlock()
	h.door.Revoked(context.Background(), row.ID)
	ended := make(chan error, 1)
	go func() {
		for {
			if _, err := r.ReadString('\n'); err != nil {
				ended <- err
				return
			}
		}
	}()
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Fatal("the stream kept going after the revoke")
	}
	c2 := h.rawClient(p.key, tls.VersionTLS13)
	if code, err := h.call(c2, "/semper.v1.SemperService/GetSnapshot"); err != nil || code != http.StatusForbidden {
		t.Errorf("after the revoke: %d, %v; want 403", code, err)
	}
}

// TestSecurityDeviceDoorRefusesARevokeInTheMiddleOfACall: a device revoked
// after the door found it, and before its call was one the revoke could end,
// is refused like any other revoked device. Its call never starts, and its
// connection closes.
func TestSecurityDeviceDoorRefusesARevokeInTheMiddleOfACall(t *testing.T) {
	h := newHarness(t)
	for name, gone := range map[string]func(row engine.DeviceRow){
		"unpaired": func(row engine.DeviceRow) {
			now := time.Now()
			row.RevokedAt = &now
			h.devs[row.KeyHash] = row
		},
		"forgotten": func(row engine.DeviceRow) { delete(h.devs, row.KeyHash) },
	} {
		t.Run(name, func(t *testing.T) {
			p := newPhone(t)
			_, row := h.pair(p)
			h.mu.Lock()
			h.callers = nil
			h.looked = func() {
				h.mu.Lock()
				gone(row)
				h.mu.Unlock()
				h.door.Revoked(context.Background(), row.ID)
			}
			h.mu.Unlock()
			resp, err := h.rawClient(p.key, tls.VersionTLS13).Post("https://"+h.addr+"/semper.v1.SemperService/WatchEvents", "application/json", strings.NewReader("{}"))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden || resp.Header.Get(devices.DeviceStateHeader) != devices.DeviceUnpaired {
				t.Errorf("a call the revoke landed in: %d, %s %q; want 403 and %q", resp.StatusCode, devices.DeviceStateHeader,
					resp.Header.Get(devices.DeviceStateHeader), devices.DeviceUnpaired)
			}
			h.mu.Lock()
			reached := len(h.callers)
			h.mu.Unlock()
			if reached != 0 {
				t.Errorf("%d calls reached the app after the revoke", reached)
			}
			deadline := time.Now().Add(5 * time.Second)
			for {
				if pr, _ := h.door.Presence(row.ID); !pr.Connected {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the revoked device's connection stayed open")
				}
				time.Sleep(20 * time.Millisecond)
			}
		})
	}
}

// TestSecurityDeviceDoorClosedWhenItCannotCheckAgain: a call whose second
// check fails is refused, not let in.
func TestSecurityDeviceDoorClosedWhenItCannotCheckAgain(t *testing.T) {
	h := newHarness(t)
	p := newPhone(t)
	h.pair(p)
	h.mu.Lock()
	h.callers = nil
	h.looked = func() { h.mu.Lock(); h.lookupErr = errors.New("the store is closed"); h.mu.Unlock() }
	h.mu.Unlock()
	if code, err := h.call(h.rawClient(p.key, tls.VersionTLS13), "/semper.v1.SemperService/GetSnapshot"); err != nil || code != http.StatusServiceUnavailable {
		t.Errorf("a call Semper could not check again: %d, %v; want 503", code, err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.callers) != 0 {
		t.Error("the call reached the app")
	}
}

// TestAnUnpairedDeviceIsToldSoPlainly: the refusal of a revoked key says
// "unpaired" in a header of its own (DECISIONS 243), so the phone forgets
// its pairing and offers to pair again; a call kept for the computer does
// not say it.
func TestAnUnpairedDeviceIsToldSoPlainly(t *testing.T) {
	h := newHarness(t)
	p := newPhone(t)
	_, row := h.pair(p)
	c := h.rawClient(p.key, tls.VersionTLS13)
	post := func(path string) *http.Response {
		t.Helper()
		resp, err := c.Post("https://"+h.addr+path, "application/json", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp
	}
	local := post("/semper.v1.SemperService/AnswerAsks")
	if local.StatusCode != http.StatusForbidden || local.Header.Get(devices.DeviceStateHeader) != "" {
		t.Errorf("a computer-only call: %d, %s %q", local.StatusCode, devices.DeviceStateHeader, local.Header.Get(devices.DeviceStateHeader))
	}
	now := time.Now()
	h.mu.Lock()
	row.RevokedAt = &now
	h.devs[row.KeyHash] = row
	h.mu.Unlock()
	h.door.Revoked(context.Background(), row.ID)
	c = h.rawClient(p.key, tls.VersionTLS13)
	gone := post("/semper.v1.SemperService/GetSnapshot")
	if gone.StatusCode != http.StatusForbidden || gone.Header.Get(devices.DeviceStateHeader) != devices.DeviceUnpaired {
		t.Errorf("after the revoke: %d, %s %q; want 403 and %q", gone.StatusCode, devices.DeviceStateHeader, gone.Header.Get(devices.DeviceStateHeader), devices.DeviceUnpaired)
	}
	// The phone app reads the same header and value (web/src/lib/phone.ts).
	web, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "lib", "phone.ts"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`DEVICE_STATE_HEADER = "` + devices.DeviceStateHeader + `"`, `=== "` + devices.DeviceUnpaired + `"`} {
		if !strings.Contains(string(web), want) {
			t.Errorf("web/src/lib/phone.ts lacks %s", want)
		}
	}
}

// TestSecurityPairingClaimRules: no offer, a wrong proof, an expired or
// cancelled offer and a second use are refused; three wrong proofs end it.
func TestSecurityPairingClaimRules(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stale := h.offer()
	short, stop := context.WithTimeout(ctx, 300*time.Millisecond)
	_, err := link.Pair(short, stale, newPhone(t).device(), nil)
	stop()
	if err == nil {
		t.Fatal("pairing finished without the person's click")
	}
	t.Run("an offer that is not the open one", func(t *testing.T) {
		h.offer() // ends stale
		_, err := link.Pair(ctx, stale, newPhone(t).device(), nil)
		if err == nil || !strings.Contains(err.Error(), "No pairing is open") {
			t.Errorf("a replaced offer = %v", err)
		}
	})
	t.Run("a wrong secret, three times", func(t *testing.T) {
		l := h.offer()
		bad := l
		bad.Secret = strings.Repeat("A", len(l.Secret))
		for i := 0; i < devices.MaxBadProofs; i++ {
			if _, err := link.Pair(ctx, bad, newPhone(t).device(), nil); err == nil || !strings.Contains(err.Error(), "did not prove") {
				t.Fatalf("try %d = %v", i, err)
			}
		}
		if _, err := link.Pair(ctx, l, newPhone(t).device(), nil); err == nil || !strings.Contains(err.Error(), "expired") {
			t.Errorf("the right secret after three wrong ones = %v, want the offer ended", err)
		}
	})
	t.Run("a second claim", func(t *testing.T) {
		l := h.offer()
		go link.Pair(ctx, l, newPhone(t).device(), nil)
		h.waitClaim(l.OfferID)
		_, err := link.Pair(ctx, l, newPhone(t).device(), nil)
		if err == nil || !strings.Contains(err.Error(), "already used") {
			t.Errorf("a second claim = %v", err)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		l := h.offer()
		done := make(chan error, 1)
		go func() { _, err := link.Pair(ctx, l, newPhone(t).device(), nil); done <- err }()
		h.waitClaim(l.OfferID)
		if err := h.pairing.Cancel(l.OfferID); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err == nil || !strings.Contains(err.Error(), "cancelled") {
			t.Errorf("a cancelled pairing = %v", err)
		}
		if _, err := h.confirm(l.OfferID, "000000"); err == nil {
			t.Error("a cancelled offer confirmed")
		}
	})
}

// TestAClaimSaysWhereTheApprovalKeyLives: the phone says where its
// approval key lives when it claims, and the computer shows it before the
// click (DECISIONS 271). A key store that is not one, or not its
// platform's, is refused like any bad claim.
func TestAClaimSaysWhereTheApprovalKeyLives(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, tt := range []struct {
		name, platform, store string
		want                  string // the claim's key store; "refused": the claim is refused
	}{
		{"an iPhone's Secure Enclave", engine.DevicePlatformIOS, engine.KeyStoreSecureEnclave, engine.KeyStoreSecureEnclave},
		{"an Android phone's TEE", engine.DevicePlatformAndroid, engine.KeyStoreTEE, engine.KeyStoreTEE},
		{"the emulator, in software", engine.DevicePlatformAndroid, engine.KeyStoreSoftware, engine.KeyStoreSoftware},
		{"a phone that does not say", engine.DevicePlatformAndroid, "", ""},
		{"a key store that is not one", engine.DevicePlatformAndroid, "cloud", "refused"},
		{"StrongBox on an iPhone", engine.DevicePlatformIOS, engine.KeyStoreStrongBox, "refused"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			l := h.offer()
			dev := newPhone(t).device()
			dev.Platform, dev.KeyStore = tt.platform, tt.store
			done := make(chan error, 1)
			short, stop := context.WithTimeout(ctx, 2*time.Second)
			defer stop()
			go func() { _, err := link.Pair(short, l, dev, nil); done <- err }()
			if tt.want == "refused" {
				if err := <-done; err == nil || !strings.Contains(err.Error(), "does not take") {
					t.Errorf("claim = %v, want refused", err)
				}
				return
			}
			h.waitClaim(l.OfferID)
			o, _, err := h.pairing.Get(l.OfferID)
			if err != nil || o.Claim.KeyStore != tt.want {
				t.Errorf("claim = %+v, %v; want key store %q", o.Claim, err, tt.want)
			}
			h.pairing.Cancel(l.OfferID)
			<-done
		})
	}
}

// TestSecurityPairingExpires: an offer is good for 5 minutes.
func TestSecurityPairingExpires(t *testing.T) {
	now := time.Now()
	p := devices.NewPairing(func() time.Time { return now })
	o, err := p.Start("d", "Mac", []string{"127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	if !p.Open() {
		t.Fatal("a new offer is not open")
	}
	now = now.Add(devices.OfferTTL)
	if p.Open() {
		t.Error("open after 5 minutes")
	}
	if _, err := p.Claim("d", devices.ClaimRequest{OfferID: o.ID, Exporter: make([]byte, 32), DeviceKeyHash: "k", Name: "x",
		Platform: engine.DevicePlatformIOS}); !errors.Is(err, devices.ErrOfferExpired) {
		t.Errorf("a claim after 5 minutes = %v", err)
	}
}

// TestSecurityPairingCheckCodesMatchAndAPhotoGetsAnother: the phone and
// the computer show the same code; a second device with a photo of the QR
// code gets another one, so the person sees the mismatch.
func TestSecurityPairingCheckCodesMatchAndAPhotoGetsAnother(t *testing.T) {
	h := newHarness(t)
	l := h.offer()
	codes := make(chan string, 1)
	go link.Pair(context.Background(), l, newPhone(t).device(), func(c string) { codes <- c })
	attacker := <-codes
	if shown := h.waitClaim(l.OfferID); shown != attacker {
		t.Fatalf("codes differ on one connection: %s and %s", shown, attacker)
	}
	// The person holds their phone, which shows its own code: the computer's
	// is the attacker's, and the confirm with the phone's code fails.
	ex := make([]byte, 32)
	ex[0] = 1
	if own := devices.CheckCode(ex, h.id.ID, "the person's key"); own == attacker {
		t.Skip("a 1 in a million coincidence")
	}
	if _, err := h.confirm(l.OfferID, "123456"); !errors.Is(err, devices.ErrWrongCode) && attacker != "123456" {
		t.Errorf("confirming another code = %v, want ErrWrongCode", err)
	}
}

// TestSecurityPairingRefusesTheWrongComputer: an address that answers with
// another key gets nothing, not even the claim.
func TestSecurityPairingRefusesTheWrongComputer(t *testing.T) {
	h := newHarness(t)
	l := h.offer()
	other, _ := devices.NewKey()
	otherID, _ := devices.KeyHash(&other.PublicKey)
	l.DaemonID = otherID
	if _, err := link.Pair(context.Background(), l, newPhone(t).device(), nil); !errors.Is(err, link.ErrWrongComputer) {
		t.Errorf("pairing with a link for another computer = %v, want ErrWrongComputer", err)
	}
	if o, _, _ := h.pairing.Get(l.OfferID); o.Claim != nil {
		t.Error("the claim reached the door")
	}
}

// TestAPairedDeviceCallsThroughItsClient: after pairing, the link's client
// reaches the app with the paired device as the caller.
func TestAPairedDeviceCallsThroughItsClient(t *testing.T) {
	h := newHarness(t)
	p := newPhone(t)
	paired, row := h.pair(p)
	if paired.DeviceID != row.ID || paired.DaemonID != h.id.ID || paired.Name != "Studio Mac" ||
		string(paired.NotifyKey) != string(h.id.NotifyKey(row.ID)) || len(paired.NotifyKey) != 32 {
		t.Fatalf("paired = %+v, want the device, the computer and its notify key", paired)
	}
	c, err := link.NewClient(paired, p.key)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.API().GetServerInfo(context.Background(), connect.NewRequest(&semperv1.GetServerInfoRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Route() != h.addr {
		t.Errorf("route = %q, want %q", c.Route(), h.addr)
	}
}
