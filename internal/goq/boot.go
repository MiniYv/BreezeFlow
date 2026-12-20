package main

// boot.go — goq entry orchestration. It builds the one Engine, registers the
// atoms and starts the IPC loop on a Go goroutine, so the C caller's thread is
// never blocked. All of this is pure Go and shared by every platform; the cgo
// exports and the runtime setup come from the build-tagged files.

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

// BootCtx is what the C shell hands goq at startup. The cgo export (boot_cgo.go)
// fills it from the C handoff struct; a unit test can fill it directly.
type BootCtx struct {
	// Env is the napi_env the shell captured from the JS thread.
	Env NapiEnv
	// VT is the resolved napi function-pointer table.
	VT *VTable
	// PipeHandle is an already-connected IPC stream (a Windows HANDLE or a POSIX
	// fd). Zero means the shell did not open one and goq should fall back to
	// PipeName.
	PipeHandle uintptr
	// PipeName is the named pipe / socket to dial when PipeHandle is zero.
	PipeName string
	// SelfUin is the logged-in uin the shell captured from the login store; the
	// self atom uses it as a fallback.
	SelfUin string
}

// bootOnce guards the single boot: the C shell may hand the napi vtable over
// more than once (goq_recv_napi is gated on the C side, but a race between the
// goq_thread boot and the JS-detour handshake can still reach goq_recv_napi
// twice). Booting twice starts two reconnectLoop/serve goroutines that dial the
// same fixed pipe and close each other's connection, which is exactly the
// reconnect/EOF loop seen in the field. boot runs exactly once per process.
var bootOnce sync.Once

// bootErr is the error from the single boot call, surfaced on any later call.
var bootErr error

// boot wires the engine and starts serving IPC on a Go goroutine, then returns.
// bindPrims was already called by the cgo export (goq_recv_napi) before this;
// the !cgo build binds failing trampolines in init(). An error is returned only
// when the IPC stream cannot be opened.
func boot(ctx *BootCtx) error {
	bootOnce.Do(func() { bootErr = bootOnceRun(ctx) })
	return bootErr
}

// helloIdentity is the uin/pid the serve loop announces in its hello frame. It
// is set once before the first connection is served; pid is the host process
// the library landed in.
var (
	helloIdentityMu sync.Mutex
	helloUIN        string
	helloPID        uint32
)

func setHelloIdentity(uin string, pid uint32) {
	helloIdentityMu.Lock()
	helloUIN, helloPID = uin, pid
	helloIdentityMu.Unlock()
}

func currentHelloIdentity() (string, uint32) {
	helloIdentityMu.Lock()
	defer helloIdentityMu.Unlock()
	return helloUIN, helloPID
}

// bootOnceRun is the single-shot body of boot. It is called exactly once by
// boot's sync.Once guard.
func bootOnceRun(ctx *BootCtx) error {
	diagLog("boot enter")
	eng := NewEngine(ctx.Env, ctx.VT)

	rw, err := openPipe(ctx)
	diagLog(fmt.Sprintf("boot openPipe rw=%v err=%v", rw != nil, err))
	if err != nil {
		// The obrtd pipe may not exist yet when a late-injected client boots.
		// Keep the runtime alive and let reconnectLoop dial until it appears.
		diagLog("boot openPipe failed; retrying in background")
		rw = nil
	} else if rw == nil {
		// No transport available (e.g. the shell handed no name): nothing to
		// serve, but the engine is still usable for tests.
		return nil
	}

	actions := map[string]Action{
		"getSelfUin": (&selfAtom{napi: eng, selfUin: ctx.SelfUin}).getSelfUin,
		// "status" is the liveness probe obrtd uses instead of the old HTTP ping.
		"status": func(json.RawMessage) (any, error) {
			return map[string]any{"ok": true, "protocol": "wire/1"}, nil
		},
	}
	// One register function per migrated family, so the atoms stay grouped by
	// family and boot only wires them together.
	registerMsg(actions, eng, ctx)
	registerNotify(actions, eng, ctx)
	registerMisc(actions, eng, ctx)
	registerFriend(actions, eng, ctx)
	registerGroup(actions, eng, ctx)
	registerAv(actions, eng, ctx)

	// Listener callbacks push serialized events here; serve drains it on a
	// writer goroutine. Buffered so a burst of callbacks never blocks the JS
	// thread's pump.
	events := make(chan []byte, 256)
	if br := currentBridge(); br != nil && br.hub != nil {
		if err := installListeners(eng, br.hub, events); err != nil {
			diagLog(fmt.Sprintf("installListeners err=%v", err))
		}
	}

	// Actively grab the NT wrapper session on a background goroutine: the passive
	// getNTWrapperSession detour may miss it when injection lands late, so grab it
	// directly and keep the pinned refs for the atoms to switch onto later.
	startGrabSession(eng)

	// serve blocks reading frames, so it must run on its own goroutine: the
	// export that reaches boot is called on QQ's JS thread, and blocking there
	// would freeze the client. That goroutine also owns reconnection: when obrtd
	// restarts the transport drops and serve returns, so it re-dials the same
	// BootCtx transport and serves again on the actions/events built once above.
	setHelloIdentity(ctx.SelfUin, uint32(os.Getpid()))
	go reconnectLoop(ctx, rw, actions, events)

	// Prewarm the slow list atoms right after login so get_friend_list and
	// get_group_list answer from cache instead of blocking on the first call,
	// matching the login-time fill goq did. Each atom warms on its own
	// goroutine: the slow getter walks (qzoneClientKey ~54s, qzonePSkey ~32s)
	// await concurrently, so their awaits overlap instead of summing.
	prewarm := func(name string, params json.RawMessage) {
		go func() {
			time.Sleep(3 * time.Second)
			if fn := actions[name]; fn != nil {
				diagLog("prewarm " + name)
				_, _ = fn(params)
			} else {
				diagLog("prewarm " + name + " missing")
			}
		}()
	}
	prewarm("buddyList", json.RawMessage(`[false,0]`))
	// groupList is NOT prewarmed: its groupService() touches getGroupService,
	// which drains through the bridge while QQ's C++ kernel is still initialising
	// and creates the IKernelGroupService prematurely as a NULL-impl shell (the
	// root cause of getGroupList throwing "Cannot convert undefined"). It is
	// fetched on the first get_group_list instead, after the kernel has wired.
	// qzoneCookies runs Electron session.cookies.get, a synchronous IPC that
	// blocks the JS thread for ~5-8s per store (~35s total). Prewarming it right
	// after boot starves every later submitC (each queues ~1.3s behind it), so it
	// is fetched lazily on the first qzone action instead of at boot.
	// qzoneClientKey/qzonePSkey are NOT prewarmed either: their awaits hold a
	// fillSem slot for ~30-50s while not touching the bridge, so prewarming them
	// starves on-demand atoms (get_group_list) behind the global fill semaphore.
	// They lazy-load on the first qzone action, the same as qzoneCookies.

	// Periodic Go-side memory diagnostics: the leak is suspected in the native
	// napi ref table, which Go cannot see, so this ticker confirms whether the
	// Go heap/goroutines/event queue grow on their own. Read-only, no business
	// logic. len(events) is the Go listener->writer queue, the only Go-owned
	// buffer that can back up; the C callback ring is invisible to Go here.
	go func() {
		t := time.NewTicker(10 * time.Second)
		defer t.Stop()
		for range t.C {
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			diagLog(fmt.Sprintf("memdiag heapAlloc=%d heapObjects=%d numGC=%d numGoroutine=%d evtQueue=%d",
				ms.HeapAlloc, ms.HeapObjects, ms.NumGC, runtime.NumGoroutine(), len(events)))
		}
	}()
	return nil
}

// diagLog is a temporary boot-trace sink for debugging the host stall. It is
// NOT for production and only writes when BF_GOQ_DIAG names a log path (no
// hard-coded absolute path); remove it once goq_boot no longer hangs QQ.
func diagLog(s string) {
	p := os.Getenv("BF_GOQ_DIAG")
	if p == "" {
		// TEMP: env may not propagate into QQ's spawned child; fall back to the
		// per-OS temp dir. The old hard-coded Windows path became a relative
		// filename on Linux, hiding the trace.
		p = filepath.Join(os.TempDir(), "goq-diag.log")
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()
	f.WriteString(fmt.Sprintf("%d %s\n", os.Getpid(), s))
}

// runtimeSetup applies the injected-library defaults: one proc so Go's
// scheduler does not compete with QQ's threads, and a note on signal handling.
func runtimeSetup() {
	diagLog("runtimeSetup enter")
	runtime.GOMAXPROCS(1)
	diagLog("runtimeSetup GOMAXPROCS done")
}

// openPipe returns the IPC stream from the boot context. The Windows named-pipe
// dial and the Linux socket dial live in the build-tagged transport files;
// until stage 1 they return a clear "not implemented" rather than guessing.
func openPipe(ctx *BootCtx) (io.ReadWriteCloser, error) {
	if ctx.PipeHandle != 0 {
		return os.NewFile(ctx.PipeHandle, "goq-ipc"), nil
	}
	if ctx.PipeName == "" {
		return nil, nil
	}
	return dialPipe(ctx.PipeName)
}

// Reconnect pacing: a fixed, jitter-free sleep between dial attempts, growing
// by reconnectBase each failure up to reconnectCap so a restarting obrtd is not
// hammered. The first dial error is reported by boot, not here.
const (
	reconnectBase = 1500 * time.Millisecond
	reconnectCap  = 5 * time.Second
)

// reconnectLoop serves the already-open first connection, then re-dials the
// BootCtx transport whenever serve returns (transport dropped). actions and
// events are built once by boot and reused across reconnects, so nothing is
// re-registered. It runs detached and never returns while obrtd may come back.
func reconnectLoop(ctx *BootCtx, rw io.ReadWriteCloser, actions map[string]Action, events <-chan []byte) {
	serveReconnect(rw, actions, events, func() (io.ReadWriteCloser, error) {
		return openPipe(ctx)
	})
}

// serveReconnect owns the serve-and-redial loop. The opener is injected so a
// test can drive it with in-memory pipes; returning nil,nil stops the loop.
func serveReconnect(rw io.ReadWriteCloser, actions map[string]Action, events <-chan []byte, open func() (io.ReadWriteCloser, error)) {
	backoff := reconnectBase
	for {
		if rw != nil {
			_ = serve(rw, actions, events)
			_ = rw.Close()
		}
		// serve returned: the pipe/socket closed (obrtd restarted). Sleep, then
		// dial again; grow the backoff on repeated failures.
		time.Sleep(backoff)
		if backoff < reconnectCap {
			backoff += reconnectBase
			if backoff > reconnectCap {
				backoff = reconnectCap
			}
		}
		var err error
		rw, err = open()
		if err != nil {
			diagLog(fmt.Sprintf("reconnect open err=%v", err))
			rw = nil
			continue
		}
		if rw == nil {
			// No transport to dial (empty PipeName and no handle): stop.
			return
		}
		backoff = reconnectBase
		diagLog("reconnect open ok")
	}
}
