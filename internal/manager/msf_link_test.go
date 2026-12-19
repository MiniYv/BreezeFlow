package manager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"obrt/internal/msf/ams"
	"obrt/internal/msf/driver"
	"obrt/internal/msf/fsm"
	"obrt/internal/msf/state"
	"obrt/internal/obs"
	"obrt/internal/protocol/msf/codec"
	"obrt/internal/protocol/msf/highway"
	"obrt/internal/protocol/msf/pb"
	"obrt/internal/ui"
)

type fakeMSFBridge struct {
	t           *testing.T
	mem         *ams.MemoryNetwork
	srv         *ams.Server
	ctrlLn      net.Listener
	recvLn      net.Listener
	rtDir       string
	session     *ams.SessionRecord
	ssoSeq      atomic.Uint64
	detachCount atomic.Int32
	mu          sync.Mutex
	handlers    map[string]func(f ams.Frame) ([]byte, error)
	calls       map[string]int
}

func newFakeMSFBridge(t *testing.T, pid uint32, uin uint64, ready bool) *fakeMSFBridge {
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

	b := &fakeMSFBridge{
		t:        t,
		mem:      ams.NewMemoryNetwork(),
		rtDir:    rtDir,
		handlers: make(map[string]func(f ams.Frame) ([]byte, error)),
		calls:    make(map[string]int),
		session: &ams.SessionRecord{
			SchemaVersion:    ams.SessionSchemaVersion,
			PID:              pid,
			Gen:              gen,
			Arch:             "x64",
			ProcessStartTime: "123456789",
			CtrlEndpoint:     ctrlEP,
			RecvEndpoint:     recvEP,
			AuthTokenHex:     token,
		},
	}
	if err := ams.WriteSessionAtomic(ams.SessionFilePath(rtDir, pid), b.session); err != nil {
		t.Fatalf("WriteSessionAtomic: %v", err)
	}

	b.startServer(ready, uin)
	t.Cleanup(func() { b.close() })
	return b
}

func (b *fakeMSFBridge) startServer(ready bool, uin uint64) {
	b.t.Helper()
	ctrlLn, err := b.mem.Listen(b.session.CtrlEndpoint)
	if err != nil {
		b.t.Fatalf("Listen ctrl: %v", err)
	}
	recvLn, err := b.mem.Listen(b.session.RecvEndpoint)
	if err != nil {
		_ = ctrlLn.Close()
		b.t.Fatalf("Listen recv: %v", err)
	}
	state := "Ready"
	if !ready {
		state = "WaitingLogin"
	}
	srv, err := ams.NewServer(ams.ServerConfig{
		PID:          b.session.PID,
		GenHex:       b.session.Gen,
		Arch:         "x64",
		AuthTokenHex: b.session.AuthTokenHex,
		MsfKind:      "core",
		State:        state,
		Ready:        ready,
		UIN:          uin,
		OnSendSSO: func(s *ams.Server, f ams.Frame) {
			b.handleSendSSO(s, f)
		},
		OnDetach: func(_ *ams.Server, f ams.Frame) ams.Frame {
			b.detachCount.Add(1)
			return ams.Frame{
				Op:        ams.OpDetachOK,
				Flags:     ams.FlagIsResponse,
				Status:    ams.StatusOK,
				RequestID: f.RequestID,
				Meta:      map[string]any{"status": "ok"},
			}
		},
	})
	if err != nil {
		_ = ctrlLn.Close()
		_ = recvLn.Close()
		b.t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Start(ctrlLn, recvLn); err != nil {
		_ = srv.Close()
		b.t.Fatalf("Server.Start: %v", err)
	}
	b.ctrlLn = ctrlLn
	b.recvLn = recvLn
	b.srv = srv
}

func (b *fakeMSFBridge) close() {
	if b.srv != nil {
		_ = b.srv.Close()
		b.srv = nil
	}
}

func (b *fakeMSFBridge) onSSO(cmd string, fn func(f ams.Frame) ([]byte, error)) {
	b.mu.Lock()
	b.handlers[cmd] = fn
	b.mu.Unlock()
}

func (b *fakeMSFBridge) callCount(cmd string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls[cmd]
}

func (b *fakeMSFBridge) handleSendSSO(s *ams.Server, f ams.Frame) {
	seq := b.ssoSeq.Add(1)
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
	b.mu.Lock()
	b.calls[f.Cmd]++
	h := b.handlers[f.Cmd]
	b.mu.Unlock()

	go func() {
		if h == nil {
			_ = s.SendRecv(ams.Frame{
				Op:        ams.OpSendReply,
				Flags:     ams.FlagIsResponse,
				Status:    ams.ErrCodeNotFound,
				RequestID: f.RequestID,
				Seq:       seq,
				Cmd:       f.Cmd,
				Meta:      map[string]any{"code": "ERR_NOT_FOUND", "message": "unhandled " + f.Cmd},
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

func (b *fakeMSFBridge) hooks() *driver.HostHooks {
	return &driver.HostHooks{
		Dialer: b.mem,
		VerifyAlive: func(_ context.Context, pid uint32, startTime string) (bool, error) {
			return pid == b.session.PID && startTime == b.session.ProcessStartTime, nil
		},
	}
}

func msfTestEncodeOIDBOK(cmd, sub uint32, body []byte) []byte {
	return pb.NewWriter().
		Varint(1, uint64(cmd)).
		Varint(2, uint64(sub)).
		Varint(3, 0).
		BytesField(4, body).
		Bytes()
}

func msfTestBuildGroupMsg(groupID, fromUIN int64, fromUID, nick string, seq, msgTime, msgRand uint64, elems [][]byte) []byte {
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

func msfTestBuildPrivateMsg(fromUIN int64, fromUID string, toUIN int64, toUID, nick string, seq, msgTime, msgRand uint64, elems [][]byte) []byte {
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

func registerStandardMSFHandlers(b *fakeMSFBridge) {
	var sentSeq atomic.Int64
	sentSeq.Store(500)

	b.onSSO(codec.CmdPbSendMsg, func(_ ams.Frame) ([]byte, error) {
		seq := sentSeq.Add(1)
		return pb.NewWriter().Varint(1, 0).Varint(3, 1700000300).Varint(11, uint64(seq)).Bytes(), nil
	})
	b.onSSO(codec.CmdGroupRecallMsg, func(_ ams.Frame) ([]byte, error) {
		return pb.NewWriter().Varint(1, 0).Bytes(), nil
	})
	b.onSSO(codec.CmdC2CRecallMsg, func(_ ams.Frame) ([]byte, error) {
		return pb.NewWriter().Varint(1, 0).Bytes(), nil
	})
	b.onSSO(codec.CmdSendPoke, func(_ ams.Frame) ([]byte, error) {
		return msfTestEncodeOIDBOK(0xed3, 1, nil), nil
	})
	b.onSSO(codec.CmdSendLike, func(f ams.Frame) ([]byte, error) {
		pkg, err := codec.DecodeOIDB(f.Body)
		if err != nil {
			return nil, err
		}
		if pkg.HasUIDFlag {
			return nil, errors.New("0x7e5_104 must omit field 12")
		}
		return msfTestEncodeOIDBOK(0x7e5, 104, nil), nil
	})
	b.onSSO(codec.CmdGetUserInfo, func(_ ams.Frame) ([]byte, error) {
		inner := pb.NewWriter().Message(1, func(u *pb.Writer) {
			u.String(1, "u_alice_msf").Varint(3, 10002).Message(2, func(props *pb.Writer) {
				props.Message(2, func(sp *pb.Writer) { sp.Varint(1, 20002).String(2, "AliceMSF") })
			})
		}).Bytes()
		return msfTestEncodeOIDBOK(0xfe1, 2, inner), nil
	})
	b.onSSO(codec.CmdGetFriendList, func(_ ams.Frame) ([]byte, error) {
		inner := pb.NewWriter().
			Message(101, func(item *pb.Writer) {
				item.String(1, "u_alice_msf").Varint(3, 10002).Message(10001, func(add *pb.Writer) {
					add.Message(2, func(l1 *pb.Writer) {
						l1.Message(2, func(sp *pb.Writer) { sp.Varint(1, 20002).String(2, "AliceMSF") })
					})
				})
			}).Bytes()
		return msfTestEncodeOIDBOK(0xfd4, 1, inner), nil
	})
	b.onSSO(codec.CmdGetGroupList, func(_ ams.Frame) ([]byte, error) {
		inner := pb.NewWriter().Message(2, func(item *pb.Writer) {
			item.Varint(3, 88001).Message(4, func(info *pb.Writer) {
				info.Varint(3, 200).Varint(4, 15).String(5, "MSFGroup")
			})
		}).Bytes()
		return msfTestEncodeOIDBOK(0xfe5, 2, inner), nil
	})
	b.onSSO(codec.CmdGetGroupMembers, func(_ ams.Frame) ([]byte, error) {
		inner := pb.NewWriter().Varint(1, 88001).Message(2, func(item *pb.Writer) {
			item.Message(1, func(id *pb.Writer) {
				id.String(2, "u_alice_msf").Varint(4, 10002)
			}).String(10, "AliceMSF").String(11, "AliceCard").Varint(107, 2)
		}).Bytes()
		return msfTestEncodeOIDBOK(0xfe7, 3, inner), nil
	})
	b.onSSO(codec.CmdGetGroupInfo, func(_ ams.Frame) ([]byte, error) {
		inner := pb.NewWriter().Message(1, func(e *pb.Writer) {
			e.Varint(1, 88001).Varint(2, 0).Message(3, func(info *pb.Writer) {
				info.Varint(22, 20)
			})
		}).Bytes()
		return msfTestEncodeOIDBOK(0x88d, 0, inner), nil
	})
	b.onSSO(codec.CmdGetGroupMsg, func(_ ams.Frame) ([]byte, error) {
		tElem := pb.NewWriter().Message(1, func(tw *pb.Writer) { tw.String(1, "group-hist") }).Bytes()
		m20 := msfTestBuildGroupMsg(88001, 10002, "u_alice_msf", "AliceMSF", 20, 1700000200, 20, [][]byte{tElem})
		return pb.NewWriter().Varint(1, 0).Message(3, func(w *pb.Writer) {
			w.BytesField(6, m20)
		}).Bytes(), nil
	})
	b.onSSO(codec.CmdGetPeerSeq, func(_ ams.Frame) ([]byte, error) {
		return pb.NewWriter().Varint(3, 15).Bytes(), nil
	})
	b.onSSO(codec.CmdGetC2CMsg, func(_ ams.Frame) ([]byte, error) {
		tElem := pb.NewWriter().Message(1, func(tw *pb.Writer) { tw.String(1, "c2c-hist") }).Bytes()
		m15 := msfTestBuildPrivateMsg(10002, "u_alice_msf", 10001, "u_self_msf", "AliceMSF", 15, 1700000215, 15, [][]byte{tElem})
		return pb.NewWriter().Varint(1, 0).BytesField(7, m15).Bytes(), nil
	})
	b.onSSO(codec.CmdSetGroupKick, func(_ ams.Frame) ([]byte, error) { return msfTestEncodeOIDBOK(0x8a0, 1, nil), nil })
	b.onSSO(codec.CmdSetGroupBan, func(_ ams.Frame) ([]byte, error) { return msfTestEncodeOIDBOK(0x1253, 1, nil), nil })
	b.onSSO(codec.CmdSetGroupWholeBan, func(_ ams.Frame) ([]byte, error) { return msfTestEncodeOIDBOK(0x89a, 0, nil), nil })
	b.onSSO(codec.CmdSetGroupName, func(_ ams.Frame) ([]byte, error) { return msfTestEncodeOIDBOK(0x89a, 15, nil), nil })
	b.onSSO(codec.CmdSetGroupCard, func(_ ams.Frame) ([]byte, error) { return msfTestEncodeOIDBOK(0x8fc, 3, nil), nil })
	b.onSSO(codec.CmdSetGroupAdmin, func(_ ams.Frame) ([]byte, error) { return msfTestEncodeOIDBOK(0x1096, 1, nil), nil })
	b.onSSO(codec.CmdSetGroupLeave, func(_ ams.Frame) ([]byte, error) { return msfTestEncodeOIDBOK(0x1097, 1, nil), nil })
	b.onSSO(codec.CmdSetGroupAddRequest, func(_ ams.Frame) ([]byte, error) { return msfTestEncodeOIDBOK(0x10c8, 1, nil), nil })
	b.onSSO(codec.CmdGetCookies, func(_ ams.Frame) ([]byte, error) {
		inner := pb.NewWriter().
			Message(1, func(e *pb.Writer) { e.String(1, "qun.qq.com").String(2, "@pskey_qun") }).
			Message(1, func(e *pb.Writer) { e.String(1, "qzone.qq.com").String(2, "@pskey_qz").String(3, "pt4_tok") }).
			String(2, "@skey_msf").Bytes()
		return msfTestEncodeOIDBOK(0x102a, 0, inner), nil
	})
	b.onSSO(highway.CmdGetRkey, func(_ ams.Frame) ([]byte, error) {
		inner := pb.NewWriter().Message(4, func(r *pb.Writer) {
			r.Message(1, func(item *pb.Writer) {
				item.String(1, "rk_priv_1").Varint(2, 3600).Varint(5, 10)
			})
			r.Message(1, func(item *pb.Writer) {
				item.String(1, "rk_grp_2").Varint(2, 3600).Varint(5, 20)
			})
		}).Bytes()
		return msfTestEncodeOIDBOK(0x9067, 202, inner), nil
	})
}

func runActionOK(t *testing.T, m *Manager, instID, action string, params map[string]any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"action": action, "params": params})
	if err != nil {
		t.Fatalf("marshal %s: %v", action, err)
	}
	resp, err := m.Action(instID, raw)
	if err != nil {
		t.Fatalf("action %s error: %v", action, err)
	}
	encoded, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal resp %s: %v", action, err)
	}
	var out map[string]any
	if err := json.Unmarshal(encoded, &out); err != nil {
		t.Fatalf("unmarshal resp %s: %v", action, err)
	}
	if out["status"] != "ok" {
		t.Fatalf("action %s failed: %+v", action, out)
	}
	return out
}

func TestMSFManagerEndToEndLifecycleAndActions(t *testing.T) {
	const (
		pid uint32 = 42420
		uin uint64 = 10001
	)
	bridge := newFakeMSFBridge(t, pid, uin, true)
	registerStandardMSFHandlers(bridge)

	root := testRoot(t)
	cfgPath := filepath.Join(root, "obrt.json")
	initialCfg := map[string]any{
		"webui": map[string]any{"port": 9420},
		"instances": []any{map[string]any{
			"id":       "msf-main",
			"enabled":  true,
			"identity": map[string]any{"uin": 0, "nickname": ""},
			"source":   map[string]any{"kind": "msf", "autoInject": true},
			"onebot":   map[string]any{"http": map[string]any{"enabled": false}, "ws": map[string]any{"enabled": false}},
		}},
	}
	initBytes, _ := json.Marshal(initialCfg)
	if err := os.WriteFile(cfgPath, initBytes, 0o600); err != nil {
		t.Fatalf("write obrt.json: %v", err)
	}

	m, ctx := newManager(t)
	m.SetConfigPath(cfgPath)

	httpPort, wsPort := freePort(t), freePort(t)
	cfg := Config{
		ID:       "msf-main",
		Enabled:  true,
		Nickname: "MSFBot",
		Source: SourceConfig{
			Kind:       "msf",
			AutoInject: true,
			InjectMode: "auto",
			MSF: &MSFSourceConfig{
				RuntimeDir:          bridge.rtDir,
				AllowUnverified:     true,
				ReconnectTimeoutMs:  2000,
				HeartbeatMs:         15000,
				StableOnlineResetMs: 500,
				Hooks:               bridge.hooks(),
			},
		},
		HTTP:          HTTPConfig{Enabled: true, Host: "127.0.0.1", Port: httpPort, Path: "/", MaxBody: 1 << 20},
		WS:            WSConfig{Enabled: true, Host: "127.0.0.1", Port: wsPort, Path: "/", Role: "Universal"},
		MessageFormat: "array",
		StorePath:     filepath.Join(root, "msf-main.db"),
		DataDir:       root,
		ConfigPath:    cfgPath,
		AppVersion:    "test",
	}

	if errs := m.Load(ctx, []Config{cfg}); len(errs) > 0 {
		t.Fatalf("manager.Load msf: %v", errs)
	}

	waitFor(t, "msf instance online and good", func() bool {
		views := m.Instances()
		return len(views) == 1 && views[0].Online && views[0].Good && views[0].UIN == int64(uin)
	})

	views := m.Instances()
	if views[0].Source != "msf:Ready" {
		t.Fatalf("view.Source=%q, want msf:Ready", views[0].Source)
	}
	if !m.hooked(pid) {
		t.Fatalf("expected Manager.hooked(%d) == true", pid)
	}

	inst, err := m.lookup("msf-main")
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if inst.msflnk == nil || !inst.msflnk.Healthy() {
		t.Fatal("expected msfLink to be initialized and healthy")
	}
	if gotPID := inst.msflnk.HookedPID(); gotPID != pid {
		t.Fatalf("HookedPID=%d, want %d", gotPID, pid)
	}
	if desc := inst.msflnk.Describe(); !strings.Contains(desc, "phase=Ready") {
		t.Fatalf("unexpected Describe=%q", desc)
	}

	// Verify identity persisted back to obrt.json.
	waitFor(t, "identity persisted", func() bool {
		raw, rerr := os.ReadFile(cfgPath)
		if rerr != nil {
			return false
		}
		var doc map[string]any
		if json.Unmarshal(raw, &doc) != nil {
			return false
		}
		arr, _ := doc["instances"].([]any)
		if len(arr) == 0 {
			return false
		}
		ident, _ := arr[0].(map[string]any)["identity"].(map[string]any)
		gotUIN, _ := ident["uin"].(float64)
		return int64(gotUIN) == int64(uin)
	})

	// Subscribe over WebSocket and verify inbound MSF push arrives as a OneBot message event.
	wsConn := dialWS(t, wsPort)
	defer wsConn.Close()
	_ = readJSON(t, wsConn) // lifecycle connect

	textElem := pb.NewWriter().Message(1, func(tw *pb.Writer) { tw.String(1, "hello-from-msf") }).Bytes()
	inMsg := msfTestBuildGroupMsg(88001, 10002, "u_alice_msf", "AliceMSF", 77, 1700000777, 777, [][]byte{textElem})
	pushBody := pb.NewWriter().BytesField(1, inMsg).Bytes()
	if err := bridge.srv.SendRecv(ams.Frame{
		Op:   ams.OpRecvPacket,
		Cmd:  codec.CmdPushMsg,
		Body: pushBody,
	}); err != nil {
		t.Fatalf("SendRecv push: %v", err)
	}
	evMsg := readMessageEvent(t, wsConn)
	if evMsg["message_type"] != "group" || int64(evMsg["group_id"].(float64)) != 88001 {
		t.Fatalf("unexpected WS group event: %+v", evMsg)
	}
	if evMsg["raw_message"] != "hello-from-msf" {
		t.Fatalf("raw_message=%v, want hello-from-msf", evMsg["raw_message"])
	}
	if inMsgID, ok := evMsg["message_id"].(float64); ok && inMsgID != 0 {
		if seq, found := inst.msflnk.ReplyTarget(int32(inMsgID)); !found || seq != 77 {
			t.Fatalf("ReplyTarget(inbound=%d)=(%d,%v), want (77,true)", int32(inMsgID), seq, found)
		}
	}

	// Execute OneBot actions across all Host capabilities + optional Credentials & CleanCache.
	loginResp := runActionOK(t, m, "msf-main", "get_login_info", map[string]any{})
	if int64(loginResp["data"].(map[string]any)["user_id"].(float64)) != int64(uin) {
		t.Fatalf("get_login_info=%+v", loginResp)
	}

	sendResp := runActionOK(t, m, "msf-main", "send_group_msg", map[string]any{
		"group_id": 88001,
		"message":  "ping from msf",
	})
	sentID := int32(sendResp["data"].(map[string]any)["message_id"].(float64))
	if sentID <= 0 {
		t.Fatalf("expected positive message_id, got %d", sentID)
	}
	if seq, ok := inst.msflnk.ReplyTarget(sentID); !ok || seq <= 500 {
		t.Fatalf("ReplyTarget(sent=%d)=(%d,%v), want seq>500", sentID, seq, ok)
	}

	_ = runActionOK(t, m, "msf-main", "send_private_msg", map[string]any{
		"user_id": 10002,
		"message": "private ping",
	})
	_ = runActionOK(t, m, "msf-main", "delete_msg", map[string]any{"message_id": sentID})
	_ = runActionOK(t, m, "msf-main", "send_poke", map[string]any{"group_id": 88001, "user_id": 10002})
	_ = runActionOK(t, m, "msf-main", "send_poke", map[string]any{"user_id": 10002})

	likeResp := runActionOK(t, m, "msf-main", "send_like", map[string]any{"user_id": 10002, "times": 5})
	if int(likeResp["data"].(map[string]any)["succ_count"].(float64)) != 5 {
		t.Fatalf("send_like=%+v", likeResp)
	}

	strangerResp := runActionOK(t, m, "msf-main", "get_stranger_info", map[string]any{"user_id": 10002})
	if strangerResp["data"].(map[string]any)["nickname"] != "AliceMSF" {
		t.Fatalf("get_stranger_info=%+v", strangerResp)
	}

	friendsResp := runActionOK(t, m, "msf-main", "get_friend_list", map[string]any{})
	if len(friendsResp["data"].([]any)) != 1 {
		t.Fatalf("get_friend_list=%+v", friendsResp)
	}

	groupsResp := runActionOK(t, m, "msf-main", "get_group_list", map[string]any{"no_cache": true})
	if len(groupsResp["data"].([]any)) != 1 {
		t.Fatalf("get_group_list=%+v", groupsResp)
	}

	membersResp := runActionOK(t, m, "msf-main", "get_group_member_list", map[string]any{"group_id": 88001})
	if len(membersResp["data"].([]any)) != 1 {
		t.Fatalf("get_group_member_list=%+v", membersResp)
	}

	memberResp := runActionOK(t, m, "msf-main", "get_group_member_info", map[string]any{"group_id": 88001, "user_id": 10002})
	if memberResp["data"].(map[string]any)["card"] != "AliceCard" {
		t.Fatalf("get_group_member_info=%+v", memberResp)
	}

	_ = runActionOK(t, m, "msf-main", "set_group_kick", map[string]any{"group_id": 88001, "user_id": 10002, "reject_add_request": false})
	_ = runActionOK(t, m, "msf-main", "set_group_ban", map[string]any{"group_id": 88001, "user_id": 10002, "duration": 60})
	_ = runActionOK(t, m, "msf-main", "set_group_whole_ban", map[string]any{"group_id": 88001, "enable": true})
	_ = runActionOK(t, m, "msf-main", "set_group_name", map[string]any{"group_id": 88001, "group_name": "RenamedMSF"})
	_ = runActionOK(t, m, "msf-main", "set_group_card", map[string]any{"group_id": 88001, "user_id": 10002, "card": "NewCard"})
	_ = runActionOK(t, m, "msf-main", "set_group_admin", map[string]any{"group_id": 88001, "user_id": 10002, "enable": true})
	_ = runActionOK(t, m, "msf-main", "set_group_leave", map[string]any{"group_id": 88001, "is_dismiss": false})
	_ = runActionOK(t, m, "msf-main", "set_group_add_request", map[string]any{
		"flag":    "msf:group:add:88001:9001:1",
		"approve": true,
		"reason":  "",
	})

	histGrp := runActionOK(t, m, "msf-main", "get_group_msg_history", map[string]any{"group_id": 88001, "count": 5})
	if len(histGrp["data"].(map[string]any)["messages"].([]any)) != 1 {
		t.Fatalf("get_group_msg_history=%+v", histGrp)
	}
	histPriv := runActionOK(t, m, "msf-main", "get_private_msg_history", map[string]any{"user_id": 10002, "count": 5})
	if len(histPriv["data"].(map[string]any)["messages"].([]any)) != 1 {
		t.Fatalf("get_private_msg_history=%+v", histPriv)
	}

	credResp := runActionOK(t, m, "msf-main", "get_credentials", map[string]any{"domain": "qun.qq.com"})
	credData := credResp["data"].(map[string]any)
	if !strings.Contains(credData["cookies"].(string), "p_skey=@pskey_qun") {
		t.Fatalf("get_credentials cookies=%q", credData["cookies"])
	}
	csrfResp := runActionOK(t, m, "msf-main", "get_csrf_token", map[string]any{"domain": "qun.qq.com"})
	if int64(csrfResp["data"].(map[string]any)["token"].(float64)) != int64(codec.ComputeBkn("@pskey_qun")) {
		t.Fatalf("get_csrf_token=%+v", csrfResp)
	}
	defaultCred := runActionOK(t, m, "msf-main", "get_cookies", map[string]any{})
	if !strings.Contains(defaultCred["data"].(map[string]any)["cookies"].(string), "pt4_token=pt4_tok") {
		t.Fatalf("get_cookies default=%+v", defaultCred)
	}

	// Verify MediaInfo resolves MSF NTV2 MediaTokenStore entries and appends rkey.
	inst.msflnk.Driver().MediaTokens().Remember(state.MediaTokenEntry{
		FileKey:  "ntv2-img-1",
		FileID:   "ntv2-img-1",
		URL:      "https://multimedia.nt.qq.com.cn/download?appid=1407&fileid=abc",
		FileName: "pic.png",
		FileSize: 1234,
		ChatType: state.ChatTypeGroup,
		PeerID:   88001,
		Kind:     "image",
	})
	imgResp := runActionOK(t, m, "msf-main", "get_image", map[string]any{"file": "ntv2-img-1"})
	imgURL := imgResp["data"].(map[string]any)["url"].(string)
	if !strings.Contains(imgURL, "rkey=rk_grp_2") {
		t.Fatalf("expected signed NTV2 rkey URL, got %q", imgURL)
	}

	_ = runActionOK(t, m, "msf-main", "clean_cache", map[string]any{})

	// Graceful stop should send DETACH (default DetachOnStop=true) and reach PhaseStopped.
	stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	m.StopAll(stopCtx)

	if st := inst.msflnk.Status(); st.Phase != fsm.PhaseStopped {
		t.Fatalf("after StopAll phase=%s, want Stopped", st.Phase)
	}
	if inst.msflnk.Healthy() {
		t.Fatal("msfLink should be unhealthy after StopAll")
	}
	if inst.msflnk.HookedPID() != 0 {
		t.Fatalf("HookedPID=%d after StopAll, want 0", inst.msflnk.HookedPID())
	}
	if bridge.detachCount.Load() < 1 {
		t.Fatalf("expected DETACH to be sent on graceful stop, got count=%d", bridge.detachCount.Load())
	}
}

func TestMSFDormantInjectDetachAndReattach(t *testing.T) {
	const (
		pid uint32 = 43430
		uin uint64 = 10002
	)
	bridge := newFakeMSFBridge(t, pid, uin, true)
	detachFalse := false

	root := testRoot(t)
	m, ctx := newManager(t)
	cfg := Config{
		ID:      "msf-manual",
		Enabled: true,
		Source: SourceConfig{
			Kind:       "msf",
			AutoInject: false,
			InjectMode: "auto",
			MSF: &MSFSourceConfig{
				RuntimeDir:      bridge.rtDir,
				AllowUnverified: true,
				DetachOnStop:    &detachFalse,
				Hooks:           bridge.hooks(),
			},
		},
		HTTP:          HTTPConfig{Enabled: true, Host: "127.0.0.1", Port: freePort(t), Path: "/", MaxBody: 1 << 20},
		StorePath:     filepath.Join(root, "msf-manual.db"),
		DataDir:       root,
		MessageFormat: "array",
		AppVersion:    "test",
	}
	if errs := m.Load(ctx, []Config{cfg}); len(errs) > 0 {
		t.Fatalf("load dormant msf: %v", errs)
	}

	inst, err := m.lookup("msf-manual")
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if !inst.running {
		t.Fatal("dormant control plane should be running")
	}
	if inst.msflnk.HookedPID() != 0 || inst.msflnk.Status().Phase != fsm.PhaseIdle {
		t.Fatalf("dormant msf touched driver prematurely: pid=%d phase=%s", inst.msflnk.HookedPID(), inst.msflnk.Status().Phase)
	}

	// Panel Inject attaches without restarting the control plane.
	res, err := m.Inject(ui.InjectRequest{})
	if err != nil {
		t.Fatalf("Inject: %v", err)
	}
	if res.PID != pid || res.Instance != "msf-manual" {
		t.Fatalf("Inject result=%+v, want pid=%d", res, pid)
	}
	waitFor(t, "msf online after inject", func() bool {
		return m.Instances()[0].Online
	})

	// Panel Detach stops MSF link only, leaving control plane alive.
	if err := m.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	if !inst.running {
		t.Fatal("Detach must not stop control plane")
	}
	if inst.msflnk.HookedPID() != 0 {
		t.Fatalf("HookedPID=%d after Detach, want 0", inst.msflnk.HookedPID())
	}
	if m.Instances()[0].Online {
		t.Fatal("expected offline after Detach")
	}
	if bridge.detachCount.Load() != 0 {
		t.Fatalf("zero-drop DetachOnStop=false should not send DETACH, got %d", bridge.detachCount.Load())
	}

	// Re-inject after PhaseStopped transparently creates a fresh driver and reconnects.
	res2, err := m.Inject(ui.InjectRequest{})
	if err != nil {
		t.Fatalf("second Inject: %v", err)
	}
	if res2.PID != pid {
		t.Fatalf("second Inject pid=%d, want %d", res2.PID, pid)
	}
	waitFor(t, "msf online after re-inject", func() bool {
		return m.Instances()[0].Online
	})
}

func TestMSFZeroDropRestartInstance(t *testing.T) {
	const (
		pid uint32 = 44440
		uin uint64 = 10003
	)
	bridge := newFakeMSFBridge(t, pid, uin, true)
	detachFalse := false

	root := testRoot(t)
	m, ctx := newManager(t)
	cfg := Config{
		ID:      "msf-zd",
		Enabled: true,
		Source: SourceConfig{
			Kind:       "msf",
			AutoInject: true,
			MSF: &MSFSourceConfig{
				RuntimeDir:      bridge.rtDir,
				AllowUnverified: true,
				DetachOnStop:    &detachFalse,
				Hooks:           bridge.hooks(),
			},
		},
		HTTP:          HTTPConfig{Enabled: true, Host: "127.0.0.1", Port: freePort(t), Path: "/", MaxBody: 1 << 20},
		StorePath:     filepath.Join(root, "msf-zd.db"),
		DataDir:       root,
		MessageFormat: "array",
		AppVersion:    "test",
	}
	if errs := m.Load(ctx, []Config{cfg}); len(errs) > 0 {
		t.Fatalf("load: %v", errs)
	}
	waitFor(t, "initial online", func() bool { return m.Instances()[0].Online })

	if err := m.RestartInstance("msf-zd"); err != nil {
		t.Fatalf("RestartInstance: %v", err)
	}
	waitFor(t, "reconnected after restart", func() bool {
		views := m.Instances()
		return len(views) == 1 && views[0].Online && views[0].UIN == int64(uin)
	})
	if bridge.detachCount.Load() != 0 {
		t.Fatalf("expected 0 DETACH in zero-drop restart, got %d", bridge.detachCount.Load())
	}
}

func TestMSFPersistAndBindAccount(t *testing.T) {
	root := testRoot(t)
	cfgPath := filepath.Join(root, "obrt.json")
	initial := map[string]any{
		"webui": map[string]any{"port": 9420},
		"instances": []any{
			map[string]any{
				"id":       "tcp-legacy",
				"enabled":  false,
				"source":   map[string]any{"kind": "tcp", "addr": "127.0.0.1:6700"},
				"identity": map[string]any{"uin": 0},
				"onebot":   map[string]any{"http": map[string]any{"enabled": false}, "ws": map[string]any{"enabled": false}},
			},
		},
	}
	raw, _ := json.Marshal(initial)
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	hot := false
	detach := false
	msfCfg := Config{
		ID:      "msf-persisted",
		Enabled: false,
		Source: SourceConfig{
			Kind:       "msf",
			InjectMode: "attach",
			MSF: &MSFSourceConfig{
				CompatPath:          "compat/qq.json",
				RuntimeDir:          "/tmp/msf-rt",
				PipePrefix:          "bf-msf",
				QQVersion:           "9.9.17",
				AllowUnverified:     true,
				HotAttach:           &hot,
				DetachOnStop:        &detach,
				ReconnectTimeoutMs:  8000,
				HeartbeatMs:         12000,
				StableOnlineResetMs: 60000,
				Hooks:               &driver.HostHooks{},
			},
		},
		MessageFormat: "array",
		StorePath:     filepath.Join(root, "msf-p.db"),
	}
	if err := persistInstanceConfig(cfgPath, msfCfg, false); err != nil {
		t.Fatalf("persistInstanceConfig msf: %v", err)
	}

	savedBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(savedBytes), "Hooks") {
		t.Fatalf("internal Hooks leaked into persisted config:\n%s", string(savedBytes))
	}
	var saved map[string]any
	if err := json.Unmarshal(savedBytes, &saved); err != nil {
		t.Fatal(err)
	}
	instances := saved["instances"].([]any)
	if len(instances) != 2 {
		t.Fatalf("want 2 instances, got %d", len(instances))
	}
	// Legacy tcp instance must not be polluted with "msf" key.
	tcpSrc := instances[0].(map[string]any)["source"].(map[string]any)
	if _, polluted := tcpSrc["msf"]; polluted {
		t.Fatalf("legacy tcp source polluted with msf key: %+v", tcpSrc)
	}
	msfSrc := instances[1].(map[string]any)["source"].(map[string]any)
	msfBlock, ok := msfSrc["msf"].(map[string]any)
	if !ok {
		t.Fatalf("missing source.msf block: %+v", msfSrc)
	}
	if msfBlock["compatPath"] != "compat/qq.json" || msfBlock["hotAttach"] != false || msfBlock["detachOnStop"] != false {
		t.Fatalf("unexpected persisted source.msf: %+v", msfBlock)
	}

	// Pre-load BindAccount should bind the msf instance in obrt.json.
	m := New(obs.New(obs.Warn, 32, nil), root, "test")
	m.SetConfigPath(cfgPath)
	if err := m.BindAccount(20002); err != nil {
		t.Fatalf("BindAccount pre-load msf: %v", err)
	}
	savedBytes, _ = os.ReadFile(cfgPath)
	_ = json.Unmarshal(savedBytes, &saved)
	instances = saved["instances"].([]any)
	msfIdent := instances[1].(map[string]any)["identity"].(map[string]any)
	if int64(msfIdent["uin"].(float64)) != 20002 {
		t.Fatalf("BindAccount did not update msf uin: %+v", msfIdent)
	}
	tcpIdent := instances[0].(map[string]any)["identity"].(map[string]any)
	if int64(tcpIdent["uin"].(float64)) != 0 {
		t.Fatalf("BindAccount must not touch tcp uin: %+v", tcpIdent)
	}
}

func TestMSFInboundMessageIDConsistencyWithOneBotActions(t *testing.T) {
	const (
		pid uint32 = 45450
		uin uint64 = 10001
	)
	bridge := newFakeMSFBridge(t, pid, uin, true)
	registerStandardMSFHandlers(bridge)

	var (
		mu             sync.Mutex
		recalledSeqs   []uint32
		outboundReplies []uint64
	)
	bridge.onSSO(codec.CmdGroupRecallMsg, func(f ams.Frame) ([]byte, error) {
		m, err := pb.Decode(f.Body)
		if err != nil {
			return nil, err
		}
		if info, _ := m.Message(3); info != nil {
			if seq, _ := info.Uint32(1); seq > 0 {
				mu.Lock()
				recalledSeqs = append(recalledSeqs, seq)
				mu.Unlock()
			}
		}
		return pb.NewWriter().Varint(1, 0).Bytes(), nil
	})
	var nextSeq atomic.Int64
	nextSeq.Store(600)
	bridge.onSSO(codec.CmdPbSendMsg, func(f ams.Frame) ([]byte, error) {
		m, err := pb.Decode(f.Body)
		if err == nil {
			if mb, _ := m.Message(3); mb != nil {
				if rt, _ := mb.Message(1); rt != nil {
					for _, rawEl := range rt.RepeatedBytes(2) {
						if el, derr := pb.Decode(rawEl); derr == nil {
							if src, _ := el.Message(45); src != nil {
								if seqs, _ := src.RepeatedUint64(1); len(seqs) > 0 {
									mu.Lock()
									outboundReplies = append(outboundReplies, seqs[0])
									mu.Unlock()
								}
							}
						}
					}
				}
			}
		}
		seq := nextSeq.Add(1)
		return pb.NewWriter().Varint(1, 0).Varint(3, 1700000600).Varint(11, uint64(seq)).Bytes(), nil
	})

	root := testRoot(t)
	m, ctx := newManager(t)
	wsPort := freePort(t)
	cfg := Config{
		ID:      "msf-msgid",
		Enabled: true,
		Source: SourceConfig{
			Kind:       "msf",
			AutoInject: true,
			MSF: &MSFSourceConfig{
				RuntimeDir:      bridge.rtDir,
				AllowUnverified: true,
				Hooks:           bridge.hooks(),
			},
		},
		HTTP:          HTTPConfig{Enabled: true, Host: "127.0.0.1", Port: freePort(t), Path: "/", MaxBody: 1 << 20},
		WS:            WSConfig{Enabled: true, Host: "127.0.0.1", Port: wsPort, Path: "/", Role: "Universal"},
		MessageFormat: "array",
		StorePath:     filepath.Join(root, "msf-msgid.db"),
		DataDir:       root,
		AppVersion:    "test",
	}
	if errs := m.Load(ctx, []Config{cfg}); len(errs) > 0 {
		t.Fatalf("Load: %v", errs)
	}
	waitFor(t, "msf-msgid online", func() bool {
		views := m.Instances()
		return len(views) == 1 && views[0].Online && views[0].Good
	})

	wsConn := dialWS(t, wsPort)
	defer wsConn.Close()
	_ = readJSON(t, wsConn) // lifecycle connect

	// 1. Push inbound group message A (seq=77).
	textA := pb.NewWriter().Message(1, func(tw *pb.Writer) { tw.String(1, "inbound-origin-A") }).Bytes()
	msgA := msfTestBuildGroupMsg(88001, 10002, "u_alice_msf", "AliceMSF", 77, 1700000777, 7701, [][]byte{textA})
	if err := bridge.srv.SendRecv(ams.Frame{
		Op:   ams.OpRecvPacket,
		Cmd:  codec.CmdPushMsg,
		Body: pb.NewWriter().BytesField(1, msgA).Bytes(),
	}); err != nil {
		t.Fatalf("push msgA: %v", err)
	}
	evA := readMessageEvent(t, wsConn)
	inID := int32(evA["message_id"].(float64))
	if inID == 0 {
		t.Fatalf("expected non-zero inbound message_id, got %+v", evA)
	}

	// 2. get_msg using inbound event's message_id must return original message A body.
	gotA := runActionOK(t, m, "msf-msgid", "get_msg", map[string]any{"message_id": inID})
	if gotA["data"].(map[string]any)["raw_message"] != "inbound-origin-A" {
		t.Fatalf("get_msg(%d) mismatch: %+v", inID, gotA)
	}

	// 3. Bot replies to inbound message A using inbound event's message_id -> PbSendMsg must carry SrcMsg seq=77.
	sendReplyResp := runActionOK(t, m, "msf-msgid", "send_group_msg", map[string]any{
		"group_id": 88001,
		"message": []any{
			map[string]any{"type": "reply", "data": map[string]any{"id": fmt.Sprintf("%d", inID)}},
			map[string]any{"type": "text", "data": map[string]any{"text": "bot-reply-to-A"}},
		},
	})
	sentID := int32(sendReplyResp["data"].(map[string]any)["message_id"].(float64))
	if sentID <= 0 {
		t.Fatalf("expected positive sent message_id, got %d", sentID)
	}
	mu.Lock()
	gotReplySeqs := append([]uint64(nil), outboundReplies...)
	mu.Unlock()
	if len(gotReplySeqs) != 1 || gotReplySeqs[0] != 77 {
		t.Fatalf("expected outbound PbSendMsg SrcMsg seq=77, got %v", gotReplySeqs)
	}

	// 4. Inbound message B (seq=78) quoting inbound message A (ReplySeq=77):
	//    reply segment id in OneBot event MUST equal inID (ev.MessageID()), NOT MessageStore sequential ID 1.
	srcElemA := pb.NewWriter().Message(45, func(sm *pb.Writer) {
		sm.Varint(1, 77).Varint(2, 10002).Varint(3, 1700000777)
	}).Bytes()
	textB := pb.NewWriter().Message(1, func(tw *pb.Writer) { tw.String(1, "user-reply-to-A") }).Bytes()
	msgB := msfTestBuildGroupMsg(88001, 10003, "u_bob_msf", "BobMSF", 78, 1700000778, 7702, [][]byte{srcElemA, textB})
	if err := bridge.srv.SendRecv(ams.Frame{
		Op:   ams.OpRecvPacket,
		Cmd:  codec.CmdPushMsg,
		Body: pb.NewWriter().BytesField(1, msgB).Bytes(),
	}); err != nil {
		t.Fatalf("push msgB: %v", err)
	}
	evB := readMessageEvent(t, wsConn)
	segsB := evB["message"].([]any)
	replySegB := segsB[0].(map[string]any)
	if replySegB["type"] != "reply" {
		t.Fatalf("expected first segment of msgB to be reply, got %+v", segsB)
	}
	replyIDB := replySegB["data"].(map[string]any)["id"].(string)
	if replyIDB != fmt.Sprintf("%d", inID) {
		t.Fatalf("inbound reply segment id=%q, want %d (OneBot ev.MessageID of msgA)", replyIDB, inID)
	}

	// 5. Inbound message C (seq=79) quoting Bot's sent message (seq=601):
	//    reply segment id MUST match sentID so get_msg(replyIDC) hits the sent message record.
	srcElemBot := pb.NewWriter().Message(45, func(sm *pb.Writer) {
		sm.Varint(1, 601).Varint(2, uin).Varint(3, 1700000600)
	}).Bytes()
	textC := pb.NewWriter().Message(1, func(tw *pb.Writer) { tw.String(1, "user-reply-to-bot") }).Bytes()
	msgC := msfTestBuildGroupMsg(88001, 10002, "u_alice_msf", "AliceMSF", 79, 1700000779, 7703, [][]byte{srcElemBot, textC})
	if err := bridge.srv.SendRecv(ams.Frame{
		Op:   ams.OpRecvPacket,
		Cmd:  codec.CmdPushMsg,
		Body: pb.NewWriter().BytesField(1, msgC).Bytes(),
	}); err != nil {
		t.Fatalf("push msgC: %v", err)
	}
	evC := readMessageEvent(t, wsConn)
	segsC := evC["message"].([]any)
	replyIDC := segsC[0].(map[string]any)["data"].(map[string]any)["id"].(string)
	if replyIDC != fmt.Sprintf("%d", sentID) {
		t.Fatalf("inbound reply to bot message id=%q, want sentID=%d", replyIDC, sentID)
	}
	gotSent := runActionOK(t, m, "msf-msgid", "get_msg", map[string]any{"message_id": sentID})
	if gotSent["data"].(map[string]any)["raw_message"] != "bot-reply-to-A" {
		t.Fatalf("get_msg(sentID=%d) mismatch: %+v", sentID, gotSent)
	}

	// 6. delete_msg using inbound event's message_id must recall group seq=77.
	_ = runActionOK(t, m, "msf-msgid", "delete_msg", map[string]any{"message_id": inID})
	mu.Lock()
	gotRecalls := append([]uint32(nil), recalledSeqs...)
	mu.Unlock()
	if len(gotRecalls) != 1 || gotRecalls[0] != 77 {
		t.Fatalf("expected delete_msg(%d) to recall seq=77, got %v", inID, gotRecalls)
	}
}
