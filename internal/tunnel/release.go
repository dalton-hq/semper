package tunnel

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/ident"
	"github.com/dalton-hq/semper/internal/usage"
)

// Version is the one cloudflared release Semper downloads (DECISIONS 282):
// the newest at least two weeks old when it was pinned, 2026-11-23.
const Version = "2026.11.2"

// Asset is one file of the pinned release.
type Asset struct {
	Name string
	// SHA256 is the file's, as GitHub's release lists it and as Semper
	// downloaded it on 2026-12-14. Anything else is refused.
	SHA256 string
	// Tgz: the file is a gzipped tar holding cloudflared (the Macs').
	Tgz bool
}

// The pinned files, by GOOS/GOARCH. The Macs' hashes are GitHub's asset
// digests, which match the bytes served; the release notes list older ones
// for the two tgz files.
var assets = map[string]Asset{
	"darwin/arm64":  {Name: "cloudflared-darwin-arm64.tgz", SHA256: "f6d58eeec91ad1ec5fd1f7e4a587303772929b2625be5d24068033851c36ff55", Tgz: true},
	"darwin/amd64":  {Name: "cloudflared-darwin-amd64.tgz", SHA256: "6153d9ec629174882a3adbff2f7dc5a24b4f3bdd7ccc38eaa84fba26eb890311", Tgz: true},
	"linux/amd64":   {Name: "cloudflared-linux-amd64", SHA256: "56f13335143ec0e22772963290683a84a04114a35ec64cbc794a4d39ff9bb8cf"},
	"linux/arm64":   {Name: "cloudflared-linux-arm64", SHA256: "04a7b7f08bce85d56b26ffe1fdbfbb21a074495a363d16f0783c40e25b5c5281"},
	"windows/amd64": {Name: "cloudflared-windows-amd64.exe", SHA256: "555b46c85582461d189cac30d14ad05480d612613801be9f110b8ce08c5b2113"},
}

// AssetFor is the pinned file for a system, if there is one.
func AssetFor(goos, goarch string) (Asset, bool) {
	a, ok := assets[goos+"/"+goarch]
	return a, ok
}

// The hosts the download may reach: the release's own address, and the one
// GitHub redirects a release file to.
const (
	ReleaseHost = "github.com"
	AssetHost   = "release-assets.githubusercontent.com"
)

// ReleasePath is the pinned release's folder on ReleaseHost.
const ReleasePath = "/cloudflare/cloudflared/releases/download/" + Version + "/"

// URL is where the file is downloaded from.
func (a Asset) URL() string { return "https://" + ReleaseHost + ReleasePath + a.Name }

// The words a failed download shows, each one sentence.
const (
	MismatchWords = "The downloaded cloudflared did not match the copy Semper expects, so Semper did not keep it."
	DownloadWords = "Semper could not download cloudflared from GitHub: check this computer's internet connection, then try again."
	NoAssetWords  = "Semper has no cloudflared to download for this computer: install it from Cloudflare, then try again."
	KeepWords     = "Semper could not keep cloudflared in its folder: check that the Semper home can be written, then try again."
)

// MaxDownload caps what Semper reads: the largest pinned file is 56 MB.
const MaxDownload = 128 << 20

// DefaultDownloadTimeout bounds the whole download.
const DefaultDownloadTimeout = 10 * time.Minute

// ErrNotAllowed means a request would go somewhere, or carry something, the
// policy does not allow. Nothing was sent.
var ErrNotAllowed = errors.New("the cloudflared download may only GET the pinned release from GitHub")

// wordsErr is an error the person reads: its words, and the cause for logs.
type wordsErr struct {
	words string
	err   error
}

func (e wordsErr) Error() string { return e.words }
func (e wordsErr) Unwrap() error { return e.err }

// Policy decides what the download may send: a GET over https on port 443 to
// the pinned release's file on github.com, or to GitHub's asset host where
// it redirects, with a User-Agent and nothing else. No credential, cookie,
// body or other header.
type Policy struct {
	// AllowLoopback lets tests talk to a fake GitHub on this computer. Set
	// it in code, never from the environment or a flag.
	AllowLoopback bool
}

func deny(why string) error { return fmt.Errorf("%w: %s", ErrNotAllowed, why) }

// CheckURL returns nil when rawURL is one the download may ask.
func (p Policy) CheckURL(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return deny("not an absolute URL")
	}
	return p.checkURL(u)
}

func pinnedName(name string) bool {
	for _, a := range assets {
		if a.Name == name {
			return true
		}
	}
	return false
}

func (p Policy) checkURL(u *url.URL) error {
	host := strings.ToLower(u.Hostname())
	switch {
	case u.User != nil:
		return deny("the URL has user info")
	case u.Fragment != "":
		return deny("the URL has a fragment")
	}
	if p.AllowLoopback && (host == "127.0.0.1" || host == "::1" || host == "localhost") && (u.Scheme == "http" || u.Scheme == "https") {
		return nil
	}
	switch {
	case u.Scheme != "https":
		return deny("not https")
	case u.Port() != "" && u.Port() != "443":
		return deny("not port 443")
	}
	switch host {
	case ReleaseHost:
		name, ok := strings.CutPrefix(u.Path, ReleasePath)
		switch {
		case u.RawQuery != "" || u.ForceQuery:
			return deny("a query on " + ReleaseHost)
		case !ok || !pinnedName(name) || (u.RawPath != "" && u.RawPath != u.Path):
			return deny("not a pinned file of cloudflared " + Version)
		}
		return nil
	case AssetHost:
		return nil // GitHub's signed address for the file: the hash decides
	}
	return deny("not " + ReleaseHost + " or " + AssetHost)
}

// Check returns nil when r may go: a GET with no body and no header but
// User-Agent (Go's transport adds Accept-Encoding itself).
func (p Policy) Check(r *http.Request) error {
	if r.Method != http.MethodGet {
		return deny("not a GET")
	}
	if r.Body != nil && r.Body != http.NoBody || r.ContentLength != 0 {
		return deny("the request has a body")
	}
	for k := range r.Header {
		if c := http.CanonicalHeaderKey(k); c != "User-Agent" && c != "Accept-Encoding" {
			return deny("the request carries " + c)
		}
	}
	return p.checkURL(r.URL)
}

// checked refuses any request the policy does not allow, before connecting.
type checked struct {
	policy Policy
	next   http.RoundTripper
}

func (c checked) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := c.policy.Check(r); err != nil {
		return nil, err
	}
	return c.next.RoundTrip(r)
}

// DownloadOptions configures Download. The zero value downloads for this
// computer from GitHub.
type DownloadOptions struct {
	GOOS, GOARCH string
	Home         string
	// Version is this Semper's, for the User-Agent.
	Version string
	Policy  Policy
	// Base replaces https://github.com, and Asset the pinned file: tests
	// only, and Base must still pass Policy.
	Base  string
	Asset *Asset
	// Transport carries the requests (tests: the fake's). nil: Go's default.
	Transport http.RoundTripper
	Timeout   time.Duration
	// Meter counts the download for Settings, Usage. nil: usage.Default.
	Meter *usage.Meter
}

// Download fetches the pinned cloudflared for this computer, checks its
// SHA-256, and keeps it as <home>/bin/cloudflared, ready to run. Its errors
// are one sentence the person reads; the cause is wrapped for logs.
func Download(ctx context.Context, o DownloadOptions) (string, error) {
	if o.GOOS == "" {
		o.GOOS, o.GOARCH = runtime.GOOS, runtime.GOARCH
	}
	a, ok := AssetFor(o.GOOS, o.GOARCH)
	if o.Asset != nil {
		a, ok = *o.Asset, true
	}
	if !ok {
		return "", wordsErr{words: NoAssetWords, err: fmt.Errorf("no pinned cloudflared for %s/%s", o.GOOS, o.GOARCH)}
	}
	src := a.URL()
	if o.Base != "" {
		src = strings.TrimSuffix(o.Base, "/") + ReleasePath + a.Name
	}
	if err := o.Policy.CheckURL(src); err != nil {
		return "", wordsErr{words: DownloadWords, err: err}
	}
	if o.Timeout <= 0 {
		o.Timeout = DefaultDownloadTimeout
	}
	if o.Meter == nil {
		o.Meter = usage.Default
	}
	next := o.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	hc := &http.Client{
		Timeout:   o.Timeout,
		Transport: checked{policy: o.Policy, next: next},
		// No Jar. A redirect is followed only to a place the policy allows,
		// and the policy lets no credential through.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return deny("too many redirects")
			}
			req.Header.Del("Referer") // Go adds it on a redirect; the asset host needs none
			return o.Policy.Check(req)
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
	if err != nil {
		return "", wordsErr{words: DownloadWords, err: err}
	}
	req.Header.Set("User-Agent", ident.UserAgent(o.Version))
	o.Meter.Count(UsageTool, DownloadCall)
	res, err := hc.Do(req)
	if err != nil {
		return "", wordsErr{words: DownloadWords, err: err}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", wordsErr{words: DownloadWords, err: fmt.Errorf("GitHub answered HTTP %d", res.StatusCode)}
	}
	dir := BinDir(o.Home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", wordsErr{words: KeepWords, err: err}
	}
	part, err := os.CreateTemp(dir, ".download-*")
	if err != nil {
		return "", wordsErr{words: KeepWords, err: err}
	}
	defer os.Remove(part.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(part, h), io.LimitReader(res.Body, MaxDownload+1))
	if cerr := part.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil:
		return "", wordsErr{words: DownloadWords, err: err}
	case n > MaxDownload:
		return "", wordsErr{words: MismatchWords, err: fmt.Errorf("the download is over %d bytes", MaxDownload)}
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != a.SHA256 {
		return "", wordsErr{words: MismatchWords, err: fmt.Errorf("SHA-256 %s, want %s", got, a.SHA256)}
	}
	bin := part.Name()
	if a.Tgz {
		if bin, err = untar(part.Name(), dir); err != nil {
			return "", wordsErr{words: MismatchWords, err: err}
		}
		defer os.Remove(bin)
	}
	if err := os.Chmod(bin, 0o755); err != nil {
		return "", wordsErr{words: KeepWords, err: err}
	}
	final := filepath.Join(dir, BinName(o.GOOS))
	if err := os.Rename(bin, final); err != nil {
		return "", wordsErr{words: KeepWords, err: err}
	}
	return final, nil
}

// untar takes the file named cloudflared out of a checked tgz, into dir.
func untar(archive, dir string) (string, error) {
	f, err := os.Open(archive)
	if err != nil {
		return "", err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return "", err
	}
	r := tar.NewReader(z)
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return "", errors.New("the archive holds no cloudflared")
		}
		if err != nil {
			return "", err
		}
		if h.Typeflag != tar.TypeReg || filepath.Base(h.Name) != "cloudflared" || h.Name != filepath.Base(h.Name) {
			continue
		}
		out, err := os.CreateTemp(dir, ".cloudflared-*")
		if err != nil {
			return "", err
		}
		n, err := io.Copy(out, io.LimitReader(r, MaxDownload+1))
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err == nil && n > MaxDownload {
			err = errors.New("cloudflared in the archive is too large")
		}
		if err != nil {
			os.Remove(out.Name())
			return "", err
		}
		return out.Name(), nil
	}
}
