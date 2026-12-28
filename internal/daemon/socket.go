package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"runtime"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/official"
)

var (
	// ErrAlreadyRunning means another daemon answers on the socket.
	ErrAlreadyRunning = errors.New("semper is already running")
	// ErrNotRunning means no daemon answers on the socket.
	ErrNotRunning = errors.New("semper is not running")
)

// listenSocket opens the control socket, mode 0600 (ARCHITECTURE 13). A socket
// file nobody answers on is left from a crash and is replaced.
func listenSocket(path string) (net.Listener, error) {
	if _, err := os.Stat(path); err == nil {
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			c.Close()
			return nil, ErrAlreadyRunning
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("remove the old socket: %w", err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("check the socket: %w", err)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("open the socket %s: %w", path, err)
	}
	// The Semper home is 0700, so nobody else can reach the socket before this.
	if err := makeSocketPrivate(path, runtime.GOOS); err != nil {
		ln.Close()
		return nil, fmt.Errorf("make the socket private: %w", err)
	}
	return ln, nil
}

// makeSocketPrivate sets the socket to 0600. Not on Windows: a mode there
// holds only read-only, chmod on a Unix socket may fail, and the socket is
// private through the user's folder (%USERPROFILE%\.semper).
func makeSocketPrivate(path, goos string) error {
	if goos == "windows" {
		return nil
	}
	return os.Chmod(path, 0o600)
}

type signInReply struct {
	URL string `json:"url"`
}

// socketProcedures are the API calls the socket serves: the CLI's deadlines
// (semper duty), groups (semper group, DECISIONS 091), questions (semper
// ask, DECISIONS 092 and 159) and what the daemon knows of a newer Semper
// (semper doctor, DECISIONS 157), pairing devices (semper pair and
// semper devices, DECISIONS 222), and Stop all (semper stop --all,
// DECISIONS 208): its review, the stops it names, and the reads beside it,
// history and rules. Stopping is the safe direction, and the person types
// yes to the list first. Sends, answers, keys and the switch are not among
// them.
var socketProcedures = map[string]bool{
	semperv1connect.SemperServiceListDutiesProcedure:          true,
	semperv1connect.SemperServiceUpsertDutyProcedure:          true,
	semperv1connect.SemperServiceDeleteDutyProcedure:          true,
	semperv1connect.SemperServicePreviewDutyScheduleProcedure: true,
	semperv1connect.SemperServiceListGroupsProcedure:          true,
	semperv1connect.SemperServiceSaveGroupProcedure:           true,
	semperv1connect.SemperServiceArchiveGroupProcedure:        true,
	semperv1connect.SemperServiceAskSemperProcedure:           true,
	semperv1connect.SemperServiceGetVersionStatusProcedure:    true,
	// Ask Semper with a model (DECISIONS 159): reads, like AskSemper. Setting
	// the model up carries a key, so it stays in the app.
	semperv1connect.SemperServiceAskSemperStreamProcedure: true,
	semperv1connect.SemperServiceGetAskModelProcedure:     true,
	semperv1connect.SemperServicePreviewStopAllProcedure:  true,
	semperv1connect.SemperServiceStopAgentsProcedure:      true,
	semperv1connect.SemperServiceListHistoryProcedure:     true,
	semperv1connect.SemperServiceListRulesProcedure:       true,
	// Pairing from the terminal on a headless box (semper pair, semper
	// devices, DECISIONS 222): the socket is this computer's user, like the
	// local door.
	semperv1connect.SemperServiceGetServerInfoProcedure:  true,
	semperv1connect.SemperServiceStartPairingProcedure:   true,
	semperv1connect.SemperServiceWatchPairingProcedure:   true,
	semperv1connect.SemperServiceConfirmPairingProcedure: true,
	semperv1connect.SemperServiceCancelPairingProcedure:  true,
	semperv1connect.SemperServiceListDevicesProcedure:    true,
	semperv1connect.SemperServiceRevokeDeviceProcedure:   true,
	// semper hook (DECISIONS 218): list, add (off), pause and remove. Turning
	// a hook on stays in the app, where it shows what the person agrees to.
	semperv1connect.SemperServiceListHooksProcedure:     true,
	semperv1connect.SemperServiceSaveHookProcedure:      true,
	semperv1connect.SemperServiceSetHookStateProcedure:  true,
	semperv1connect.SemperServiceRemoveHookProcedure:    true,
	semperv1connect.SemperServiceListMailboxesProcedure: true,
	// semper doctor says where a platform's way to Semper stops (DECISIONS
	// 388). It reads: Allow, Revoke and the switch stay in the app.
	semperv1connect.SemperServiceGetConnectorSetupProcedure: true,
}

// socketService is the API as the socket serves it: a hook is never turned
// on from here.
type socketService struct {
	semperv1connect.SemperServiceHandler
}

func (s socketService) SetHookState(ctx context.Context, req *connect.Request[semperv1.SetHookStateRequest]) (*connect.Response[semperv1.SetHookStateResponse], error) {
	if req.Msg.State == semperv1.HookState_HOOK_STATE_ON {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("turn a hook on in Semper's app, where it shows what you agree to"))
	}
	return s.SemperServiceHandler.SetHookState(ctx, req)
}

// SaveHook from the socket never makes a new secret for an existing hook:
// the app shows it once.
func (s socketService) SaveHook(ctx context.Context, req *connect.Request[semperv1.SaveHookRequest]) (*connect.Response[semperv1.SaveHookResponse], error) {
	if req.Msg.NewSecret {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("make a new secret in Semper's app"))
	}
	return s.SemperServiceHandler.SaveHook(ctx, req)
}

// controlHandler answers on the socket. Only a process of the same user can
// reach it, so a link from here proves the browser belongs to that user, and
// a duty command from here comes from that user (DECISIONS 064).
func controlHandler(g *api.Guard, svc semperv1connect.SemperServiceHandler, bots http.Handler) http.Handler {
	mux := http.NewServeMux()
	path, h := semperv1connect.NewSemperServiceHandler(socketService{svc})
	mux.Handle(path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !socketProcedures[r.URL.Path] {
			http.NotFound(w, r)
			return
		}
		// Every command here came from the terminal (DECISIONS 207).
		h.ServeHTTP(w, r.WithContext(api.FromTerminal(r.Context())))
	}))
	if bots != nil { // the person's own bots, semper bot (DECISIONS 353)
		mux.Handle(official.LocalPath, bots)
	}
	mux.HandleFunc("/sign-in", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "use POST", http.StatusMethodNotAllowed)
			return
		}
		code, err := g.NewCode()
		if err != nil {
			http.Error(w, "could not make a sign-in code", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(signInReply{URL: g.URL(code)})
	})
	return mux
}

func socketHTTP(socketPath string) *http.Client {
	return &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socketPath)
		},
	}}
}

// SocketClient is the API client over the control socket, for the CLI's
// deadlines. ErrNotRunning when no daemon answers there.
func SocketClient(socketPath string) (semperv1connect.SemperServiceClient, error) {
	return SocketClientFor(socketPath, CallTimeout)
}

// CallTimeout is the longest one call through SocketClient may take.
const CallTimeout = 5 * time.Second

// SocketClientFor is SocketClient with a longer time for one call, such as
// a question a model answers (DECISIONS 159). Zero means no limit of the
// client's own, for a stream the daemon ends, such as WatchPairing.
func SocketClientFor(socketPath string, timeout time.Duration) (semperv1connect.SemperServiceClient, error) {
	c, err := net.DialTimeout("unix", socketPath, time.Second)
	if err != nil {
		return nil, ErrNotRunning
	}
	c.Close()
	hc := socketHTTP(socketPath)
	hc.Timeout = timeout
	return semperv1connect.NewSemperServiceClient(hc, "http://semper"), nil
}

// RequestSignIn asks the running daemon for a one-time sign-in link.
func RequestSignIn(ctx context.Context, socketPath string) (string, error) {
	client := socketHTTP(socketPath)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://semper/sign-in", nil)
	if err != nil {
		return "", err
	}
	res, err := client.Do(req)
	if err != nil {
		var op *net.OpError
		if errors.As(err, &op) && op.Op == "dial" {
			return "", ErrNotRunning
		}
		return "", fmt.Errorf("ask Semper for a sign-in link: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ask Semper for a sign-in link: HTTP %d", res.StatusCode)
	}
	var reply signInReply
	if err := json.NewDecoder(res.Body).Decode(&reply); err != nil || reply.URL == "" {
		return "", fmt.Errorf("the sign-in reply has no link: %v", err)
	}
	return reply.URL, nil
}
