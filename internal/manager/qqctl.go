package manager

// qqctl.go — the panel's view of the client: scan, inject, detach.
//
// Injection is the composition root's job, so this file only describes state and
// delegates the actual hooking to the instance that already knows how.

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"obrt/internal/host/qq"
	"obrt/internal/ui"
)

// Scan lists QQ processes and reports which ones carry our hook.
func (m *Manager) Scan() (ui.QQScan, error) {
	procs, err := qq.FindProcesses(qq.ProcessName())
	if err != nil {
		return ui.QQScan{}, err
	}
	mains, _ := qq.MainProcesses(qq.ProcessName())
	mainSet := make(map[uint32]bool, len(mains))
	clientPath := ""
	for _, p := range mains {
		mainSet[p.PID] = true
		if clientPath == "" {
			clientPath = p.Exe
		}
	}

	out := ui.QQScan{Processes: make([]ui.QQProcess, 0, len(mains)+2)}
	for _, proc := range procs {
		isMain := mainSet[proc.PID]
		injected := m.hooked(proc.PID)
		// Multi-account view: show every account's main launcher plus any hooked
		// process; helper children stay hidden unless they are the hook target.
		if !isMain && !injected {
			continue
		}
		entry := ui.QQProcess{
			PID:       proc.PID,
			ParentPID: proc.ParentPID,
			ImagePath: proc.Exe,
			Main:      isMain,
			Injected:  injected,
		}
		if dir, derr := qq.ProcessProfileDir(proc.PID); derr == nil {
			entry.ProfileDir = dir
			entry.InstanceID = m.instanceForProfile(dir)
		}
		out.Processes = append(out.Processes, entry)
	}
	out.ClientPath = clientPath
	return out, nil
}

// instanceForProfile maps a process profile directory to its configured QQ
// instance so the panel can scope the process list to the selected account.
func (m *Manager) instanceForProfile(profile string) string {
	if profile == "" {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, inst := range m.insts {
		if inst.cfg.Source.Kind == "qq" && inst.cfg.Source.ProfileDir != "" &&
			qq.SameProfileDir(inst.cfg.Source.ProfileDir, profile) {
			return inst.cfg.ID
		}
	}
	return ""
}

// hooked reports whether the instance is attached to this pid.
func (m *Manager) hooked(pid uint32) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, inst := range m.insts {
		if inst.qqlnk != nil && inst.qqlnk.HookedPID() == pid {
			return true
		}
	}
	return false
}

// Inject starts the runtime for the named client, launching QQ when allowed.
//
// The panel calls this on a button press; nothing here restarts a client that is
// already running, because a reconnect is enough to pick up an existing hook.
func (m *Manager) Inject(req ui.InjectRequest) (ui.InjectResult, error) {
	m.mu.RLock()
	all := make([]*instance, 0, len(m.insts))
	for _, inst := range m.insts {
		if inst.cfg.Source.Kind == "qq" {
			all = append(all, inst)
		}
	}
	m.mu.RUnlock()
	if len(all) == 0 {
		return ui.InjectResult{}, fmt.Errorf("no qq instance configured")
	}

	var target *instance
	if id := strings.TrimSpace(req.Instance); id != "" {
		for _, inst := range all {
			if inst.cfg.ID == id {
				target = inst
				break
			}
		}
		if target == nil {
			return ui.InjectResult{}, fmt.Errorf("unknown qq instance %q", id)
		}
	}

	procProfile := ""
	if req.PID != 0 {
		procs, err := qq.FindProcesses(qq.ProcessName())
		if err != nil {
			return ui.InjectResult{}, fmt.Errorf("selected QQ pid %d is not running: %w", req.PID, err)
		}
		found := false
		for _, proc := range procs {
			if proc.PID == req.PID {
				found = true
				break
			}
		}
		if !found {
			return ui.InjectResult{}, fmt.Errorf("selected QQ pid %d is not running", req.PID)
		}
		procProfile, err = qq.ProcessProfileDir(req.PID)
		if err != nil {
			return ui.InjectResult{}, fmt.Errorf("cannot identify profile of QQ pid %d: %w", req.PID, err)
		}
		if target != nil {
			if target.cfg.Source.ProfileDir == "" || !qq.SameProfileDir(target.cfg.Source.ProfileDir, procProfile) {
				return ui.InjectResult{}, fmt.Errorf("QQ pid %d belongs to profile %q, not instance %s profile %q", req.PID, procProfile, target.cfg.ID, target.cfg.Source.ProfileDir)
			}
		} else {
			for _, inst := range all {
				if inst.cfg.Source.ProfileDir != "" && qq.SameProfileDir(inst.cfg.Source.ProfileDir, procProfile) {
					target = inst
					break
				}
			}
			if target == nil {
				return ui.InjectResult{}, fmt.Errorf("no qq instance configured for profile %q (pid %d)", procProfile, req.PID)
			}
		}
		for _, inst := range all {
			if inst != target && inst.qqlnk != nil && inst.qqlnk.HookedPID() == req.PID {
				return ui.InjectResult{}, fmt.Errorf("QQ pid %d is already hooked by instance %s", req.PID, inst.cfg.ID)
			}
		}
	}

	if target == nil {
		if len(all) == 1 {
			target = all[0]
		} else {
			return ui.InjectResult{}, fmt.Errorf("instance is required when multiple qq instances exist")
		}
	}

	stopCapture := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = target.StopQQCapture(ctx)
	}
	resultFor := func(pid uint32) ui.InjectResult {
		uin, nick := target.eng.Identity()
		return ui.InjectResult{
			PID:      pid,
			UIN:      uin,
			Nickname: nick,
			HTTPPort: target.cfg.HTTP.Port,
			WSPort:   target.cfg.WS.Port,
			Instance: target.cfg.ID,
		}
	}

	// One QQ client owns one profile. If another instance already claims this
	// profile, attaching would hijack that account's process and its pipe.
	if target.cfg.Source.ProfileDir != "" {
		m.mu.RLock()
		for _, other := range m.insts {
			if other == target || other == nil || other.cfg.Source.Kind != "qq" {
				continue
			}
			if other.cfg.Source.ProfileDir == "" ||
				!qq.SameProfileDir(other.cfg.Source.ProfileDir, target.cfg.Source.ProfileDir) {
				continue
			}
			m.mu.RUnlock()
			return ui.InjectResult{}, fmt.Errorf(
				"profile %s is already used by instance %s; give account %d its own profile",
				target.cfg.Source.ProfileDir, other.cfg.ID, target.cfg.UIN)
		}
		m.mu.RUnlock()
	}

	curPID := uint32(0)
	if target.qqlnk != nil {
		curPID = target.qqlnk.HookedPID()
	}
	if req.PID == 0 && curPID != 0 {
		if target.cfg.Source.ProfileDir == "" {
			return resultFor(curPID), nil
		}
		if err := qq.VerifyProcessProfile(curPID, target.cfg.Source.ProfileDir); err == nil {
			return resultFor(curPID), nil
		}
		// Stale/wrong attachment from an earlier version: drop it before retrying.
		stopCapture()
	}
	if req.PID != 0 && curPID != 0 && curPID != req.PID {
		stopCapture()
	}

	// Pin the PID only for this attempt; never let an instance inherit a stale
	// PID across restarts. Profile identity is re-validated by the source.
	target.mu.Lock()
	target.cfg.Source.PID = req.PID
	target.mu.Unlock()

	if !target.running {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		err := target.Start(ctx)
		cancel()
		if err != nil {
			target.mu.Lock()
			target.cfg.Source.PID = 0
			target.mu.Unlock()
			return ui.InjectResult{}, err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	err := target.startQQCapture(ctx)
	cancel()
	if err != nil {
		stopCapture()
		target.mu.Lock()
		target.cfg.Source.PID = 0
		target.mu.Unlock()
		return ui.InjectResult{}, err
	}

	deadline := time.Now().Add(25 * time.Second)
	pid := uint32(0)
	for {
		pid = target.qqlnk.HookedPID()
		if pid != 0 || !time.Now().Before(deadline) {
			break
		}
		target.mu.Lock()
		active := target.captureCancel != nil
		target.mu.Unlock()
		if !active {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if pid == 0 {
		stopCapture()
		target.mu.Lock()
		target.cfg.Source.PID = 0
		target.mu.Unlock()
		return ui.InjectResult{}, fmt.Errorf("hook not attached for instance %s (profile %q); no matching QQ process launched or injection failed", target.cfg.ID, target.cfg.Source.ProfileDir)
	}
	if target.cfg.Source.ProfileDir != "" {
		if err := qq.VerifyProcessProfile(pid, target.cfg.Source.ProfileDir); err != nil {
			stopCapture()
			target.mu.Lock()
			target.cfg.Source.PID = 0
			target.mu.Unlock()
			return ui.InjectResult{}, fmt.Errorf("attached QQ pid %d does not match instance %s: %w", pid, target.cfg.ID, err)
		}
	}
	for _, inst := range all {
		if inst != target && inst.qqlnk != nil && inst.qqlnk.HookedPID() == pid {
			stopCapture()
			target.mu.Lock()
			target.cfg.Source.PID = 0
			target.mu.Unlock()
			return ui.InjectResult{}, fmt.Errorf("QQ pid %d already belongs to instance %s", pid, inst.cfg.ID)
		}
	}
	target.mu.Lock()
	target.cfg.Source.PID = 0
	target.mu.Unlock()
	return resultFor(pid), nil
}

// CreateQQAccount adds a manually requested QQ account. The boot layer's
// registrar writes registry.json and instance.json, then loads the instance into
// the running manager so the panel sees it without a restart.
func (m *Manager) CreateQQAccount(req ui.QQAccountRequest) error {
	if req.UIN <= 0 {
		return fmt.Errorf("uin must be a positive number")
	}
	id := fmt.Sprintf("qq-%d", req.UIN)
	m.mu.RLock()
	for _, inst := range m.insts {
		if inst.cfg.ID == id || (inst.cfg.Source.Kind == "qq" && inst.cfg.UIN == req.UIN) {
			m.mu.RUnlock()
			return fmt.Errorf("account %d or instance %s already exists", req.UIN, id)
		}
	}
	m.mu.RUnlock()

	profile := strings.TrimSpace(req.ProfileDir)
	if profile == "" {
		// New accounts created by us live under the runtime data directory;
		// discovered/existing profiles keep their configured paths.
		profile = qq.ManagedProfileDir(m.dataDir, req.UIN)
	} else {
		profile = filepath.Clean(profile)
		m.mu.RLock()
		for _, inst := range m.insts {
			if inst.cfg.Source.Kind == "qq" && inst.cfg.Source.ProfileDir != "" &&
				qq.SameProfileDir(profile, inst.cfg.Source.ProfileDir) {
				m.mu.RUnlock()
				return fmt.Errorf("profile %s is already used by instance %s", profile, inst.cfg.ID)
			}
		}
		m.mu.RUnlock()
	}
	register := m.registerExplicit
	if register == nil {
		register = m.registerAccount
	}
	if register == nil {
		return fmt.Errorf("account registration is unavailable")
	}
	if err := register(req.UIN, strings.TrimSpace(req.Nickname), profile); err != nil {
		return err
	}
	m.mu.RLock()
	_, loaded := m.insts[id]
	m.mu.RUnlock()
	if !loaded {
		return fmt.Errorf("account %d was written to config but not loaded into the runtime", req.UIN)
	}
	return nil
}

// Detach stops the runtime without touching the client process. With several
// QQ accounts every account's capture is detached, matching the global button.
func (m *Manager) Detach() error {
	m.mu.RLock()
	var targets []*instance
	for _, inst := range m.insts {
		if inst.cfg.Source.Kind == "qq" {
			targets = append(targets, inst)
		}
	}
	m.mu.RUnlock()
	if len(targets) == 0 {
		return fmt.Errorf("no qq instance configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var firstErr error
	for _, target := range targets {
		var err error
		if target.cfg.Source.Kind == "qq" {
			err = target.StopQQCapture(ctx)
		} else {
			err = target.Stop(ctx)
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
