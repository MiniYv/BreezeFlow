package config

// registry.go owns config/instances/registry.json: the single index that answers
// "which accounts are registered, where each lives, and whether it auto-injects".
// It is keyed by uin, so a manual add and a later discovery of the same account
// must never produce two rows.

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// RegistryVersion is the registry.json schema version.
const RegistryVersion = 1

// Account is one registered QQ account row. UIN is the unique key.
type Account struct {
	UIN        int64  `json:"uin"`
	InstanceID string `json:"instanceId"`
	ProfileDir string `json:"profileDir,omitempty"`
	AutoInject bool   `json:"autoInject"`
	Nickname   string `json:"nickname,omitempty"`
}

// Registry is the account index file.
type Registry struct {
	Version  int       `json:"version"`
	Accounts []Account `json:"accounts"`
}

// NewRegistry returns an empty registry at the current schema version.
func NewRegistry() *Registry {
	return &Registry{Version: RegistryVersion, Accounts: []Account{}}
}

// Normalize fills the schema version and drops duplicate uin rows (first wins),
// so a hand-edited file cannot leave the index ambiguous. A nil account list is
// promoted to an empty array so the file always carries [] rather than null.
func (r *Registry) Normalize() {
	if r == nil {
		return
	}
	if r.Version == 0 {
		r.Version = RegistryVersion
	}
	if r.Accounts == nil {
		r.Accounts = []Account{}
	}
	seen := make(map[int64]bool, len(r.Accounts))
	out := r.Accounts[:0]
	for _, a := range r.Accounts {
		if a.UIN <= 0 || seen[a.UIN] {
			continue
		}
		seen[a.UIN] = true
		out = append(out, a)
	}
	r.Accounts = out
}

// FindByUIN returns the account row for a uin, if present.
func (r *Registry) FindByUIN(uin int64) (Account, bool) {
	if r == nil {
		return Account{}, false
	}
	for _, a := range r.Accounts {
		if a.UIN == uin {
			return a, true
		}
	}
	return Account{}, false
}

// FindByInstanceID returns the account row whose instance id matches, if any.
func (r *Registry) FindByInstanceID(id string) (Account, bool) {
	if r == nil {
		return Account{}, false
	}
	for _, a := range r.Accounts {
		if a.InstanceID == id {
			return a, true
		}
	}
	return Account{}, false
}

// Add appends an account row, rejecting a duplicate uin so the key stays unique.
func (r *Registry) Add(a Account) error {
	if a.UIN <= 0 {
		return fmt.Errorf("config: registry uin must be positive")
	}
	if _, ok := r.FindByUIN(a.UIN); ok {
		return fmt.Errorf("config: registry already has uin %d", a.UIN)
	}
	r.Accounts = append(r.Accounts, a)
	return nil
}

// Update replaces the row with the same uin, returning false when absent.
func (r *Registry) Update(a Account) bool {
	for i := range r.Accounts {
		if r.Accounts[i].UIN == a.UIN {
			r.Accounts[i] = a
			return true
		}
	}
	return false
}

// Remove deletes the row with the given uin.
func (r *Registry) Remove(uin int64) bool {
	for i := range r.Accounts {
		if r.Accounts[i].UIN == uin {
			r.Accounts = append(r.Accounts[:i], r.Accounts[i+1:]...)
			return true
		}
	}
	return false
}

// LoadRegistry reads registry.json. A missing or empty file yields an empty
// registry without writing anything; a corrupt file is an error.
func LoadRegistry(path string) (*Registry, error) {
	raw, err := ReadFileNoSymlink(path)
	if err != nil {
		if os.IsNotExist(err) {
			return NewRegistry(), nil
		}
		return nil, fmt.Errorf("config: read %s: %w", path, err)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return NewRegistry(), nil
	}
	r := &Registry{}
	if err := json.Unmarshal(raw, r); err != nil {
		return nil, fmt.Errorf("config: parse %s: %w", path, err)
	}
	r.Normalize()
	return r, nil
}

// SaveRegistry normalizes and atomically writes registry.json.
func SaveRegistry(path string, r *Registry) error {
	if r == nil {
		return fmt.Errorf("config: registry is nil")
	}
	r.Normalize()
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return fmt.Errorf("config: marshal registry: %w", err)
	}
	raw = append(raw, '\n')
	return WriteFileAtomic(path, raw, 0o600)
}
