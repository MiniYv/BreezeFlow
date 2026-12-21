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
	main, mainErr := qq.MainProcess(qq.ProcessName())

	out := ui.QQScan{Processes: make([]ui.QQProcess, 0, len(procs))}
	for _, proc := range procs {
		entry := ui.QQProcess{
			PID:       proc.PID,
			ParentPID: proc.ParentPID,
			ImagePath: proc.Exe,
			Main:      mainErr == nil && proc.PID == main.PID,
			Injected:  m.hooked(proc.PID),
		}
		out.Processes = append(out.Processes, entry)
	}
	if mainErr == nil {
		out.ClientPath = main.Exe
	}
	// One client runs as a tree of helper processes, and listing all of them
	// leaves the operator guessing which one matters. Show only what is actually
	// injected; before an injection, show just the launcher.
	injectedAny := false
	for _, p := range out.Processes {
		if p.Injected {
			injectedAny = true
			break
		}
	}
	shown := make([]ui.QQProcess, 0, 2)
	for _, p := range out.Processes {
		if injectedAny {
			if p.Injected {
				shown = append(shown, p)
			}
			continue
		}
		if p.Main {
			shown = append(shown, p)
		}
	}
	out.Processes = shown
	return out, nil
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
	// When a pid is given, prefer the instance whose profileDir matches that
	// process so multi-account injection never lands on the wrong account.
	wantProfile := ""
	if req.PID != 0 {
		if cmd, cerr := qq.CommandLine(req.PID); cerr == nil {
			wantProfile = qq.ExtractUserDataDir(qq.SplitCommandLine(cmd))
			if wantProfile == "" {
				wantProfile = qq.DefaultProfileDir()
			}
		}
	}
	m.mu.RLock()
	var target *instance
	for _, inst := range m.insts {
		if inst.cfg.Source.Kind != "qq" {
			continue
		}
		if wantProfile != "" {
			if inst.cfg.Source.ProfileDir != "" &&
				strings.EqualFold(filepath.Clean(inst.cfg.Source.ProfileDir), filepath.Clean(wantProfile)) {
				target = inst
				break
			}
			continue
		}
		if target == nil {
			target = inst
		}
	}
	m.mu.RUnlock()
	if target == nil {
		return ui.InjectResult{}, fmt.Errorf("no qq instance configured")
	}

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
		if target.qqlnk != nil && target.qqlnk.HookedPID() != 0 && target.qqlnk.HookedPID() != req.PID {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			if err := target.StopQQCapture(ctx); err != nil {
				cancel()
				return ui.InjectResult{}, err
			}
			cancel()
		}
		target.cfg.Source.PID = req.PID
	}

	if !target.running {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		if err := target.Start(ctx); err != nil {
			return ui.InjectResult{}, err
		}
	}
	if target.cfg.Source.Kind == "qq" {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		if err := target.startQQCapture(ctx); err != nil {
			return ui.InjectResult{}, err
		}
	}

	// The bridge connects asynchronously: Start returns once the runtime is up, not
	// once the module has dialled in. Waiting here is what makes inject work on the
	// first press after a detach, instead of requiring a restart.
	pid := target.qqlnk.HookedPID()
	if pid == 0 {
		deadline := time.Now().Add(20 * time.Second)
		for pid == 0 && time.Now().Before(deadline) {
			time.Sleep(500 * time.Millisecond)
			pid = target.qqlnk.HookedPID()
		}
	}
	if pid == 0 {
		return ui.InjectResult{}, fmt.Errorf("hook not attached yet")
	}

	uin, nick := target.eng.Identity()
	return ui.InjectResult{
		PID:      pid,
		UIN:      uin,
		Nickname: nick,
		HTTPPort: target.cfg.HTTP.Port,
		WSPort:   target.cfg.WS.Port,
		Instance: target.cfg.ID,
	}, nil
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
