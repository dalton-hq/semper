package tunnel

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/dalton-hq/semper/internal/usage"
)

// Every pinned file is one of the release's own, with a SHA-256.
func TestThePinnedRelease(t *testing.T) {
	hex64 := regexp.MustCompile(`^[0-9a-f]{64}$`)
	for _, sys := range []string{"darwin/arm64", "darwin/amd64", "linux/amd64", "linux/arm64", "windows/amd64"} {
		goos, goarch, _ := strings.Cut(sys, "/")
		a, ok := AssetFor(goos, goarch)
		if !ok {
			t.Errorf("no cloudflared for %s", sys)
			continue
		}
		if !hex64.MatchString(a.SHA256) {
			t.Errorf("%s: %q is not a SHA-256", sys, a.SHA256)
		}
		if !strings.HasPrefix(a.Name, "cloudflared-"+goos+"-"+goarch) {
			t.Errorf("%s: %q is another system's file", sys, a.Name)
		}
		if a.Tgz != (goos == "darwin") {
			t.Errorf("%s: tgz %v", sys, a.Tgz)
		}
		if want := "https://github.com/cloudflare/cloudflared/releases/download/" + Version + "/" + a.Name; a.URL() != want {
			t.Errorf("%s: URL %q, want %q", sys, a.URL(), want)
		}
		if err := (Policy{}).CheckURL(a.URL()); err != nil {
			t.Errorf("%s: the policy refuses the pinned URL: %v", sys, err)
		}
	}
	if _, ok := AssetFor("plan9", "amd64"); ok {
		t.Error("a system with no pinned file has one")
	}
}

// The download may reach only the release's address and where GitHub sends
// it, over https on 443, with nothing that could carry a credential.
func TestTheDownloadPolicy(t *testing.T) {
	a, _ := AssetFor("darwin", "arm64")
	pinned := a.URL()
	for _, tc := range []struct {
		name string
		url  string
		ok   bool
	}{
		{"the pinned file", pinned, true},
		{"port 443 said out loud", strings.Replace(pinned, "github.com", "github.com:443", 1), true},
		{"GitHub's asset host, with its signed query", "https://" + AssetHost + "/github-production-release-asset/106867604/abc?sp=r&sig=x", true},
		{"plain http", strings.Replace(pinned, "https://", "http://", 1), false},
		{"another port", strings.Replace(pinned, "github.com", "github.com:8443", 1), false},
		{"user info", strings.Replace(pinned, "https://", "https://me:secret@", 1), false},
		{"another release", strings.Replace(pinned, Version, "2020.1.1", 1), false},
		{"another repository", "https://github.com/someone/cloudflared/releases/download/" + Version + "/" + a.Name, false},
		{"a file that is not pinned", "https://github.com/cloudflare/cloudflared/releases/download/" + Version + "/cloudflared-linux-386", false},
		{"a query on github.com", pinned + "?x=1", false},
		{"a fragment", pinned + "#x", false},
		{"a look-alike host", strings.Replace(pinned, "github.com", "github.com.example.com", 1), false},
		{"objects host", "https://objects.githubusercontent.com/x", false},
		{"loopback without the test switch", "https://127.0.0.1/cloudflare/cloudflared/releases/download/" + Version + "/" + a.Name, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := Policy{}.CheckURL(tc.url)
			if (err == nil) != tc.ok {
				t.Errorf("CheckURL(%q) = %v, want ok %v", tc.url, err, tc.ok)
			}
		})
	}
	req, _ := http.NewRequest(http.MethodGet, pinned, nil)
	req.Header.Set("Authorization", "Bearer x")
	if err := (Policy{}).Check(req); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("a request with Authorization: %v", err)
	}
	req, _ = http.NewRequest(http.MethodPost, pinned, nil)
	if err := (Policy{}).Check(req); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("a POST: %v", err)
	}
}

func tgz(t *testing.T, name string, body []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	if err := w.WriteHeader(&tar.Header{Name: "README", Mode: 0o644, Size: 2, Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	w.Write([]byte("hi"))
	if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	w.Write(body)
	w.Close()
	z.Close()
	return b.Bytes()
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// fakeGitHub serves the release's file the way GitHub does: the release's
// address answers 302 to the asset host's signed address, which answers the
// bytes. It fails the test on any request that carries a credential.
func fakeGitHub(t *testing.T, name string, body []byte) (*httptest.Server, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.String())
		mu.Unlock()
		for k := range r.Header {
			switch http.CanonicalHeaderKey(k) {
			case "User-Agent", "Accept-Encoding":
			default:
				t.Errorf("the download sent %s", k)
			}
		}
		switch r.URL.Path {
		case "/cloudflare/cloudflared/releases/download/" + Version + "/" + name:
			http.Redirect(w, r, "/github-production-release-asset/1/x?sp=r&sig=abc", http.StatusFound)
		case "/github-production-release-asset/1/x":
			w.Write(body)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

func downloadOpts(t *testing.T, srv *httptest.Server, a Asset, goos string) DownloadOptions {
	t.Helper()
	return DownloadOptions{GOOS: goos, Home: t.TempDir(), Version: "0.1.0", Base: srv.URL, Asset: &a,
		Policy: Policy{AllowLoopback: true}, Transport: srv.Client().Transport, Meter: usage.NewMeter(nil)}
}

// Get cloudflared: the pinned file, through GitHub's redirect, checked, and
// kept in the Semper home's bin folder, ready to run.
func TestDownloadKeepsThePinnedFile(t *testing.T) {
	bin := []byte("#!/bin/sh\necho a fake cloudflared\n")
	for _, tc := range []struct {
		name string
		goos string
		file []byte
		tgz  bool
	}{
		{"a Mac's tgz", "darwin", tgz(t, "cloudflared", bin), true},
		{"Linux's plain file", "linux", bin, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := Asset{Name: "cloudflared-test", SHA256: sum(tc.file), Tgz: tc.tgz}
			srv, seen := fakeGitHub(t, a.Name, tc.file)
			o := downloadOpts(t, srv, a, tc.goos)
			path, err := Download(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			if want := filepath.Join(o.Home, "bin", BinName(tc.goos)); path != want {
				t.Errorf("kept at %q, want %q", path, want)
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, bin) {
				t.Fatalf("kept %q (%v), want the binary", got, err)
			}
			if fi, _ := os.Stat(path); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o755 {
				t.Errorf("mode %v", fi.Mode())
			}
			entries, _ := os.ReadDir(filepath.Join(o.Home, "bin"))
			if len(entries) != 1 {
				t.Errorf("the bin folder holds %d files, want only cloudflared", len(entries))
			}
			if len(*seen) != 2 || !strings.Contains((*seen)[1], "sig=abc") {
				t.Errorf("requests = %v, want the release, then the asset", *seen)
			}
			if n := counted(o.Meter, DownloadCall); n != 1 {
				t.Errorf("counted %d downloads, want 1", n)
			}
		})
	}
}

func counted(m *usage.Meter, key string) int64 {
	for _, c := range m.Snapshot() {
		if c.Tool == UsageTool && c.Key == key {
			return c.N
		}
	}
	return 0
}

// A download that is not the pinned file is thrown away, with one plain
// sentence, and nothing is kept.
func TestDownloadRefusesAnotherFile(t *testing.T) {
	file := tgz(t, "cloudflared", []byte("not the one"))
	a := Asset{Name: "cloudflared-test", SHA256: sum([]byte("the pinned one")), Tgz: true}
	srv, _ := fakeGitHub(t, a.Name, file)
	o := downloadOpts(t, srv, a, "darwin")
	_, err := Download(context.Background(), o)
	if err == nil || err.Error() != MismatchWords {
		t.Fatalf("err = %v, want %q", err, MismatchWords)
	}
	if strings.Count(MismatchWords, ". ") != 0 || !strings.HasSuffix(MismatchWords, ".") {
		t.Errorf("%q is not one sentence", MismatchWords)
	}
	entries, _ := os.ReadDir(filepath.Join(o.Home, "bin"))
	if len(entries) != 0 {
		t.Errorf("kept %d files after a refusal", len(entries))
	}
}

// A redirect anywhere but GitHub's asset host is never followed.
func TestDownloadFollowsNoRedirectElsewhere(t *testing.T) {
	a := Asset{Name: "cloudflared-test", SHA256: sum([]byte("x"))}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.example/cloudflared", http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	o := downloadOpts(t, srv, a, "linux")
	_, err := Download(context.Background(), o)
	if err == nil || err.Error() != DownloadWords {
		t.Fatalf("err = %v, want %q", err, DownloadWords)
	}
	if !errors.Is(err, ErrNotAllowed) {
		t.Errorf("err = %v, want it refused by the policy", err)
	}
}

// A computer with no pinned file is told so, and nothing is fetched.
func TestDownloadWithNoPinnedFile(t *testing.T) {
	_, err := Download(context.Background(), DownloadOptions{GOOS: "plan9", GOARCH: "amd64", Home: t.TempDir()})
	if err == nil || err.Error() != NoAssetWords {
		t.Fatalf("err = %v, want %q", err, NoAssetWords)
	}
}

// The base a test sets must still be one the policy allows.
func TestDownloadRefusesABaseThePolicyDoesNot(t *testing.T) {
	a := Asset{Name: "cloudflared-test", SHA256: sum([]byte("x"))}
	_, err := Download(context.Background(), DownloadOptions{GOOS: "linux", Home: t.TempDir(), Base: "https://example.com", Asset: &a})
	if !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("err = %v, want refused", err)
	}
}
