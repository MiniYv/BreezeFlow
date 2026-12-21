package qq

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"obrt/internal/obs"
	"obrt/internal/session"
)

// PipePrefix is the named-pipe namespace shared with the injected module.
const PipePrefix = `\\.\pipe\`

// Config describes how to attach to a running QQ client.
type Config struct {
	// ProcessName defaults to QQ.exe.
	ProcessName string
	// DLLPath is the BreezeFlow hook module to inject.
	DLLPath string
	// PipeName defaults to "breezeflow".
	PipeName string
	// MaxFrameBytes bounds one wire frame.
	MaxFrameBytes int
	// AttachTimeout bounds injection + pipe dial.
	AttachTimeout time.Duration
	// PID pins a specific process; 0 selects the first match.
	PID uint32
	// ProfileDir is the QQ --user-data-dir of this account. When set, process
	// selection only considers the main process launched with that directory.
	ProfileDir string
	// QQPath is the client executable, launched when QQ is not running.
	QQPath string
	// SessionAddr is the TCP listener for external injectors (Linux).
	SessionAddr string
	// InjectMode selects how the hook module gets into QQ:
	//   ""/"proxy" - the client loads it itself (winmm proxy in its folder)
	//   "spawn"    - this process starts QQ suspended and maps the module before
	//                the client runs any code; nothing is written to the QQ folder
	//   "attach"   - inject into an already running client; needs SeDebugPrivilege
	InjectMode string
	// LaunchTimeout bounds waiting for a freshly launched client (default 90s).
	LaunchTimeout time.Duration
	Log           *obs.Logger
}

// Source implements session.Endpoint over an injected QQ process.
type Source struct {
	cfg Config

	mu               sync.Mutex
	conn             session.Conn
	pid              uint32
	busy             bool
	closed           bool
	tempCleanup      func() bool
	tempSidecarDir   string
	sidecarWatch     bool
	earlyInjectedPID uint32
}

// New returns a source. No injection happens until Accept.
func New(cfg Config) *Source {
	if cfg.ProcessName == "" {
		cfg.ProcessName = "QQ.exe"
	}
	if cfg.PipeName == "" {
		cfg.PipeName = "breezeflow"
	}
	if cfg.AttachTimeout <= 0 {
		cfg.AttachTimeout = 45 * time.Second
	}
	if cfg.LaunchTimeout <= 0 {
		cfg.LaunchTimeout = 90 * time.Second
	}
	if cfg.Log != nil {
		cfg.Log = cfg.Log.Scope("qq")
	}
	return &Source{cfg: cfg}
}

// Addr reports the pipe address currently in use.
func (s *Source) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fmt.Sprintf("%s%s.%d", PipePrefix, s.cfg.PipeName, s.pid)
}

// PID returns the attached process id (0 before attach).
func (s *Source) PID() uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pid
}

// Accept attaches to QQ (inject if needed) and returns one framed connection.
// Only one connection is served per source; call Close to reset.
func (s *Source) Accept(ctx context.Context) (session.Conn, error) {
	cleanupSidecar := func() bool { return true }
	mode := strings.ToLower(strings.TrimSpace(s.cfg.InjectMode))
	if needsProxySidecar(mode) {
		qqPath := s.cfg.QQPath
		needSidecar := true
		if proc, err := MainProcess(s.cfg.ProcessName); err == nil {
			qqPath = proc.Exe
			needSidecar = !s.hookAlreadyLive(proc.PID)
		}
		if needSidecar {
			if qqPath == "" {
				var err error
				qqPath, err = ResolveQQPath()
				if err != nil {
					return nil, err
				}
			}
			var err error
			var sidecarDir string
			cleanupSidecar, sidecarDir, err = prepareProxySidecar(qqPath)
			if err != nil {
				return nil, err
			}
			if cleanupSidecar == nil {
				cleanupSidecar = func() bool { return true }
			}
			s.mu.Lock()
			s.tempSidecarDir = sidecarDir
			s.mu.Unlock()
		}
	}
	committed := false
	commitConn := func(conn session.Conn) session.Conn {
		s.mu.Lock()
		s.tempCleanup = cleanupSidecar
		s.mu.Unlock()
		committed = true
		return &trackedConn{Conn: conn, src: s}
	}
	defer func() {
		if !committed && !cleanupSidecar() && s.cfg.Log != nil {
			s.cfg.Log.Warnf("temporary bfwinmm.dll remains locked until QQ exits")
		}
	}()
	if IsExternalInjectMode(mode) {
		conn, err := s.acceptExternal(ctx)
		if err != nil {
			return nil, err
		}
		return commitConn(conn), nil
	}
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return nil, fmt.Errorf("qq: source closed")
		}
		if !s.busy {
			s.mu.Unlock()
			break
		}
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}

	pid, tr, err := s.selectProcessTraced()
	s.mu.Lock()
	earlyInjectedPID := s.earlyInjectedPID
	s.earlyInjectedPID = 0
	s.mu.Unlock()
	tr.Flush(s.cfg.Log)
	if err != nil {
		dumpAndLogPID(tr, s.cfg.Log, err.Error(), 0)
		return nil, err
	}
	pipeName := fmt.Sprintf("%s.%d", s.cfg.PipeName, pid)
	if conn, derr := DialPipe(pipeName, s.cfg.MaxFrameBytes); derr == nil {
		s.mu.Lock()
		s.pid = pid
		s.busy = true
		s.mu.Unlock()
		if s.cfg.Log != nil {
			s.cfg.Log.Infof("attached to existing hook pipe pid=%d", pid)
		}
		return commitConn(conn), nil
	} else if s.cfg.Log != nil {
		s.cfg.Log.Warnf("pipe %s not ready: %v", PipePrefix+pipeName, derr)
	}

	// The pipe serves one client. A predecessor that has not finished closing --
	// a restart, a crash, a killed process -- keeps the only instance busy, so the
	// dial is retried instead of declaring the session offline.
	if conn := s.waitPipeConn(ctx, pipeName, 20*time.Second); conn != nil {
		s.mu.Lock()
		s.pid = pid
		s.busy = true
		s.mu.Unlock()
		if s.cfg.Log != nil {
			s.cfg.Log.Infof("hook pipe connected after wait pid=%d", pid)
		}
		return commitConn(conn), nil
	}

	// Confirm the target actually lacks our module before injecting:
	// double injection corrupts the IAT state and kills QQ. The probe dial is
	// returned as the connection itself: the pipe serves one client, so
	// "probe then redial" races against nothing and still loses.
	if conn, live := s.probeLive(pid); live {
		s.mu.Lock()
		s.pid = pid
		s.busy = true
		s.mu.Unlock()
		if s.cfg.Log != nil {
			s.cfg.Log.Infof("attached via probe pid=%d", pid)
		}
		return commitConn(conn), nil
	}
	// In spawn mode this process already mapped the module before the client ran
	// a single instruction. A second injection would corrupt it, and a late one
	// cannot capture the session anyway, so the only correct move is to wait for
	// the previous client's connection to be released.
	if strings.EqualFold(s.cfg.InjectMode, "spawn") || earlyInjectedPID == pid {
		deadline := time.Now().Add(s.cfg.AttachTimeout)
		for {
			conn, derr := DialPipe(pipeName, s.cfg.MaxFrameBytes)
			if derr == nil {
				s.mu.Lock()
				s.pid = pid
				s.busy = true
				s.mu.Unlock()
				if s.cfg.Log != nil {
					s.cfg.Log.Infof("attached to injected hook pid=%d", pid)
				}
				return commitConn(conn), nil
			}
			if !time.Now().Before(deadline) {
				return nil, fmt.Errorf("qq: early injection produced no pipe for pid %d: %w", pid, derr)
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
		}
	}

	// The hook can become live between probeLive and this guard. Reuse it rather
	// than reporting a conflict: loading a second copy is unsafe, but attaching to
	// the pipe that just appeared is the correct recovery path.
	if s.hookAlreadyLive(pid) {
		tr.Addf("pid=%d acquired hook pipe while selecting; reconnecting", pid)
		if conn, derr := DialPipe(pipeName, s.cfg.MaxFrameBytes); derr == nil {
			s.mu.Lock()
			s.pid = pid
			s.busy = true
			s.mu.Unlock()
			return commitConn(conn), nil
		}
		if conn := s.waitPipeConn(ctx, pipeName, 2*time.Second); conn != nil {
			s.mu.Lock()
			s.pid = pid
			s.busy = true
			s.mu.Unlock()
			return commitConn(conn), nil
		}
		return nil, fmt.Errorf("%s: hook pipe for pid %d appeared but could not be reconnected", ReasonConflict, pid)
	}
	if s.cfg.Log != nil {
		s.cfg.Log.Infof("injecting hook into pid=%d", pid)
	}
	// The module path and its stamp are part of the evidence: a stale or missing
	// DLL explains a map failure that otherwise looks like a client problem.
	if fi, statErr := os.Stat(s.cfg.DLLPath); statErr == nil {
		tr.Addf("inject dll=%s size=%d mtime=%s", s.cfg.DLLPath, fi.Size(), fi.ModTime().Format(time.RFC3339))
	} else {
		tr.Addf("inject dll=%s STAT FAILED: %v", s.cfg.DLLPath, statErr)
	}
	injectStart := time.Now()
	if err := InjectAttach(pid, s.cfg.DLLPath); err != nil {
		tr.Addf("LoadLibrary injection rejected after %s: %v", time.Since(injectStart).Round(time.Millisecond), err)
		dumpAndLogPID(tr, s.cfg.Log, ReasonInjectFail, pid)
		s.recordAttachError(err)
		return nil, fmt.Errorf("%s: %w", ReasonInjectFail, err)
	}
	tr.Addf("LoadLibrary injection completed in %s", time.Since(injectStart).Round(time.Millisecond))

	deadline := time.Now().Add(s.cfg.AttachTimeout)
	pipeStart := time.Now()
	for {
		conn, derr := DialPipe(pipeName, s.cfg.MaxFrameBytes)
		if derr == nil {
			s.mu.Lock()
			s.pid = pid
			s.busy = true
			s.mu.Unlock()
			if s.cfg.Log != nil {
				s.cfg.Log.Infof("hook pipe connected pid=%d", pid)
			}
			tr.Addf("pipe %s answered after %s", pipeName, time.Since(pipeStart).Round(time.Millisecond))
			return commitConn(conn), nil
		}
		if !time.Now().Before(deadline) {
			tr.Addf("pipe %s never answered in %s, last error: %v", pipeName, s.cfg.AttachTimeout, derr)
			dumpAndLogPID(tr, s.cfg.Log, ReasonPipeMissing, pid)
			return nil, fmt.Errorf("%s: qq: hook pipe never appeared for pid %d: %w", ReasonPipeMissing, pid, derr)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// ownerWithPipe returns the pid of a running client whose hook pipe answers.
// When restrictPID is non-zero only that process is considered, so a
// profile-pinned account never reuses another account's hook.
func (s *Source) ownerWithPipe(restrictPID uint32) uint32 {
	procs, err := FindProcesses(s.cfg.ProcessName)
	if err != nil {
		return 0
	}
	for _, p := range procs {
		if restrictPID != 0 && p.PID != restrictPID {
			continue
		}
		if s.hookAlreadyLive(p.PID) {
			return p.PID
		}
	}
	return 0
}

// Keep the successful connection: closing a probe races the single-client pipe.
func (s *Source) waitPipeConn(ctx context.Context, pipeName string, d time.Duration) session.Conn {
	return waitPipeConn(ctx, d, func() (session.Conn, error) {
		return DialPipe(pipeName, s.cfg.MaxFrameBytes)
	})
}

func waitPipeConn(ctx context.Context, d time.Duration, dial func() (session.Conn, error)) session.Conn {
	deadline := time.Now().Add(d)
	for {
		if ctx.Err() != nil {
			return nil
		}
		if conn, err := dial(); err == nil {
			return conn
		}
		if !time.Now().Before(deadline) {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// hookAlreadyLive reports whether our named pipe answers for the pid.
//
// A dial, not a filesystem lookup: os.Stat on a pipe name fails on Windows even
// when the pipe is there, which made every probe report "no hook".
func (s *Source) hookAlreadyLive(pid uint32) bool {
	conn, err := DialPipe(fmt.Sprintf("%s.%d", s.cfg.PipeName, pid), s.cfg.MaxFrameBytes)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// probeLive dials the pipe and hands the live connection back: with a
// single-client pipe, a successful probe that closes is a wasted slot and a
// race window for the next caller.
func (s *Source) probeLive(pid uint32) (session.Conn, bool) {
	conn, err := DialPipe(fmt.Sprintf("%s.%d", s.cfg.PipeName, pid), s.cfg.MaxFrameBytes)
	if err != nil {
		return nil, false
	}
	return conn, true
}

func (s *Source) release() {
	s.mu.Lock()
	s.busy = false
	s.conn = nil
	s.mu.Unlock()
}

type trackedConn struct {
	session.Conn
	src *Source
}

func (t *trackedConn) ReadFrame() ([]byte, error) {
	frame, err := t.Conn.ReadFrame()
	if err != nil {
		t.src.release()
	}
	return frame, err
}

func (t *trackedConn) Close() error {
	t.src.release()
	return t.Conn.Close()
}

// ProxySidecarReady removes the temporary system winmm copy after the managed
// bridge has answered and registered its listeners.
func (s *Source) ProxySidecarReady() {
	s.mu.Lock()
	cleanup := s.tempCleanup
	s.mu.Unlock()
	if cleanup == nil {
		return
	}
	if cleanup() {
		s.mu.Lock()
		s.tempCleanup = nil
		s.mu.Unlock()
		return
	}
	if s.cfg.Log != nil {
		s.cfg.Log.Warnf("temporary bfwinmm.dll is locked by QQ; it will be removed after QQ exits")
	}
	s.mu.Lock()
	if s.tempCleanup != nil && !s.sidecarWatch {
		s.sidecarWatch = true
		go s.cleanupSidecarAfterQQExit()
	}
	s.mu.Unlock()
}

func (s *Source) cleanupSidecarAfterQQExit() {
	for {
		if _, err := MainProcess(s.cfg.ProcessName); err != nil {
			s.mu.Lock()
			cleanup := s.tempCleanup
			s.mu.Unlock()
			if cleanup == nil || cleanup() {
				s.mu.Lock()
				s.tempCleanup = nil
				s.tempSidecarDir = ""
				s.sidecarWatch = false
				s.mu.Unlock()
				if s.cfg.Log != nil {
					s.cfg.Log.Infof("temporary bfwinmm.dll removed after QQ exit")
				}
				return
			}
		}
		time.Sleep(time.Second)
	}
}

func (s *Source) recordAttachError(err error) {
	_ = err
}

// selectProcessTraced picks the target process and records how it decided.
//
// The mode is the first thing an operator gets wrong: spawn refuses to work
// against a client it did not start, so "open QQ, then run start.bat" fails
// with a guard that says nothing about the fix. The trace states the running
// processes, whether a hook pipe already answers, and what to change.
func (s *Source) selectProcessTraced() (uint32, *Tracer, error) {
	t := NewTracer()
	t.Addf("injectMode=%q pid=%d processName=%s qqPath=%q dll=%q", s.cfg.InjectMode, s.cfg.PID, s.cfg.ProcessName, s.cfg.QQPath, s.cfg.DLLPath)
	if s.cfg.PID != 0 {
		t.Addf("pinned pid=%d", s.cfg.PID)
		return s.cfg.PID, t, nil
	}
	mode := strings.ToLower(strings.TrimSpace(s.cfg.InjectMode))
	if mode == "" {
		mode = "auto"
	}
	if mode == "external" || mode == "proxy" {
		proc, err := EnsureRunning(s.cfg.QQPath, s.cfg.LaunchTimeout)
		if err != nil {
			return 0, t, err
		}
		t.Addf("mode=%s client pid=%d exe=%s", mode, proc.PID, proc.Exe)
		return proc.PID, t, nil
	}

	procs, procErr := FindProcesses(s.cfg.ProcessName)
	if procErr != nil {
		procs = nil
	}
	for i := range procs {
		if p, err := imagePath(procs[i].PID); err == nil {
			procs[i].Exe = p
		}
		t.Addf("candidate pid=%d parent=%d image=%q hookPipe=%v", procs[i].PID, procs[i].ParentPID, procs[i].Exe, s.hookAlreadyLive(procs[i].PID))
	}

	// Multi-account: a configured profileDir pins the account to the main
	// process launched with that --user-data-dir. Other QQ instances must never
	// be selected, injected or reused for this account.
	profilePID := uint32(0)
	if s.cfg.ProfileDir != "" {
		profilePID = MainPIDForProfile(s.cfg.ProcessName, s.cfg.ProfileDir)
		t.Addf("profile=%q main pid=%d", s.cfg.ProfileDir, profilePID)
	}

	// Reuse wins for every mode. Never map a second copy into a process with a
	// live Breezeflow pipe: duplicate IAT patching corrupts the target. When a
	// profile is configured only that account's process may be reused: an
	// unmatched profile (profilePID == 0) must not reuse another account's hook.
	if s.cfg.ProfileDir == "" || profilePID != 0 {
		if pid := s.ownerWithPipe(profilePID); pid != 0 {
			t.Addf("selected existing hook pid=%d (reuse)", pid)
			return pid, t, nil
		}
	}

	if mode == "auto" || mode == "attach" {
		if len(procs) > 0 {
			selected := uint32(0)
			if s.cfg.PID != 0 {
				for _, p := range procs {
					if p.PID == s.cfg.PID {
						selected = p.PID
						break
					}
				}
				if selected == 0 {
					return 0, t, fmt.Errorf("%s: selected pid %d is not a running QQ process", ReasonConflict, s.cfg.PID)
				}
			} else if s.cfg.ProfileDir != "" {
				// Profile-pinned account: never fall back to another account's
				// process. A miss means this account's QQ is not running.
				selected = profilePID
				if selected == 0 {
					if mode == "attach" {
						return 0, t, fmt.Errorf("%s: QQ for profile %s is not running", ReasonConflict, s.cfg.ProfileDir)
					}
					t.Addf("no running QQ for profile %q; spawning", s.cfg.ProfileDir)
				}
			} else if main, err := MainProcess(s.cfg.ProcessName); err == nil {
				selected = main.PID
			} else {
				selected = procs[0].PID
			}
			if selected != 0 && s.hookAlreadyLive(selected) {
				t.Addf("selected pid=%d has hook pipe; reuse", selected)
				return selected, t, nil
			}
			if selected != 0 {
				if s.cfg.Log != nil {
					s.cfg.Log.Infof("inject mode=%s selected running pid=%d (attach)", mode, selected)
				}
				t.Addf("selected running pid=%d for attach; hook pipe confirmed absent", selected)
				return selected, t, nil
			}
		}
		if mode == "attach" {
			return 0, t, fmt.Errorf("%s: attach requested but no %s process is running", ReasonConflict, s.cfg.ProcessName)
		}
	}

	if mode == "spawn" || mode == "auto" {
		if len(procs) > 0 && s.cfg.ProfileDir == "" {
			return 0, t, fmt.Errorf("%s: QQ is running without a hook; explicit spawn mode will not inject into it. Use auto/attach or stop QQ", ReasonConflict)
		}
		if s.cfg.ProfileDir != "" {
			if existing := MainPIDForProfile(s.cfg.ProcessName, s.cfg.ProfileDir); existing != 0 {
				return 0, t, fmt.Errorf("%s: QQ for profile %s is already running (pid %d) without a hook; stop it before a spawn injection", ReasonConflict, s.cfg.ProfileDir, existing)
			}
		}
		qqPath := s.cfg.QQPath
		if qqPath == "" {
			inst, lanes, derr := DiscoverReport()
			for _, l := range lanes {
				t.Addf("%s", l)
			}
			if derr != nil {
				return 0, t, derr
			}
			qqPath = inst.Exe
		}
		if s.cfg.Log != nil {
			s.cfg.Log.Infof("inject mode=%s spawning %s with early injection", mode, qqPath)
		}
		pid, err := SpawnAndInject(qqPath, s.cfg.DLLPath, s.cfg.ProfileDir)
		if err != nil {
			t.Addf("spawn+inject failed: %v", err)
			return 0, t, fmt.Errorf("%s: %w", ReasonInjectFail, err)
		}
		t.Addf("spawned pid=%d and loaded the hook", pid)
		s.mu.Lock()
		s.earlyInjectedPID = pid
		s.mu.Unlock()
		return pid, t, nil
	}
	return 0, t, fmt.Errorf("unknown injectMode %q (expected auto, spawn, attach, proxy, external)", s.cfg.InjectMode)
}

// Close releases the current connection. The injected module keeps running in QQ.
func (s *Source) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	conn := s.conn
	s.conn = nil
	cleanup := s.tempCleanup
	s.tempCleanup = nil
	if conn != nil {
		_ = conn.Close()
	}
	if cleanup != nil && !cleanup() && s.cfg.Log != nil {
		s.cfg.Log.Warnf("temporary bfwinmm.dll remains locked until QQ exits")
	}
	return nil
}
