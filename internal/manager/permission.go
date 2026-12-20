package manager

import (
	"sort"
	"strings"

	"obrt/internal/manager/permission"
	"obrt/internal/model"
	"obrt/internal/ui"
)

// Permissions exposes the runtime permission service to protocol adapters.
func (m *Manager) Permissions() *permission.Service { return m.perm }

// actionCatalog merges every live engine action with the locked local actions.
func (m *Manager) actionCatalog() []model.PermissionActionInfo {
	m.mu.RLock()
	insts := make([]*instance, 0, len(m.order))
	for _, id := range m.order {
		if inst := m.insts[id]; inst != nil {
			insts = append(insts, inst)
		}
	}
	m.mu.RUnlock()
	seen := map[string]model.PermissionActionInfo{}
	for _, inst := range insts {
		if inst.eng == nil {
			continue
		}
		for _, d := range inst.eng.ActionDocs() {
			if d.Name == "" {
				continue
			}
			if _, ok := seen[d.Name]; ok {
				continue
			}
			seen[d.Name] = model.PermissionActionInfo{
				Name: d.Name, Category: d.Category, Summary: d.Summary,
				Locked: model.IsLockedAction(d.Name),
			}
		}
	}
	for _, locked := range model.LockedActions() {
		if _, ok := seen[locked]; !ok {
			seen[locked] = model.PermissionActionInfo{Name: locked, Locked: true}
		}
	}
	out := make([]model.PermissionActionInfo, 0, len(seen))
	for _, a := range seen {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// PermissionActions returns the action catalog used by the permission UI.
func (m *Manager) PermissionActions() ([]model.PermissionActionInfo, error) {
	return m.actionCatalog(), nil
}

// PermissionGroups returns every permission group.
func (m *Manager) PermissionGroups() []model.PermissionGroup {
	if m.perm == nil {
		return nil
	}
	return m.perm.Store().Groups()
}

// PermissionGroup returns one permission group.
func (m *Manager) PermissionGroup(id string) (model.PermissionGroup, bool) {
	if m.perm == nil {
		return model.PermissionGroup{}, false
	}
	return m.perm.Store().Group(id)
}

// CreatePermissionGroup clones the OneBot default group under a new name.
func (m *Manager) CreatePermissionGroup(name, desc string) (model.PermissionGroup, error) {
	return m.CreatePermissionGroupFor(model.GroupProtocolOneBot, name, desc)
}

// CreatePermissionGroupFor creates a group inside one protocol unit.
func (m *Manager) CreatePermissionGroupFor(protocol, name, desc string) (model.PermissionGroup, error) {
	if m.perm == nil {
		return model.PermissionGroup{}, permission.ErrGroupNotFound
	}
	return m.perm.Store().CreateGroupFor(protocol, name, desc)
}

// UpdatePermissionGroup validates and atomically replaces a group.
func (m *Manager) UpdatePermissionGroup(id string, g model.PermissionGroup) (model.PermissionGroup, error) {
	if m.perm == nil {
		return model.PermissionGroup{}, permission.ErrGroupNotFound
	}
	return m.perm.Store().UpdateGroup(id, g)
}

// DeletePermissionGroup removes a group; force is required when it is bound.
// A forced delete rebinds affected endpoints to the default group so no server
// or MCP binding points at a dead group.
func (m *Manager) DeletePermissionGroup(id string, force bool) error {
	if m.perm == nil {
		return permission.ErrGroupNotFound
	}
	if err := m.perm.Store().DeleteGroup(id, force); err != nil {
		return err
	}
	if force {
		m.rebindAfterForceDelete(id)
	}
	return nil
}

func (m *Manager) rebindAfterForceDelete(id string) {
	m.mu.RLock()
	insts := make([]*instance, 0, len(m.order))
	for _, iid := range m.order {
		if inst := m.insts[iid]; inst != nil {
			insts = append(insts, inst)
		}
	}
	m.mu.RUnlock()
	for _, inst := range insts {
		changed := false
		inst.mu.Lock()
		for _, entry := range inst.servers {
			if entry == nil || groupOrDefault(entry.spec.PermissionGroupID) != id {
				continue
			}
			entry.spec.PermissionGroupID = permission.DefaultGroupID
			m.perm.SetEndpointPolicy("onebot", inst.cfg.ID, entry.spec.ID, endpointPolicyFor(entry.spec))
			setEntryPermissionGroup(entry, permission.DefaultGroupID)
			changed = true
		}
		// The primary slots are configured in onebot.http/ws and may have no
		// matching entry in servers, so they need their own rebind.
		if groupOrDefault(inst.cfg.HTTP.PermissionGroupID) == id {
			inst.cfg.HTTP.PermissionGroupID = permission.DefaultGroupID
			if inst.http != nil {
				inst.http.SetPermissionGroup(permission.DefaultGroupID)
			}
			changed = true
		}
		if groupOrDefault(inst.cfg.WS.PermissionGroupID) == id {
			inst.cfg.WS.PermissionGroupID = permission.DefaultGroupID
			if inst.ws != nil {
				inst.ws.SetPermissionGroup(permission.DefaultGroupID)
			}
			changed = true
		}
		inst.mu.Unlock()
		if !changed {
			continue
		}
		m.refreshInstanceBindings(inst)
		if err := m.persistServers(inst); err != nil && m.log != nil {
			m.log.Warnf("persist permission rebind: %v", err)
		}
	}
	if m.perm.Store().MCPPermissionGroup() == id {
		// MCP falls back to its own unit default, never to the OneBot group.
		if err := m.perm.Store().SetMCPPermissionGroup(model.MCPDefaultGroupID); err == nil {
			m.setMCPEndpointPolicy(model.MCPDefaultGroupID)
			if err := m.persistMCPPermissionGroup(model.MCPDefaultGroupID); err != nil && m.log != nil {
				m.log.Warnf("persist mcp permission rebind: %v", err)
			}
		}
	}
}

// setEntryPermissionGroup rebinds the live adapter of one entry as well, so the
// next frame is checked against the new group without a restart.
func setEntryPermissionGroup(entry *serverEntry, groupID string) {
	if entry.http != nil {
		entry.http.SetPermissionGroup(groupID)
	}
	if entry.ws != nil {
		entry.ws.SetPermissionGroup(groupID)
	}
}

// PermissionBindings reports endpoint bindings for the permission UI.
func (m *Manager) PermissionBindings() model.PermissionBindings {
	out := model.PermissionBindings{ServerCounts: map[string]int{}}
	if m.perm == nil {
		return out
	}
	st := m.perm.Store()
	out.MCPPermissionGroupID = st.MCPPermissionGroup()
	existing := map[string]bool{}
	for _, g := range st.Groups() {
		existing[g.ID] = true
	}
	for gid, count := range st.ServerCounts() {
		if existing[gid] {
			out.ServerCounts[gid] = count
		}
	}
	return out
}

// SetMCPPermissionGroup binds the MCP endpoint and persists the binding.
func (m *Manager) SetMCPPermissionGroup(groupID string) error {
	if m.perm == nil {
		return permission.ErrGroupNotFound
	}
	if err := m.perm.Store().SetMCPPermissionGroup(groupID); err != nil {
		return err
	}
	current := m.perm.Store().MCPPermissionGroup()
	m.setMCPEndpointPolicy(current)
	return m.persistMCPPermissionGroup(current)
}

// setMCPEndpointPolicy registers the shared MCP endpoint. It is keyed without an
// instance, matching the one-endpoint registration in the permission service.
func (m *Manager) setMCPEndpointPolicy(groupID string) {
	if m.perm == nil {
		return
	}
	m.perm.SetSharedEndpointPolicy(model.ProtocolMCP, permission.MCPEndpointID,
		permission.EndpointPolicy{GroupID: groupOrDefault(groupID)})
}

func groupOrDefault(id string) string {
	if strings.TrimSpace(id) == "" {
		return permission.DefaultGroupID
	}
	return id
}

// validateOneBotGroup rejects a per-account onebot binding that names a missing
// group or one of the other protocol unit.
func (m *Manager) validateOneBotGroup(groupID string) error {
	if m.perm == nil {
		return nil
	}
	return m.perm.Store().ValidateBinding(groupID, model.GroupProtocolOneBot)
}

func instanceConcurrencyOf(c *model.ConcurrencyLimit) model.ConcurrencyLimit {
	if c == nil {
		return model.ConcurrencyLimit{Enabled: true, Max: permission.DefaultInstanceConcurrency}
	}
	if !c.Enabled {
		return model.ConcurrencyLimit{Enabled: false}
	}
	if c.Max < permission.MinInstanceConcurrency || c.Max > permission.MaxInstanceConcurrency {
		return model.ConcurrencyLimit{Enabled: true, Max: permission.DefaultInstanceConcurrency}
	}
	return model.ConcurrencyLimit{Enabled: true, Max: c.Max}
}

// instanceConcurrencyView is the value reported to the panel and list views.
func instanceConcurrencyView(c *model.ConcurrencyLimit) model.ConcurrencyLimit {
	if c == nil {
		return model.ConcurrencyLimit{Enabled: true, Max: permission.DefaultInstanceConcurrency}
	}
	if err := permission.ValidateInstanceConcurrency(*c); err != nil {
		return model.ConcurrencyLimit{Enabled: true, Max: permission.DefaultInstanceConcurrency}
	}
	return *c
}

func endpointPolicyFor(spec ui.ServerSpec) permission.EndpointPolicy {
	return permission.EndpointPolicy{
		GroupID:   groupOrDefault(spec.PermissionGroupID),
		RateLimit: spec.RateLimit, Concurrency: spec.Concurrency,
	}
}

func validateServerPermission(spec ui.ServerSpec) error {
	if err := permission.ValidateRateLimitOverride(spec.RateLimit); err != nil {
		return err
	}
	if spec.Concurrency != nil {
		if err := permission.ValidateConcurrency(*spec.Concurrency); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) registerServerPolicy(instanceID string, spec ui.ServerSpec) {
	if m.perm == nil {
		return
	}
	m.perm.SetEndpointPolicy("onebot", instanceID, spec.ID, endpointPolicyFor(spec))
}

func (m *Manager) removeServerPolicy(instanceID, serverID string) {
	if m.perm == nil {
		return
	}
	m.perm.RemoveEndpointPolicy("onebot", instanceID, serverID)
}

func (m *Manager) registerInstancePermissions(inst *instance) {
	if m.perm == nil || inst == nil {
		return
	}
	_ = m.perm.SetInstanceConcurrency(inst.cfg.ID, instanceConcurrencyOf(inst.cfg.InstanceConcurrency))
	inst.mu.RLock()
	specs := make([]ui.ServerSpec, 0, len(inst.servers))
	for _, entry := range inst.servers {
		if entry != nil {
			specs = append(specs, entry.spec)
		}
	}
	inst.mu.RUnlock()
	entries := make(map[string]string, len(specs))
	for _, spec := range specs {
		m.perm.SetEndpointPolicy("onebot", inst.cfg.ID, spec.ID, endpointPolicyFor(spec))
		entries[spec.ID] = groupOrDefault(spec.PermissionGroupID)
	}
	m.perm.Store().ReplaceInstanceBindings(inst.cfg.ID, entries)
}

func (m *Manager) refreshInstanceBindings(inst *instance) {
	if m.perm == nil || inst == nil {
		return
	}
	inst.mu.RLock()
	entries := make(map[string]string, len(inst.servers))
	for _, entry := range inst.servers {
		if entry != nil {
			entries[entry.spec.ID] = groupOrDefault(entry.spec.PermissionGroupID)
		}
	}
	inst.mu.RUnlock()
	m.perm.Store().ReplaceInstanceBindings(inst.cfg.ID, entries)
}

func (m *Manager) removeInstancePermissions(instanceID string) {
	if m.perm == nil {
		return
	}
	m.perm.Store().RemoveInstanceBindings(instanceID)
	m.perm.RemoveInstance(instanceID)
}

func (m *Manager) syncPermissions() {
	if m.perm == nil {
		return
	}
	if err := m.perm.Store().EnsureDefaultActions(m.actionCatalog()); err != nil && m.log != nil {
		m.log.Warnf("permission sync actions: %v", err)
	}
	m.mu.RLock()
	insts := make([]*instance, 0, len(m.order))
	for _, id := range m.order {
		if inst := m.insts[id]; inst != nil {
			insts = append(insts, inst)
		}
	}
	m.mu.RUnlock()
	for _, inst := range insts {
		m.registerInstancePermissions(inst)
	}
}
