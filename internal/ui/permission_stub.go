package ui

import (
	"fmt"
	"strings"

	"obrt/internal/model"
)

// Fixed catalog for the stub host so permission and MCP tests can run offline.
func stubPermissionActions() []model.PermissionActionInfo {
	locked := model.LockedActions()
	out := make([]model.PermissionActionInfo, 0, len(locked)+5)
	for _, name := range locked {
		out = append(out, model.PermissionActionInfo{Name: name, Category: "info", Summary: name, Locked: true})
	}
	for _, name := range []string{"delete_msg", "get_friend_list", "send_group_msg", "send_private_msg", "send_msg"} {
		out = append(out, model.PermissionActionInfo{Name: name, Category: "message", Summary: name})
	}
	// Keep the same ordering the manager reports.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Name < out[j-1].Name; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func stubDefaultActionPermission(name string, defaultLimit model.RateLimit) model.ActionPermission {
	if model.IsLockedAction(name) {
		return model.ActionPermission{Enabled: true, InheritLimit: false, LimitEnabled: false, Limit: defaultLimit}
	}
	return model.ActionPermission{Enabled: true, InheritLimit: true, LimitEnabled: true, Limit: defaultLimit}
}

func cloneStubGroup(g model.PermissionGroup) model.PermissionGroup {
	out := g
	out.Actions = make(map[string]model.ActionPermission, len(g.Actions))
	for name, ap := range g.Actions {
		out.Actions[name] = ap
	}
	return out
}

// ensurePermissionsLocked seeds the default group. Caller holds s.mu.
func (s *Stub) ensurePermissionsLocked() {
	if s.permInited {
		return
	}
	s.permInited = true
	infos := stubPermissionActions()
	makeDefault := func(id, protocol, name string) model.PermissionGroup {
		g := model.PermissionGroup{
			ID: id, Protocol: protocol, Name: name,
			Builtin: true, Deletable: false,
			Actions:             map[string]model.ActionPermission{},
			DefaultLimitEnabled: true,
			DefaultLimit:        model.RateLimit{Count: model.DefaultRateCount, Window: model.DefaultRateWindow},
			DefaultConcurrency:  model.ConcurrencyLimit{Enabled: true, Max: model.DefaultEndpointConcurrency},
		}
		for _, info := range infos {
			g.Actions[info.Name] = stubDefaultActionPermission(info.Name, g.DefaultLimit)
		}
		return g
	}
	def := makeDefault(model.DefaultGroupID, model.GroupProtocolOneBot, model.DefaultGroupName)
	mcpDef := makeDefault(model.MCPDefaultGroupID, model.GroupProtocolMCP, model.MCPDefaultGroupName)
	if s.permGroups == nil {
		s.permGroups = map[string]model.PermissionGroup{}
	}
	s.permGroups[def.ID] = def
	s.permGroups[mcpDef.ID] = mcpDef
	s.permOrder = []string{def.ID, mcpDef.ID}
	s.mcpPerm = model.MCPDefaultGroupID
}

func (s *Stub) PermissionActions() ([]model.PermissionActionInfo, error) {
	return stubPermissionActions(), nil
}

func (s *Stub) PermissionGroups() []model.PermissionGroup {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensurePermissionsLocked()
	out := make([]model.PermissionGroup, 0, len(s.permOrder))
	for _, id := range s.permOrder {
		if g, ok := s.permGroups[id]; ok {
			out = append(out, cloneStubGroup(g))
		}
	}
	return out
}

func (s *Stub) PermissionGroup(id string) (model.PermissionGroup, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensurePermissionsLocked()
	g, ok := s.permGroups[id]
	if !ok {
		return model.PermissionGroup{}, false
	}
	return cloneStubGroup(g), true
}

func (s *Stub) CreatePermissionGroup(name, desc string) (model.PermissionGroup, error) {
	return s.CreatePermissionGroupFor(model.GroupProtocolOneBot, name, desc)
}

func (s *Stub) CreatePermissionGroupFor(protocol, name, desc string) (model.PermissionGroup, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensurePermissionsLocked()
	name = strings.TrimSpace(name)
	if name == "" {
		return model.PermissionGroup{}, fmt.Errorf("permission group name is required")
	}
	if protocol != model.GroupProtocolMCP {
		protocol = model.GroupProtocolOneBot
	}
	defID := model.DefaultGroupID
	if protocol == model.GroupProtocolMCP {
		defID = model.MCPDefaultGroupID
	}
	def, ok := s.permGroups[defID]
	if !ok {
		return model.PermissionGroup{}, fmt.Errorf("default permission group not found")
	}
	id := ""
	for i := s.permNext + 1; ; i++ {
		if _, exists := s.permGroups[fmt.Sprintf("group-%d", i)]; !exists {
			id = fmt.Sprintf("group-%d", i)
			s.permNext = i
			break
		}
	}
	g := cloneStubGroup(def)
	g.ID = id
	g.Protocol = protocol
	g.Name = name
	g.Description = strings.TrimSpace(desc)
	g.Builtin = false
	g.Deletable = true
	for _, info := range stubPermissionActions() {
		if _, exists := g.Actions[info.Name]; !exists {
			g.Actions[info.Name] = stubDefaultActionPermission(info.Name, g.DefaultLimit)
		}
	}
	if err := g.Validate(); err != nil {
		return model.PermissionGroup{}, err
	}
	s.permGroups[id] = cloneStubGroup(g)
	s.permOrder = append(s.permOrder, id)
	return cloneStubGroup(g), nil
}

func (s *Stub) UpdatePermissionGroup(id string, g model.PermissionGroup) (model.PermissionGroup, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensurePermissionsLocked()
	if _, ok := s.permGroups[id]; !ok {
		return model.PermissionGroup{}, fmt.Errorf("permission group not found: %s", id)
	}
	g.ID = id
	if id == model.DefaultGroupID {
		g.Builtin = true
		g.Deletable = false
	} else {
		g.Builtin = false
		g.Deletable = true
	}
	if err := g.Validate(); err != nil {
		return model.PermissionGroup{}, err
	}
	s.permGroups[id] = cloneStubGroup(g)
	return cloneStubGroup(g), nil
}

func (s *Stub) DeletePermissionGroup(id string, force bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensurePermissionsLocked()
	if id == model.DefaultGroupID {
		return fmt.Errorf("default permission group cannot be deleted")
	}
	if _, ok := s.permGroups[id]; !ok {
		return fmt.Errorf("permission group not found: %s", id)
	}
	if s.permissionBindingCountLocked(id) > 0 && !force {
		return fmt.Errorf("permission group is bound to an endpoint: %s", id)
	}
	delete(s.permGroups, id)
	out := s.permOrder[:0]
	for _, cur := range s.permOrder {
		if cur != id {
			out = append(out, cur)
		}
	}
	s.permOrder = out
	return nil
}

func (s *Stub) permissionBindingCountLocked(id string) int {
	count := 0
	for _, entries := range s.servers {
		for _, spec := range entries {
			group := spec.PermissionGroupID
			if strings.TrimSpace(group) == "" {
				group = model.DefaultGroupID
			}
			if _, ok := s.permGroups[group]; !ok {
				continue
			}
			if group == id {
				count++
			}
		}
	}
	if s.mcpPerm == id {
		count++
	}
	return count
}

func (s *Stub) PermissionBindings() model.PermissionBindings {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensurePermissionsLocked()
	out := model.PermissionBindings{
		MCPPermissionGroupID: s.mcpPerm,
		ServerCounts:         map[string]int{},
	}
	if out.MCPPermissionGroupID == "" {
		out.MCPPermissionGroupID = model.DefaultGroupID
	}
	for id := range s.permGroups {
		out.ServerCounts[id] = 0
	}
	for _, entries := range s.servers {
		for _, spec := range entries {
			group := spec.PermissionGroupID
			if strings.TrimSpace(group) == "" {
				group = model.DefaultGroupID
			}
			if _, ok := s.permGroups[group]; ok {
				out.ServerCounts[group]++
			}
		}
	}
	return out
}

func (s *Stub) SetMCPPermissionGroup(groupID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensurePermissionsLocked()
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		groupID = model.MCPDefaultGroupID
	}
	if g, ok := s.permGroups[groupID]; !ok {
		return fmt.Errorf("permission group not found: %s", groupID)
	} else if g.Protocol != model.GroupProtocolMCP {
		return fmt.Errorf("permission group belongs to another unit: %s", groupID)
	}
	s.mcpPerm = groupID
	return nil
}

// ---- event filter stub ----

func (s *Stub) EventFilter() model.EventFilter {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.eventFilter
	out.Entries = append([]model.EventFilterEntry(nil), out.Entries...)
	if out.Version == 0 {
		out.Version = model.EventFilterVersion
		out.Mode = model.EventFilterModeBlacklist
	}
	if out.Entries == nil {
		out.Entries = []model.EventFilterEntry{}
	}
	return out
}

func (s *Stub) SaveEventFilter(policy model.EventFilter) error {
	policy.Normalize()
	if err := policy.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	policy.Entries = append([]model.EventFilterEntry(nil), policy.Entries...)
	s.eventFilter = policy
	return nil
}

func (s *Stub) AddEventFilterEntries(kind string, uins []uint64, account uint64) (added, skipped []uint64, err error) {
	cur := s.EventFilter()
	seen := map[uint64]bool{}
	for _, e := range cur.Entries {
		if e.Kind == kind {
			seen[e.UIN] = true
		}
	}
	for _, u := range uins {
		if u == 0 || seen[u] {
			skipped = append(skipped, u)
			continue
		}
		seen[u] = true
		cur.Entries = append(cur.Entries, model.EventFilterEntry{Kind: kind, UIN: u, NameSource: model.EventFilterNameAPI})
		added = append(added, u)
	}
	if len(added) == 0 {
		return nil, skipped, nil
	}
	return added, skipped, s.SaveEventFilter(cur)
}

func (s *Stub) RemoveEventFilterEntry(kind string, uin uint64, account uint64) error {
	cur := s.EventFilter()
	out := cur.Entries[:0]
	for _, e := range cur.Entries {
		if e.Kind == kind && e.UIN == uin {
			continue
		}
		out = append(out, e)
	}
	cur.Entries = out
	return s.SaveEventFilter(cur)
}

func (s *Stub) RenameEventFilterEntry(kind string, uin uint64, name string, account uint64) error {
	cur := s.EventFilter()
	found := false
	for i := range cur.Entries {
		if cur.Entries[i].Kind == kind && cur.Entries[i].UIN == uin {
			cur.Entries[i].Name = strings.TrimSpace(name)
			cur.Entries[i].NameSource = model.EventFilterNameManual
			found = true
		}
	}
	if !found {
		return fmt.Errorf("eventfilter: entry %s:%d not found", kind, uin)
	}
	return s.SaveEventFilter(cur)
}

func (s *Stub) RefreshEventFilter(kind string, uin uint64) (refreshed, failed int, err error) {
	return 0, 0, nil
}
