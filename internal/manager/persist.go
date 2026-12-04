package manager

// persist.go — write adapter and identity changes back to the config file.
//
// The panel edits a live process, so every structural change is saved immediately
// rather than only on exit. A failed save is reported, never silently dropped.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"obrt/internal/ui"
)

var persistMu sync.Mutex

// configPath is where obrt.json lives, resolved on first use.
var configPath = "obrt.json"

// SetConfigPath records the configuration file the runtime was started with.
func SetConfigPath(path string) {
	if path == "" {
		return
	}
	configPath = path
}

// persistServers writes the adapter list of one instance into the config file.
func (m *Manager) persistServers(inst *instance) error {
	persistMu.Lock()
	defer persistMu.Unlock()

	raw, err := readConfigMap()
	if err != nil {
		return err
	}
	instances, ok := raw["instances"].([]any)
	if !ok {
		return nil
	}

	inst.mu.RLock()
	specs := make([]map[string]any, 0, len(inst.servers))
	// The primary slots are written both here and back into onebot.http/ws, so an
	// edit to their port survives a restart even though the loader builds them
	// from the onebot block rather than from this list.
	var primaryHTTP, primaryWS map[string]any
	for _, entry := range inst.servers {
		// Everything, including extra HTTP/WS listeners, is a server in its own
		// right and must be stored here -- skipping by kind is what silently
		// swallowed a newly created adapter.
		spec := map[string]any{
			"id": entry.spec.ID, "kind": entry.spec.Kind, "role": entry.spec.Role,
			"name": entry.spec.Name, "host": entry.spec.Host, "port": entry.spec.Port,
			"path": entry.spec.Path, "accessToken": entry.spec.Token,
			"suffix": entry.spec.Suffix, "enabled": entry.spec.Enabled,
			"target": entry.spec.Target, "retrySecond": entry.spec.RetrySecond,
			"messageFormat": entry.spec.MessageFormat,
			"report": entry.spec.Report,
			"reportUrl": entry.spec.ReportURL,
			// These two keys must match ServerConfig's json tags or the values are
			// written under a name the loader never reads back.
			"maxPayloadBytes": entry.spec.MaxPayload, "maxBodyBytes": entry.spec.MaxBody,
		}
		specs = append(specs, spec)
		switch entry.spec.ID {
		case "http":
			primaryHTTP = spec
		case "ws":
			primaryWS = spec
		}
	}
	instID := inst.cfg.ID
	inst.mu.RUnlock()

	for _, item := range instances {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if id, _ := obj["id"].(string); id != instID {
			continue
		}
		onebot, ok := obj["onebot"].(map[string]any)
		if !ok {
			onebot = map[string]any{}
			obj["onebot"] = onebot
		}
		onebot["servers"] = specs
		if primaryHTTP != nil {
			onebot["http"] = map[string]any{
				"enabled": primaryHTTP["enabled"], "host": primaryHTTP["host"],
				"port": primaryHTTP["port"], "path": primaryHTTP["path"],
				"accessToken": primaryHTTP["accessToken"],
				"maxBodyBytes": primaryHTTP["maxBodyBytes"],
			}
		}
		if primaryWS != nil {
			onebot["ws"] = map[string]any{
				"enabled": primaryWS["enabled"], "host": primaryWS["host"],
				"port": primaryWS["port"], "path": primaryWS["path"],
				"accessToken": primaryWS["accessToken"], "role": primaryWS["role"],
				"maxPayloadBytes": primaryWS["maxPayloadBytes"],
			}
		}
	}
	raw["instances"] = instances
	return writeConfigMap(raw)
}

// SaveIdentity writes the account number and nickname into the config file, so a
// later start binds the right instance without the panel being involved.
func (m *Manager) SaveIdentity(instanceID string, uin int64, nickname string) error {
	return persistAccount(instanceID, uin, nickname)
}

// persistAccount is the package-level form: an instance has no manager handle,
// and a learned identity must reach the file all the same.
func persistAccount(instanceID string, uin int64, nickname string) error {
	persistMu.Lock()
	defer persistMu.Unlock()

	raw, err := readConfigMap()
	if err != nil {
		return err
	}
	instances, ok := raw["instances"].([]any)
	if !ok {
		return nil
	}
	for _, item := range instances {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if id, _ := obj["id"].(string); id != instanceID {
			continue
		}
		identity, ok := obj["identity"].(map[string]any)
		if !ok {
			identity = map[string]any{}
			obj["identity"] = identity
		}
		identity["uin"] = uin
		// Keep the flat field in step as well: the runtime reads the account from
		// whichever of the two spellings the config happens to carry.
		obj["uin"] = uin
		if nickname != "" {
			identity["nickname"] = nickname
		}
	}
	raw["instances"] = instances
	return writeConfigMap(raw)
}

func readConfigMap() (map[string]any, error) {
	b, err := os.ReadFile(configPath)
	if err != nil {
		return nil, err
	}
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// writeConfigMap replaces the file atomically: a half written config would make
// the next start fail to parse.
func writeConfigMap(raw map[string]any) error {
	b, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return err
	}
	tmp := configPath + ".tmp"
	if dir := filepath.Dir(configPath); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, configPath)
}

// serverSpecFromView keeps the compiler honest about the shared shape.
func serverSpecFromView(view ui.ServerView) ui.ServerSpec { return view.ServerSpec }

// BindAccount pins the QQ account for every qq-kind instance, writing it to the
// config and to the in-memory config so a command-line start needs no editor.
func (m *Manager) BindAccount(uin int64) error {
	if uin <= 0 {
		return nil
	}
	m.mu.RLock()
	ids := make([]string, 0, 2)
	for id, inst := range m.insts {
		if inst.cfg.Source.Kind == "qq" {
			ids = append(ids, id)
		}
	}
	m.mu.RUnlock()
	if len(ids) == 0 {
		// Nothing is running yet (a startup-time bind), so write every qq entry
		// in the file directly; the ids only matter for the in-memory copy.
		raw, err := readConfigMap()
		if err != nil {
			return err
		}
		instances, ok := raw["instances"].([]any)
		if !ok {
			return fmt.Errorf("bind account: no instances in config")
		}
		touched := 0
		for _, item := range instances {
			obj, ok := item.(map[string]any)
			if !ok {
				continue
			}
			src, _ := obj["source"].(map[string]any)
			if kind, _ := src["kind"].(string); kind != "qq" {
				continue
			}
			identity, ok := obj["identity"].(map[string]any)
			if !ok {
				identity = map[string]any{}
				obj["identity"] = identity
			}
			identity["uin"] = uin
			touched++
		}
		if touched == 0 {
			return fmt.Errorf("bind account: no qq instance in config")
		}
		return writeConfigMap(raw)
	}
	for _, id := range ids {
		if err := m.SaveIdentity(id, uin, ""); err != nil {
			return err
		}
		m.mu.Lock()
		if inst, ok := m.insts[id]; ok {
			inst.cfg.UIN = uin
		}
		m.mu.Unlock()
	}
	return nil
}
