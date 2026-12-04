package qq

// loginprobe.go — detects when the client finishes logging in.
//
// The bridge install rides the njs queue, which only runs when QQ is active.
// Before a login the client sits on its welcome screen and never drains the
// queue, so the installer would wait blind. The probe is itself a queued job:
// it writes a result file only when the account service answers, so the file's
// appearance is the login signal — even though the bridge is not installed yet.

import (
	"context"
	"os"
	"path/filepath"
	"time"
)

// LoginReady queues a tiny probe and checks whether its result file appears.
// The file is written by QQ's node process, so a successful write proves both
// that the queue runs and that the account service is up.
func (s *Service) LoginReady(ctx context.Context) bool {
	id, err := s.rpc.EvalQueued("return '"+time.Now().Format("150405")+"'", 5*time.Second)
	if err != nil {
		return false
	}
	idStr := string(id)
	path := filepath.Join(RPCDir, idStr+".json")
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			os.Remove(path)
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(500 * time.Millisecond):
		}
	}
	rememberLate(idStr)
	return false
}

// WaitForLogin polls until the account session appears or the deadline passes.
func (s *Service) WaitForLogin(ctx context.Context, deadline time.Time) bool {
	interval := 3 * time.Second
	for time.Now().Before(deadline) {
		if s.LoginReady(ctx) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(interval):
		}
		interval = min(interval*2, 15*time.Second)
	}
	return false
}
