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
	"strings"
	"sync"
	"time"

	"obrt/internal/model"
)

var persistMu sync.Mutex

// persistServers writes the adapter list of one instance into the config file.
func (m *Manager) persistServers(inst *instance) error {
	persistMu.Lock()
	defer persistMu.Unlock()

	raw, err := readConfigMapAt(m.configPath)
	if err != nil {
		return err
	}
	instances, legacy := raw["instances"].([]any)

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
			"report":        entry.spec.Report,
			"reportUrl":     entry.spec.ReportURL,
			// These two keys must match ServerConfig's json tags or the values are
			// written under a name the loader never reads back.
			"maxPayloadBytes": entry.spec.MaxPayload, "maxBodyBytes": entry.spec.MaxBody,
		}
		if entry.spec.InstanceID != "" {
			spec["instanceId"] = entry.spec.InstanceID
		}
		if entry.spec.PermissionGroupID != "" {
			spec["permissionGroupId"] = entry.spec.PermissionGroupID
		}
		if entry.spec.RateLimit != nil {
			spec["rateLimit"] = entry.spec.RateLimit
		}
		if entry.spec.Concurrency != nil {
			spec["concurrency"] = entry.spec.Concurrency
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

	if !legacy {
		// Split config: each account owns config/instances/<id>/instance.json.
		// The primary http/ws slots live in onebot.http/ws; the loader skips
		// same-id entries in the servers list, so do not write them twice.
		extras := make([]map[string]any, 0, len(specs))
		for _, spec := range specs {
			if id, _ := spec["id"].(string); id == "http" || id == "ws" {
				continue
			}
			extras = append(extras, spec)
		}
		file := instanceJSONPath(m.configPath, instID)
		obj, rerr := readConfigMapAt(file)
		if rerr != nil {
			return rerr
		}
		applyServersObject(obj, extras, primaryHTTP, primaryWS)
		return writeConfigMapAt(file, obj)
	}

	for _, item := range instances {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if id, _ := obj["id"].(string); id != instID {
			continue
		}
		applyServersObject(obj, specs, primaryHTTP, primaryWS)
	}
	raw["instances"] = instances
	return writeConfigMapAt(m.configPath, raw)
}

// applyServersObject writes an adapter snapshot into one instance config object.
func applyServersObject(obj map[string]any, specs []map[string]any, primaryHTTP, primaryWS map[string]any) {
	onebot, ok := obj["onebot"].(map[string]any)
	if !ok {
		onebot = map[string]any{}
		obj["onebot"] = onebot
	}
	onebot["servers"] = specs
	if primaryHTTP != nil {
		httpSpec := map[string]any{
			"enabled": primaryHTTP["enabled"], "host": primaryHTTP["host"],
			"port": primaryHTTP["port"], "path": primaryHTTP["path"],
			"accessToken":  primaryHTTP["accessToken"],
			"maxBodyBytes": primaryHTTP["maxBodyBytes"],
		}
		copyPermissionFields(httpSpec, primaryHTTP)
		onebot["http"] = httpSpec
	}
	if primaryWS != nil {
		wsSpec := map[string]any{
			"enabled": primaryWS["enabled"], "host": primaryWS["host"],
			"port": primaryWS["port"], "path": primaryWS["path"],
			"accessToken": primaryWS["accessToken"], "role": primaryWS["role"],
			"maxPayloadBytes": primaryWS["maxPayloadBytes"],
		}
		copyPermissionFields(wsSpec, primaryWS)
		onebot["ws"] = wsSpec
	}
}

// instanceJSONPath locates one account's config file beside obrt.json.
func instanceJSONPath(configPath, id string) string {
	return filepath.Join(filepath.Dir(configPath), "instances", id, "instance.json")
}

func copyPermissionFields(dst, src map[string]any) {
	for _, key := range []string{"permissionGroupId", "rateLimit", "concurrency"} {
		if v, ok := src[key]; ok {
			dst[key] = v
		}
	}
}

// persistMCPPermissionGroup saves the MCP binding into obrt.json when present.
func (m *Manager) persistMCPPermissionGroup(groupID string) error {
	if m.configPath == "" {
		return nil
	}
	if _, err := os.Stat(m.configPath); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	persistMu.Lock()
	defer persistMu.Unlock()
	raw, err := readConfigMapAt(m.configPath)
	if err != nil {
		return err
	}
	webui, ok := raw["webui"].(map[string]any)
	if !ok {
		webui = map[string]any{}
		raw["webui"] = webui
	}
	webui["mcpPermissionGroupId"] = groupID
	return writeConfigMapAt(m.configPath, raw)
}

// SaveIdentity writes the account number and nickname into the config file, so a
// later start binds the right instance without the panel being involved.
func (m *Manager) SaveIdentity(instanceID string, uin int64, nickname string) error {
	return persistAccountAt(m.configPath, instanceID, uin, nickname)
}

func persistAccountAt(path, instanceID string, uin int64, nickname string) error {
	persistMu.Lock()
	defer persistMu.Unlock()

	raw, err := readConfigMapAt(path)
	if err != nil {
		return err
	}
	instances, legacy := raw["instances"].([]any)
	if !legacy {
		// Split config: the identity lives in config/instances/<id>/instance.json.
		file := instanceJSONPath(path, instanceID)
		obj, rerr := readConfigMapAt(file)
		if rerr != nil {
			if os.IsNotExist(rerr) {
				return nil
			}
			return rerr
		}
		identity, _ := obj["identity"].(map[string]any)
		if identity == nil {
			identity = map[string]any{}
			obj["identity"] = identity
		}
		identity["uin"] = uin
		// Preserve the operator's manual display name; an empty value clears it.
		if strings.TrimSpace(nickname) != "" {
			identity["nickname"] = nickname
		}
		obj["uin"] = uin
		return writeConfigMapAt(file, obj)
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
		// identity.nickname holds the operator's manual display name, so it is
		// written through rather than deleted.
		if strings.TrimSpace(nickname) != "" {
			identity["nickname"] = nickname
		}
		obj["uin"] = uin
	}
	raw["instances"] = instances
	return writeConfigMapAt(path, raw)
}

func readConfigMapAt(path string) (map[string]any, error) {
	b, err := os.ReadFile(path)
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
func writeConfigMapAt(path string, raw map[string]any) error {
	b, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func persistInstanceConfig(path string, cfg Config, remove bool) error {
	persistMu.Lock()
	defer persistMu.Unlock()
	raw, err := readConfigMapAt(path)
	if err != nil {
		return err
	}
	instances, legacy := raw["instances"].([]any)
	if !legacy {
		return persistInstanceFile(path, cfg, remove)
	}
	found := -1
	var existing map[string]any
	for i, item := range instances {
		if obj, ok := item.(map[string]any); ok {
			if id, _ := obj["id"].(string); id == cfg.ID {
				found, existing = i, obj
				break
			}
		}
	}
	if remove {
		if found >= 0 {
			instances = append(instances[:found], instances[found+1:]...)
		}
		raw["instances"] = instances
		return writeConfigMapAt(path, raw)
	}
	if found >= 0 {
		applyInstanceConfig(existing, cfg)
	} else {
		instances = append(instances, instanceConfigMap(cfg))
	}
	raw["instances"] = instances
	return writeConfigMapAt(path, raw)
}

// persistInstanceFile writes one account's data into its per-account file when
// the global config has no legacy instances array.
func persistInstanceFile(path string, cfg Config, remove bool) error {
	file := instanceJSONPath(path, cfg.ID)
	if remove {
		if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
			return err
		}
		// Remove the now-empty per-account directory; leaving it behind makes
		// the next boot think every directory must contain instance.json.
		_ = os.Remove(filepath.Dir(file))
		return nil
	}
	obj, err := readConfigMapAt(file)
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		obj = instanceConfigMap(cfg)
	}
	applyInstanceConfig(obj, cfg)
	return writeConfigMapAt(file, obj)
}

func applyInstanceConfig(obj map[string]any, cfg Config) {
	obj["id"], obj["enabled"] = cfg.ID, cfg.Enabled
	identity, _ := obj["identity"].(map[string]any)
	if identity == nil {
		identity = map[string]any{}
		obj["identity"] = identity
	}
	identity["uin"] = cfg.UIN
	// identity.nickname is the operator's manual display name: persist it and
	// never let a config write drop it. Empty means "use the fetched name".
	if strings.TrimSpace(cfg.Nickname) != "" {
		identity["nickname"] = cfg.Nickname
	} else {
		delete(identity, "nickname")
	}
	source, _ := obj["source"].(map[string]any)
	if source == nil {
		source = map[string]any{}
		obj["source"] = source
	}
	source["autoInject"] = cfg.Source.AutoInject
	if cfg.Source.AutoLogin != nil {
		source["autoLogin"] = *cfg.Source.AutoLogin
	} else {
		delete(source, "autoLogin")
	}
	if cfg.Source.LoginMode != "" {
		source["loginMode"] = cfg.Source.LoginMode
	}
	if cfg.Source.ProfileDir != "" {
		source["profileDir"] = cfg.Source.ProfileDir
	}
	onebot, _ := obj["onebot"].(map[string]any)
	if onebot == nil {
		onebot = map[string]any{}
		obj["onebot"] = onebot
	}
	onebot["messageFormat"], onebot["reportSelfMessage"] = cfg.MessageFormat, cfg.ReportSelf
	if cfg.InstanceConcurrency != nil {
		obj["instanceConcurrency"] = cfg.InstanceConcurrency
	}
	// Merge instead of replacing: the primary slots carry the permission
	// binding and rate overrides, and dropping them on any instance edit would
	// silently rebind both endpoints to the default group after a restart.
	httpSlot := mergeConfigMap(onebot, "http")
	httpSlot["enabled"], httpSlot["host"] = cfg.HTTP.Enabled, cfg.HTTP.Host
	httpSlot["port"], httpSlot["path"] = cfg.HTTP.Port, cfg.HTTP.Path
	httpSlot["accessToken"], httpSlot["maxBodyBytes"] = cfg.HTTP.AccessToken, cfg.HTTP.MaxBody
	writePermissionFields(httpSlot, cfg.HTTP.PermissionGroupID, cfg.HTTP.RateLimit, cfg.HTTP.Concurrency)
	wsSlot := mergeConfigMap(onebot, "ws")
	wsSlot["enabled"], wsSlot["host"] = cfg.WS.Enabled, cfg.WS.Host
	wsSlot["port"], wsSlot["path"] = cfg.WS.Port, cfg.WS.Path
	wsSlot["accessToken"], wsSlot["role"] = cfg.WS.AccessToken, cfg.WS.Role
	wsSlot["maxPayloadBytes"] = cfg.WS.MaxPayload
	writePermissionFields(wsSlot, cfg.WS.PermissionGroupID, cfg.WS.RateLimit, cfg.WS.Concurrency)
}

// mergeConfigMap reuses the stored object for key, so unknown keys survive.
func mergeConfigMap(parent map[string]any, key string) map[string]any {
	m, _ := parent[key].(map[string]any)
	if m == nil {
		m = map[string]any{}
	}
	parent[key] = m
	return m
}

// writePermissionFields mirrors the runtime binding into the slot, removing a
// key the runtime no longer carries.
func writePermissionFields(slot map[string]any, groupID string, rate *model.RateLimitOverride, conc *model.ConcurrencyLimit) {
	if g := strings.TrimSpace(groupID); g != "" {
		slot["permissionGroupId"] = g
	} else {
		delete(slot, "permissionGroupId")
	}
	if rate != nil {
		slot["rateLimit"] = rate
	} else {
		delete(slot, "rateLimit")
	}
	if conc != nil {
		slot["concurrency"] = conc
	} else {
		delete(slot, "concurrency")
	}
}

func instanceConfigMap(cfg Config) map[string]any {
	out := map[string]any{
		"id": cfg.ID, "enabled": cfg.Enabled,
		"identity": map[string]any{"uin": cfg.UIN},
		"source": map[string]any{
			"kind": cfg.Source.Kind, "addr": cfg.Source.Addr, "maxFrameBytes": cfg.Source.MaxFrameBytes,
			"processName": cfg.Source.ProcessName, "dllPath": cfg.Source.DLLPath, "pipeName": cfg.Source.PipeName,
			"qqPath": cfg.Source.QQPath, "pid": cfg.Source.PID, "autoInject": cfg.Source.AutoInject,
			"injectMode": cfg.Source.InjectMode, "sessionAddr": cfg.Source.SessionAddr,
			"uiSendScript": cfg.UISendScript,
		},
		"onebot": map[string]any{
			"http":    map[string]any{"enabled": cfg.HTTP.Enabled, "host": cfg.HTTP.Host, "port": cfg.HTTP.Port, "path": cfg.HTTP.Path, "accessToken": cfg.HTTP.AccessToken, "maxBodyBytes": cfg.HTTP.MaxBody},
			"ws":      map[string]any{"enabled": cfg.WS.Enabled, "host": cfg.WS.Host, "port": cfg.WS.Port, "path": cfg.WS.Path, "accessToken": cfg.WS.AccessToken, "role": cfg.WS.Role, "maxPayloadBytes": cfg.WS.MaxPayload},
			"servers": cfg.Servers, "messageFormat": cfg.MessageFormat, "reportSelfMessage": cfg.ReportSelf,
		},
		"qzone": map[string]any{
			"enabled":          cfg.Qzone.Enabled,
			"requestTimeoutMs": int(cfg.Qzone.RequestTimeout / time.Millisecond),
			"credentialTtlSec": int(cfg.Qzone.CredentialTTL / time.Second),
			"pollEnabled":      cfg.Qzone.PollEnabled,
			"pollIntervalSec":  int(cfg.Qzone.PollInterval / time.Second),
		},
		"store": map[string]any{"path": cfg.StorePath},
	}
	if cfg.InstanceConcurrency != nil {
		out["instanceConcurrency"] = cfg.InstanceConcurrency
	}
	return out
}

// BindAccount pins the QQ account for every qq-kind instance, writing it to the
// config and to the in-memory config so a command-line start needs no editor.
// BindAccount assigns uin to the unbound QQ instance (or confirms an existing
// binding). Other accounts' identities are never overwritten.
func (m *Manager) BindAccount(uin int64) error {
	if uin <= 0 {
		return nil
	}
	m.mu.RLock()
	var boundIDs, unboundIDs []string
	for id, inst := range m.insts {
		if inst.cfg.Source.Kind != "qq" {
			continue
		}
		switch inst.cfg.UIN {
		case uin:
			boundIDs = append(boundIDs, id)
		case 0:
			unboundIDs = append(unboundIDs, id)
		}
	}
	m.mu.RUnlock()
	if len(boundIDs) > 0 {
		return nil
	}
	// Loaded instances: bind at most the first unbound one.
	if len(unboundIDs) > 0 {
		id := unboundIDs[0]
		if err := m.SaveIdentity(id, uin, ""); err != nil {
			return err
		}
		m.mu.Lock()
		if inst, ok := m.insts[id]; ok {
			inst.cfg.UIN = uin
		}
		m.mu.Unlock()
		return nil
	}
	// Nothing loaded yet (startup-time bind): edit the split instance files.
	dir := filepath.Join(filepath.Dir(m.configPath), "instances")
	entries, derr := os.ReadDir(dir)
	if derr != nil {
		return fmt.Errorf("bind account: %v", derr)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		file := instanceJSONPath(m.configPath, e.Name())
		obj, rerr := readConfigMapAt(file)
		if rerr != nil {
			continue
		}
		src, _ := obj["source"].(map[string]any)
		if kind, _ := src["kind"].(string); kind != "qq" {
			continue
		}
		identity, _ := obj["identity"].(map[string]any)
		if identity == nil {
			identity = map[string]any{}
			obj["identity"] = identity
		}
		cur, _ := identity["uin"].(float64)
		if int64(cur) == uin {
			return nil
		}
		if cur == 0 {
			identity["uin"] = uin
			obj["uin"] = uin
			return writeConfigMapAt(file, obj)
		}
	}
	return fmt.Errorf("bind account: no unbound qq instance for %d", uin)
}
