package endpoint

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSecurityNoWayToSkipTheCertificateCheck: no Go file Semper ships turns
// certificate checks off, and only tests give an endpoint another root
// (DECISIONS 109). The words are split so this file does not match itself.
// One file is named: a paired device's TLS, where the computer's key is
// pinned by its hash in place of a chain (DECISIONS 222). It must keep the
// pin.
func TestSecurityNoWayToSkipTheCertificateCheck(t *testing.T) {
	root := moduleRoot(t)
	skip, trust := "Insecure"+"SkipVerify", ".With"+"Trust("
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", ".git", "vendor", "dist":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if strings.Contains(string(b), skip) && !pinned(rel, string(b)) {
			t.Errorf("%s turns certificate checks off", rel)
		}
		if strings.Contains(string(b), trust) && filepath.Dir(rel) != filepath.Join("internal", "provider", "endpoint") {
			t.Errorf("%s gives an endpoint a trust of its own outside a test", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// pinned is the paired device's TLS: the chain check off, the pin in its
// place, in the one file allowed.
func pinned(rel, src string) bool {
	return rel == filepath.Join("internal", "link", "pin.go") &&
		strings.Contains(src, "VerifyConnection:") && strings.Contains(src, "devices.KeyHash(cs.PeerCertificates[0].PublicKey)") &&
		strings.Contains(src, "h != daemonID")
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above the test")
		}
		dir = parent
	}
}
