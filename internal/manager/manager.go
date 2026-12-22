package manager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"obrt/internal/manager/permission"
	"obrt/internal/model"
	"obrt/internal/obs"
	"obrt/internal/onebot/actions"
	"obrt/internal/session"
	"obrt/internal/ui"
)

type Manager struct {
	log        *obs.Logger
	dataDir    string
	configPath string
	version    string
	started    time.Time

	mu    sync.RWMutex
	insts map[string]*instance
	order []string
	// used maps a claimed port to the instance id that owns it, so a manual
	// port edit can be checked for collisions instead of silently shifted.
	used map[int]string

	perm     *permission.Service
	permPath string

	// evf is the hot-swapped message-event drop policy.
	evf eventFilterAtomic

	// goq watcher binds pending goq connections (hello uin=0) once login.enc
	// reveals the account; it runs only while a qq-kind instance exists.
	goqWatchOnce sync.Once
	goqWatchDone chan struct{}

	// registerAccount persists a discovered account; set by the composition
	// root (manager must not import config).
	registerAccount func(uin int64, nickname, profileDir string) error
	// registerExplicit is the operator-driven path (panel add); discovery uses
	// registerAccount, which must never invent instances for unknown uins.
	registerExplicit func(uin int64, nickname, profileDir string) error
	removeAccount    func(uin int64) error

	// auditLog is the dedicated audit-file logger (shared ring, own file sink).
	auditLog *obs.Logger
}

func New(root *obs.Logger, dataDir, version string) *Manager {
	m := &Manager{
		log: root, dataDir: dataDir, configPath: "obrt.json", version: version, started: time.Now(),
		insts: map[string]*instance{}, used: map[int]string{},
	}
	// The audit channel writes its own daily file but shares the ring/console,
	// so the panel can list audits separately while failures land in audit.log.
	auditLog := root
	if dataDir != "" {
		auditLog = root.WithFileSink(filepath.Join(dataDir, "audit.log"), "")
	}
	m.auditLog = auditLog
	svc, err := permission.NewService(permission.Options{Log: root, AuditLog: auditLog, Actions: m.actionCatalog})
	if err != nil && root != nil {
		root.Warnf("permission init: %v", err)
	}
	m.perm = svc
	return m
}

// SetAccountRegistrar installs the account registrar supplied by the
// composition root. It persists a discovered account into config/instances/.
// SetExplicitAccountRegistrar sets the panel/CLI add path.
func (m *Manager) SetExplicitAccountRegistrar(fn func(uin int64, nickname, profileDir string) error) {
	m.registerExplicit = fn
}

func (m *Manager) SetAccountRegistrar(fn func(uin int64, nickname, profileDir string) error) {
	m.registerAccount = fn
}

// SetAccountRemover deletes the persisted registry row for a deleted instance.
func (m *Manager) SetAccountRemover(fn func(uin int64) error) {
	m.removeAccount = fn
}

func (m *Manager) SetConfigPath(path string) {
	if path != "" {
		m.configPath = path
		if m.permPath == "" {
			m.SetPermissionPath(filepath.Join(filepath.Dir(path), "permissions.json"))
		}
	}
}

// SetPermissionPath overrides the permissions file location; an empty path is
// never used because the manager always needs a runtime store.
func (m *Manager) SetPermissionPath(path string) {
	if path == "" {
		return
	}
	m.permPath = path
	if m.perm != nil {
		if err := m.perm.SetPath(path); err != nil && m.log != nil {
			m.log.Warnf("permission load %s: %v", path, err)
		}
	}
}

func (m *Manager) Load(ctx context.Context, cfgs []Config) []error {
	m.installGoqBinderFor(cfgs)
	var errs []error
	for _, cfg := range cfgs {
		if err := m.add(ctx, cfg); err != nil {
			errs = append(errs, err)
		}
	}
	m.syncPermissions()
	return errs
}

// AddInstanceFromConfig loads one persisted instance into the running manager.
// It is used when discovery registers a new account at runtime, so the panel
// sees it without a daemon restart.
func (m *Manager) AddInstanceFromConfig(ctx context.Context, cfg Config) error {
	m.mu.RLock()
	_, exists := m.insts[cfg.ID]
	m.mu.RUnlock()
	if exists {
		return nil
	}
	return m.add(ctx, cfg)
}

func (m *Manager) add(ctx context.Context, cfg Config) error {
	m.mu.Lock()
	if _, exists := m.insts[cfg.ID]; exists {
		m.mu.Unlock()
		return fmt.Errorf("instance %q already exists", cfg.ID)
	}
	httpPort, wsPort := 0, 0
	// A fresh discovered account has both primary slots disabled with empty
	// ports: leave them empty instead of auto-assigning a port pair. Anything
	// with a port or an enabled slot goes through the explicit allocator.
	if cfg.HTTP.Port > 0 || cfg.WS.Port > 0 || cfg.HTTP.Enabled || cfg.WS.Enabled {
		var err error
		httpPort, wsPort, err = allocPortPair(len(m.order), m.used, cfg.HTTP.Port, cfg.WS.Port)
		if err != nil {
			m.mu.Unlock()
			return err
		}
	}
	cfg.HTTP.Port, cfg.WS.Port = httpPort, wsPort
	// Zero means "not configured": do not reserve a port nobody owns.
	if httpPort > 0 {
		m.used[httpPort] = cfg.ID
	}
	if wsPort > 0 && wsPort != httpPort {
		m.used[wsPort] = cfg.ID
	}
	committed := false
	defer func() {
		if !committed {
			m.releasePorts(cfg.ID, httpPort, wsPort)
		}
	}()
	if cfg.StorePath == "" {
		cfg.StorePath = filepath.Join(m.dataDir, cfg.ID+".db")
	}
	if cfg.DataDir == "" {
		cfg.DataDir = m.dataDir
	}
	if cfg.ConfigPath == "" {
		cfg.ConfigPath = m.configPath
	}
	if cfg.Permission == nil {
		cfg.Permission = m.perm
	}
	m.mu.Unlock()

	inst, err := newInstance(cfg, m.log)
	if err != nil {
		return err
	}
	m.wireInstance(inst)
	m.registerInstancePermissions(inst)
	if cfg.Enabled {
		if err := inst.Start(ctx); err != nil {
			_ = inst.Stop(ctx)
			m.removeInstancePermissions(cfg.ID)
			return err
		}
	}
	m.mu.Lock()
	m.insts[cfg.ID] = inst
	m.order = append(m.order, cfg.ID)
	committed = true
	m.mu.Unlock()
	m.syncPermissions()
	return nil
}

// releasePorts frees ports this instance claimed but never committed.
func (m *Manager) releasePorts(id string, ports ...int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range ports {
		if p > 0 && m.used[p] == id {
			delete(m.used, p)
		}
	}
}

func (m *Manager) StopAll(ctx context.Context) {
	if m.goqWatchDone != nil {
		close(m.goqWatchDone)
		m.goqWatchDone = nil
	}
	if m.auditLog != nil {
		m.auditLog.CloseFile()
	}
	m.mu.RLock()
	ids := append([]string(nil), m.order...)
	m.mu.RUnlock()
	for _, id := range ids {
		m.mu.RLock()
		inst := m.insts[id]
		m.mu.RUnlock()
		if inst != nil {
			_ = inst.Stop(ctx)
		}
	}
}

func (m *Manager) lookup(id string) (*instance, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	inst, ok := m.insts[id]
	if !ok {
		return nil, fmt.Errorf("instance %q not found", id)
	}
	return inst, nil
}

func (m *Manager) State() ui.StateView {
	return ui.StateView{
		Version: m.version, UptimeSec: m.UptimeSec(),
		Instances: m.Instances(), LogLevel: m.log.Level().String(),
	}
}

func (m *Manager) Instances() []ui.InstanceView {
	m.mu.RLock()
	order := append([]string(nil), m.order...)
	insts := make([]*instance, 0, len(order))
	for _, id := range order {
		insts = append(insts, m.insts[id])
	}
	m.mu.RUnlock()
	out := make([]ui.InstanceView, 0, len(insts))
	for _, inst := range insts {
		if inst != nil {
			out = append(out, inst.view())
		}
	}
	// QQ process existence is independent of injection. Report it separately so
	// a dormant account does not look "offline" when its QQ client is running.
	if scan, err := m.Scan(); err == nil {
		alive := make(map[string]bool)
		for _, proc := range scan.Processes {
			if proc.Main && proc.InstanceID != "" {
				alive[proc.InstanceID] = true
			}
		}
		for idx := range out {
			if strings.HasPrefix(out[idx].Source, "qq") {
				out[idx].QQProcessRunning = alive[out[idx].ID]
			}
		}
	}
	return out
}

func (m *Manager) CreateInstance(spec ui.InstanceSpec) error {
	cfg := Config{
		ID: spec.ID, Enabled: spec.Enabled,
		Source: SourceConfig{Kind: spec.Source, Addr: "127.0.0.1:6700"},
		UIN:    spec.UIN, Nickname: strings.TrimSpace(spec.Nickname),
		MessageFormat: spec.MessageFormat, ReportSelf: spec.ReportSelf,
		AppVersion: m.version,
	}
	if cfg.Source.Kind == "" {
		cfg.Source.Kind = "tcp"
	}
	cfg.HTTP = HTTPConfig{Enabled: true, Host: "127.0.0.1", Port: spec.HTTPPort, Path: "/", MaxBody: model.DefaultHTTPMaxBodyBytes, PermissionGroupID: spec.HTTPPermissionGroupID}
	cfg.WS = WSConfig{Enabled: true, Host: "127.0.0.1", Port: spec.WSPort, Path: "/", Role: "Universal", PermissionGroupID: spec.WSPermissionGroupID}
	cfg.StorePath = filepath.Join(m.dataDir, spec.ID+".db")
	if err := m.add(context.Background(), cfg); err != nil {
		return err
	}
	if err := persistInstanceConfig(m.configPath, cfg, false); err != nil {
		_ = m.DeleteInstance(spec.ID)
		return err
	}
	return nil
}

func (m *Manager) UpdateInstance(id string, patch ui.InstancePatch) error {
	inst, err := m.lookup(id)
	if err != nil {
		return err
	}
	restart := false
	cfg := inst.cfg
	concChanged := false
	cfgChanged := false
	if patch.InstanceConcurrency != nil {
		next := *patch.InstanceConcurrency
		if err := permission.ValidateInstanceConcurrency(next); err != nil {
			return err
		}
		if cfg.InstanceConcurrency == nil || *cfg.InstanceConcurrency != next {
			cfg.InstanceConcurrency = &next
			concChanged = true
		}
	}
	if patch.Nickname != nil {
		// A manual name is user intent, not fetched state: persist it and never
		// let the identity probe or discovery overwrite it.
		if name := strings.TrimSpace(*patch.Nickname); name != cfg.Nickname {
			cfg.Nickname = name
			cfgChanged = true
		}
	}
	if patch.Enabled != nil && *patch.Enabled != inst.running {
		restart = true
	}
	if patch.HTTPPort != nil && *patch.HTTPPort != cfg.HTTP.Port {
		if err := m.checkPortFree(id, *patch.HTTPPort, "http"); err != nil {
			return err
		}
		cfg.HTTP.Port = *patch.HTTPPort
		restart = true
	}
	if patch.WSPort != nil && *patch.WSPort != cfg.WS.Port {
		if err := m.checkPortFree(id, *patch.WSPort, "ws"); err != nil {
			return err
		}
		cfg.WS.Port = *patch.WSPort
		restart = true
	}
	if patch.HTTPPermissionGroupID != nil && groupOrDefault(*patch.HTTPPermissionGroupID) != groupOrDefault(cfg.HTTP.PermissionGroupID) {
		if err := m.validateOneBotGroup(*patch.HTTPPermissionGroupID); err != nil {
			return err
		}
		cfg.HTTP.PermissionGroupID = groupOrDefault(*patch.HTTPPermissionGroupID)
		restart = true
	}
	if patch.WSPermissionGroupID != nil && groupOrDefault(*patch.WSPermissionGroupID) != groupOrDefault(cfg.WS.PermissionGroupID) {
		if err := m.validateOneBotGroup(*patch.WSPermissionGroupID); err != nil {
			return err
		}
		cfg.WS.PermissionGroupID = groupOrDefault(*patch.WSPermissionGroupID)
		restart = true
	}
	if patch.Source != nil {
		cfg.Source.Kind = *patch.Source
		restart = true
	}
	if patch.MessageFormat != nil {
		cfg.MessageFormat = *patch.MessageFormat
		restart = true
	}
	if patch.AutoInject != nil && *patch.AutoInject != cfg.Source.AutoInject {
		cfg.Source.AutoInject = *patch.AutoInject
		cfgChanged = true
	}
	if patch.AutoLogin != nil {
		v := *patch.AutoLogin
		if cfg.Source.AutoLogin == nil || *cfg.Source.AutoLogin != v {
			cfg.Source.AutoLogin = &v
			cfgChanged = true
		}
	}
	if patch.ReportSelf != nil {
		cfg.ReportSelf = *patch.ReportSelf
		restart = true
	}
	if !restart {
		if !concChanged && !cfgChanged {
			return nil
		}
		oldConc := inst.cfg.InstanceConcurrency
		oldAutoInject := inst.cfg.Source.AutoInject
		oldAutoLogin := inst.cfg.Source.AutoLogin
		inst.mu.Lock()
		if concChanged {
			inst.cfg.InstanceConcurrency = cfg.InstanceConcurrency
		}
		if cfgChanged {
			inst.cfg.Source.AutoInject = cfg.Source.AutoInject
			inst.cfg.Source.AutoLogin = cfg.Source.AutoLogin
			// The manual nickname lives on the config, so the running view must
			// pick it up immediately instead of waiting for a restart.
			inst.cfg.Nickname = cfg.Nickname
		}
		inst.mu.Unlock()
		if concChanged {
			if err := m.perm.SetInstanceConcurrency(id, instanceConcurrencyOf(cfg.InstanceConcurrency)); err != nil {
				inst.mu.Lock()
				inst.cfg.InstanceConcurrency = oldConc
				inst.mu.Unlock()
				return err
			}
		}
		if err := persistInstanceConfig(m.configPath, cfg, false); err != nil {
			inst.mu.Lock()
			inst.cfg.InstanceConcurrency = oldConc
			inst.cfg.Source.AutoInject = oldAutoInject
			inst.cfg.Source.AutoLogin = oldAutoLogin
			inst.mu.Unlock()
			if concChanged {
				_ = m.perm.SetInstanceConcurrency(id, instanceConcurrencyOf(oldConc))
			}
			return err
		}
		if cfgChanged && inst.qqlnk != nil {
			inst.qqlnk.SetLoginPolicy(cfg.Source.LoginMode, cfg.Source.AutoLogin)
		}
		return nil
	}
	enabled := inst.running
	if patch.Enabled != nil {
		enabled = *patch.Enabled
	}
	cfg.Enabled = enabled
	if cfg.Permission == nil {
		cfg.Permission = m.perm
	}
	ctx := context.Background()
	if err := inst.Stop(ctx); err != nil {
		return err
	}
	newInst, err := newInstance(cfg, m.log)
	if err != nil {
		return err
	}
	m.wireInstance(newInst)
	m.registerInstancePermissions(newInst)
	if enabled {
		if err := newInst.Start(ctx); err != nil {
			_ = newInst.Stop(ctx)
			return err
		}
	}
	m.mu.Lock()
	m.insts[id] = newInst
	m.mu.Unlock()
	if err := persistInstanceConfig(m.configPath, cfg, false); err != nil {
		_ = newInst.Stop(context.Background())
		restoredCfg := inst.cfg
		if restoredCfg.Permission == nil {
			restoredCfg.Permission = m.perm
		}
		restored, restoreErr := newInstance(restoredCfg, m.log)
		if restoreErr == nil {
			m.wireInstance(restored)
		}
		if restoreErr == nil {
			m.registerInstancePermissions(restored)
		}
		if restoreErr == nil && inst.running {
			restoreErr = restored.Start(ctx)
		}
		if restoreErr != nil {
			return fmt.Errorf("persist instance: %w; restore failed: %v", err, restoreErr)
		}
		m.mu.Lock()
		m.insts[id] = restored
		m.mu.Unlock()
		return err
	}
	m.rehomePorts(id, inst.cfg.HTTP.Port, inst.cfg.WS.Port, cfg.HTTP.Port, cfg.WS.Port)
	return nil
}

// checkPortFree reports a clear error when another instance already owns port.
func (m *Manager) checkPortFree(id string, port int, kind string) error {
	if port <= 0 {
		return nil
	}
	m.mu.RLock()
	owner := m.used[port]
	m.mu.RUnlock()
	if owner != "" && owner != id {
		return fmt.Errorf("%s port %d already used by instance %s", kind, port, owner)
	}
	return nil
}

// rehomePorts moves the claimed-port ownership after an instance edit changes
// its ports. Old ports are freed, new ones claimed.
func (m *Manager) rehomePorts(id string, oldHTTP, oldWS, newHTTP, newWS int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if oldHTTP != newHTTP {
		if m.used[oldHTTP] == id {
			delete(m.used, oldHTTP)
		}
		if newHTTP > 0 {
			m.used[newHTTP] = id
		}
	}
	if oldWS != newWS {
		if m.used[oldWS] == id {
			delete(m.used, oldWS)
		}
		if newWS > 0 {
			m.used[newWS] = id
		}
	}
}

func (m *Manager) DeleteInstance(id string) error {
	inst, err := m.lookup(id)
	if err != nil {
		return err
	}
	if err := persistInstanceConfig(m.configPath, inst.cfg, true); err != nil {
		return err
	}
	_ = inst.Stop(context.Background())
	m.mu.Lock()
	delete(m.insts, id)
	if m.used[inst.cfg.HTTP.Port] == id {
		delete(m.used, inst.cfg.HTTP.Port)
	}
	if m.used[inst.cfg.WS.Port] == id {
		delete(m.used, inst.cfg.WS.Port)
	}
	out := m.order[:0]
	for _, cur := range m.order {
		if cur != id {
			out = append(out, cur)
		}
	}
	m.order = out
	m.mu.Unlock()
	m.removeInstancePermissions(id)
	if m.removeAccount != nil && inst.cfg.UIN > 0 {
		if err := m.removeAccount(inst.cfg.UIN); err != nil && m.log != nil {
			m.log.Warnf("delete instance %s: remove account %d: %v", id, inst.cfg.UIN, err)
		}
	}
	return nil
}

func (m *Manager) RestartInstance(id string) error {
	inst, err := m.lookup(id)
	if err != nil {
		return err
	}
	cfg := inst.cfg
	if cfg.Permission == nil {
		cfg.Permission = m.perm
	}
	ctx := context.Background()
	if err := inst.Stop(ctx); err != nil {
		return err
	}
	newInst, err := newInstance(cfg, m.log)
	if err != nil {
		return err
	}
	m.wireInstance(newInst)
	m.registerInstancePermissions(newInst)
	if err := newInst.Start(ctx); err != nil {
		_ = newInst.Stop(ctx)
		return err
	}
	// Panel restart means "re-inject this one account": a dormant QQ instance
	// (autoInject=false) only starts its control plane in Start, so open its
	// capture path explicitly. Other accounts are untouched.
	if cfg.Source.Kind == "qq" {
		if err := newInst.startQQCapture(ctx); err != nil {
			_ = newInst.Stop(ctx)
			return err
		}
	}
	m.mu.Lock()
	m.insts[id] = newInst
	m.mu.Unlock()
	return nil
}

// logMatchesScope reports whether an entry belongs in the requested view. Owner
// is the single source of truth: empty means system, anything else is an id.
func logMatchesScope(instanceID string, e obs.Entry) bool {
	if instanceID == "all" {
		return true
	}
	if instanceID == "system" {
		return e.Owner == ""
	}
	return e.Owner == instanceID
}

func (m *Manager) Logs(instanceID, level string, after int64, limit int) ([]ui.LogEntry, error) {
	if instanceID != "all" && instanceID != "system" {
		if _, err := m.lookup(instanceID); err != nil {
			return nil, err
		}
	}
	min, ok := obs.ParseLevel(level)
	if !ok {
		min = obs.Debug
	}
	raw := m.log.Recent(after, min, 0)
	out := make([]ui.LogEntry, 0, len(raw))
	for _, e := range raw {
		if !logMatchesScope(instanceID, e) {
			continue
		}
		out = append(out, ui.LogEntry{ID: e.ID, Time: e.Time, Level: e.Level.String(),
			Scope: e.Scope, Msg: e.Msg, Line: e.Line, Fields: e.Fields})
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

func (m *Manager) SubscribeLogs(instanceID, level string) (<-chan ui.LogEntry, func(), error) {
	if instanceID != "all" && instanceID != "system" {
		if _, err := m.lookup(instanceID); err != nil {
			return nil, nil, err
		}
	}
	// A minimum level keeps the stream aligned with the history seed below.
	min, ok := obs.ParseLevel(level)
	if !ok {
		min = obs.Debug
	}
	src, cancel := m.log.Subscribe(128)
	dst := make(chan ui.LogEntry, 128)
	done := make(chan struct{})
	go func() {
		defer close(dst)
		for {
			select {
			case <-done:
				return
			case e, ok := <-src:
				if !ok {
					return
				}
				if !logMatchesScope(instanceID, e) {
					continue
				}
				if e.Level < min {
					continue
				}
				select {
				case dst <- ui.LogEntry{ID: e.ID, Time: e.Time, Level: e.Level.String(),
					Scope: e.Scope, Msg: e.Msg, Line: e.Line, Fields: e.Fields}:
				default:
				}
			}
		}
	}()
	return dst, func() {
		close(done)
		cancel()
	}, nil
}

func (m *Manager) Action(instanceID string, raw []byte) (map[string]any, error) {
	inst, err := m.lookup(instanceID)
	if err != nil {
		return nil, err
	}
	var probe struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, fmt.Errorf("invalid json: %w", err)
	}
	if strings.TrimSpace(probe.Action) == "" {
		return nil, errors.New("action is required")
	}
	return inst.actionRaw(context.Background(), raw), nil
}

// ExecuteAction runs one raw OneBot action for an outer protocol adapter. It is
// the same path the panel and the wire adapters use, so an MCP tool behaves
// exactly like any other client.
func (m *Manager) ExecuteAction(ctx context.Context, instanceID string, raw []byte) (map[string]any, error) {
	inst, err := m.lookup(instanceID)
	if err != nil {
		return nil, err
	}
	return inst.actionRaw(ctx, raw), nil
}

func (m *Manager) ActionNames(instanceID string) ([]string, error) {
	inst, err := m.lookup(instanceID)
	if err != nil {
		return nil, err
	}
	names := inst.eng.ActionNames()
	sort.Strings(names)
	return names, nil
}

// ActionDocs lists every action with the metadata a debugger needs: category,
// parameter shapes and whether it is OneBot core or a BreezeFlow extension.
func (m *Manager) ActionDocs(instanceID string) ([]ui.ActionDoc, error) {
	inst, err := m.lookup(instanceID)
	if err != nil {
		return nil, err
	}
	src := inst.eng.ActionDocs()
	out := make([]ui.ActionDoc, 0, len(src))
	for _, d := range src {
		v := ui.ActionDoc{
			Name: d.Name, Category: d.Category, Summary: d.Summary,
			Aliases: d.Aliases, Type: actions.APIKind(d.Name),
		}
		for _, p := range d.Params {
			v.Params = append(v.Params, ui.ActionParam{
				Name: p.Name, Type: p.Type, Required: p.Required, Desc: p.Desc,
			})
		}
		out = append(out, v)
	}
	return out, nil
}

// DebugEndpoint exposes the instance endpoint for tests and local diagnostics.
func (m *Manager) DebugEndpoint(id string) (session.Endpoint, bool) {
	inst, err := m.lookup(id)
	if err != nil || inst.ep == nil {
		return nil, false
	}
	return inst.ep, true
}

func (m *Manager) Version() string { return m.version }

func (m *Manager) UptimeSec() int64 { return int64(time.Since(m.started).Seconds()) }

func (m *Manager) SetLogLevel(level string) error {
	lv, ok := obs.ParseLevel(level)
	if !ok {
		return fmt.Errorf("unknown log level %q", level)
	}
	m.log.SetLevel(lv)
	return nil
}
