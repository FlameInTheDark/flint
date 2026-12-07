package database

import (
	"fmt"
	"strings"

	"github.com/FlameInTheDark/flint/internal/secrets"
)

// Category groups engines by interaction model. The UI adapts per
// category: SQL engines get consoles + data editors, document/KV/search
// engines get their own viewers over the same Result model.
type Category string

const (
	CategorySQL        Category = "sql"
	CategoryDocument   Category = "document"
	CategoryKeyValue   Category = "key-value"
	CategoryWideColumn Category = "wide-column"
	CategorySearch     Category = "search"
)

// Profile is one named database connection (a data source in IntelliJ
// terms). It never holds a password: PasswordRef names the secret in the
// secrets store (or "env:NAME"). DSN, when set, overrides the field-built
// connection string and is treated as secret material — it is stripped
// from project files and exports.
type Profile struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Engine      string            `json:"engine"` // registry id: postgres, mysql, …
	Host        string            `json:"host,omitempty"`
	Port        int               `json:"port,omitempty"`
	Database    string            `json:"database,omitempty"`
	User        string            `json:"user,omitempty"`
	PasswordRef string            `json:"password_ref,omitempty"`
	DSN         string            `json:"dsn,omitempty"`
	SSLMode     string            `json:"ssl_mode,omitempty"` // disable|require|verify-ca|verify-full (engine spelling)
	Params      map[string]string `json:"params,omitempty"`
	ReadOnly    bool              `json:"read_only,omitempty"`
	Color       string            `json:"color,omitempty"` // datasource color tag (#RRGGBB)
	Group       string            `json:"group,omitempty"`

	// Project is set at load time when the profile came from the
	// project's .flint/connections.json (shared, secret-free).
	Project bool `json:"-"`
}

// DisplayName returns the profile name or a synthesized fallback.
func (p Profile) DisplayName() string {
	if p.Name != "" {
		return p.Name
	}
	if p.Host != "" {
		return p.Host
	}
	return p.ID
}

// Endpoint renders host:port/database for tree labels (no secrets).
func (p Profile) Endpoint() string {
	loc := p.Host
	if p.Port != 0 {
		loc = fmt.Sprintf("%s:%d", p.Host, p.Port)
	}
	if p.Database != "" {
		if loc != "" {
			loc += "/"
		}
		loc += p.Database
	}
	return loc
}

// Password resolves the profile password through ref resolution: the
// vault (via store) or an env: reference. Empty when no ref is set.
func (p Profile) Password(store secrets.SecretStore) (string, error) {
	if p.PasswordRef == "" {
		return "", nil
	}
	return secrets.Resolve(store, p.PasswordRef)
}

// Redacted returns a copy safe to log or export: secrets dropped.
func (p Profile) Redacted() Profile {
	out := p
	out.PasswordRef = ""
	out.DSN = ""
	out.Project = false
	if out.Params != nil {
		cp := make(map[string]string, len(out.Params))
		for k, v := range out.Params {
			// Common password-carrying param names never leave the machine.
			lk := strings.ToLower(k)
			if strings.Contains(lk, "password") || strings.Contains(lk, "passwd") || lk == "pwd" {
				continue
			}
			cp[k] = v
		}
		out.Params = cp
	}
	return out
}

// Validate checks the fields every engine needs.
func (p Profile) Validate() error {
	if strings.TrimSpace(p.ID) == "" {
		return fmt.Errorf("connection id is required")
	}
	if strings.TrimSpace(p.Engine) == "" {
		return fmt.Errorf("connection %q: engine is required", p.DisplayName())
	}
	return nil
}
