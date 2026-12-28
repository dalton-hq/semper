package cli

import (
	"context"
	"io"
	"log/slog"
	"os"
	"runtime"
	"time"

	"github.com/dalton-hq/semper/internal/codexapp"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
	"github.com/dalton-hq/semper/internal/provider/endpoint"
	"github.com/dalton-hq/semper/internal/secrets"
)

// Deps is everything the CLI touches outside itself. Tests replace it in
// code; nothing here can be changed from the environment except SEMPER_HOME.
type Deps struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	Getenv         func(string) string
	UserHome       string
	GOOS           string

	Registry *secrets.Registry
	Now      func() time.Time
	// OpenBrowser opens a URL. nil means the OS's default browser.
	OpenBrowser func(url string) error
	// AnthropicURL is Anthropic's API. Empty means the real one. Only tests
	// set it, with AnthropicPolicy allowing loopback (DECISIONS 065).
	AnthropicURL    string
	AnthropicPolicy claudeapi.Policy
	// Codex starts the Codex on this computer, in an empty folder of Semper's.
	// nil means that there is none, so that no test starts a real one.
	Codex func(dir string) codexapp.Launch
	// SocketAnswers reports whether a daemon answers on a Unix socket. nil
	// means config.SocketAnswers.
	SocketAnswers func(path string) bool
	// Executable is where this semper is, for how to update it. nil means os.Executable.
	Executable func() (string, error)
	// RunScript runs install.sh for semper update. nil means sh.
	RunScript func(ctx context.Context, script string, args []string, out, errOut io.Writer) error

	// hermesEndpoint checks a Hermes address. nil means endpoint.Parse: the
	// system's roots and resolver. Only tests set it, to reach a fake Hermes
	// on another machine through a test authority (DECISIONS 109).
	hermesEndpoint func(raw string) (endpoint.Endpoint, error)
	// devicesOnLoopback puts the device door on 127.0.0.1 with a loopback
	// address in the pairing link. Only tests set it: the door's own guard
	// keeps loopback peers too.
	devicesOnLoopback bool
	// firstAnswerIn is how long serve waits for each platform's first answer
	// before it listens. Zero means 2 s. Only tests set it.
	firstAnswerIn time.Duration
	// socketTimeout is the longest one call to the daemon's control socket
	// may take. Zero means daemon.CallTimeout. Only tests set it shorter.
	socketTimeout time.Duration
}

// DefaultDeps returns the real world.
func DefaultDeps() Deps {
	home, _ := os.UserHomeDir()
	return Deps{
		Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
		Getenv: os.Getenv, UserHome: home, GOOS: runtime.GOOS,
		Registry: secrets.Default, Now: time.Now,
		Codex: func(dir string) codexapp.Launch {
			return codexapp.Program{Look: codexapp.Here(home, os.Getenv), Dir: dir}.Launch
		},
	}
}

// fill gives every unset field a safe value, so tests can set only what they need.
func (d Deps) fill() Deps {
	if d.Stdin == nil {
		d.Stdin = eofReader{}
	}
	if d.Stdout == nil {
		d.Stdout = io.Discard
	}
	if d.Stderr == nil {
		d.Stderr = io.Discard
	}
	if d.Getenv == nil {
		d.Getenv = func(string) string { return "" }
	}
	if d.SocketAnswers == nil {
		d.SocketAnswers = config.SocketAnswers
	}
	if d.GOOS == "" {
		d.GOOS = runtime.GOOS
	}
	if d.Registry == nil {
		d.Registry = secrets.Default
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.OpenBrowser == nil {
		d.OpenBrowser = openBrowser(d.GOOS)
	}
	if d.Executable == nil {
		d.Executable = os.Executable
	}
	if d.RunScript == nil {
		d.RunScript = runScript
	}
	if d.hermesEndpoint == nil {
		d.hermesEndpoint = endpoint.Parse
	}
	return d
}

// firstAnswer bounds each platform's first call at start: nothing answers the
// person until all are done, and one that hangs, or no network, must not hold
// the app back (DECISIONS 326). Each is asked again by its own polling.
func (d Deps) firstAnswer() time.Duration {
	if d.firstAnswerIn > 0 {
		return d.firstAnswerIn
	}
	return 2 * time.Second
}

func (d Deps) logger() *slog.Logger {
	h := slog.NewTextHandler(d.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})
	return slog.New(secrets.Redact(h, d.Registry))
}

type eofReader struct{}

func (eofReader) Read([]byte) (int, error) { return 0, io.EOF }

// plain is an error that is already one plain sentence for the user (DESIGN 9).
type plain string

func (p plain) Error() string { return string(p) }

// ctxKey carries Deps to subcommands.
type ctxKey struct{}

func depsFrom(ctx context.Context) Deps {
	d, _ := ctx.Value(ctxKey{}).(Deps)
	return d
}
