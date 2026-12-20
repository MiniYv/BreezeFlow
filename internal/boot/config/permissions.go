package config

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"

	"obrt/internal/model"
	"obrt/internal/onebot/actions"
)

// PermissionsVersion is the permissions.json schema version.
const PermissionsVersion = 1

// PermissionsFile stores every permission group and its action policies.
type PermissionsFile struct {
	Version int                     `json:"version"`
	Groups  []model.PermissionGroup `json:"groups"`
	// MCPPermissionGroupID mirrors the runtime store's persisted MCP binding.
	MCPPermissionGroupID string `json:"mcpPermissionGroupId,omitempty"`
}

// KnownActionNames returns every canonical action name from the registry.
func KnownActionNames() map[string]bool {
	known := make(map[string]bool)
	for _, d := range actions.DescribeAll() {
		known[d.Name] = true
	}
	return known
}

// KnownActions returns the sorted canonical action names.
func KnownActions() []string {
	docs := actions.DescribeAll()
	out := make([]string, 0, len(docs))
	for _, d := range docs {
		out = append(out, d.Name)
	}
	sort.Strings(out)
	return out
}

// DefaultPermissions builds the built-in groups for both protocol units.
func DefaultPermissions() *PermissionsFile {
	return &PermissionsFile{
		Version: PermissionsVersion,
		Groups: []model.PermissionGroup{
			model.NewDefaultPermissionGroupFor(model.GroupProtocolOneBot, KnownActions()),
			model.NewDefaultPermissionGroupFor(model.GroupProtocolMCP, KnownActions()),
		},
		MCPPermissionGroupID: model.MCPDefaultGroupID,
	}
}

// Normalize fills schema defaults and locked action invariants.
func (f *PermissionsFile) Normalize() {
	if f == nil {
		return
	}
	if f.Version == 0 {
		f.Version = PermissionsVersion
	}
	for i := range f.Groups {
		f.Groups[i].Normalize()
	}
	// Legacy files predate protocol-scoped groups: add the missing built-in
	// defaults so every unit always has one.
	addDefault := func(protocol, groupID string) bool {
		for i := range f.Groups {
			if f.Groups[i].ID == groupID {
				return false
			}
		}
		f.Groups = append(f.Groups, model.NewDefaultPermissionGroupFor(protocol, KnownActions()))
		return true
	}
	addDefault(model.GroupProtocolOneBot, model.DefaultGroupID)
	addDefault(model.GroupProtocolMCP, model.MCPDefaultGroupID)
	// The MCP binding must point at an MCP group; anything else falls back.
	if !f.isProtocolGroup(f.MCPPermissionGroupID, model.GroupProtocolMCP) {
		f.MCPPermissionGroupID = model.MCPDefaultGroupID
	}
}

// isProtocolGroup reports whether id exists and belongs to protocol.
func (f *PermissionsFile) isProtocolGroup(id, protocol string) bool {
	g, ok := f.Group(id)
	return ok && g.Protocol == protocol
}

// Validate checks versions, group constraints and known action names.
func (f *PermissionsFile) Validate() error {
	if f == nil {
		return fmt.Errorf("config: permissions file is nil")
	}
	if f.Version != PermissionsVersion {
		return fmt.Errorf("config: unsupported permissions version %d", f.Version)
	}
	known := KnownActionNames()
	seen := make(map[string]bool, len(f.Groups))
	hasDefault := false
	hasMCPDefault := false
	for i := range f.Groups {
		g := &f.Groups[i]
		if err := g.Validate(); err != nil {
			return fmt.Errorf("config: permissions: %w", err)
		}
		if seen[g.ID] {
			return fmt.Errorf("config: permissions: duplicate group id %q", g.ID)
		}
		seen[g.ID] = true
		if g.ID == model.DefaultGroupID {
			hasDefault = true
		}
		if g.ID == model.MCPDefaultGroupID {
			hasMCPDefault = true
		}
		for name := range g.Actions {
			if !known[name] {
				return fmt.Errorf("config: permissions: group %q has unknown action %q", g.ID, name)
			}
		}
	}
	if !hasDefault {
		return fmt.Errorf("config: permissions: missing default group %q", model.DefaultGroupID)
	}
	if !hasMCPDefault {
		return fmt.Errorf("config: permissions: missing default group %q", model.MCPDefaultGroupID)
	}
	if f.MCPPermissionGroupID != "" && !f.ValidateMCPBinding() {
		return fmt.Errorf("config: permissions: mcpPermissionGroupId %q is not an MCP group", f.MCPPermissionGroupID)
	}
	return nil
}

// ValidateMCPBinding reports whether MCPPermissionGroupID names an MCP group.
func (f *PermissionsFile) ValidateMCPBinding() bool {
	return f.isProtocolGroup(f.MCPPermissionGroupID, model.GroupProtocolMCP)
}

// Group returns the group with the given id.
func (f *PermissionsFile) Group(id string) (*model.PermissionGroup, bool) {
	if f == nil {
		return nil, false
	}
	for i := range f.Groups {
		if f.Groups[i].ID == id {
			return &f.Groups[i], true
		}
	}
	return nil, false
}

// DefaultGroup returns the built-in OneBot default group, if present.
func (f *PermissionsFile) DefaultGroup() *model.PermissionGroup {
	g, _ := f.Group(model.DefaultGroupID)
	return g
}

// MCPDefaultGroup returns the built-in MCP default group, if present.
func (f *PermissionsFile) MCPDefaultGroup() *model.PermissionGroup {
	g, _ := f.Group(model.MCPDefaultGroupID)
	return g
}

// Clone deep-copies the file so callers can edit without shared maps.
func (f *PermissionsFile) Clone() *PermissionsFile {
	if f == nil {
		return nil
	}
	out := &PermissionsFile{
		Version:              f.Version,
		Groups:               make([]model.PermissionGroup, len(f.Groups)),
		MCPPermissionGroupID: f.MCPPermissionGroupID,
	}
	copy(out.Groups, f.Groups)
	for i := range out.Groups {
		src := f.Groups[i].Actions
		if src == nil {
			out.Groups[i].Actions = nil
			continue
		}
		dst := make(map[string]model.ActionPermission, len(src))
		for k, v := range src {
			dst[k] = v
		}
		out.Groups[i].Actions = dst
	}
	return out
}

// LoadPermissions reads and validates permissions.json; a missing file yields
// the built-in defaults without writing anything.
func LoadPermissions(path string) (*PermissionsFile, error) {
	raw, err := ReadFileNoSymlink(path)
	if err != nil {
		if os.IsNotExist(err) {
			return DefaultPermissions(), nil
		}
		return nil, fmt.Errorf("config: read %s: %w", path, err)
	}
	f := &PermissionsFile{}
	if err := json.Unmarshal(raw, f); err != nil {
		return nil, fmt.Errorf("config: parse %s: %w", path, err)
	}
	f.Normalize()
	if err := f.Validate(); err != nil {
		return nil, err
	}
	return f, nil
}

// SavePermissions normalizes, validates and atomically writes permissions.json.
func SavePermissions(path string, f *PermissionsFile) error {
	if f == nil {
		return fmt.Errorf("config: permissions file is nil")
	}
	f.Normalize()
	if err := f.Validate(); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("config: marshal permissions: %w", err)
	}
	raw = append(raw, '\n')
	return WriteFileAtomic(path, raw, 0o600)
}
