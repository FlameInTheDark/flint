// Package secrets stores credentials referenced by database connection
// profiles and API environments. Profile files (shareable, committable)
// only ever hold a *reference* to a secret; the value lives here.
//
// Two backends ship in v1 behind one interface:
//
//   - "env:NAME" references resolve from the process environment and
//     store nothing (the CI/team convention).
//   - everything else is a vault key in ~/.go-gpui/editor/secrets.json,
//     written 0600 (best-effort on Windows, where the config dir ACL is
//     the real boundary) with atomic temp+rename writes.
//
// An OS-keychain backend (Windows Credential Manager / Secret Service)
// can be added behind SecretStore later without touching callers.
package secrets

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/FlameInTheDark/flint/internal/config"
)

// SecretStore resolves and writes named secrets.
type SecretStore interface {
	Get(ref string) (string, error)
	Set(ref, value string) error
	Delete(ref string) error
}

// EnvRef prefixes a reference resolved from the environment.
const EnvRef = "env:"

// Resolve returns the value for a reference: env:NAME from the
// environment, otherwise the vault key.
func Resolve(store SecretStore, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", nil
	}
	if strings.HasPrefix(ref, EnvRef) {
		name := strings.TrimPrefix(ref, EnvRef)
		v, ok := os.LookupEnv(name)
		if !ok {
			return "", fmt.Errorf("environment variable %s is not set", name)
		}
		return v, nil
	}
	if store == nil {
		return "", fmt.Errorf("no secret store configured for reference %q", ref)
	}
	return store.Get(ref)
}

// VaultKey is the canonical vault key for a connection profile's password.
func VaultKey(profileID string) string { return "database/" + profileID + "/password" }

// FileVault is the JSON-file SecretStore at <configDir>/secrets.json.
type FileVault struct {
	mu   sync.Mutex
	path string
	data map[string]string
}

// NewFileVault loads the vault at the config dir (missing file = empty).
func NewFileVault() *FileVault {
	p := filepath.Join(config.Dir(), "secrets.json")
	v := &FileVault{path: p, data: map[string]string{}}
	if b, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(b, &v.data)
		if v.data == nil {
			v.data = map[string]string{}
		}
	}
	return v
}

// NewVaultAt loads a vault from an explicit path (tests).
func NewVaultAt(path string) *FileVault {
	v := &FileVault{path: path, data: map[string]string{}}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &v.data)
		if v.data == nil {
			v.data = map[string]string{}
		}
	}
	return v
}

func (v *FileVault) Get(ref string) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	s, ok := v.data[ref]
	if !ok {
		return "", fmt.Errorf("secret %q not found in vault", ref)
	}
	return s, nil
}

func (v *FileVault) Set(ref, value string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.data[ref] = value
	return v.saveLocked()
}

func (v *FileVault) Delete(ref string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.data, ref)
	return v.saveLocked()
}

func (v *FileVault) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(v.path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v.data, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(v.path), "secrets-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// Best-effort owner-only permissions (POSIX); Windows ignores the bits.
	_ = os.Chmod(name, 0o600)
	return os.Rename(name, v.path)
}
