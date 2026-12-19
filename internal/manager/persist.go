package manager

// persist.go — write adapter and identity changes back to the config file.
//
// The panel edits a live process, so every structural change is saved immediately
// rather than only on exit. A failed save is reported, never silently dropped.

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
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
			"report":        entry.spec.Report,
			"reportUrl":     entry.spec.ReportURL,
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
				"accessToken":  primaryHTTP["accessToken"],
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
	return writeConfigMapAt(path, raw)
}

func readConfigMapAt(path string) (map[string]any, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		// Self-heal a 0-byte config file from its backup if valid.
		bakPath := path + ".bak"
		bak, bakErr := os.ReadFile(bakPath)
		if bakErr != nil || len(bytes.TrimSpace(bak)) == 0 {
			return nil, fmt.Errorf("persist: config %s is empty and backup unavailable", path)
		}
		var recovered map[string]any
		if uerr := json.Unmarshal(bak, &recovered); uerr != nil || recovered == nil {
			return nil, fmt.Errorf("persist: config %s is empty and backup invalid: %w", path, uerr)
		}
		_ = atomicWriteConfigFile(path, bak)
		return recovered, nil
	}
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// writeConfigMapAt replaces the file atomically with fsync, Windows transient
// lock retries, Docker EXDEV/EBUSY fallback, and .bak backup preservation.
// (Implemented locally because internal/manager cannot import internal/boot.)
func writeConfigMapAt(path string, raw map[string]any) error {
	b, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return err
	}
	bakPath := path + ".bak"
	if existing, rerr := os.ReadFile(path); rerr == nil && isValidJSONObj(existing) {
		if berr := atomicWriteConfigFile(bakPath, existing); berr != nil {
			return berr
		}
	}
	if err := atomicWriteConfigFile(path, b); err != nil {
		return err
	}
	if _, err := os.Stat(bakPath); os.IsNotExist(err) {
		_ = atomicWriteConfigFile(bakPath, b)
	}
	return nil
}

func isValidJSONObj(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	var obj map[string]json.RawMessage
	return json.Unmarshal(trimmed, &obj) == nil && obj != nil
}

var persistRenameDelays = []time.Duration{
	15 * time.Millisecond,
	35 * time.Millisecond,
	75 * time.Millisecond,
	140 * time.Millisecond,
}

func isPersistRetryableRename(err error) bool {
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EBUSY) || errors.Is(err, os.ErrPermission) {
		return true
	}
	if runtime.GOOS == "windows" {
		var errno syscall.Errno
		if errors.As(err, &errno) {
			return errno == 5 || errno == 32 || errno == 33
		}
	}
	return false
}

func atomicWriteConfigFile(target string, data []byte) error {
	if dir := filepath.Dir(target); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	var tmp string
	var f *os.File
	var openErr error
	pid := os.Getpid()
	for attempt := 0; attempt < 5; attempt++ {
		buf := make([]byte, 8)
		_, _ = rand.Read(buf)
		tmp = fmt.Sprintf("%s.tmp-%d-%s", target, pid, hex.EncodeToString(buf))
		f, openErr = os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if openErr == nil {
			break
		}
		if !os.IsExist(openErr) {
			return openErr
		}
	}
	if openErr != nil {
		return openErr
	}
	cleanup := true
	defer func() {
		if cleanup && tmp != "" {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	var renameErr error
	for attempt := 0; attempt <= len(persistRenameDelays); attempt++ {
		renameErr = os.Rename(tmp, target)
		if renameErr == nil {
			cleanup = false
			return nil
		}
		if errors.Is(renameErr, syscall.EXDEV) {
			break
		}
		if attempt < len(persistRenameDelays) && isPersistRetryableRename(renameErr) {
			time.Sleep(persistRenameDelays[attempt])
			continue
		}
		break
	}
	if errors.Is(renameErr, syscall.EXDEV) || errors.Is(renameErr, syscall.EBUSY) {
		of, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
		if err != nil {
			return err
		}
		if _, err := of.Write(data); err != nil {
			_ = of.Close()
			return err
		}
		if err := of.Sync(); err != nil {
			_ = of.Close()
			return err
		}
		return of.Close()
	}
	return renameErr
}

func persistInstanceConfig(path string, cfg Config, remove bool) error {
	persistMu.Lock()
	defer persistMu.Unlock()
	raw, err := readConfigMapAt(path)
	if err != nil {
		return err
	}
	instances, ok := raw["instances"].([]any)
	if !ok {
		return fmt.Errorf("persist instance: config has no instances array")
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

func applyInstanceConfig(obj map[string]any, cfg Config) {
	obj["id"], obj["enabled"] = cfg.ID, cfg.Enabled
	identity, _ := obj["identity"].(map[string]any)
	if identity == nil {
		identity = map[string]any{}
		obj["identity"] = identity
	}
	identity["uin"], identity["nickname"] = cfg.UIN, cfg.Nickname
	if cfg.Source.Kind != "" || cfg.Source.MSF != nil {
		src, _ := obj["source"].(map[string]any)
		if src == nil {
			src = map[string]any{}
			obj["source"] = src
		}
		if cfg.Source.Kind != "" {
			src["kind"] = cfg.Source.Kind
		}
		if msfMap := msfConfigMap(cfg.Source.MSF); len(msfMap) > 0 {
			src["msf"] = msfMap
		}
	}
	onebot, _ := obj["onebot"].(map[string]any)
	if onebot == nil {
		onebot = map[string]any{}
		obj["onebot"] = onebot
	}
	onebot["messageFormat"], onebot["reportSelfMessage"] = cfg.MessageFormat, cfg.ReportSelf
	onebot["http"] = map[string]any{"enabled": cfg.HTTP.Enabled, "host": cfg.HTTP.Host, "port": cfg.HTTP.Port, "path": cfg.HTTP.Path, "accessToken": cfg.HTTP.AccessToken, "maxBodyBytes": cfg.HTTP.MaxBody}
	onebot["ws"] = map[string]any{"enabled": cfg.WS.Enabled, "host": cfg.WS.Host, "port": cfg.WS.Port, "path": cfg.WS.Path, "accessToken": cfg.WS.AccessToken, "role": cfg.WS.Role, "maxPayloadBytes": cfg.WS.MaxPayload}
}

func msfConfigMap(m *MSFSourceConfig) map[string]any {
	if m == nil {
		return nil
	}
	out := map[string]any{}
	if m.CompatPath != "" {
		out["compatPath"] = m.CompatPath
	}
	if m.WrapperPath != "" {
		out["wrapperPath"] = m.WrapperPath
	}
	if m.WrapperSHA256 != "" {
		out["wrapperSha256"] = m.WrapperSHA256
	}
	if m.InjectorPath != "" {
		out["injectorPath"] = m.InjectorPath
	}
	if m.BridgeLibPath != "" {
		out["bridgeLibPath"] = m.BridgeLibPath
	}
	if m.RuntimeDir != "" {
		out["runtimeDir"] = m.RuntimeDir
	}
	if m.PipePrefix != "" {
		out["pipePrefix"] = m.PipePrefix
	}
	if m.QQVersion != "" {
		out["qqVersion"] = m.QQVersion
	}
	if m.AllowUnverified {
		out["allowUnverified"] = true
	}
	if m.AllowExpSend {
		out["allowExpSend"] = true
	}
	if m.HotAttach != nil {
		out["hotAttach"] = *m.HotAttach
	}
	if m.DetachOnStop != nil {
		out["detachOnStop"] = *m.DetachOnStop
	}
	if m.ReconnectTimeoutMs > 0 {
		out["reconnectTimeoutMs"] = m.ReconnectTimeoutMs
	}
	if m.HeartbeatMs > 0 {
		out["heartbeatMs"] = m.HeartbeatMs
	}
	if m.StableOnlineResetMs > 0 {
		out["stableOnlineResetMs"] = m.StableOnlineResetMs
	}
	if m.CtrlEndpoint != "" {
		out["ctrlEndpoint"] = m.CtrlEndpoint
	}
	if m.RecvEndpoint != "" {
		out["recvEndpoint"] = m.RecvEndpoint
	}
	if m.AuthTokenHex != "" {
		out["authTokenHex"] = m.AuthTokenHex
	}
	if m.GenHex != "" {
		out["genHex"] = m.GenHex
	}
	return out
}

func instanceConfigMap(cfg Config) map[string]any {
	srcMap := map[string]any{
		"kind": cfg.Source.Kind, "addr": cfg.Source.Addr, "maxFrameBytes": cfg.Source.MaxFrameBytes,
		"processName": cfg.Source.ProcessName, "dllPath": cfg.Source.DLLPath, "pipeName": cfg.Source.PipeName,
		"qqPath": cfg.Source.QQPath, "pid": cfg.Source.PID, "autoInject": cfg.Source.AutoInject,
		"injectMode": cfg.Source.InjectMode, "sessionAddr": cfg.Source.SessionAddr,
		"uiSendScript": cfg.UISendScript,
	}
	if msfMap := msfConfigMap(cfg.Source.MSF); len(msfMap) > 0 {
		srcMap["msf"] = msfMap
	}
	return map[string]any{
		"id": cfg.ID, "enabled": cfg.Enabled,
		"identity": map[string]any{"uin": cfg.UIN, "nickname": cfg.Nickname},
		"source":   srcMap,
		"onebot": map[string]any{
			"http":    map[string]any{"enabled": cfg.HTTP.Enabled, "host": cfg.HTTP.Host, "port": cfg.HTTP.Port, "path": cfg.HTTP.Path, "accessToken": cfg.HTTP.AccessToken, "maxBodyBytes": cfg.HTTP.MaxBody},
			"ws":      map[string]any{"enabled": cfg.WS.Enabled, "host": cfg.WS.Host, "port": cfg.WS.Port, "path": cfg.WS.Path, "accessToken": cfg.WS.AccessToken, "role": cfg.WS.Role, "maxPayloadBytes": cfg.WS.MaxPayload},
			"servers": cfg.Servers, "messageFormat": cfg.MessageFormat, "reportSelfMessage": cfg.ReportSelf,
		},
		"store": map[string]any{"path": cfg.StorePath},
	}
}

// BindAccount pins the QQ account for every qq-kind and msf-kind instance, writing
// it to the config and to the in-memory config so a command-line start needs no editor.
func (m *Manager) BindAccount(uin int64) error {
	if uin <= 0 {
		return nil
	}
	m.mu.RLock()
	ids := make([]string, 0, 2)
	for id, inst := range m.insts {
		if inst.cfg.Source.Kind == "qq" || inst.cfg.Source.Kind == "msf" {
			ids = append(ids, id)
		}
	}
	m.mu.RUnlock()
	if len(ids) == 0 {
		// Nothing is running yet (a startup-time bind), so write every qq/msf entry
		// in the file directly; the ids only matter for the in-memory copy.
		raw, err := readConfigMapAt(m.configPath)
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
			if kind, _ := src["kind"].(string); kind != "qq" && kind != "msf" {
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
			return fmt.Errorf("bind account: no qq or msf instance in config")
		}
		return writeConfigMapAt(m.configPath, raw)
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
