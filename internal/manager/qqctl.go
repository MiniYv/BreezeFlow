package manager

// qqctl.go — the panel's view of the client: scan, inject, detach.
//
// Injection is the composition root's job, so this file only describes state and
// delegates the actual hooking to the instance that already knows how.

import (
	"context"
	"fmt"
	"time"

	"obrt/internal/host/qq"
	"obrt/internal/msf/fsm"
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

// hooked reports whether any qq or msf instance is attached to this pid.
func (m *Manager) hooked(pid uint32) bool {
	if pid == 0 {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, inst := range m.insts {
		if inst.qqlnk != nil && inst.qqlnk.HookedPID() == pid {
			return true
		}
		if inst.msflnk != nil && inst.msflnk.HookedPID() == pid {
			return true
		}
	}
	return false
}

func (m *Manager) findClientTarget() *instance {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, id := range m.order {
		inst := m.insts[id]
		if inst != nil && (inst.cfg.Source.Kind == "qq" || inst.cfg.Source.Kind == "msf") {
			return inst
		}
	}
	for _, inst := range m.insts {
		if inst.cfg.Source.Kind == "qq" || inst.cfg.Source.Kind == "msf" {
			return inst
		}
	}
	return nil
}

func instanceHookedPID(inst *instance) uint32 {
	if inst == nil {
		return 0
	}
	if inst.cfg.Source.Kind == "msf" {
		if inst.msflnk != nil {
			return inst.msflnk.HookedPID()
		}
		return 0
	}
	if inst.qqlnk != nil {
		return inst.qqlnk.HookedPID()
	}
	return 0
}

// Inject starts the runtime for the named client, launching QQ when allowed.
//
// The panel calls this on a button press; nothing here restarts a client that is
// already running, because a reconnect is enough to pick up an existing hook.
func (m *Manager) Inject(req ui.InjectRequest) (ui.InjectResult, error) {
	target := m.findClientTarget()
	if target == nil {
		return ui.InjectResult{}, fmt.Errorf("no qq or msf instance configured")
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
		if curPID := instanceHookedPID(target); curPID != 0 && curPID != req.PID {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			var stopErr error
			if target.cfg.Source.Kind == "msf" {
				stopErr = target.StopMSFCapture(ctx)
			} else {
				stopErr = target.StopQQCapture(ctx)
			}
			cancel()
			if stopErr != nil {
				return ui.InjectResult{}, stopErr
			}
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
	switch target.cfg.Source.Kind {
	case "qq":
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		if err := target.startQQCapture(ctx); err != nil {
			return ui.InjectResult{}, err
		}
	case "msf":
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		if err := target.startMSFCapture(ctx); err != nil {
			return ui.InjectResult{}, err
		}
	}

	// The bridge connects asynchronously: Start returns once the runtime is up, not
	// once the module has dialled in. Waiting here is what makes inject work on the
	// first press after a detach, instead of requiring a restart.
	pid := instanceHookedPID(target)
	if pid == 0 {
		deadline := time.Now().Add(20 * time.Second)
		for pid == 0 && time.Now().Before(deadline) {
			if target.cfg.Source.Kind == "msf" && target.msflnk != nil {
				st := target.msflnk.Status()
				if st.Phase == fsm.PhaseFaulted {
					return ui.InjectResult{}, fmt.Errorf("msf driver faulted: %s", st.LastError)
				}
			}
			time.Sleep(500 * time.Millisecond)
			pid = instanceHookedPID(target)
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

// Detach stops the runtime without touching the client process.
func (m *Manager) Detach() error {
	target := m.findClientTarget()
	if target == nil {
		return fmt.Errorf("no qq or msf instance configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	switch target.cfg.Source.Kind {
	case "qq":
		return target.StopQQCapture(ctx)
	case "msf":
		return target.StopMSFCapture(ctx)
	default:
		return target.Stop(ctx)
	}
}
