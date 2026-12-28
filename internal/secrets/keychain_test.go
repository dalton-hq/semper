package secrets

import (
	"errors"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/dalton-hq/semper/internal/config"
)

func newTestKeychain(t *testing.T) (*Keychain, *Registry) {
	t.Helper()
	keyring.MockInit() // in-memory store: tests never touch the real keychain
	reg := NewRegistry()
	return NewKeychain("semper-test", reg), reg
}

func TestKeychainRoundTrip(t *testing.T) {
	kc, _ := newTestKeychain(t)
	if err := kc.Set("session-key", "s3cret-value"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	got, err := kc.Get("session-key")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got != "s3cret-value" {
		t.Errorf("Get = %q, want %q", got, "s3cret-value")
	}
}

func TestKeychainMissingKeyIsErrNotFound(t *testing.T) {
	kc, _ := newTestKeychain(t)
	_, err := kc.Get("nope")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get missing = %v, want ErrNotFound", err)
	}
}

func TestKeychainDeleteRemovesTheValue(t *testing.T) {
	kc, _ := newTestKeychain(t)
	if err := kc.Set("k", "v-to-delete"); err != nil {
		t.Fatal(err)
	}
	if err := kc.Delete("k"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := kc.Get("k"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete = %v, want ErrNotFound", err)
	}
}

func TestSecurityKeychainValuesAreRegisteredForRedaction(t *testing.T) {
	tests := map[string]func(kc *Keychain) string{
		"set": func(kc *Keychain) string {
			_ = kc.Set("a", "value-from-set")
			return "value-from-set"
		},
		"get": func(kc *Keychain) string {
			keyring.Set("semper-test", "b", "value-from-get") // stored by an earlier run
			_, _ = kc.Get("b")
			return "value-from-get"
		},
	}
	for name, use := range tests {
		t.Run(name, func(t *testing.T) {
			kc, reg := newTestKeychain(t)
			secret := use(kc)
			if got := reg.Scrub("x " + secret + " y"); strings.Contains(got, secret) {
				t.Errorf("value from %s is not registered: Scrub gave %q", name, got)
			}
		})
	}
}

func TestAKeyUnderAFormerServiceIsCopiedOnRead(t *testing.T) {
	keyring.MockInit()
	reg := NewRegistry()
	if err := keyring.Set("old-test", "hermes-api-key:a", "key-from-before"); err != nil {
		t.Fatal(err)
	}
	kc := NewKeychain("new-test", reg, "old-test")
	got, err := kc.Get("hermes-api-key:a")
	if err != nil || got != "key-from-before" {
		t.Fatalf("Get = %q, %v; want the former service's value", got, err)
	}
	if v, err := keyring.Get("new-test", "hermes-api-key:a"); err != nil || v != "key-from-before" {
		t.Errorf("not copied to the new service: %q, %v", v, err)
	}
	if v, err := keyring.Get("old-test", "hermes-api-key:a"); err != nil || v != "key-from-before" {
		t.Errorf("the former value changed: %q, %v", v, err)
	}
	if s := reg.Scrub("x key-from-before y"); strings.Contains(s, "key-from-before") {
		t.Errorf("a copied value is not registered for redaction: %q", s)
	}
}

func TestTheNewServiceWinsOverAFormerOne(t *testing.T) {
	keyring.MockInit()
	keyring.Set("old-test", "k", "old-value")
	keyring.Set("new-test", "k", "new-value")
	got, err := NewKeychain("new-test", NewRegistry(), "old-test").Get("k")
	if err != nil || got != "new-value" {
		t.Errorf("Get = %q, %v; want the new service's value", got, err)
	}
}

func TestDeleteRemovesTheKeyUnderEveryName(t *testing.T) {
	keyring.MockInit()
	keyring.Set("old-test", "k", "old-value")
	keyring.Set("new-test", "k", "new-value")
	kc := NewKeychain("new-test", NewRegistry(), "old-test")
	if err := kc.Delete("k"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	// Otherwise the next read would bring the former value back.
	if _, err := kc.Get("k"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete = %v, want ErrNotFound", err)
	}
	if err := kc.Delete("k"); !errors.Is(err, ErrNotFound) {
		t.Errorf("second Delete = %v, want ErrNotFound", err)
	}
}

func TestAFormerServiceEqualToTheCurrentOneIsSkipped(t *testing.T) {
	keyring.MockInit()
	kc := NewKeychain("same-test", NewRegistry(), "same-test")
	if err := kc.Set("k", "v"); err != nil {
		t.Fatal(err)
	}
	if err := kc.Delete("k"); err != nil {
		t.Errorf("Delete = %v, want nil", err)
	}
}

func TestTheProductServiceAlwaysLooksUnderItsFormerNames(t *testing.T) {
	// Every keychain for Semper's own service carries keys over, even when its
	// caller passes no former names, so a new connector is covered too.
	keyring.MockInit()
	save := config.FormerKeychainServices
	t.Cleanup(func() { config.FormerKeychainServices = save })
	config.FormerKeychainServices = []string{"old-product-test"}
	keyring.Set("old-product-test", "claude-api-key", "key-from-before")
	got, err := NewKeychain(config.KeychainService, NewRegistry()).Get("claude-api-key")
	if err != nil || got != "key-from-before" {
		t.Errorf("Get = %q, %v; want the former service's value", got, err)
	}
	// Another service gets only what its caller names.
	if _, err := NewKeychain("other-test", NewRegistry()).Get("claude-api-key"); !errors.Is(err, ErrNotFound) {
		t.Errorf("another service read the product's former one: %v", err)
	}
}
