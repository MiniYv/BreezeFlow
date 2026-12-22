package manager

// servers.go — the adapter list of one instance.
//
// The runtime keeps a collection instead of one HTTP and one WS slot: a user may
// need several listeners for different bots, and an outbound client to another
// OneBot host at the same time. Adding one takes effect immediately.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"obrt/internal/model"
	"obrt/internal/transport"
	"obrt/internal/ui"
)

// serverEntry is one adapter plus the state the panel displays.
type serverEntry struct {
	spec     ui.ServerSpec
	status   string
	detail   string
	http     *transport.HTTPServer
	ws       *transport.WSServer
	wsClient *transport.WSClient
}

// Servers returns the adapter list of an instance.
func (m *Manager) Servers(instanceID string) ([]ui.ServerView, error) {
	inst, err := m.lookup(instanceID)
	if err != nil {
		return nil, err
	}
	inst.mu.RLock()
	defer inst.mu.RUnlock()
	out := make([]ui.ServerView, 0, len(inst.servers))
	for _, entry := range inst.servers {
		status, detail := entry.status, entry.detail
		if entry.wsClient != nil {
			live := entry.wsClient.Status()
			status, detail = live.Status, live.Detail
		} else if entry.http != nil {
			live := entry.http.Status()
			status, detail = live.Status, live.Detail
		} else if entry.ws != nil {
			live := entry.ws.Status()
			status, detail = live.Status, live.Detail
		}
		out = append(out, ui.ServerView{ServerSpec: entry.spec, Status: status, Detail: detail})
	}
	return out, nil
}

// CreateServer adds an adapter and starts it when enabled.
func (m *Manager) CreateServer(instanceID string, spec ui.ServerSpec) error {
	inst, err := m.lookup(instanceID)
	if err != nil {
		return err
	}
	// The URL path is the owner: a server created inside an account's card is
	// always bound to that account, never to another selected QQ instance.
	spec.InstanceID = instanceID
	normaliseServer(&spec)
	if spec.ID == "" {
		spec.ID = nextServerID(inst)
	}
	if err := m.checkServerPermission(spec); err != nil {
		return err
	}

	inst.mu.Lock()
	for _, entry := range inst.servers {
		if entry.spec.ID == spec.ID {
			inst.mu.Unlock()
			return fmt.Errorf("server %q already exists", spec.ID)
		}
	}
	entry := &serverEntry{spec: spec, status: "stopped"}
	inst.servers = append(inst.servers, entry)
	inst.mu.Unlock()
	m.registerServerPolicy(inst.cfg.ID, spec)
	m.refreshInstanceBindings(inst)

	if spec.Enabled {
		if err := startServer(inst, entry); err != nil {
			// Leaving a dead entry behind looks like the add succeeded while
			// nothing listens, and the next save appears to "edit" it. Drop it and
			// report the real reason instead.
			inst.mu.Lock()
			for i, item := range inst.servers {
				if item == entry {
					inst.servers = append(inst.servers[:i], inst.servers[i+1:]...)
					break
				}
			}
			inst.mu.Unlock()
			m.removeServerPolicy(inst.cfg.ID, spec.ID)
			m.refreshInstanceBindings(inst)
			return err
		}
	}
	return m.persistServers(inst)
}

// UpdateServer replaces an adapter definition, restarting it when it was live.
func (m *Manager) UpdateServer(instanceID, serverID string, spec ui.ServerSpec) error {
	inst, err := m.lookup(instanceID)
	if err != nil {
		return err
	}
	spec.InstanceID = instanceID
	normaliseServer(&spec)
	if spec.ID == "" {
		spec.ID = serverID
	}
	if err := m.checkServerPermission(spec); err != nil {
		return err
	}

	inst.mu.Lock()
	var entry *serverEntry
	for _, item := range inst.servers {
		if item.spec.ID == serverID {
			entry = item
			break
		}
	}
	inst.mu.Unlock()
	if entry == nil {
		return fmt.Errorf("server %q not found", serverID)
	}

	wasLive := entry.status == "ok"
	stopServer(inst, entry)

	inst.mu.Lock()
	entry.spec = spec
	entry.status = "stopped"
	entry.detail = ""
	inst.mu.Unlock()
	m.registerServerPolicy(inst.cfg.ID, spec)
	m.refreshInstanceBindings(inst)

	// The stop above is unconditional, so the new enabled bit alone decides
	// whether the adapter runs. Gating on wasLive made a disabled-to-enabled
	// edit a silent no-op: the toggle said on while nothing listened.
	if spec.Enabled {
		if err := startServer(inst, entry); err != nil {
			return err
		}
	} else if wasLive {
		if inst.log != nil {
			inst.log.Infof("adapter %s disabled by edit", spec.ID)
		}
	}
	return m.persistServers(inst)
}

// DeleteServer stops an adapter and removes it from the list.
func (m *Manager) DeleteServer(instanceID, serverID string) error {
	inst, err := m.lookup(instanceID)
	if err != nil {
		return err
	}

	inst.mu.Lock()
	idx := -1
	var entry *serverEntry
	for i, item := range inst.servers {
		if item.spec.ID == serverID {
			idx, entry = i, item
			break
		}
	}
	if idx < 0 {
		inst.mu.Unlock()
		return fmt.Errorf("server %q not found", serverID)
	}
	inst.servers = append(inst.servers[:idx], inst.servers[idx+1:]...)
	inst.mu.Unlock()

	stopServer(inst, entry)
	m.removeServerPolicy(inst.cfg.ID, serverID)
	m.refreshInstanceBindings(inst)
	return m.persistServers(inst)
}

// normaliseServer fills the defaults a form may leave blank.
func normaliseServer(spec *ui.ServerSpec) {
	if spec.Kind == "" {
		spec.Kind = "http"
	}
	if spec.Host == "" {
		spec.Host = "127.0.0.1"
	}
	if spec.Path == "" {
		spec.Path = "/"
	}
	if spec.Role == "" {
		spec.Role = "Universal"
	}
	if spec.MaxBody <= 0 {
		spec.MaxBody = model.DefaultHTTPMaxBodyBytes
	}
	if spec.MaxPayload <= 0 {
		spec.MaxPayload = model.DefaultWSMaxPayloadBytes
	}
	if spec.Name == "" {
		spec.Name = strings.ToUpper(spec.Kind)
	}
	spec.PermissionGroupID = groupOrDefault(spec.PermissionGroupID)
}

// checkServerPermission validates overrides and requires an existing group.
func (m *Manager) checkServerPermission(spec ui.ServerSpec) error {
	if err := validateServerPermission(spec); err != nil {
		return err
	}
	if m.perm != nil {
		// A OneBot server may only bind a OneBot group; MCP keeps its own.
		if err := m.perm.Store().ValidateBinding(spec.PermissionGroupID, model.GroupProtocolOneBot); err != nil {
			return err
		}
	}
	return nil
}

// nextServerID picks an unused identifier for a new adapter.
func nextServerID(inst *instance) string {
	inst.mu.RLock()
	defer inst.mu.RUnlock()
	for i := 1; i < 1000; i++ {
		candidate := fmt.Sprintf("srv-%d", i)
		used := false
		for _, entry := range inst.servers {
			if entry.spec.ID == candidate {
				used = true
				break
			}
		}
		if !used {
			return candidate
		}
	}
	return fmt.Sprintf("srv-%d", len(inst.servers)+1)
}

// startServer brings one adapter up according to its kind.
func startServer(inst *instance, entry *serverEntry) error {
	switch entry.spec.Kind {
	case "http":
		srv := transport.NewHTTP(transport.HTTPConfig{
			Host: entry.spec.Host, Port: entry.spec.Port, Path: entry.spec.Path,
			AccessToken: entry.spec.Token, MaxBody: entry.spec.MaxBody,
			InstanceID: inst.cfg.ID, ServerID: entry.spec.ID,
			PermissionGroupID: groupOrDefault(entry.spec.PermissionGroupID),
		}, inst.eng, inst.log)
		if err := srv.Start(); err != nil {
			entry.status = "down"
			entry.detail = err.Error()
			return err
		}
		entry.http = srv
		entry.status = "ok"
		entry.detail = "listening " + srv.Addr()
	case "ws-server":
		srv := transport.NewWS(transport.WSConfig{
			Host: entry.spec.Host, Port: entry.spec.Port, Path: entry.spec.Path,
			AccessToken: entry.spec.Token, Role: entry.spec.Role,
			MaxPayload:    entry.spec.MaxPayload,
			MessageFormat: entry.spec.MessageFormat,
			InstanceID:    inst.cfg.ID, ServerID: entry.spec.ID,
			PermissionGroupID: groupOrDefault(entry.spec.PermissionGroupID),
		}, inst.eng, inst.log)
		if err := srv.Start(); err != nil {
			entry.status = "down"
			entry.detail = err.Error()
			return err
		}
		entry.ws = srv
		entry.status = "ok"
		entry.detail = "listening " + srv.Addr()
	case "ws-client":
		cl := transport.NewWSClient(transport.WSClientConfig{
			Target: entry.spec.Target, AccessToken: entry.spec.Token,
			Role: entry.spec.Role, MaxPayload: entry.spec.MaxPayload,
			SelfID:        inst.cfg.UIN,
			RetrySecond:   entry.spec.RetrySecond,
			MessageFormat: entry.spec.MessageFormat,
			// Inbound action frames on this client are external calls, so they
			// carry the same endpoint identity and permission group as a server.
			InstanceID:        inst.cfg.ID,
			ServerID:          entry.spec.ID,
			PermissionGroupID: entry.spec.PermissionGroupID,
		}, inst.eng, inst.log)
		if err := cl.Start(); err != nil {
			entry.status = "down"
			entry.detail = err.Error()
			return err
		}
		entry.wsClient = cl
		status := cl.Status()
		entry.status = status.Status
		entry.detail = status.Detail
	default:
		// The HTTP report client is not available yet; report that plainly
		// instead of leaving a misleading "pending" adapter forever.
		entry.status = "unsupported"
		entry.detail = ""
	}
	return nil
}

// stopServer shuts one adapter down.
func stopServer(inst *instance, entry *serverEntry) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if entry.http != nil {
		_ = entry.http.Stop(ctx)
		entry.http = nil
	}
	if entry.ws != nil {
		_ = entry.ws.Stop(ctx)
		entry.ws = nil
	}
	if entry.wsClient != nil {
		_ = entry.wsClient.Stop(ctx)
		entry.wsClient = nil
	}
	entry.status = "stopped"
}
