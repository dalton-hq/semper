package secrets

import (
	"errors"
	"fmt"
	"slices"

	"github.com/zalando/go-keyring"

	"github.com/dalton-hq/semper/internal/config"
)

// ErrNotFound means the keychain has no value for the key.
var ErrNotFound = errors.New("not found in the keychain")

// Keychain stores Semper's own secrets in the OS keychain. Every value it reads
// or writes is registered for redaction. It never touches other apps' items.
type Keychain struct {
	service string
	former  []string
	reg     *Registry
}

// NewKeychain returns a keychain for one service name, e.g. "semper". former are
// the service names used before a rename (DECISIONS 070): a key found only
// under one of them is copied to service when read, and Delete removes it
// under every name. For Semper's own service (config.KeychainService) the
// former names in config are always added, so every caller carries its keys
// over. A former name equal to service is skipped.
func NewKeychain(service string, reg *Registry, former ...string) *Keychain {
	if service == config.KeychainService {
		former = append(former, config.FormerKeychainServices...)
	}
	k := &Keychain{service: service, reg: reg}
	for _, f := range former {
		if f != service && !slices.Contains(k.former, f) {
			k.former = append(k.former, f)
		}
	}
	return k
}

// Get returns the value for key, or an error wrapping ErrNotFound.
func (k *Keychain) Get(key string) (string, error) {
	v, err := keyring.Get(k.service, key)
	if errors.Is(err, keyring.ErrNotFound) {
		return k.copyFormer(key)
	}
	if err != nil {
		return "", k.fail("read", key, err)
	}
	k.reg.Add(v)
	return v, nil
}

// copyFormer looks for key under the former service names, newest first, and
// copies the first value found to the current service. The former item stays,
// so an older version still finds it.
func (k *Keychain) copyFormer(key string) (string, error) {
	for _, f := range k.former {
		v, err := keyring.Get(f, key)
		if errors.Is(err, keyring.ErrNotFound) {
			continue
		}
		if err != nil {
			return "", k.fail("read", key, err)
		}
		k.reg.Add(v)
		if err := keyring.Set(k.service, key, v); err != nil {
			return "", k.fail("write", key, err)
		}
		return v, nil
	}
	return "", fmt.Errorf("keychain %s/%s: %w", k.service, key, ErrNotFound)
}

// Set stores value under key.
func (k *Keychain) Set(key, value string) error {
	k.reg.Add(value)
	if err := keyring.Set(k.service, key, value); err != nil {
		return k.fail("write", key, err)
	}
	return nil
}

// Delete removes key under the service and every former name, so a later
// read cannot bring an old value back. Deleting a key that is under none of
// them returns an error wrapping ErrNotFound.
func (k *Keychain) Delete(key string) error {
	found := false
	for _, s := range append([]string{k.service}, k.former...) {
		err := keyring.Delete(s, key)
		if errors.Is(err, keyring.ErrNotFound) {
			continue
		}
		if err != nil {
			return k.fail("delete", key, err)
		}
		found = true
	}
	if !found {
		return fmt.Errorf("keychain %s/%s: %w", k.service, key, ErrNotFound)
	}
	return nil
}

// fail wraps a keychain error with its text scrubbed, in case the backend
// echoed a value back.
func (k *Keychain) fail(action, key string, err error) error {
	return fmt.Errorf("keychain %s %s/%s: %s", action, k.service, key, k.reg.Scrub(err.Error()))
}
