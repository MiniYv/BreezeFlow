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
	webhook  *transport.WebhookClient
}

// entryLiveStatus reads the live status from the active transport adapter
// instead of returning a stale snapshot captured at start time.
func entryLiveStatus(entry *serverEntry) (status, detail string) {
	switch {
	case entry.http != nil:
		s := entry.http.Status()
		return s.Status, s.Detail
	case entry.ws != nil:
		s := entry.ws.Status()
		return s.Status, s.Detail
	case entry.wsClient != nil:
		s := entry.wsClient.Status()
		return s.Status, s.Detail
	case entry.webhook != nil:
		s := entry.webhook.Status()
		return s.Status, s.Detail
	default:
		return entry.status, entry.detail
	}
}

// Servers returns the adapter list of an instance with live status and detail.
func (m *Manager) Servers(instanceID string) ([]ui.ServerView, error) {
	inst, err := m.lookup(instanceID)
	if err != nil {
		return nil, err
	}
	inst.mu.RLock()
	defer inst.mu.RUnlock()
	out := make([]ui.ServerView, 0, len(inst.servers))
	for _, entry := range inst.servers {
		status, detail := entryLiveStatus(entry)
		out = append(out, ui.ServerView{
			ServerSpec: entry.spec, Status: status, Detail: detail,
		})
	}
	return out, nil
}

// CreateServer adds an adapter and starts it when enabled.
func (m *Manager) CreateServer(instanceID string, spec ui.ServerSpec) error {
	inst, err := m.lookup(instanceID)
	if err != nil {
		return err
	}
	normaliseServer(&spec)
	if spec.ID == "" {
		spec.ID = nextServerID(inst)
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
			return err
		}
	}
	return m.persistServers(inst)
}

// UpdateServer replaces an adapter definition, restarting it when enabled.
func (m *Manager) UpdateServer(instanceID, serverID string, spec ui.ServerSpec) error {
	inst, err := m.lookup(instanceID)
	if err != nil {
		return err
	}
	normaliseServer(&spec)
	if spec.ID == "" {
		spec.ID = serverID
	}

	inst.mu.Lock()
	var entry *serverEntry
	for _, item := range inst.servers {
		if item.spec.ID == serverID {
			entry = item
			break
		}
	}
	var wasLive bool
	if entry != nil {
		curStatus, _ := entryLiveStatus(entry)
		wasLive = curStatus == "ok" || entry.http != nil || entry.ws != nil || entry.wsClient != nil || entry.webhook != nil
	}
	inst.mu.Unlock()
	if entry == nil {
		return fmt.Errorf("server %q not found", serverID)
	}

	stopServer(inst, entry)

	inst.mu.Lock()
	entry.spec = spec
	entry.status = "stopped"
	entry.detail = ""
	inst.mu.Unlock()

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
		spec.MaxBody = transport.DefaultHTTPMaxBody
	}
	if spec.MaxPayload <= 0 {
		spec.MaxPayload = transport.DefaultWSMaxPayload
	}
	if spec.Name == "" {
		spec.Name = strings.ToUpper(spec.Kind)
	}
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
	inst.mu.RLock()
	spec := entry.spec
	inst.mu.RUnlock()

	msgFmt := spec.MessageFormat
	if msgFmt == "" {
		msgFmt = inst.cfg.MessageFormat
	}

	switch spec.Kind {
	case "http":
		srv := transport.NewHTTP(transport.HTTPConfig{
			Host: spec.Host, Port: spec.Port, Path: spec.Path,
			AccessToken: spec.Token, MaxBody: spec.MaxBody,
		}, inst.eng, inst.log)
		if err := srv.Start(); err != nil {
			inst.mu.Lock()
			entry.status = "down"
			entry.detail = err.Error()
			inst.mu.Unlock()
			return err
		}
		var wh *transport.WebhookClient
		if spec.Report && strings.TrimSpace(spec.ReportURL) != "" {
			wh = transport.NewWebhook(transport.WebhookConfig{
				Target:        spec.ReportURL,
				AccessToken:   spec.Token,
				SelfID:        inst.cfg.UIN,
				MessageFormat: msgFmt,
			}, inst.eng, inst.log)
			if err := wh.Start(); err != nil {
				_ = srv.Stop(context.Background())
				inst.mu.Lock()
				entry.status = "down"
				entry.detail = err.Error()
				inst.mu.Unlock()
				return err
			}
		}
		status := srv.Status()
		inst.mu.Lock()
		entry.http = srv
		entry.webhook = wh
		entry.status = status.Status
		entry.detail = status.Detail
		inst.mu.Unlock()
	case "ws-server":
		srv := transport.NewWS(transport.WSConfig{
			Host: spec.Host, Port: spec.Port, Path: spec.Path,
			AccessToken: spec.Token, Role: spec.Role,
			MaxPayload:    spec.MaxPayload,
			MessageFormat: msgFmt,
		}, inst.eng, inst.log)
		if err := srv.Start(); err != nil {
			inst.mu.Lock()
			entry.status = "down"
			entry.detail = err.Error()
			inst.mu.Unlock()
			return err
		}
		status := srv.Status()
		inst.mu.Lock()
		entry.ws = srv
		entry.status = status.Status
		entry.detail = status.Detail
		inst.mu.Unlock()
	case "ws-client":
		cl := transport.NewWSClient(transport.WSClientConfig{
			Target: spec.Target, AccessToken: spec.Token,
			Role: spec.Role, MaxPayload: spec.MaxPayload,
			SelfID:        inst.cfg.UIN,
			RetrySecond:   spec.RetrySecond,
			MessageFormat: msgFmt,
		}, inst.eng, inst.log)
		if err := cl.Start(); err != nil {
			inst.mu.Lock()
			entry.status = "down"
			entry.detail = err.Error()
			inst.mu.Unlock()
			return err
		}
		status := cl.Status()
		inst.mu.Lock()
		entry.wsClient = cl
		entry.status = status.Status
		entry.detail = status.Detail
		inst.mu.Unlock()
	case "http-client":
		wh := transport.NewWebhook(transport.WebhookConfig{
			Target:        spec.Target,
			ReportURL:     spec.ReportURL,
			AccessToken:   spec.Token,
			SelfID:        inst.cfg.UIN,
			MessageFormat: msgFmt,
		}, inst.eng, inst.log)
		if err := wh.Start(); err != nil {
			inst.mu.Lock()
			entry.status = "down"
			entry.detail = err.Error()
			inst.mu.Unlock()
			return err
		}
		status := wh.Status()
		inst.mu.Lock()
		entry.webhook = wh
		entry.status = status.Status
		entry.detail = status.Detail
		inst.mu.Unlock()
	default:
		inst.mu.Lock()
		entry.status = "down"
		entry.detail = fmt.Sprintf("unsupported adapter kind %q", spec.Kind)
		inst.mu.Unlock()
		return fmt.Errorf("unsupported server kind %q", spec.Kind)
	}
	return nil
}

// stopServer shuts one adapter down.
func stopServer(inst *instance, entry *serverEntry) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	inst.mu.Lock()
	httpSrv := entry.http
	wsSrv := entry.ws
	wsCli := entry.wsClient
	whCli := entry.webhook
	entry.http = nil
	entry.ws = nil
	entry.wsClient = nil
	entry.webhook = nil
	entry.status = "stopped"
	entry.detail = ""
	inst.mu.Unlock()

	if httpSrv != nil {
		_ = httpSrv.Stop(ctx)
	}
	if wsSrv != nil {
		_ = wsSrv.Stop(ctx)
	}
	if wsCli != nil {
		_ = wsCli.Stop(ctx)
	}
	if whCli != nil {
		_ = whCli.Stop(ctx)
	}
}
