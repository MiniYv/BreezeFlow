package driver

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"obrt/internal/model"
	"obrt/internal/msf/abi"
	"obrt/internal/msf/ams"
	"obrt/internal/msf/fsm"
	"obrt/internal/msf/state"
	"obrt/internal/netsec"
	"obrt/internal/protocol/msf/codec"
	"obrt/internal/protocol/msf/highway"
	"obrt/internal/protocol/msf/pb"
)

// ============================================================================
// Test Fixture: Fake AMS Server over ams.MemoryNetwork
// ============================================================================

type fakeAMSEnv struct {
	t        *testing.T
	mem      *ams.MemoryNetwork
	srv      *ams.Server
	ctrlLn   net.Listener
	recvLn   net.Listener
	rtDir    string
	session  *ams.SessionRecord
	ssoSeq   atomic.Uint64
	mu       sync.Mutex
	handlers map[string]func(f ams.Frame) ([]byte, error)
	ssoCalls map[string]int
}

func newFakeAMSEnv(t *testing.T, pid uint32, uin uint64, ready bool, extraCfg func(*ams.ServerConfig)) *fakeAMSEnv {
	t.Helper()
	gen, err := ams.GenerateGenHex()
	if err != nil {
		t.Fatalf("GenerateGenHex: %v", err)
	}
	token, err := ams.GenerateAuthTokenHex()
	if err != nil {
		t.Fatalf("GenerateAuthTokenHex: %v", err)
	}

	rtDir := t.TempDir()
	ctrlEP := fmt.Sprintf("mem.msf.%d.%s.ctrl", pid, gen)
	recvEP := fmt.Sprintf("mem.msf.%d.%s.recv", pid, gen)

	env := &fakeAMSEnv{
		t:        t,
		mem:      ams.NewMemoryNetwork(),
		rtDir:    rtDir,
		handlers: make(map[string]func(f ams.Frame) ([]byte, error)),
		ssoCalls: make(map[string]int),
		session: &ams.SessionRecord{
			SchemaVersion:    ams.SessionSchemaVersion,
			PID:              pid,
			Gen:              gen,
			Arch:             "x64",
			ProcessStartTime: "987654321",
			CtrlEndpoint:     ctrlEP,
			RecvEndpoint:     recvEP,
			AuthTokenHex:     token,
		},
	}

	if err := ams.WriteSessionAtomic(ams.SessionFilePath(rtDir, pid), env.session); err != nil {
		t.Fatalf("WriteSessionAtomic: %v", err)
	}

	cfg := ams.ServerConfig{
		PID:          pid,
		GenHex:       gen,
		Arch:         "x64",
		AuthTokenHex: token,
		MsfKind:      "core",
		State:        "Ready",
		Ready:        ready,
		UIN:          uin,
		OnSendSSO: func(s *ams.Server, f ams.Frame) {
			env.handleSendSSO(s, f)
		},
	}
	if !ready {
		cfg.State = "WaitingLogin"
	}
	if extraCfg != nil {
		extraCfg(&cfg)
	}

	env.startServer(cfg)
	t.Cleanup(func() {
		env.close()
	})
	return env
}

func (e *fakeAMSEnv) startServer(cfg ams.ServerConfig) {
	e.t.Helper()
	ctrlLn, err := e.mem.Listen(e.session.CtrlEndpoint)
	if err != nil {
		e.t.Fatalf("Listen ctrl: %v", err)
	}
	recvLn, err := e.mem.Listen(e.session.RecvEndpoint)
	if err != nil {
		_ = ctrlLn.Close()
		e.t.Fatalf("Listen recv: %v", err)
	}
	srv, err := ams.NewServer(cfg)
	if err != nil {
		_ = ctrlLn.Close()
		_ = recvLn.Close()
		e.t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Start(ctrlLn, recvLn); err != nil {
		_ = srv.Close()
		e.t.Fatalf("Server.Start: %v", err)
	}
	e.ctrlLn = ctrlLn
	e.recvLn = recvLn
	e.srv = srv
}

func (e *fakeAMSEnv) close() {
	if e.srv != nil {
		_ = e.srv.Close()
		e.srv = nil
	}
}

func (e *fakeAMSEnv) onSSO(cmd string, fn func(f ams.Frame) ([]byte, error)) {
	e.mu.Lock()
	e.handlers[cmd] = fn
	e.mu.Unlock()
}

func (e *fakeAMSEnv) callCount(cmd string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.ssoCalls[cmd]
}

func (e *fakeAMSEnv) handleSendSSO(s *ams.Server, f ams.Frame) {
	seq := e.ssoSeq.Add(1)
	_ = s.SendCtrl(ams.Frame{
		Op:        ams.OpSendAck,
		Flags:     ams.FlagIsResponse,
		Status:    ams.StatusOK,
		RequestID: f.RequestID,
		Seq:       seq,
		Cmd:       f.Cmd,
	})
	if f.Flags&ams.FlagNoReply != 0 {
		return
	}

	e.mu.Lock()
	e.ssoCalls[f.Cmd]++
	h := e.handlers[f.Cmd]
	e.mu.Unlock()

	go func() {
		if h == nil {
			_ = s.SendRecv(ams.Frame{
				Op:        ams.OpSendReply,
				Flags:     ams.FlagIsResponse,
				Status:    ams.ErrCodeNotFound,
				RequestID: f.RequestID,
				Seq:       seq,
				Cmd:       f.Cmd,
				Meta:      map[string]any{"code": "ERR_NOT_FOUND", "message": "unhandled cmd " + f.Cmd},
			})
			return
		}
		respBody, err := h(f)
		if err != nil {
			_ = s.SendRecv(ams.Frame{
				Op:        ams.OpSendReply,
				Flags:     ams.FlagIsResponse,
				Status:    ams.ErrCodeSendFailed,
				RequestID: f.RequestID,
				Seq:       seq,
				Cmd:       f.Cmd,
				Meta:      map[string]any{"code": "ERR_SSO_FAILED", "message": err.Error()},
			})
			return
		}
		_ = s.SendRecv(ams.Frame{
			Op:        ams.OpSendReply,
			Flags:     ams.FlagIsResponse,
			Status:    ams.StatusOK,
			RequestID: f.RequestID,
			Seq:       seq,
			Cmd:       f.Cmd,
			Body:      respBody,
		})
	}()
}

func (e *fakeAMSEnv) baseConfig() Config {
	cfg := DefaultConfig()
	cfg.RuntimeDir = e.rtDir
	cfg.AllowUnverified = true
	cfg.DetachOnStop = true
	cfg.DisableHeartbeat = true
	cfg.StableOnlineReset = 80 * time.Millisecond
	cfg.FSMOptions = fsm.Options{
		InitialBackoff:       30 * time.Millisecond,
		MaxBackoff:           120 * time.Millisecond,
		MaxReconnectAttempts: 5,
	}
	return cfg
}

func (e *fakeAMSEnv) baseHooks() *HostHooks {
	return &HostHooks{
		Dialer: e.mem,
		VerifyAlive: func(_ context.Context, pid uint32, startTime string) (bool, error) {
			return pid == e.session.PID && startTime == e.session.ProcessStartTime, nil
		},
	}
}

func encodeOIDBOK(cmd, sub uint32, body []byte) []byte {
	return pb.NewWriter().
		Varint(1, uint64(cmd)).
		Varint(2, uint64(sub)).
		Varint(3, 0).
		BytesField(4, body).
		Bytes()
}

func buildInboundMsgPush(msgBytes []byte) []byte {
	return pb.NewWriter().BytesField(1, msgBytes).Bytes()
}

func buildCommonGroupMessage(groupID, fromUIN int64, fromUID, nick string, seq, msgTime, msgRand uint64, elems [][]byte) []byte {
	return pb.NewWriter().
		Message(1, func(rh *pb.Writer) {
			rh.Varint(1, uint64(fromUIN)).
				String(2, fromUID).
				Message(8, func(g *pb.Writer) {
					g.Varint(1, uint64(groupID)).String(4, nick).String(7, "TestGroup").Varint(9, 0)
				})
		}).
		Message(2, func(ch *pb.Writer) {
			ch.Varint(1, 82).
				Varint(4, msgRand).
				Varint(5, seq).
				Varint(6, msgTime).
				Varint(12, seq*1000+7)
		}).
		Message(3, func(mb *pb.Writer) {
			mb.Message(1, func(rt *pb.Writer) {
				for _, el := range elems {
					rt.BytesField(2, el)
				}
			})
		}).Bytes()
}

func buildCommonPrivateMessage(fromUIN int64, fromUID string, toUIN int64, toUID, nick string, seq, msgTime, msgRand uint64, elems [][]byte) []byte {
	return pb.NewWriter().
		Message(1, func(rh *pb.Writer) {
			rh.Varint(1, uint64(fromUIN)).
				String(2, fromUID).
				Varint(5, uint64(toUIN)).
				String(6, toUID).
				Message(7, func(c *pb.Writer) {
					c.String(1, nick)
				})
		}).
		Message(2, func(ch *pb.Writer) {
			ch.Varint(1, 166).
				Varint(4, msgRand).
				Varint(5, seq).
				Varint(6, msgTime).
				Varint(11, seq).
				Varint(12, seq*1000+9)
		}).
		Message(3, func(mb *pb.Writer) {
			mb.Message(1, func(rt *pb.Writer) {
				for _, el := range elems {
					rt.BytesField(2, el)
				}
			})
		}).Bytes()
}

// ============================================================================
// 1. Golden Start, Preflight Compat Matrix, DiagDump, RawSSO, Graceful Stop
// ============================================================================

func TestGoldenStartAndGracefulStop(t *testing.T) {
	var detachReceived atomic.Bool
	env := newFakeAMSEnv(t, 4100, 10001, true, func(cfg *ams.ServerConfig) {
		cfg.OnDetach = func(_ *ams.Server, f ams.Frame) ams.Frame {
			detachReceived.Store(true)
			return ams.Frame{
				Op:        ams.OpDetachOK,
				Flags:     ams.FlagIsResponse,
				RequestID: f.RequestID,
				Meta:      map[string]any{"elapsed_ms": 2, "hooks_restored": 2},
			}
		}
	})

	env.onSSO("Echo.Ping", func(f ams.Frame) ([]byte, error) {
		return append([]byte("pong:"), f.Body...), nil
	})

	cfg := env.baseConfig()
	// Exercise real embedded compat/qq.json resolution inside defaultPreflight.
	cfg.AllowUnverified = true
	cfg.Platform = abi.PlatformWinX64
	cfg.QQVersion = "9.9.37-54395"
	cfg.WrapperSHA256 = "FED532AD58D2404DCEDF2858554E8FA52A5F4E65B271C008D2FACA4011D7D4A2"

	d := New(cfg, env.baseHooks())
	var (
		stateMu sync.Mutex
		states  []bool
	)
	d.SetStateSink(func(online bool, uin int64, _ string) {
		stateMu.Lock()
		states = append(states, online)
		stateMu.Unlock()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := d.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	st, err := d.WaitPhase(ctx, fsm.PhaseReady, fsm.PhaseFaulted)
	if err != nil {
		t.Fatalf("WaitPhase Ready: %v (status=%+v)", err, st)
	}
	if st.Phase != fsm.PhaseReady {
		t.Fatalf("expected Ready, got %s (err=%s)", st.Phase, st.LastError)
	}
	if !d.Healthy() || d.SelfUIN() != 10001 || d.PID() != 4100 {
		t.Fatalf("unexpected driver metadata: healthy=%v uin=%d pid=%d desc=%s", d.Healthy(), d.SelfUIN(), d.PID(), d.Describe())
	}

	diag, err := d.DiagDump(ctx)
	if err != nil {
		t.Fatalf("DiagDump: %v", err)
	}
	if diag["driver_phase"] != "Ready" || diag["driver_uin"] != int64(10001) {
		t.Fatalf("unexpected DiagDump: %#v", diag)
	}

	rawResp, err := d.RawSSO(ctx, "Echo.Ping", []byte("hello"))
	if err != nil {
		t.Fatalf("RawSSO: %v", err)
	}
	if string(rawResp.Body) != "pong:hello" {
		t.Fatalf("unexpected RawSSO response: %q", string(rawResp.Body))
	}

	if err := d.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if !detachReceived.Load() {
		t.Fatalf("expected graceful Stop to send OpDetach")
	}
	if d.Status().Phase != fsm.PhaseStopped {
		t.Fatalf("expected Stopped after Stop, got %s", d.Status().Phase)
	}
	if d.Healthy() {
		t.Fatalf("expected Healthy=false after Stop")
	}
	// Stopped is strictly absorbing: Reset must not leave Stopped and Start must fail.
	if resetSt := d.Reset(); resetSt.Phase != fsm.PhaseStopped {
		t.Fatalf("expected Stopped to ignore Reset, got %s", resetSt.Phase)
	}
	if err := d.Start(ctx); !errors.Is(err, ErrDriverStopped) {
		t.Fatalf("expected ErrDriverStopped on restart, got %v", err)
	}

	stateMu.Lock()
	gotStates := append([]bool(nil), states...)
	stateMu.Unlock()
	if len(gotStates) < 2 || !gotStates[0] || gotStates[len(gotStates)-1] {
		t.Fatalf("expected online->offline state transitions, got %v", gotStates)
	}
}

// ============================================================================
// 2. Hot Attach (PROCESS_FOUND) & Spawn (NEED_SPAWN) + Handoff Zeroing
// ============================================================================

func TestHotAttachAndSpawnHandoffZeroing(t *testing.T) {
	t.Run("HotAttach_ProcessFound", func(t *testing.T) {
		mem := ams.NewMemoryNetwork()
		rtDir := t.TempDir()
		var (
			capturedHandoff *ams.HandoffPayload
			attachPID       int
			srv             *ams.Server
		)

		cfg := DefaultConfig()
		cfg.RuntimeDir = rtDir
		cfg.AllowUnverified = true
		cfg.HotAttach = true
		cfg.DisableHeartbeat = true

		hooks := &HostHooks{
			Dialer: mem,
			FindRunningQQ: func(_ context.Context, _ Config) (int, bool, error) {
				return 4242, true, nil
			},
			Attach: func(_ context.Context, _ Config, pid int, handoff *ams.HandoffPayload) (*HandoffResult, error) {
				attachPID = pid
				capturedHandoff = handoff
				if handoff.PID != uint32(pid) || !ams.IsValidHex64(handoff.AuthTokenHex) {
					return nil, fmt.Errorf("invalid attach handoff pid=%d", handoff.PID)
				}
				ctrlEP := fmt.Sprintf("mem.hot.%d.%s.ctrl", pid, handoff.Gen)
				recvEP := fmt.Sprintf("mem.hot.%d.%s.recv", pid, handoff.Gen)
				cLn, err := mem.Listen(ctrlEP)
				if err != nil {
					return nil, err
				}
				rLn, err := mem.Listen(recvEP)
				if err != nil {
					_ = cLn.Close()
					return nil, err
				}
				s, err := ams.NewServer(ams.ServerConfig{
					PID:          uint32(pid),
					GenHex:       handoff.Gen,
					AuthTokenHex: handoff.AuthTokenHex,
					MsfKind:      "core",
					Ready:        true,
					UIN:          10009,
				})
				if err != nil {
					return nil, err
				}
				if err := s.Start(cLn, rLn); err != nil {
					return nil, err
				}
				srv = s
				return &HandoffResult{
					PID: pid,
					Gen: handoff.Gen,
					Session: &ams.SessionRecord{
						SchemaVersion:    ams.SessionSchemaVersion,
						PID:              uint32(pid),
						Gen:              handoff.Gen,
						Arch:             handoff.Arch,
						ProcessStartTime: "11223344",
						CtrlEndpoint:     ctrlEP,
						RecvEndpoint:     recvEP,
						AuthTokenHex:     handoff.AuthTokenHex,
					},
				}, nil
			},
		}
		t.Cleanup(func() {
			if srv != nil {
				_ = srv.Close()
			}
		})

		d := New(cfg, hooks)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := d.Start(ctx); err != nil {
			t.Fatalf("Start: %v", err)
		}
		st, err := d.WaitPhase(ctx, fsm.PhaseReady, fsm.PhaseFaulted)
		if err != nil || st.Phase != fsm.PhaseReady {
			t.Fatalf("expected Ready via hot-attach, got phase=%s err=%v lastErr=%s", st.Phase, err, st.LastError)
		}
		if attachPID != 4242 || d.PID() != 4242 || d.SelfUIN() != 10009 {
			t.Fatalf("unexpected hot-attach identity: attachPID=%d pid=%d uin=%d", attachPID, d.PID(), d.SelfUIN())
		}
		// Security invariant: HandoffPayload is zeroed immediately once Attach finishes.
		if capturedHandoff == nil || capturedHandoff.AuthTokenHex != "" {
			t.Fatalf("expected HandoffPayload.AuthTokenHex to be zeroed after attach")
		}
		if err := d.Stop(ctx); err != nil {
			t.Fatalf("Stop: %v", err)
		}
	})

	t.Run("NeedSpawn_TemplateResolve", func(t *testing.T) {
		mem := ams.NewMemoryNetwork()
		rtDir := t.TempDir()
		var (
			spawnHandoff *ams.HandoffPayload
			srv          *ams.Server
		)

		cfg := DefaultConfig()
		cfg.RuntimeDir = rtDir
		cfg.AllowUnverified = true
		cfg.HotAttach = false
		cfg.DisableHeartbeat = true

		hooks := &HostHooks{
			Dialer: mem,
			Spawn: func(_ context.Context, _ Config, handoff *ams.HandoffPayload) (*SpawnResult, error) {
				spawnHandoff = handoff
				if handoff.PID != 0 || !strings.Contains(handoff.CtrlEndpoint, ams.SpawnPIDPlaceholder) {
					return nil, fmt.Errorf("expected spawn template with __PID__, got pid=%d ctrl=%s", handoff.PID, handoff.CtrlEndpoint)
				}
				resolved, err := handoff.ResolveSpawnPID(5151)
				if err != nil {
					return nil, err
				}
				ctrlEP := fmt.Sprintf("mem.spawn.5151.%s.ctrl", resolved.Gen)
				recvEP := fmt.Sprintf("mem.spawn.5151.%s.recv", resolved.Gen)
				cLn, err := mem.Listen(ctrlEP)
				if err != nil {
					return nil, err
				}
				rLn, err := mem.Listen(recvEP)
				if err != nil {
					_ = cLn.Close()
					return nil, err
				}
				s, err := ams.NewServer(ams.ServerConfig{
					PID:          5151,
					GenHex:       resolved.Gen,
					AuthTokenHex: resolved.AuthTokenHex,
					MsfKind:      "legacy",
					Ready:        true,
					UIN:          10010,
				})
				if err != nil {
					return nil, err
				}
				if err := s.Start(cLn, rLn); err != nil {
					return nil, err
				}
				srv = s
				return &SpawnResult{
					PID: 5151,
					Session: &ams.SessionRecord{
						SchemaVersion:    ams.SessionSchemaVersion,
						PID:              5151,
						Gen:              resolved.Gen,
						Arch:             resolved.Arch,
						ProcessStartTime: "55667788",
						CtrlEndpoint:     ctrlEP,
						RecvEndpoint:     recvEP,
						AuthTokenHex:     resolved.AuthTokenHex,
					},
				}, nil
			},
		}
		t.Cleanup(func() {
			if srv != nil {
				_ = srv.Close()
			}
		})

		d := New(cfg, hooks)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := d.Start(ctx); err != nil {
			t.Fatalf("Start: %v", err)
		}
		st, err := d.WaitPhase(ctx, fsm.PhaseReady, fsm.PhaseFaulted)
		if err != nil || st.Phase != fsm.PhaseReady {
			t.Fatalf("expected Ready via spawn, got phase=%s err=%v lastErr=%s", st.Phase, err, st.LastError)
		}
		if st.MsfKind != fsm.MsfKindLegacy || st.PID != 5151 {
			t.Fatalf("unexpected spawn status: %+v", st)
		}
		if spawnHandoff == nil || spawnHandoff.AuthTokenHex != "" {
			t.Fatalf("expected spawn HandoffPayload.AuthTokenHex to be zeroed")
		}
		if err := d.Stop(ctx); err != nil {
			t.Fatalf("Stop: %v", err)
		}
	})
}

// ============================================================================
// 3. Zero-Drop Reconnect (SESSION_FOUND) + STABLE_ONLINE_RESET
// ============================================================================

func TestZeroDropReconnectAndStableOnlineReset(t *testing.T) {
	t.Run("AutoReconnect_And_StableOnlineReset", func(t *testing.T) {
		env := newFakeAMSEnv(t, 4201, 10021, true, nil)
		cfg := env.baseConfig()
		cfg.StableOnlineReset = 70 * time.Millisecond

		d := New(cfg, env.baseHooks())
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := d.Start(ctx); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if st, err := d.WaitPhase(ctx, fsm.PhaseReady); err != nil || st.ReconnectAttempt != 0 {
			t.Fatalf("initial Ready failed: st=%+v err=%v", st, err)
		}

		// Force server restart on the exact same session endpoints to trigger disconnect -> reconnect.
		env.close()
		if _, err := d.WaitPhase(ctx, fsm.PhaseReconnecting); err != nil {
			t.Fatalf("expected Reconnecting after server drop: %v", err)
		}
		if d.Status().ReconnectAttempt < 1 {
			t.Fatalf("expected ReconnectAttempt >= 1, got %d", d.Status().ReconnectAttempt)
		}

		// Bring server back up on the same session record (zero-drop SESSION_FOUND).
		env.startServer(ams.ServerConfig{
			PID:          env.session.PID,
			GenHex:       env.session.Gen,
			Arch:         "x64",
			AuthTokenHex: env.session.AuthTokenHex,
			MsfKind:      "core",
			State:        "Ready",
			Ready:        true,
			UIN:          10021,
			OnSendSSO:    env.handleSendSSO,
		})

		st, err := d.WaitPhase(ctx, fsm.PhaseReady)
		if err != nil {
			t.Fatalf("expected Ready after zero-drop reconnect: %v", err)
		}
		if st.ReconnectAttempt < 1 {
			t.Fatalf("expected ReconnectAttempt >= 1 immediately upon re-entering Ready, got %d", st.ReconnectAttempt)
		}

		// Wait for STABLE_ONLINE_RESET to clear ReconnectAttempt back to 0.
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if d.Status().ReconnectAttempt == 0 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if got := d.Status().ReconnectAttempt; got != 0 {
			t.Fatalf("expected STABLE_ONLINE_RESET to zero ReconnectAttempt, got %d", got)
		}
		if err := d.Stop(ctx); err != nil {
			t.Fatalf("Stop: %v", err)
		}
	})

	t.Run("CrossDriverZeroDropRestart_DetachOnStopFalse", func(t *testing.T) {
		var detachCount atomic.Int32
		env := newFakeAMSEnv(t, 4202, 10022, true, func(cfg *ams.ServerConfig) {
			cfg.OnDetach = func(_ *ams.Server, f ams.Frame) ams.Frame {
				detachCount.Add(1)
				return ams.Frame{Op: ams.OpDetachOK, Flags: ams.FlagIsResponse, RequestID: f.RequestID}
			}
		})

		cfg := env.baseConfig()
		cfg.DetachOnStop = false // zero-drop mode: keep native bridge alive

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		d1 := New(cfg, env.baseHooks())
		if err := d1.Start(ctx); err != nil {
			t.Fatalf("d1.Start: %v", err)
		}
		if _, err := d1.WaitPhase(ctx, fsm.PhaseReady); err != nil {
			t.Fatalf("d1 WaitPhase Ready: %v", err)
		}
		if err := d1.Stop(ctx); err != nil {
			t.Fatalf("d1.Stop: %v", err)
		}
		if detachCount.Load() != 0 {
			t.Fatalf("expected 0 detach calls when DetachOnStop=false, got %d", detachCount.Load())
		}

		// Second Driver reattaches seamlessly to the still-running native session.
		d2 := New(cfg, env.baseHooks())
		if err := d2.Start(ctx); err != nil {
			t.Fatalf("d2.Start: %v", err)
		}
		if st, err := d2.WaitPhase(ctx, fsm.PhaseReady); err != nil || st.UIN != 10022 {
			t.Fatalf("d2 WaitPhase Ready: st=%+v err=%v", st, err)
		}
		if err := d2.Stop(ctx); err != nil {
			t.Fatalf("d2.Stop: %v", err)
		}
	})
}

// ============================================================================
// 4. Detach Busy / Timeout Never Stalls Detaching + Sticky STATE_UPDATE + UIN Switch
// ============================================================================

func TestDetachBusyTimeoutAndStickyStateUpdate(t *testing.T) {
	t.Run("DetachBusyMovesToFaultedAndResetWorks", func(t *testing.T) {
		env := newFakeAMSEnv(t, 4301, 10031, true, func(cfg *ams.ServerConfig) {
			cfg.OnDetach = func(_ *ams.Server, f ams.Frame) ams.Frame {
				return ams.Frame{
					Op:        ams.OpDetachBusy,
					Flags:     ams.FlagIsResponse,
					RequestID: f.RequestID,
					Meta:      map[string]any{"active_refs": 3, "retry_after_ms": 500},
				}
			}
		})

		d := New(env.baseConfig(), env.baseHooks())
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := d.Start(ctx); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if _, err := d.WaitPhase(ctx, fsm.PhaseReady); err != nil {
			t.Fatalf("WaitPhase Ready: %v", err)
		}
		if err := d.Stop(ctx); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		st := d.Status()
		if st.Phase != fsm.PhaseFaulted || !strings.Contains(st.LastError, "active_refs=3") {
			t.Fatalf("expected Faulted with DETACH_BUSY active_refs=3, got %+v", st)
		}
		// Faulted must respond to Reset -> Idle.
		if rst := d.Reset(); rst.Phase != fsm.PhaseIdle {
			t.Fatalf("expected Reset from Faulted -> Idle, got %+v", rst)
		}
	})

	t.Run("DetachTimeoutNeverStalls", func(t *testing.T) {
		env := newFakeAMSEnv(t, 4302, 10032, true, nil)
		cfg := env.baseConfig()
		cfg.DetachDrainTimeout = 50 * time.Millisecond
		cfg.DetachTimeout = 80 * time.Millisecond

		hooks := env.baseHooks()
		hooks.SendDetach = func(ctx context.Context, _ *ams.Transport, _ time.Duration) (*ams.DetachResult, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}

		d := New(cfg, hooks)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		if err := d.Start(ctx); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if _, err := d.WaitPhase(ctx, fsm.PhaseReady); err != nil {
			t.Fatalf("WaitPhase Ready: %v", err)
		}
		if err := d.Stop(ctx); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		if d.Status().Phase != fsm.PhaseFaulted {
			t.Fatalf("expected Faulted after detach timeout, got %s", d.Status().Phase)
		}
	})

	t.Run("StickyStateUpdateAndUINSwitchClearsCaches", func(t *testing.T) {
		env := newFakeAMSEnv(t, 4303, 10033, false, func(cfg *ams.ServerConfig) {
			// Server sends AUTH_OK(ready=false) + STATE_UPDATE(ready=true) glued in one packet.
			cfg.OnAuthOKExtra = func(ch ams.Channel) []ams.Frame {
				if ch != ams.ChannelCtrl {
					return nil
				}
				return []ams.Frame{{
					Op: ams.OpStateUpdate,
					Meta: map[string]any{
						"ready":    true,
						"state":    "Ready",
						"msf_kind": "core",
						"uin":      10033,
						"nickname": "BotAlpha",
					},
				}}
			}
		})

		d := New(env.baseConfig(), env.baseHooks())
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := d.Start(ctx); err != nil {
			t.Fatalf("Start: %v", err)
		}
		st, err := d.WaitPhase(ctx, fsm.PhaseReady)
		if err != nil || st.UIN != 10033 || d.SelfNick() != "BotAlpha" {
			t.Fatalf("sticky STATE_UPDATE failed: st=%+v nick=%q err=%v", st, d.SelfNick(), err)
		}

		// Populate account state stores, then trigger an account switch to 20033.
		d.UidMap().Remember(10002, "u_alice_test")
		d.MessageStore().Remember(state.StoredMessage{ChatType: state.ChatTypeGroup, PeerID: 88001, MsgSeq: 7})
		d.RequestStore().Remember(state.StoredRequest{Kind: state.RequestKindGroup, Flag: "msf:group:add:88001:1:1:10002"})
		d.MediaTokens().Remember(state.MediaTokenEntry{FileKey: "fk1", URL: "https://multimedia.nt.qq.com.cn/download?a=1"})
		d.resIDPeers.remember("res_old", GroupPeer(88001))

		if err := env.srv.SendCtrl(ams.Frame{
			Op: ams.OpStateUpdate,
			Meta: map[string]any{
				"ready":    true,
				"state":    "Ready",
				"msf_kind": "core",
				"uin":      20033,
				"nickname": "BotBeta",
			},
		}); err != nil {
			t.Fatalf("SendCtrl UIN switch: %v", err)
		}

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if d.SelfUIN() == 20033 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if d.SelfUIN() != 20033 {
			t.Fatalf("expected UIN switch to 20033, got %d", d.SelfUIN())
		}
		if d.UidMap().Len() != 0 || d.MessageStore().Len() != 0 || d.RequestStore().Len() != 0 || d.MediaTokens().Len() != 0 {
			t.Fatalf("expected all account stores cleared on UIN switch")
		}
		if _, ok := d.resIDPeers.get("res_old"); ok {
			t.Fatalf("expected resIDPeers cleared on UIN switch")
		}
		if err := d.Stop(ctx); err != nil {
			t.Fatalf("Stop: %v", err)
		}
	})
}

// ============================================================================
// 5. Inbound Push 9-Step Transaction (Dedup, Reply Remap, MediaTokens, Recall, Request)
// ============================================================================

func TestInboundPushTransactionPipeline(t *testing.T) {
	env := newFakeAMSEnv(t, 4401, 10001, true, nil)

	// Rkey handler for resolving internal unsigned NTV2 URLs.
	env.onSSO(highway.CmdGetRkey, func(_ ams.Frame) ([]byte, error) {
		inner := pb.NewWriter().Message(4, func(r *pb.Writer) {
			r.Message(1, func(item *pb.Writer) {
				item.String(1, "rk_priv_abc").Varint(2, 3600).Varint(5, 10)
			})
			r.Message(1, func(item *pb.Writer) {
				item.String(1, "rk_grp_xyz").Varint(2, 3600).Varint(5, 20)
			})
		}).Bytes()
		return encodeOIDBOK(0x9067, 202, inner), nil
	})

	var groupAddApproved atomic.Bool
	env.onSSO(codec.CmdSetGroupAddRequest, func(f ams.Frame) ([]byte, error) {
		m, err := codec.UnwrapOIDB(0x10c8, 1, f.Body)
		if err != nil {
			return nil, err
		}
		op, _ := m.Uint32(1)
		if op == 1 {
			groupAddApproved.Store(true)
		}
		return encodeOIDBOK(0x10c8, 1, nil), nil
	})

	d := New(env.baseConfig(), env.baseHooks())
	evCh := make(chan model.Event, 16)
	d.SetEventSink(func(ev model.Event) {
		evCh <- ev
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := d.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, err := d.WaitPhase(ctx, fsm.PhaseReady); err != nil {
		t.Fatalf("WaitPhase Ready: %v", err)
	}

	// Build an NTV2 image CommonElem #53 with an unsigned NTV2 download URL.
	msgInfo := pb.NewWriter().Message(1, func(body *pb.Writer) {
		body.Message(1, func(idx *pb.Writer) {
			idx.Message(1, func(fi *pb.Writer) {
				fi.Varint(1, 2048).String(2, "0123456789abcdef0123456789abcdef").String(4, "pic.png")
			}).String(2, "ntv2_fid_001")
		}).Message(2, func(picInfo *pb.Writer) {
			picInfo.String(1, "/download?appid=1407&fileid=ntv2_fid_001")
		})
	}).Bytes()
	ntv2ImgElem := pb.NewWriter().Message(53, func(ce *pb.Writer) {
		ce.Varint(1, 48).BytesField(2, msgInfo).Varint(3, 20)
	}).Bytes()
	textElem := pb.NewWriter().Message(1, func(tw *pb.Writer) {
		tw.String(1, "hello group")
	}).Bytes()

	m1Push := buildInboundMsgPush(buildCommonGroupMessage(88001, 10002, "u_alice_test", "Alice", 501, 1700000100, 777, [][]byte{textElem, ntv2ImgElem}))

	// Deliver M1 twice: second copy must be dropped by SeenEventDeduper.
	for i := 0; i < 2; i++ {
		if err := env.srv.SendRecv(ams.Frame{
			Op:   ams.OpRecvPacket,
			Cmd:  codec.CmdPushMsg,
			Body: m1Push,
		}); err != nil {
			t.Fatalf("SendRecv M1[%d]: %v", i, err)
		}
	}

	ev1 := waitEvent(t, evCh, 2*time.Second)
	if ev1.Kind != model.KindGroupMessage || ev1.GroupID != 88001 || ev1.UserID != 10002 || ev1.Seq != 501 {
		t.Fatalf("unexpected M1 event: %+v", ev1)
	}
	msg1ID := int32(ev1.ClientSeq)
	if msg1ID < 1 {
		t.Fatalf("expected positive allocated MessageID on ev1.ClientSeq, got %d", msg1ID)
	}
	if uid, ok := d.UidMap().GetUID(10002); !ok || uid != "u_alice_test" {
		t.Fatalf("expected UidMap binding 10002->u_alice_test, got %q (%v)", uid, ok)
	}
	// Unsigned NTV2 URL must not leak onto external Element, but must be resolvable via MediaTokenStore + rkey.
	for _, el := range ev1.Elements {
		if el.Type == model.ElemImage && el.URL != "" {
			t.Fatalf("unsigned NTV2 URL leaked into external segment: %q", el.URL)
		}
	}
	signedURL, _, ok, err := d.ResolveMediaURL(ctx, "ntv2_fid_001")
	if err != nil || !ok || !strings.Contains(signedURL, "rkey=rk_grp_xyz") {
		t.Fatalf("expected ResolveMediaURL to append group rkey, got url=%q ok=%v err=%v", signedURL, ok, err)
	}

	// Send M2 quoting M1's seq=501 (using legacy PushMsg alias to verify both cmd names).
	replyElem := pb.NewWriter().Message(45, func(src *pb.Writer) {
		src.Varint(1, 501).Varint(2, 10002)
	}).Bytes()
	m2Push := buildInboundMsgPush(buildCommonGroupMessage(88001, 10003, "u_bob_test", "Bob", 502, 1700000105, 778, [][]byte{replyElem, textElem}))
	if err := env.srv.SendRecv(ams.Frame{
		Op:   ams.OpRecvPacket,
		Cmd:  codec.CmdLegacyPushMsg,
		Body: m2Push,
	}); err != nil {
		t.Fatalf("SendRecv M2: %v", err)
	}

	ev2 := waitEvent(t, evCh, 2*time.Second)
	if ev2.Seq != 502 {
		t.Fatalf("expected M2 (M1 duplicate must have been dropped!), got seq=%d kind=%s", ev2.Seq, ev2.Kind)
	}
	foundReply := false
	for _, el := range ev2.Elements {
		if el.Type == model.ElemReply {
			foundReply = true
			if el.ReplyMsgID != msg1ID || el.ReplySender != 10002 {
				t.Fatalf("reply remap mismatch: got msgID=%d sender=%d want msgID=%d sender=10002", el.ReplyMsgID, el.ReplySender, msg1ID)
			}
		}
	}
	if !foundReply {
		t.Fatalf("expected ElemReply in M2 elements: %+v", ev2.Elements)
	}

	// Send group recall 732/17 recalling M1 (seq=501) with optional 7-byte header.
	recallInner := pb.NewWriter().
		Varint(4, 88001).
		Message(11, func(r *pb.Writer) {
			r.String(1, "u_alice_test").Message(3, func(e *pb.Writer) {
				e.Varint(1, 501).Varint(2, 1700000110).String(6, "u_alice_test")
			})
		}).Bytes()
	var hdr7 [7]byte
	binary.BigEndian.PutUint32(hdr7[0:4], 88001)
	hdr7[4] = 17
	binary.BigEndian.PutUint16(hdr7[5:7], uint16(len(recallInner)))
	recallPayload := append(hdr7[:], recallInner...)
	recallMsg := pb.NewWriter().
		Message(2, func(ch *pb.Writer) { ch.Varint(1, 732).Varint(2, 17).Varint(6, 1700000110) }).
		Message(3, func(mb *pb.Writer) { mb.BytesField(2, recallPayload) }).
		Bytes()
	if err := env.srv.SendRecv(ams.Frame{
		Op:   ams.OpRecvPacket,
		Cmd:  codec.CmdPushMsg,
		Body: buildInboundMsgPush(recallMsg),
	}); err != nil {
		t.Fatalf("SendRecv recall: %v", err)
	}

	evRecall := waitEvent(t, evCh, 2*time.Second)
	if evRecall.Kind != model.KindGroupRecall || evRecall.Seq != 501 || int32(evRecall.ClientSeq) != msg1ID {
		t.Fatalf("unexpected recall event: %+v (want msg1ID=%d)", evRecall, msg1ID)
	}
	if stored, ok := d.MessageStore().GetByID(msg1ID); !ok || !stored.Deleted {
		t.Fatalf("expected MessageStore entry %d to be marked deleted", msg1ID)
	}

	// Send group join request (type=84), verify RequestStore persistence and HandleGroupRequest.
	reqBody := pb.NewWriter().
		Varint(1, 88001).
		String(3, "u_bob_test").
		String(5, "please let me in").
		Varint(6, 9001).
		Bytes()
	reqMsg := pb.NewWriter().
		Message(2, func(ch *pb.Writer) { ch.Varint(1, 84).Varint(6, 1700000120) }).
		Message(3, func(mb *pb.Writer) { mb.BytesField(2, reqBody) }).
		Bytes()
	if err := env.srv.SendRecv(ams.Frame{
		Op:   ams.OpRecvPacket,
		Cmd:  codec.CmdPushMsg,
		Body: buildInboundMsgPush(reqMsg),
	}); err != nil {
		t.Fatalf("SendRecv group request: %v", err)
	}

	evReq := waitEvent(t, evCh, 2*time.Second)
	if evReq.Kind != model.KindGroupAddRequest || evReq.Flag == "" {
		t.Fatalf("unexpected group add request event: %+v", evReq)
	}
	if _, ok := d.RequestStore().Get(evReq.Flag); !ok {
		t.Fatalf("expected request flag %q stored in RequestStore", evReq.Flag)
	}
	if err := d.HandleGroupRequest(ctx, evReq.Flag, true, "welcome"); err != nil {
		t.Fatalf("HandleGroupRequest: %v", err)
	}
	if !groupAddApproved.Load() {
		t.Fatalf("expected 0x10c8_1 approve call")
	}
	if _, ok := d.RequestStore().Get(evReq.Flag); ok {
		t.Fatalf("expected request flag removed from RequestStore after handling")
	}

	if err := d.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

// ============================================================================
// 6. Business Ops E2E: Send/Delete/Poke/Like/HistoryGate/SingleFlightCache/Admin/Forward
// ============================================================================

func TestBusinessOpsEndToEnd(t *testing.T) {
	env := newFakeAMSEnv(t, 4501, 10001, true, nil)

	var (
		groupNameMu sync.Mutex
		groupName   = "AlphaGroup"
		storedFwdMu sync.Mutex
		storedFwd   []byte
	)

	// PbSendMsg
	var sentSeq atomic.Int64
	sentSeq.Store(100)
	env.onSSO(codec.CmdPbSendMsg, func(_ ams.Frame) ([]byte, error) {
		seq := sentSeq.Add(1)
		return pb.NewWriter().Varint(1, 0).Varint(3, 1700000200).Varint(11, uint64(seq)).Bytes(), nil
	})
	env.onSSO(codec.CmdGroupRecallMsg, func(_ ams.Frame) ([]byte, error) {
		return pb.NewWriter().Varint(1, 0).Bytes(), nil
	})
	env.onSSO(codec.CmdC2CRecallMsg, func(_ ams.Frame) ([]byte, error) {
		return pb.NewWriter().Varint(1, 0).Bytes(), nil
	})
	env.onSSO(codec.CmdSendPoke, func(_ ams.Frame) ([]byte, error) {
		return encodeOIDBOK(0xed3, 1, nil), nil
	})

	// SendLike 0x7e5_104: assert non-numeric UID & f12 omitted & times clamped <= 20.
	env.onSSO(codec.CmdSendLike, func(f ams.Frame) ([]byte, error) {
		pkg, err := codec.DecodeOIDB(f.Body)
		if err != nil {
			return nil, err
		}
		if pkg.HasUIDFlag {
			return nil, errors.New("0x7e5_104 must omit field 12")
		}
		m, err := pb.Decode(pkg.Body)
		if err != nil {
			return nil, err
		}
		uid, _ := m.String(11)
		cnt, _ := m.Uint32(13)
		if uid != "u_alice_test" || cnt != 20 {
			return nil, fmt.Errorf("unexpected like payload uid=%q cnt=%d", uid, cnt)
		}
		return encodeOIDBOK(0x7e5, 104, nil), nil
	})

	// UserInfo 0xfe1_2
	env.onSSO(codec.CmdGetUserInfo, func(_ ams.Frame) ([]byte, error) {
		inner := pb.NewWriter().Message(1, func(u *pb.Writer) {
			u.String(1, "u_alice_test").Varint(3, 10002).Message(2, func(props *pb.Writer) {
				props.Message(2, func(sp *pb.Writer) { sp.Varint(1, 20002).String(2, "AliceNick") })
			})
		}).Bytes()
		return encodeOIDBOK(0xfe1, 2, inner), nil
	})

	// Paginated Friends 0xfd4_1 (2 pages)
	env.onSSO(codec.CmdGetFriendList, func(f ams.Frame) ([]byte, error) {
		m, err := codec.UnwrapOIDB(0xfd4, 1, f.Body)
		if err != nil {
			return nil, err
		}
		cookie, _ := m.Bytes(4)
		if len(cookie) == 0 {
			inner := pb.NewWriter().
				BytesField(2, []byte("page2")).
				Message(101, func(item *pb.Writer) {
					item.String(1, "u_alice_test").Varint(3, 10002).Message(10001, func(add *pb.Writer) {
						add.Message(2, func(l1 *pb.Writer) {
							l1.Message(2, func(sp *pb.Writer) { sp.Varint(1, 20002).String(2, "AliceNick") })
						})
					})
				}).Bytes()
			return encodeOIDBOK(0xfd4, 1, inner), nil
		}
		inner := pb.NewWriter().
			Message(101, func(item *pb.Writer) {
				item.String(1, "u_bob_test").Varint(3, 10003).Message(10001, func(add *pb.Writer) {
					add.Message(2, func(l1 *pb.Writer) {
						l1.Message(2, func(sp *pb.Writer) { sp.Varint(1, 20002).String(2, "BobNick") })
					})
				})
			}).Bytes()
		return encodeOIDBOK(0xfd4, 1, inner), nil
	})

	// Groups 0xfe5_2
	env.onSSO(codec.CmdGetGroupList, func(_ ams.Frame) ([]byte, error) {
		groupNameMu.Lock()
		curName := groupName
		groupNameMu.Unlock()
		inner := pb.NewWriter().Message(2, func(item *pb.Writer) {
			item.Varint(3, 88001).Message(4, func(info *pb.Writer) {
				info.Varint(3, 200).Varint(4, 12).String(5, curName)
			})
		}).Bytes()
		return encodeOIDBOK(0xfe5, 2, inner), nil
	})

	// GroupInfo 0x88d_0 (returns LastMsgSeq=20)
	env.onSSO(codec.CmdGetGroupInfo, func(_ ams.Frame) ([]byte, error) {
		inner := pb.NewWriter().Message(1, func(e *pb.Writer) {
			e.Varint(1, 88001).Varint(2, 0).Message(3, func(info *pb.Writer) {
				info.Varint(22, 20)
			})
		}).Bytes()
		return encodeOIDBOK(0x88d, 0, inner), nil
	})

	// GroupHistory SsoGetGroupMsg (slight delay to test HistoryRequestGate dedup)
	env.onSSO(codec.CmdGetGroupMsg, func(_ ams.Frame) ([]byte, error) {
		time.Sleep(40 * time.Millisecond)
		tElem := pb.NewWriter().Message(1, func(tw *pb.Writer) { tw.String(1, "hist-msg") }).Bytes()
		m19 := buildCommonGroupMessage(88001, 10002, "u_alice_test", "Alice", 19, 1700000190, 19, [][]byte{tElem})
		m20 := buildCommonGroupMessage(88001, 10003, "u_bob_test", "Bob", 20, 1700000200, 20, [][]byte{tElem})
		return pb.NewWriter().Varint(1, 0).Message(3, func(b *pb.Writer) {
			b.BytesField(6, m20).BytesField(6, m19)
		}).Bytes(), nil
	})

	// PrivateHistory SsoGetPeerSeq + SsoGetC2cMsg
	env.onSSO(codec.CmdGetPeerSeq, func(_ ams.Frame) ([]byte, error) {
		return pb.NewWriter().Varint(3, 15).Bytes(), nil
	})
	env.onSSO(codec.CmdGetC2CMsg, func(_ ams.Frame) ([]byte, error) {
		tElem := pb.NewWriter().Message(1, func(tw *pb.Writer) { tw.String(1, "c2c-hist") }).Bytes()
		m15 := buildCommonPrivateMessage(10002, "u_alice_test", 10001, "u_self_test", "Alice", 15, 1700000215, 15, [][]byte{tElem})
		return pb.NewWriter().Varint(1, 0).BytesField(7, m15).Bytes(), nil
	})

	// GroupMembers 0xfe7_3
	env.onSSO(codec.CmdGetGroupMembers, func(_ ams.Frame) ([]byte, error) {
		inner := pb.NewWriter().Varint(1, 88001).Message(2, func(item *pb.Writer) {
			item.Message(1, func(id *pb.Writer) {
				id.String(2, "u_alice_test").Varint(4, 10002)
			}).String(10, "AliceNick").String(11, "AliceCard").Varint(107, 2)
		}).Bytes()
		return encodeOIDBOK(0xfe7, 3, inner), nil
	})

	// Group admin writes
	env.onSSO(codec.CmdSetGroupName, func(f ams.Frame) ([]byte, error) {
		m, err := codec.UnwrapOIDB(0x89a, 15, f.Body)
		if err != nil {
			return nil, err
		}
		if st, _ := m.Message(2); st != nil {
			if nm, _ := st.String(3); nm != "" {
				groupNameMu.Lock()
				groupName = nm
				groupNameMu.Unlock()
			}
		}
		return encodeOIDBOK(0x89a, 15, nil), nil
	})
	env.onSSO(codec.CmdSetGroupKick, func(_ ams.Frame) ([]byte, error) { return encodeOIDBOK(0x8a0, 1, nil), nil })
	env.onSSO(codec.CmdSetGroupBan, func(_ ams.Frame) ([]byte, error) { return encodeOIDBOK(0x1253, 1, nil), nil })
	env.onSSO(codec.CmdSetGroupWholeBan, func(_ ams.Frame) ([]byte, error) { return encodeOIDBOK(0x89a, 0, nil), nil })
	env.onSSO(codec.CmdSetGroupCard, func(_ ams.Frame) ([]byte, error) { return encodeOIDBOK(0x8fc, 3, nil), nil })
	env.onSSO(codec.CmdSetGroupAdmin, func(_ ams.Frame) ([]byte, error) { return encodeOIDBOK(0x1096, 1, nil), nil })
	env.onSSO(codec.CmdSetGroupLeave, func(_ ams.Frame) ([]byte, error) { return encodeOIDBOK(0x1097, 1, nil), nil })
	env.onSSO(codec.CmdGetCookies, func(_ ams.Frame) ([]byte, error) {
		inner := pb.NewWriter().
			Message(1, func(e *pb.Writer) { e.String(1, "qun.qq.com").String(2, "@pskey123") }).
			String(2, "@skey123").Bytes()
		return encodeOIDBOK(0x102a, 0, inner), nil
	})

	// LongMsg forward upload/download
	env.onSSO(codec.CmdSendLongMsg, func(f ams.Frame) ([]byte, error) {
		m, err := pb.Decode(f.Body)
		if err != nil {
			return nil, err
		}
		info, err := m.Message(2)
		if err != nil || info == nil {
			return nil, errors.New("missing SendLongMsg info")
		}
		gzBytes, _ := info.Bytes(4)
		// Validate it is valid gzip
		gr, err := gzip.NewReader(bytes.NewReader(gzBytes))
		if err != nil {
			return nil, err
		}
		_, _ = io.ReadAll(gr)
		_ = gr.Close()
		storedFwdMu.Lock()
		storedFwd = append([]byte(nil), gzBytes...)
		storedFwdMu.Unlock()
		return pb.NewWriter().Varint(1, 0).Message(2, func(res *pb.Writer) {
			res.Varint(1, 0).String(3, "resid_fwd_001")
		}).Bytes(), nil
	})
	env.onSSO(codec.CmdRecvLongMsg, func(_ ams.Frame) ([]byte, error) {
		storedFwdMu.Lock()
		gzBytes := append([]byte(nil), storedFwd...)
		storedFwdMu.Unlock()
		return pb.NewWriter().Message(1, func(res *pb.Writer) {
			res.Varint(1, 0).BytesField(4, gzBytes)
		}).Bytes(), nil
	})

	cfg := env.baseConfig()
	cfg.HistoryGateOptions = state.HistoryGateOptions{
		MaxGlobal:   2,
		MaxPerPeer:  1,
		MinInterval: 60 * time.Millisecond,
		MaxQueue:    16,
	}
	d := New(cfg, env.baseHooks())

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	if err := d.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, err := d.WaitPhase(ctx, fsm.PhaseReady); err != nil {
		t.Fatalf("WaitPhase Ready: %v", err)
	}

	// 1. SingleFlightCache coalescing on Friends (5 concurrent calls -> 1 paginated fetch = 2 SSO calls).
	var fg sync.WaitGroup
	for i := 0; i < 5; i++ {
		fg.Add(1)
		go func() {
			defer fg.Done()
			fl, err := d.Friends(ctx)
			if err != nil || len(fl) != 2 {
				t.Errorf("Friends failed: len=%d err=%v", len(fl), err)
			}
		}()
	}
	fg.Wait()
	if got := env.callCount(codec.CmdGetFriendList); got != 2 {
		t.Fatalf("expected 2 paginated 0xfd4_1 calls (coalesced across 5 callers), got %d", got)
	}
	// Cached hit on subsequent Friends call: still 2 SSO calls.
	if _, err := d.Friends(ctx); err != nil {
		t.Fatalf("cached Friends: %v", err)
	}
	if got := env.callCount(codec.CmdGetFriendList); got != 2 {
		t.Fatalf("expected Friends cache hit, got %d SSO calls", got)
	}

	// 2. UserNick
	nick, err := d.UserNick(ctx, 10002)
	if err != nil || nick != "AliceNick" {
		t.Fatalf("UserNick: got %q err=%v", nick, err)
	}

	// 3. Groups cache + RenameGroup write invalidation!
	grps1, err := d.Groups(ctx, false)
	if err != nil || len(grps1) != 1 || grps1[0].Name != "AlphaGroup" {
		t.Fatalf("Groups #1: %+v err=%v", grps1, err)
	}
	if _, err := d.Groups(ctx, false); err != nil {
		t.Fatalf("Groups #2: %v", err)
	}
	if got := env.callCount(codec.CmdGetGroupList); got != 1 {
		t.Fatalf("expected Groups cache hit (1 call), got %d", got)
	}
	if err := d.RenameGroup(ctx, 88001, "BetaGroup"); err != nil {
		t.Fatalf("RenameGroup: %v", err)
	}
	grps2, err := d.Groups(ctx, false)
	if err != nil || len(grps2) != 1 || grps2[0].Name != "BetaGroup" {
		t.Fatalf("expected RenameGroup to invalidate Groups cache, got %+v err=%v", grps2, err)
	}
	if got := env.callCount(codec.CmdGetGroupList); got != 2 {
		t.Fatalf("expected 2 GroupList calls after invalidation, got %d", got)
	}

	// 4. GroupMembers + GroupMember + all remaining group admin ops
	members, err := d.GroupMembers(ctx, 88001, false)
	if err != nil || len(members) != 1 || members[0].Card != "AliceCard" {
		t.Fatalf("GroupMembers: %+v err=%v", members, err)
	}
	mem1, err := d.GroupMember(ctx, 88001, 10002, false)
	if err != nil || mem1.UIN != 10002 || mem1.Role != "admin" {
		t.Fatalf("GroupMember: %+v err=%v", mem1, err)
	}
	if err := d.BanMember(ctx, 88001, 10002, 600); err != nil {
		t.Fatalf("BanMember: %v", err)
	}
	if err := d.WholeBan(ctx, 88001, true); err != nil {
		t.Fatalf("WholeBan: %v", err)
	}
	if err := d.SetMemberCard(ctx, 88001, 10002, "NewCard"); err != nil {
		t.Fatalf("SetMemberCard: %v", err)
	}
	if err := d.SetGroupAdmin(ctx, 88001, 10002, false); err != nil {
		t.Fatalf("SetGroupAdmin: %v", err)
	}
	if err := d.KickMember(ctx, 88001, 10002, false); err != nil {
		t.Fatalf("KickMember: %v", err)
	}
	if err := d.LeaveGroup(ctx, 88001, false); err != nil {
		t.Fatalf("LeaveGroup: %v", err)
	}

	// 5. Send, ReplyTarget, Delete (group & private), Poke, Like, Credentials
	sendRes, err := d.Send(ctx, GroupPeer(88001), []model.Element{
		{Type: model.ElemText, Text: "hi"},
		{Type: model.ElemAt, UIN: 10002, Summary: "Alice"},
	})
	if err != nil || sendRes.MessageID < 1 || sendRes.Seq <= 0 {
		t.Fatalf("Send group: %+v err=%v", sendRes, err)
	}
	if seq, ok := d.ReplyTarget(ctx, sendRes.MessageID); !ok || seq != sendRes.Seq {
		t.Fatalf("ReplyTarget mismatch: got (%d, %v) want (%d, true)", seq, ok, sendRes.Seq)
	}
	if err := d.Delete(ctx, sendRes.MessageID); err != nil {
		t.Fatalf("Delete group: %v", err)
	}
	privRes, err := d.Send(ctx, PrivatePeer(10002), []model.Element{{Type: model.ElemText, Text: "dm"}})
	if err != nil {
		t.Fatalf("Send private: %v", err)
	}
	if err := d.Delete(ctx, privRes.MessageID); err != nil {
		t.Fatalf("Delete private: %v", err)
	}
	if err := d.Poke(ctx, GroupPeer(88001), 10002); err != nil {
		t.Fatalf("Poke: %v", err)
	}
	likeRes, err := d.Like(ctx, 10002, 50)
	if err != nil || likeRes.Succ != 20 {
		t.Fatalf("Like: %+v err=%v", likeRes, err)
	}
	cookies, bkn, err := d.Credentials(ctx, "qun.qq.com")
	if err != nil || cookies.PSKey != "@pskey123" || bkn != codec.ComputeBkn("@pskey123") {
		t.Fatalf("Credentials: %+v bkn=%d err=%v", cookies, bkn, err)
	}

	// 6. History & HistoryPrivate through HistoryRequestGate (concurrent dedup)
	var hg sync.WaitGroup
	for i := 0; i < 4; i++ {
		hg.Add(1)
		go func() {
			defer hg.Done()
			evs, err := d.History(ctx, 88001, 10, 0)
			if err != nil || len(evs) != 2 || evs[0].Seq != 19 || evs[1].Seq != 20 {
				t.Errorf("History unexpected: len=%d err=%v", len(evs), err)
			}
		}()
	}
	hg.Wait()
	if got := env.callCount(codec.CmdGetGroupMsg); got != 1 {
		t.Fatalf("expected HistoryRequestGate to dedup 4 concurrent identical requests to 1 SSO call, got %d", got)
	}
	privHist, err := d.HistoryPrivate(ctx, 10002, 5, 0)
	if err != nil || len(privHist) != 1 || privHist[0].Seq != 15 {
		t.Fatalf("HistoryPrivate: %+v err=%v", privHist, err)
	}

	// 7. SendForward + GetForward round-trip
	fwdRes, resID, err := d.SendForward(ctx, GroupPeer(88001), []codec.ForwardNode{
		{
			UserID:   10002,
			Nickname: "Alice",
			Elements: []model.Element{{Type: model.ElemText, Text: "line one"}},
		},
		{
			UserID:   10003,
			Nickname: "Bob",
			Elements: []model.Element{{Type: model.ElemText, Text: "line two"}},
		},
	})
	if err != nil || fwdRes.MessageID < 1 || resID != "resid_fwd_001" {
		t.Fatalf("SendForward: res=%+v resID=%q err=%v", fwdRes, resID, err)
	}
	expanded, err := d.GetForward(ctx, resID)
	if err != nil || len(expanded) != 2 {
		t.Fatalf("GetForward: len=%d err=%v", len(expanded), err)
	}
	if expanded[0].Event.Elements[0].Text != "line one" || expanded[1].Event.Elements[0].Text != "line two" {
		t.Fatalf("GetForward content mismatch: %+v", expanded)
	}

	if err := d.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

// ============================================================================
// 7. Highway Media Upload E2E (Local File + base64 + Instant Upload + Security Blocks)
// ============================================================================

func TestHighwayMediaUploadEndToEnd(t *testing.T) {
	// Fake Highway HTTP server validating the exact 0x28..0x29 binary frame.
	var (
		hwMu          sync.Mutex
		uploadedBytes []byte
		hwUploadCalls int
	)
	hwSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		frame, err := highway.DecodeFrame(raw, nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		reqHead, err := highway.DecodeReqDataHighwayHead(frame.Head)
		if err != nil || reqHead.MsgSegHead == nil {
			http.Error(w, "bad head", http.StatusBadRequest)
			return
		}
		chunkMD5 := md5.Sum(frame.Body)
		if !bytes.Equal(chunkMD5[:], reqHead.MsgSegHead.MD5) {
			http.Error(w, "md5 mismatch", http.StatusBadRequest)
			return
		}
		hwMu.Lock()
		hwUploadCalls++
		uploadedBytes = append(uploadedBytes, frame.Body...)
		hwMu.Unlock()

		respHead := highway.EncodeRespDataHighwayHead(highway.RespDataHighwayHead{
			MsgBaseHead: &reqHead.MsgBaseHead,
			MsgSegHead:  reqHead.MsgSegHead,
			ErrorCode:   0,
		})
		respFrame, err := highway.EncodeFrame(respHead, nil, nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(respFrame)
	}))
	defer hwSrv.Close()

	hwHost, hwPortStr, err := net.SplitHostPort(strings.TrimPrefix(hwSrv.URL, "http://"))
	if err != nil {
		t.Fatalf("SplitHostPort: %v", err)
	}
	hwPort, _ := strconv.Atoi(hwPortStr)
	hwIPU32, err := highway.IPv4ToUint32LE(hwHost)
	if err != nil {
		t.Fatalf("IPv4ToUint32LE: %v", err)
	}

	env := newFakeAMSEnv(t, 4601, 10041, true, nil)

	// HttpConn.0x6ff_501 returning sigSession + our httptest Highway endpoint.
	env.onSSO(highway.CmdHttpConnSession, func(_ ams.Frame) ([]byte, error) {
		return pb.NewWriter().Message(1281, func(sub *pb.Writer) {
			sub.BytesField(1, []byte("sig-session-ticket-01")).
				BytesField(2, []byte("session-key-01")).
				Message(3, func(grp *pb.Writer) {
					grp.Varint(1, 10).Message(2, func(v4 *pb.Writer) {
						v4.Fixed32(2, hwIPU32).Varint(3, uint64(hwPort))
					})
				})
		}).Bytes(), nil
	})

	// NTV2 GroupPicUpload (0x11c4_100): returns uKey on first call, instant-upload (uKey="") on second.
	var ntv2Calls atomic.Int32
	fakeMsgInfo := pb.NewWriter().Message(1, func(b *pb.Writer) {
		b.Message(1, func(idx *pb.Writer) {
			idx.String(2, "uploaded_uuid_123")
		})
	}).Bytes()

	env.onSSO(highway.CmdGroupPicUpload, func(_ ams.Frame) ([]byte, error) {
		n := ntv2Calls.Add(1)
		uKey := "ukey_live_upload"
		if n >= 2 {
			uKey = "" // second upload exercises instant-upload shortcut
		}
		inner := pb.NewWriter().
			Message(1, func(h *pb.Writer) { h.Varint(2, 0) }).
			Message(2, func(up *pb.Writer) {
				if uKey != "" {
					up.String(1, uKey).Varint(2, 600)
				}
				up.Message(3, func(v4 *pb.Writer) {
					v4.Varint(1, uint64(hwIPU32)).Varint(2, uint64(hwPort))
				}).BytesField(6, fakeMsgInfo)
			}).Bytes()
		return encodeOIDBOK(0x11c4, 100, inner), nil
	})

	// PbSendMsg captures CommonElem #53 to verify serviceType=48, businessType=20, pbElem=fakeMsgInfo.
	var lastCommonElem53 *highway.CommonElem53
	env.onSSO(codec.CmdPbSendMsg, func(f ams.Frame) ([]byte, error) {
		m, err := pb.Decode(f.Body)
		if err != nil {
			return nil, err
		}
		mb, _ := m.Message(3)
		rt, _ := mb.Message(1)
		for _, rawEl := range rt.RepeatedBytes(2) {
			if ce, cerr := highway.DecodeCommonElem53(rawEl); cerr == nil {
				lastCommonElem53 = ce
			}
		}
		return pb.NewWriter().Varint(1, 0).Varint(11, 701).Bytes(), nil
	})

	mediaDir := t.TempDir()
	// Minimal valid PNG header (24 bytes with 4x4 dimensions) + payload.
	pngBytes := []byte{
		0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A,
		0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x04, 0x00, 0x00, 0x00, 0x04,
		0x08, 0x02, 0x00, 0x00, 0x00, 0x26, 0x93, 0x09,
	}
	imgPath := filepath.Join(mediaDir, "sample.png")
	if err := os.WriteFile(imgPath, pngBytes, 0o600); err != nil {
		t.Fatalf("WriteFile sample.png: %v", err)
	}
	envPath := filepath.Join(mediaDir, ".env")
	if err := os.WriteFile(envPath, []byte("SECRET=1"), 0o600); err != nil {
		t.Fatalf("WriteFile .env: %v", err)
	}

	cfg := env.baseConfig()
	cfg.HighwayPolicy = highway.EndpointPolicy{AllowPrivate: true}
	cfg.LocalFilePolicy = netsec.LocalFilePolicy{
		AllowLocalFileAccess: false,
		AllowedDirs:          []string{mediaDir},
	}

	d := New(cfg, env.baseHooks())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := d.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, err := d.WaitPhase(ctx, fsm.PhaseReady); err != nil {
		t.Fatalf("WaitPhase Ready: %v", err)
	}

	// 1. Local PNG upload -> full Highway transfer + CommonElem #53.
	res, err := d.Send(ctx, GroupPeer(88001), []model.Element{
		{Type: model.ElemImage, FileID: imgPath},
	})
	if err != nil || res.MessageID < 1 {
		t.Fatalf("Send local image: res=%+v err=%v", res, err)
	}
	hwMu.Lock()
	gotCalls := hwUploadCalls
	gotData := append([]byte(nil), uploadedBytes...)
	hwMu.Unlock()
	if gotCalls != 1 || !bytes.Equal(gotData, pngBytes) {
		t.Fatalf("expected 1 Highway upload matching pngBytes, got calls=%d len=%d", gotCalls, len(gotData))
	}
	if lastCommonElem53 == nil || lastCommonElem53.ServiceType != highway.CommonElemServiceNTV2 ||
		lastCommonElem53.BusinessType != 20 || !bytes.Equal(lastCommonElem53.PbElem, fakeMsgInfo) {
		t.Fatalf("unexpected CommonElem #53: %+v", lastCommonElem53)
	}

	// 2. base64:// image with instant-upload (uKey == "") skips Highway HTTP transfer.
	b64Ref := "base64://" + base64.StdEncoding.EncodeToString(pngBytes)
	if _, err := d.Send(ctx, GroupPeer(88001), []model.Element{
		{Type: model.ElemImage, URL: b64Ref},
	}); err != nil {
		t.Fatalf("Send base64 instant-upload image: %v", err)
	}
	hwMu.Lock()
	afterInstantCalls := hwUploadCalls
	hwMu.Unlock()
	if afterInstantCalls != 1 {
		t.Fatalf("expected instant-upload to skip Highway transfer, got calls=%d", afterInstantCalls)
	}

	// 3. Sensitive local file (.env) must be blocked by netsec.ResolveSafeLocalFile.
	if _, err := d.Send(ctx, GroupPeer(88001), []model.Element{
		{Type: model.ElemImage, FileID: envPath},
	}); !errors.Is(err, netsec.ErrPathBlocked) {
		t.Fatalf("expected ErrPathBlocked for .env, got %v", err)
	}

	if err := d.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	// 4. Default HighwayPolicy (AllowPrivate=false) must block private 127.0.0.1 Highway endpoint.
	ntv2Calls.Store(0)
	ssrfCfg := env.baseConfig()
	ssrfCfg.HighwayPolicy = highway.EndpointPolicy{AllowPrivate: false}
	dSSRF := New(ssrfCfg, env.baseHooks())
	if err := dSSRF.Start(ctx); err != nil {
		t.Fatalf("dSSRF.Start: %v", err)
	}
	if _, err := dSSRF.WaitPhase(ctx, fsm.PhaseReady); err != nil {
		t.Fatalf("dSSRF WaitPhase Ready: %v", err)
	}
	if _, err := dSSRF.Send(ctx, GroupPeer(88001), []model.Element{
		{Type: model.ElemImage, URL: b64Ref},
	}); err == nil {
		t.Fatalf("expected SSRF block for private Highway endpoint when AllowPrivate=false")
	}
	if err := dSSRF.Stop(ctx); err != nil {
		t.Fatalf("dSSRF.Stop: %v", err)
	}
}

// ============================================================================
// 8. Stop() Zero Goroutine Leak Verification
// ============================================================================

func TestStopZeroGoroutineLeak(t *testing.T) {
	// Warm up and settle runtime before taking baseline.
	runtime.GC()
	time.Sleep(30 * time.Millisecond)
	baseline := runtime.NumGoroutine()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	for round := 0; round < 5; round++ {
		env := newFakeAMSEnv(t, uint32(4700+round), uint64(10050+round), true, nil)
		env.onSSO(codec.CmdPbSendMsg, func(_ ams.Frame) ([]byte, error) {
			return pb.NewWriter().Varint(1, 0).Varint(11, uint64(round+1)).Bytes(), nil
		})

		cfg := env.baseConfig()
		cfg.DetachOnStop = round%2 == 0
		cfg.DisableHeartbeat = false
		cfg.HeartbeatInterval = 40 * time.Millisecond
		cfg.PingTimeout = 200 * time.Millisecond

		d := New(cfg, env.baseHooks())
		if err := d.Start(ctx); err != nil {
			t.Fatalf("round %d Start: %v", round, err)
		}
		if _, err := d.WaitPhase(ctx, fsm.PhaseReady); err != nil {
			t.Fatalf("round %d WaitPhase Ready: %v", round, err)
		}
		if _, err := d.Send(ctx, GroupPeer(88001), []model.Element{{Type: model.ElemText, Text: "ping"}}); err != nil {
			t.Fatalf("round %d Send: %v", round, err)
		}
		if err := d.Stop(ctx); err != nil {
			t.Fatalf("round %d Stop: %v", round, err)
		}
		env.close()
	}

	deadline := time.Now().Add(2 * time.Second)
	var after int
	for time.Now().Before(deadline) {
		runtime.GC()
		after = runtime.NumGoroutine()
		if after <= baseline+1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if after > baseline+2 {
		t.Fatalf("goroutine leak detected after 5 Start/Stop cycles: baseline=%d after=%d", baseline, after)
	}
}

// ============================================================================
// 9. Preflight Compat Matrix Gating, Stale lifecycleGen Guard, Heartbeat Drop & Write Invalidation Race
// ============================================================================

func TestPreflightCompatGatingAndDirectEndpoint(t *testing.T) {
	// 1. Embedded experimental entry without AllowUnverified must fail preflight into Faulted.
	cfg := DefaultConfig()
	cfg.AllowUnverified = false
	cfg.Platform = abi.PlatformWinX64
	cfg.QQVersion = "9.9.37-54395"
	cfg.WrapperSHA256 = "FED532AD58D2404DCEDF2858554E8FA52A5F4E65B271C008D2FACA4011D7D4A2"

	d := New(cfg, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := d.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	st, err := d.WaitPhase(ctx, fsm.PhaseFaulted)
	if err != nil {
		t.Fatalf("WaitPhase Faulted: %v", err)
	}
	if !strings.Contains(st.LastError, "experimental_requires_opt_in") {
		t.Fatalf("expected experimental_requires_opt_in diagnostic, got %q", st.LastError)
	}
	if err := d.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	// 2. Custom verified compat manifest passes with AllowUnverified=false and populates HandoffCompatConfig.
	manifestDir := t.TempDir()
	manifestPath := filepath.Join(manifestDir, "compat.json")
	verifiedJSON := `{
  "schema_version": 1,
  "entries": [
    {
      "platform": "linux-x64",
      "qq_version_range": "=3.2.36-55173",
      "tier": "verified",
      "msf_modes": ["core"],
      "anchors": {
        "core_send_log": "SendSSORequest cmd={} req_size={}",
        "recv_log": "recv msf push, cmd={}, size={}",
        "rtti_core": "N2nt14MSFCoreServiceE"
      },
      "abi": {
        "api_offset_hint": 0,
        "uin_offset": 552,
        "stl_abi": 3,
        "send_abi": 3
      }
    }
  ]
}`
	if err := os.WriteFile(manifestPath, []byte(verifiedJSON), 0o600); err != nil {
		t.Fatalf("WriteFile compat.json: %v", err)
	}
	res, err := defaultPreflight(ctx, Config{
		Platform:        abi.PlatformLinuxX64,
		CompatPath:      manifestPath,
		QQVersion:       "3.2.36-55173",
		AllowUnverified: false,
	})
	if err != nil {
		t.Fatalf("defaultPreflight verified manifest failed: %v", err)
	}
	if !res.Compat.Allowed || res.Compat.Tier != abi.TierVerified || res.Handoff == nil || res.Handoff.Anchors == nil || res.Handoff.ABIVerifiedForSend == nil || !*res.Handoff.ABIVerifiedForSend {
		t.Fatalf("unexpected verified preflight result: %+v", res)
	}
}

func TestStaleLifecycleGenGuardAndOfflineErrors(t *testing.T) {
	releaseStale := make(chan struct{})
	preflightStarted := make(chan struct{}, 1)

	cfg := DefaultConfig()
	cfg.AllowUnverified = true
	d := New(cfg, &HostHooks{
		Preflight: func(_ context.Context, _ Config) (*PreflightResult, error) {
			select {
			case preflightStarted <- struct{}{}:
			default:
			}
			// Ignore ctx cancellation intentionally to simulate a stubborn/slow callback
			// finishing AFTER Stop() bumped lifecycleGen.
			<-releaseStale
			return &PreflightResult{Platform: abi.PlatformWinX64}, nil
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// Offline operations before Start must return model.ErrOffline.
	if _, err := d.Send(ctx, GroupPeer(88001), []model.Element{{Type: model.ElemText, Text: "x"}}); !errors.Is(err, model.ErrOffline) {
		t.Fatalf("expected ErrOffline before Start, got %v", err)
	}
	if _, err := d.DiagDump(ctx); !errors.Is(err, model.ErrOffline) {
		t.Fatalf("expected ErrOffline for DiagDump before Start, got %v", err)
	}
	if _, err := d.RawSSO(ctx, "Test.Cmd", nil); !errors.Is(err, model.ErrOffline) {
		t.Fatalf("expected ErrOffline for RawSSO before Start, got %v", err)
	}

	if err := d.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	<-preflightStarted

	// Release stale preflight right after Stop initiates shutdown; Stopped must remain intact.
	go func() {
		time.Sleep(25 * time.Millisecond)
		close(releaseStale)
	}()
	if err := d.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if d.Status().Phase != fsm.PhaseStopped {
		t.Fatalf("stale preflight completion must not pollute Stopped phase, got %s", d.Status().Phase)
	}
}

func TestHeartbeatDropReconnectAndDeleteBySeqAndFriendReq(t *testing.T) {
	var dropPing atomic.Bool
	dropPing.Store(false)

	env := newFakeAMSEnv(t, 4801, 10061, true, func(cfg *ams.ServerConfig) {
		// Drop pings on ctrl after first connection by restarting server with DropPing=true.
		cfg.DropPing = map[ams.Channel]bool{ams.ChannelCtrl: true}
	})
	env.onSSO(codec.CmdGroupRecallMsg, func(_ ams.Frame) ([]byte, error) {
		return pb.NewWriter().Varint(1, 0).Bytes(), nil
	})
	env.onSSO(codec.CmdSetFriendAddRequest, func(_ ams.Frame) ([]byte, error) {
		return encodeOIDBOK(0xb5d, 44, nil), nil
	})

	cfg := env.baseConfig()
	cfg.DisableHeartbeat = false
	cfg.HeartbeatInterval = 35 * time.Millisecond
	cfg.PingTimeout = 40 * time.Millisecond
	cfg.MaxMissedPongs = 2
	cfg.FSMOptions.InitialBackoff = 25 * time.Millisecond

	d := New(cfg, env.baseHooks())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := d.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, err := d.WaitPhase(ctx, fsm.PhaseReady); err != nil {
		t.Fatalf("WaitPhase Ready: %v", err)
	}

	// Exercise DeleteBySeq and HandleFriendRequest (stateless flag fallback) while online.
	if err := d.DeleteBySeq(ctx, model.DeleteRequest{GroupID: 88001, Seq: 99}); err != nil {
		t.Fatalf("DeleteBySeq: %v", err)
	}
	friendFlag := state.EncodeFriendRequestFlag(10002, "u_alice_test", 77)
	if err := d.HandleFriendRequest(ctx, friendFlag, true, "hi"); err != nil {
		t.Fatalf("HandleFriendRequest: %v", err)
	}
	d.CleanCache()

	// Since server drops ctrl PINGs, dual-channel heartbeat must miss 2 pongs and enter Reconnecting!
	if _, err := d.WaitPhase(ctx, fsm.PhaseReconnecting); err != nil {
		t.Fatalf("expected heartbeat timeout to trigger Reconnecting: %v", err)
	}

	// Bring server back with healthy PING/PONG so reconnect succeeds.
	env.close()
	env.startServer(ams.ServerConfig{
		PID:          env.session.PID,
		GenHex:       env.session.Gen,
		Arch:         "x64",
		AuthTokenHex: env.session.AuthTokenHex,
		MsfKind:      "core",
		State:        "Ready",
		Ready:        true,
		UIN:          10061,
		OnSendSSO:    env.handleSendSSO,
	})

	if _, err := d.WaitPhase(ctx, fsm.PhaseReady); err != nil {
		t.Fatalf("expected reconnect back to Ready after heartbeat recovery: %v", err)
	}
	if err := d.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestSingleFlightCacheStaleBackfillPrevention(t *testing.T) {
	env := newFakeAMSEnv(t, 4901, 10071, true, nil)

	inFlightStarted := make(chan struct{}, 1)
	releaseFirstRead := make(chan struct{})
	var readCalls atomic.Int32
	var curGroupName atomic.Value
	curGroupName.Store("StaleName")

	env.onSSO(codec.CmdGetGroupList, func(_ ams.Frame) ([]byte, error) {
		n := readCalls.Add(1)
		if n == 1 {
			select {
			case inFlightStarted <- struct{}{}:
			default:
			}
			<-releaseFirstRead
			// Return stale name from the pre-write in-flight request!
			inner := pb.NewWriter().Message(2, func(item *pb.Writer) {
				item.Varint(3, 88001).Message(4, func(info *pb.Writer) {
					info.Varint(3, 200).Varint(4, 10).String(5, "StaleName")
				})
			}).Bytes()
			return encodeOIDBOK(0xfe5, 2, inner), nil
		}
		inner := pb.NewWriter().Message(2, func(item *pb.Writer) {
			item.Varint(3, 88001).Message(4, func(info *pb.Writer) {
				info.Varint(3, 200).Varint(4, 10).String(5, curGroupName.Load().(string))
			})
		}).Bytes()
		return encodeOIDBOK(0xfe5, 2, inner), nil
	})
	env.onSSO(codec.CmdSetGroupName, func(_ ams.Frame) ([]byte, error) {
		curGroupName.Store("FreshName")
		return encodeOIDBOK(0x89a, 15, nil), nil
	})

	d := New(env.baseConfig(), env.baseHooks())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := d.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, err := d.WaitPhase(ctx, fsm.PhaseReady); err != nil {
		t.Fatalf("WaitPhase Ready: %v", err)
	}

	// Start read #1 (will block in flight).
	firstDone := make(chan []model.Group, 1)
	go func() {
		grps, _ := d.Groups(ctx, false)
		firstDone <- grps
	}()
	<-inFlightStarted

	// Perform write while read #1 is in flight -> invalidates in-flight read #1.
	if err := d.RenameGroup(ctx, 88001, "FreshName"); err != nil {
		t.Fatalf("RenameGroup: %v", err)
	}
	// Release read #1; its stale result MUST NOT backfill into SingleFlightCache.
	close(releaseFirstRead)
	<-firstDone

	// Next read MUST fetch FreshName rather than seeing StaleName!
	grps, err := d.Groups(ctx, false)
	if err != nil || len(grps) != 1 || grps[0].Name != "FreshName" {
		t.Fatalf("stale backfill occurred! got %+v err=%v", grps, err)
	}
	if err := d.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestInjectorCLIContractAndRuntimeDirFallback(t *testing.T) {
	rtDir := t.TempDir()
	handoff, err := ams.BuildHandoffPayload(ams.HandoffBuildOptions{
		PID:        0,
		RuntimeDir: rtDir,
		Nonce:      "0123456789abcdef01234567",
	})
	if err != nil {
		t.Fatalf("BuildHandoffPayload: %v", err)
	}
	defer handoff.Zero()

	// 1. RuntimeDir fallback when cfg.RuntimeDir == "" resolves from handoff.SessionPath.
	resolvedDir, err := resolveHandoffRuntimeDir(Config{}, handoff)
	if err != nil {
		t.Fatalf("resolveHandoffRuntimeDir: %v", err)
	}
	if filepath.Clean(resolvedDir) != filepath.Clean(rtDir) {
		t.Fatalf("expected runtimeDir fallback %q, got %q", rtDir, resolvedDir)
	}

	// 2. Spawn injector CLI flags must strictly match native/msf/injector/inject_{win,linux}.c.
	cfg := Config{
		QQPath:  filepath.Join(rtDir, "QQ.exe"),
		LibPath: filepath.Join(rtDir, "bf-msf-bridge-x64.dll"),
	}
	spawnArgs, err := buildSpawnInjectorArgs(cfg, handoff, resolvedDir)
	if err != nil {
		t.Fatalf("buildSpawnInjectorArgs: %v", err)
	}
	wantSpawn := []string{
		"--mode", "spawn",
		"--stdin-handoff",
		"--exe", cfg.QQPath,
		"--lib", cfg.LibPath,
		"--runtime-dir", resolvedDir,
		"--nonce", handoff.Nonce,
	}
	if len(spawnArgs) != len(wantSpawn) {
		t.Fatalf("spawn args len=%d want=%d (%v)", len(spawnArgs), len(wantSpawn), spawnArgs)
	}
	for i := range wantSpawn {
		if spawnArgs[i] != wantSpawn[i] {
			t.Fatalf("spawn arg[%d]=%q want %q (all=%v)", i, spawnArgs[i], wantSpawn[i], spawnArgs)
		}
	}

	// 3. Attach injector CLI flags must strictly match inject_{win,linux}.c.
	attachArgs, err := buildAttachInjectorArgs(cfg, 4321, handoff, resolvedDir)
	if err != nil {
		t.Fatalf("buildAttachInjectorArgs: %v", err)
	}
	wantAttach := []string{
		"--mode", "attach",
		"--pid", "4321",
		"--stdin-handoff",
		"--lib", cfg.LibPath,
		"--runtime-dir", resolvedDir,
		"--nonce", handoff.Nonce,
	}
	if len(attachArgs) != len(wantAttach) {
		t.Fatalf("attach args len=%d want=%d (%v)", len(attachArgs), len(wantAttach), attachArgs)
	}
	for i := range wantAttach {
		if attachArgs[i] != wantAttach[i] {
			t.Fatalf("attach arg[%d]=%q want %q (all=%v)", i, attachArgs[i], wantAttach[i], attachArgs)
		}
	}

	// Missing required flags must fail before invoking the injector.
	if _, err := buildSpawnInjectorArgs(Config{LibPath: cfg.LibPath}, handoff, resolvedDir); err == nil {
		t.Fatalf("expected error when QQPath (--exe) is missing for spawn")
	}
	if _, err := buildAttachInjectorArgs(Config{}, 4321, handoff, resolvedDir); err == nil {
		t.Fatalf("expected error when LibPath is missing for attach")
	}

	// 4. sanitizeInjectorEnv strips BF_MSF_* secrets and injects a single BF_MSF_RUNTIME_DIR.
	sanitized := sanitizeInjectorEnv([]string{
		"PATH=/usr/bin",
		"BF_MSF_SECRET=leak",
		"BF_MSF_RUNTIME_DIR=/old/dir",
	}, resolvedDir)
	rtHits := 0
	for _, kv := range sanitized {
		if strings.HasPrefix(kv, "BF_MSF_SECRET=") {
			t.Fatalf("BF_MSF_SECRET must be stripped: %v", sanitized)
		}
		if kv == "BF_MSF_RUNTIME_DIR="+resolvedDir {
			rtHits++
		} else if strings.HasPrefix(kv, "BF_MSF_RUNTIME_DIR=") {
			t.Fatalf("unexpected stale BF_MSF_RUNTIME_DIR: %q", kv)
		}
	}
	if rtHits != 1 {
		t.Fatalf("expected exactly one BF_MSF_RUNTIME_DIR=%s, got %d (%v)", resolvedDir, rtHits, sanitized)
	}

	// 5. parseInjectorPID handles JSON ok/err responses and plain decimal fallback.
	if pid, err := parseInjectorPID([]byte(`{"ok":true,"pid":7890}` + "\n")); err != nil || pid != 7890 {
		t.Fatalf("parseInjectorPID ok=true: pid=%d err=%v", pid, err)
	}
	if _, err := parseInjectorPID([]byte(`{"ok":false,"err":"bad_args"}` + "\n")); err == nil || !strings.Contains(err.Error(), "bad_args") {
		t.Fatalf("parseInjectorPID ok=false expected bad_args error, got %v", err)
	}
	if pid, err := parseInjectorPID([]byte("4567\n")); err != nil || pid != 4567 {
		t.Fatalf("parseInjectorPID numeric fallback: pid=%d err=%v", pid, err)
	}
}

func waitEvent(t *testing.T, ch <-chan model.Event, timeout time.Duration) model.Event {
	t.Helper()
	select {
	case ev := <-ch:
		return ev
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for inbound model.Event after %v", timeout)
		return model.Event{}
	}
}

func TestSelfNickAutoBackfillAndLifecycleGenGuard(t *testing.T) {
	// 1. Entering Ready with uin > 0 and empty selfNick must NOT block Ready,
	// and asynchronously resolves UserProfile(ctx, uin) to populate SelfNick + emit stateSink(true, uin, nick).
	const selfUIN = int64(10091)
	releaseProfile := make(chan struct{})
	profileCalled := make(chan struct{}, 1)

	env := newFakeAMSEnv(t, 4951, uint64(selfUIN), true, nil)
	env.onSSO(codec.CmdGetUserInfo, func(_ ams.Frame) ([]byte, error) {
		select {
		case profileCalled <- struct{}{}:
		default:
		}
		<-releaseProfile
		inner := pb.NewWriter().Message(1, func(u *pb.Writer) {
			u.String(1, "u_self_backfill").Varint(3, uint64(selfUIN)).Message(2, func(props *pb.Writer) {
				props.Message(2, func(sp *pb.Writer) { sp.Varint(1, 20002).String(2, "AutoBackfillNick") })
			})
		}).Bytes()
		return encodeOIDBOK(0xfe1, 2, inner), nil
	})

	d := New(env.baseConfig(), env.baseHooks())
	type stateEvt struct {
		online bool
		uin    int64
		nick   string
	}
	stateCh := make(chan stateEvt, 8)
	d.SetStateSink(func(online bool, uin int64, nick string) {
		stateCh <- stateEvt{online: online, uin: uin, nick: nick}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := d.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Ready must arrive immediately while UserProfile is still blocked.
	if _, err := d.WaitPhase(ctx, fsm.PhaseReady); err != nil {
		t.Fatalf("WaitPhase Ready blocked by selfNick fetch: %v", err)
	}
	select {
	case ev := <-stateCh:
		if !ev.online || ev.uin != selfUIN || ev.nick != "" {
			t.Fatalf("expected initial online event with empty nick, got %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial online stateSink")
	}

	// Wait until async UserProfile request hits the server, then release it.
	select {
	case <-profileCalled:
	case <-time.After(2 * time.Second):
		t.Fatal("expected async UserProfile request on Ready")
	}
	close(releaseProfile)

	select {
	case ev := <-stateCh:
		if !ev.online || ev.uin != selfUIN || ev.nick != "AutoBackfillNick" {
			t.Fatalf("expected backfilled online stateSink, got %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for selfNick backfill stateSink")
	}
	if got := d.SelfNick(); got != "AutoBackfillNick" {
		t.Fatalf("SelfNick() = %q, want AutoBackfillNick", got)
	}
	if err := d.Stop(ctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	// 2. Stale lifecycleGen guard: if Stop() runs before UserProfile resolves,
	// late profile completion must be ignored and must not emit a spurious online stateSink.
	const staleUIN = int64(10092)
	staleEnv := newFakeAMSEnv(t, 4952, uint64(staleUIN), true, nil)
	staleStarted := make(chan struct{}, 1)
	staleRelease := make(chan struct{})
	staleEnv.onSSO(codec.CmdGetUserInfo, func(_ ams.Frame) ([]byte, error) {
		select {
		case staleStarted <- struct{}{}:
		default:
		}
		<-staleRelease
		inner := pb.NewWriter().Message(1, func(u *pb.Writer) {
			u.String(1, "u_stale").Varint(3, uint64(staleUIN)).Message(2, func(props *pb.Writer) {
				props.Message(2, func(sp *pb.Writer) { sp.Varint(1, 20002).String(2, "StaleNick") })
			})
		}).Bytes()
		return encodeOIDBOK(0xfe1, 2, inner), nil
	})

	d2 := New(staleEnv.baseConfig(), staleEnv.baseHooks())
	var (
		s2Mu     sync.Mutex
		s2Events []stateEvt
	)
	d2.SetStateSink(func(online bool, uin int64, nick string) {
		s2Mu.Lock()
		s2Events = append(s2Events, stateEvt{online: online, uin: uin, nick: nick})
		s2Mu.Unlock()
	})
	if err := d2.Start(ctx); err != nil {
		t.Fatalf("d2.Start: %v", err)
	}
	if _, err := d2.WaitPhase(ctx, fsm.PhaseReady); err != nil {
		t.Fatalf("d2.WaitPhase Ready: %v", err)
	}
	<-staleStarted
	if err := d2.Stop(ctx); err != nil {
		t.Fatalf("d2.Stop: %v", err)
	}
	close(staleRelease)
	if got := d2.SelfNick(); got != "" {
		t.Fatalf("stale UserProfile polluted SelfNick after Stop: %q", got)
	}
	s2Mu.Lock()
	for _, ev := range s2Events {
		if ev.nick == "StaleNick" {
			s2Mu.Unlock()
			t.Fatalf("stale selfNick emitted after Stop: %+v", s2Events)
		}
	}
	s2Mu.Unlock()
}

func TestWindowsAttachCustomRuntimeDirGuard(t *testing.T) {
	defDir := `Z:\AppData\Local\BreezeFlow\msf`

	// Empty RuntimeDir or equivalent default path (case/slash/clean variants) must be allowed.
	for _, allowed := range []string{
		"",
		"   ",
		defDir,
		`z:/appdata/local/breezeflow/msf/`,
		`Z:\AppData\Local\BreezeFlow\..\BreezeFlow\msf`,
	} {
		if err := validateWindowsAttachRuntimeDir("windows", allowed, defDir); err != nil {
			t.Fatalf("expected allowed windows attach RuntimeDir %q, got err=%v", allowed, err)
		}
	}

	// Custom RuntimeDir on Windows must fail fast with actionable error.
	customDir := `Y:\custom\msf-runtime`
	err := validateWindowsAttachRuntimeDir("windows", customDir, defDir)
	if !errors.Is(err, ErrWindowsAttachCustomRuntimeDir) {
		t.Fatalf("expected ErrWindowsAttachCustomRuntimeDir, got %v", err)
	}
	if !strings.Contains(err.Error(), strconv.Quote(customDir)) || !strings.Contains(err.Error(), strconv.Quote(defDir)) || !strings.Contains(err.Error(), `mode="spawn"`) {
		t.Fatalf("error message lacks actionable diagnostics: %v", err)
	}

	// Non-Windows platforms are unaffected.
	if err := validateWindowsAttachRuntimeDir("linux", "/tmp/custom-msf", "/run/user/1000/breezeflow/msf"); err != nil {
		t.Fatalf("expected linux attach custom RuntimeDir allowed, got %v", err)
	}

	// DefaultRuntimeDirFor on windows must return <LOCALAPPDATA>\BreezeFlow\msf without creating directories.
	gotWinDef := ams.DefaultRuntimeDirFor("windows", func(k string) string {
		if k == "LOCALAPPDATA" {
			return `Z:\AppData\Local`
		}
		return ""
	}, 0)
	if !sameWindowsPath(gotWinDef, defDir) {
		t.Fatalf("DefaultRuntimeDirFor(windows) = %q, want %q", gotWinDef, defDir)
	}

	// On Windows host, defaultAttach against an external PID with custom RuntimeDir fails immediately
	// without spawning the injector or waiting for SessionWaitTimeout.
	if runtime.GOOS == "windows" {
		customTmp := t.TempDir()
		cfg := DefaultConfig()
		cfg.Mode = ModeAttach
		cfg.RuntimeDir = customTmp
		cfg.InjectorPath = filepath.Join(customTmp, "nonexistent-injector.exe")
		cfg.LibPath = filepath.Join(customTmp, "bf-msf-bridge-x64.dll")
		cfg.SessionWaitTimeout = 10 * time.Second
		d := New(cfg, nil)
		handoff, herr := ams.BuildHandoffPayload(ams.HandoffBuildOptions{
			PID:        54321,
			RuntimeDir: customTmp,
			Nonce:      "0123456789abcdef01234567",
		})
		if herr != nil {
			t.Fatalf("BuildHandoffPayload: %v", herr)
		}
		defer handoff.Zero()

		start := time.Now()
		_, aerr := d.defaultAttach(context.Background(), cfg, 54321, handoff)
		if !errors.Is(aerr, ErrWindowsAttachCustomRuntimeDir) {
			t.Fatalf("defaultAttach expected ErrWindowsAttachCustomRuntimeDir, got %v", aerr)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("defaultAttach guard must fail fast, took %v", elapsed)
		}
	}
}
