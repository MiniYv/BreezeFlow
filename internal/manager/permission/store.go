package permission

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"obrt/internal/model"
	"obrt/internal/obs"
)

type snapshot struct {
	revision       uint64
	order          []string
	groups         map[string]model.PermissionGroup
	mcpGroup       string
	serverBindings map[string]string
}

type permissionsFile struct {
	Version              int                     `json:"version"`
	Groups               []model.PermissionGroup `json:"groups"`
	MCPPermissionGroupID string                  `json:"mcpPermissionGroupId,omitempty"`
}

// Store keeps permission groups in an immutable runtime snapshot and persists
// changes to config/permissions.json with atomic replacement.
type Store struct {
	mu      sync.Mutex
	path    string
	log     *obs.Logger
	catalog func() []model.PermissionActionInfo
	snap    atomic.Pointer[snapshot]
	// seedPending marks a default group this process generated. Only such a
	// group receives the whole catalog; a group read from disk keeps exactly
	// the actions the user left enabled.
	seedPending bool
}

// Open loads the permissions file, generating the default group when missing.
// An empty path creates a memory-only store used by tests.
func Open(path string, log *obs.Logger) (*Store, error) {
	s := &Store{path: path, log: log}
	if path == "" {
		groups := defaultGroups(s.Actions())
		s.snap.Store(newSnapshot(1, groups, model.MCPDefaultGroupID, nil))
		s.seedPending = true
		return s, nil
	}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		groups := defaultGroups(s.Actions())
		if perr := s.persistGroups(groups, model.MCPDefaultGroupID); perr != nil {
			return nil, perr
		}
		s.snap.Store(newSnapshot(1, groups, model.MCPDefaultGroupID, nil))
		s.seedPending = true
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("permission: read %s: %w", path, err)
	}
	var pf permissionsFile
	if err := json.Unmarshal(raw, &pf); err != nil {
		return nil, fmt.Errorf("permission: parse %s: %w", path, err)
	}
	groups := make([]model.PermissionGroup, 0, len(pf.Groups))
	seen := map[string]bool{}
	hasOneBotDefault := false
	hasMCPDefault := false
	for _, g := range pf.Groups {
		id := strings.TrimSpace(g.ID)
		isDefault := id == DefaultGroupID || id == model.MCPDefaultGroupID
		ng, nerr := normalizeGroup(g, isDefault, false)
		if nerr != nil {
			return nil, fmt.Errorf("permission: %s: %w", path, nerr)
		}
		if seen[ng.ID] {
			return nil, fmt.Errorf("permission: duplicate group id %q", ng.ID)
		}
		seen[ng.ID] = true
		switch ng.ID {
		case DefaultGroupID:
			hasOneBotDefault = true
		case model.MCPDefaultGroupID:
			hasMCPDefault = true
		}
		groups = append(groups, ng)
	}
	if !hasOneBotDefault {
		groups = append([]model.PermissionGroup{NewDefaultGroup(model.GroupProtocolOneBot, s.Actions())}, groups...)
		s.seedPending = true
	}
	if !hasMCPDefault {
		groups = append(groups, NewDefaultGroup(model.GroupProtocolMCP, s.Actions()))
		s.seedPending = true
	}
	mcp := strings.TrimSpace(pf.MCPPermissionGroupID)
	if !groupHasProtocol(groups, mcp, model.GroupProtocolMCP) {
		mcp = model.MCPDefaultGroupID
	}
	s.snap.Store(newSnapshot(1, groups, mcp, nil))
	return s, nil
}

func newSnapshot(revision uint64, groups []model.PermissionGroup, mcp string, bindings map[string]string) *snapshot {
	snap := &snapshot{
		revision: revision, groups: make(map[string]model.PermissionGroup, len(groups)),
		order: make([]string, 0, len(groups)), mcpGroup: mcp,
		serverBindings: make(map[string]string, len(bindings)),
	}
	for _, g := range groups {
		cp := cloneGroup(g)
		if _, exists := snap.groups[cp.ID]; !exists {
			snap.order = append(snap.order, cp.ID)
		}
		snap.groups[cp.ID] = cp
	}
	for k, v := range bindings {
		snap.serverBindings[k] = v
	}
	return snap
}

func (s *Store) current() *snapshot { return s.snap.Load() }

// SetActionCatalog installs the provider of the current action list.
func (s *Store) SetActionCatalog(fn func() []model.PermissionActionInfo) { s.catalog = fn }

// Actions returns the action catalog with locked flags applied.
func (s *Store) Actions() []model.PermissionActionInfo {
	var base []model.PermissionActionInfo
	if s.catalog != nil {
		base = append(base, s.catalog()...)
	}
	seen := map[string]bool{}
	out := make([]model.PermissionActionInfo, 0, len(base)+len(model.LockedActions()))
	for _, a := range base {
		if a.Name == "" || seen[a.Name] {
			continue
		}
		seen[a.Name] = true
		a.Locked = model.IsLockedAction(a.Name)
		out = append(out, a)
	}
	for _, locked := range model.LockedActions() {
		if seen[locked] {
			continue
		}
		seen[locked] = true
		out = append(out, model.PermissionActionInfo{Name: locked, Locked: true})
	}
	return sortInfos(out)
}

// Groups returns all groups in stable order.
func (s *Store) Groups() []model.PermissionGroup {
	snap := s.current()
	out := make([]model.PermissionGroup, 0, len(snap.order))
	for _, id := range snap.order {
		if g, ok := snap.groups[id]; ok {
			out = append(out, cloneGroup(g))
		}
	}
	return out
}

// Group returns one group copy.
func (s *Store) Group(id string) (model.PermissionGroup, bool) {
	snap := s.current()
	g, ok := snap.groups[id]
	if !ok {
		return model.PermissionGroup{}, false
	}
	return cloneGroup(g), true
}

// Enabled reports whether an action is enabled for a group. Locked actions are
// always enabled; unknown groups and actions absent from the map are denied.
func (s *Store) Enabled(groupID, action string) bool {
	if model.IsLockedAction(action) {
		return true
	}
	snap := s.current()
	g, ok := snap.groups[groupID]
	if !ok {
		return false
	}
	ap, ok := g.Actions[action]
	if !ok {
		return false
	}
	return ap.Enabled
}

// EnsureDefaultActions fills a default group this process generated with the
// whole catalog, which is the only moment a group is seeded. A group loaded
// from disk is never re-seeded: an action the user removed stays denied. Locked
// local actions are always present and enabled.
func (s *Store) EnsureDefaultActions(infos []model.PermissionActionInfo) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap := s.current()
	seed := s.seedPending && hasSelectable(infos)
	groups := make([]model.PermissionGroup, 0, len(snap.order))
	changed := false
	for _, id := range snap.order {
		cur, ok := snap.groups[id]
		if !ok {
			continue
		}
		next := cloneGroup(cur)
		// Only the built-in defaults are seeded; a user-created group must keep
		// exactly the actions it was created with.
		isDefault := id == DefaultGroupID || id == model.MCPDefaultGroupID
		if seed && isDefault {
			for _, a := range infos {
				if a.Name == "" || model.IsLockedAction(a.Name) {
					continue
				}
				if _, exists := next.Actions[a.Name]; exists {
					continue
				}
				next.Actions[a.Name] = DefaultActionPermission()
				changed = true
			}
		}
		for _, locked := range model.LockedActions() {
			if _, exists := next.Actions[locked]; exists {
				continue
			}
			next.Actions[locked] = LockedActionPermission()
			changed = true
		}
		groups = append(groups, next)
	}
	if seed {
		s.seedPending = false
	}
	if !changed {
		return nil
	}
	if err := s.persistGroups(groups, snap.mcpGroup); err != nil {
		return err
	}
	s.snap.Store(newSnapshot(snap.revision+1, groups, snap.mcpGroup, snap.serverBindings))
	return nil
}

// GroupProtocol returns the protocol unit of one group.
func (s *Store) GroupProtocol(id string) (string, bool) {
	g, ok := s.Group(id)
	if !ok {
		return "", false
	}
	return g.Protocol, true
}

// ValidateBinding rejects a bind to a group of another protocol unit.
func (s *Store) ValidateBinding(groupID, protocol string) error {
	id := strings.TrimSpace(groupID)
	if id == "" {
		id = DefaultGroupID
		if protocol == model.GroupProtocolMCP {
			id = model.MCPDefaultGroupID
		}
	}
	got, ok := s.GroupProtocol(id)
	if !ok {
		return fmt.Errorf("%w: %s", ErrGroupNotFound, id)
	}
	if got != protocol {
		return fmt.Errorf("%w: %s", ErrWrongProtocol, id)
	}
	return nil
}

// GroupsFor returns the groups of one protocol unit in stable order.
func (s *Store) GroupsFor(protocol string) []model.PermissionGroup {
	if protocol != model.GroupProtocolMCP {
		protocol = model.GroupProtocolOneBot
	}
	var out []model.PermissionGroup
	for _, g := range s.Groups() {
		if g.Protocol == protocol {
			out = append(out, g)
		}
	}
	return out
}

// hasSelectable reports whether the catalog carries an action a user may toggle.
func hasSelectable(infos []model.PermissionActionInfo) bool {
	for _, a := range infos {
		if a.Name != "" && !model.IsLockedAction(a.Name) {
			return true
		}
	}
	return false
}

func (s *Store) groupsInOrder(snap *snapshot, replace model.PermissionGroup) []model.PermissionGroup {
	out := make([]model.PermissionGroup, 0, len(snap.order))
	found := false
	for _, id := range snap.order {
		if id == replace.ID {
			out = append(out, replace)
			found = true
			continue
		}
		if g, ok := snap.groups[id]; ok {
			out = append(out, g)
		}
	}
	if !found {
		out = append(out, replace)
	}
	return out
}

// CreateGroup clones the default group base settings under a new id. The action
// map is copied verbatim, so a group created after the default was trimmed
// starts trimmed instead of resurrecting switches the user turned off.
func (s *Store) CreateGroup(name, desc string) (model.PermissionGroup, error) {
	return s.CreateGroupFor(model.GroupProtocolOneBot, name, desc)
}

// CreateGroupFor creates a group inside one protocol unit. The new group clones
// that unit's default group, so MCP and OneBot never share policies by accident.
func (s *Store) CreateGroupFor(protocol, name, desc string) (model.PermissionGroup, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return model.PermissionGroup{}, fmt.Errorf("%w: %s", ErrInvalidGroup, WordingGroupNameRequired)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if protocol != model.GroupProtocolMCP {
		protocol = model.GroupProtocolOneBot
	}
	snap := s.current()
	defID := DefaultGroupID
	if protocol == model.GroupProtocolMCP {
		defID = model.MCPDefaultGroupID
	}
	def, ok := snap.groups[defID]
	if !ok {
		def = NewDefaultGroup(protocol, s.Actions())
	}
	id := s.nextGroupID(snap)
	actions := cloneActions(def.Actions)
	g := model.PermissionGroup{
		ID: id, Protocol: protocol, Name: name, Description: strings.TrimSpace(desc),
		Actions: actions, DefaultLimitEnabled: def.DefaultLimitEnabled,
		DefaultLimit: def.DefaultLimit, DefaultConcurrency: def.DefaultConcurrency,
	}
	ng, err := normalizeGroup(g, false, true)
	if err != nil {
		return model.PermissionGroup{}, err
	}
	groups := make([]model.PermissionGroup, 0, len(snap.order)+1)
	for _, gid := range snap.order {
		if existing, exists := snap.groups[gid]; exists {
			groups = append(groups, existing)
		}
	}
	groups = append(groups, ng)
	if err := s.persistGroups(groups, snap.mcpGroup); err != nil {
		return model.PermissionGroup{}, err
	}
	s.snap.Store(newSnapshot(snap.revision+1, groups, snap.mcpGroup, snap.serverBindings))
	return cloneGroup(ng), nil
}

func (s *Store) nextGroupID(snap *snapshot) string {
	for i := 1; ; i++ {
		candidate := fmt.Sprintf("group-%d", i)
		if _, exists := snap.groups[candidate]; !exists {
			return candidate
		}
	}
}

// UpdateGroup atomically replaces one group after validation.
func (s *Store) UpdateGroup(id string, g model.PermissionGroup) (model.PermissionGroup, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap := s.current()
	if _, ok := snap.groups[id]; !ok {
		return model.PermissionGroup{}, fmt.Errorf("%w: %s", ErrGroupNotFound, id)
	}
	g.ID = id
	ng, err := normalizeGroup(g, id == DefaultGroupID, true)
	if err != nil {
		return model.PermissionGroup{}, err
	}
	if id == DefaultGroupID {
		// A saved default group is user state from here on; a later sync must
		// not seed it, or the edit would be undone by the next request.
		s.seedPending = false
	}
	groups := s.groupsInOrder(snap, ng)
	if err := s.persistGroups(groups, snap.mcpGroup); err != nil {
		return model.PermissionGroup{}, err
	}
	s.snap.Store(newSnapshot(snap.revision+1, groups, snap.mcpGroup, snap.serverBindings))
	return cloneGroup(ng), nil
}

// DeleteGroup removes a group. The default group is protected, and a bound
// group requires force after the caller confirmed the binding count.
func (s *Store) DeleteGroup(id string, force bool) error {
	if id == DefaultGroupID {
		return fmt.Errorf("%w: %s", ErrDefaultGroup, DefaultGroupID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snap := s.current()
	if _, ok := snap.groups[id]; !ok {
		return fmt.Errorf("%w: %s", ErrGroupNotFound, id)
	}
	if count := bindingCountInSnapshot(snap, id); count > 0 && !force {
		return fmt.Errorf("%w: %d endpoint(s)", ErrGroupInUse, count)
	}
	groups := make([]model.PermissionGroup, 0, len(snap.order)-1)
	for _, gid := range snap.order {
		if gid == id {
			continue
		}
		if g, ok := snap.groups[gid]; ok {
			groups = append(groups, g)
		}
	}
	if err := s.persistGroups(groups, snap.mcpGroup); err != nil {
		return err
	}
	s.snap.Store(newSnapshot(snap.revision+1, groups, snap.mcpGroup, snap.serverBindings))
	return nil
}

func (s *Store) persistGroups(groups []model.PermissionGroup, mcp string) error {
	if s.path == "" {
		return nil
	}
	pf := permissionsFile{Version: permissionsFileVersion, Groups: groups, MCPPermissionGroupID: mcp}
	raw, err := json.MarshalIndent(pf, "", "  ")
	if err != nil {
		return fmt.Errorf("permission: marshal: %w", err)
	}
	if err := writeFileAtomic(s.path, raw); err != nil {
		return fmt.Errorf("permission: write %s: %w", s.path, err)
	}
	return nil
}

func writeFileAtomic(path string, raw []byte) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	_ = os.Chmod(tmp, 0o600)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// SetMCPPermissionGroup binds the MCP endpoint to an existing group.
func (s *Store) SetMCPPermissionGroup(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		id = model.MCPDefaultGroupID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snap := s.current()
	g, ok := snap.groups[id]
	if !ok {
		return fmt.Errorf("%w: %s", ErrGroupNotFound, id)
	}
	if g.Protocol != model.GroupProtocolMCP {
		return fmt.Errorf("%w: %s", ErrWrongProtocol, id)
	}
	if snap.mcpGroup == id {
		return nil
	}
	all := s.groupsLocked(snap)
	if err := s.persistGroups(all, id); err != nil {
		return err
	}
	s.snap.Store(newSnapshot(snap.revision+1, all, id, snap.serverBindings))
	return nil
}

// groupsLocked builds the ordered group list from an existing snapshot.
func (s *Store) groupsLocked(snap *snapshot) []model.PermissionGroup {
	out := make([]model.PermissionGroup, 0, len(snap.order))
	for _, id := range snap.order {
		if g, ok := snap.groups[id]; ok {
			out = append(out, g)
		}
	}
	return out
}

// MCPPermissionGroup returns the group bound to the MCP endpoint.
func (s *Store) MCPPermissionGroup() string {
	snap := s.current()
	if snap.mcpGroup == "" {
		return DefaultGroupID
	}
	return snap.mcpGroup
}

// BindingCount counts every endpoint bound to a group, MCP included.
func (s *Store) BindingCount(id string) int {
	return bindingCountInSnapshot(s.current(), id)
}

func bindingCountInSnapshot(snap *snapshot, id string) int {
	count := 0
	if snap.mcpGroup == id {
		count++
	}
	for _, gid := range snap.serverBindings {
		if gid == id {
			count++
		}
	}
	return count
}

// Bindings lists the endpoints bound to a group.
func (s *Store) Bindings(id string) []Binding {
	snap := s.current()
	out := make([]Binding, 0, 4)
	if snap.mcpGroup == id {
		out = append(out, Binding{Kind: "mcp", EndpointID: "mcp"})
	}
	keys := make([]string, 0, len(snap.serverBindings))
	for key, gid := range snap.serverBindings {
		if gid == id {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		instanceID, serverID := splitBindingKey(key)
		out = append(out, Binding{Kind: "onebot", InstanceID: instanceID, ServerID: serverID})
	}
	return out
}

// ServerCounts counts onebot server bindings per group.
func (s *Store) ServerCounts() map[string]int {
	snap := s.current()
	out := map[string]int{}
	for _, gid := range snap.serverBindings {
		out[gid]++
	}
	return out
}

// ReplaceInstanceBindings replaces all onebot server bindings of one instance.
func (s *Store) ReplaceInstanceBindings(instanceID string, entries map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap := s.current()
	next := make(map[string]string, len(snap.serverBindings)+len(entries))
	for k, v := range snap.serverBindings {
		if !strings.HasPrefix(k, instanceID+"/") {
			next[k] = v
		}
	}
	for serverID, gid := range entries {
		if strings.TrimSpace(gid) == "" {
			gid = DefaultGroupID
		}
		next[serverIDKey(instanceID, serverID)] = gid
	}
	s.snap.Store(newSnapshot(snap.revision+1, s.groupsLocked(snap), snap.mcpGroup, next))
}

// RemoveInstanceBindings drops every onebot server binding of one instance.
func (s *Store) RemoveInstanceBindings(instanceID string) {
	s.ReplaceInstanceBindings(instanceID, nil)
}

func serverIDKey(instanceID, serverID string) string { return instanceID + "/" + serverID }

func splitBindingKey(key string) (string, string) {
	if idx := strings.Index(key, "/"); idx >= 0 {
		return key[:idx], key[idx+1:]
	}
	return key, ""
}
