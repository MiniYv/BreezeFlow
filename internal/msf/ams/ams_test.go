package ams

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type mulberry32 struct {
	state uint32
}

func newMulberry32(seed uint32) *mulberry32 {
	return &mulberry32{state: seed}
}

func (m *mulberry32) nextUint32() uint32 {
	m.state += 0x6d2b79f5
	t := m.state
	t = (t ^ (t >> 15)) * (t | 1)
	t ^= t + (t^(t>>7))*(t|61)
	return t ^ (t >> 14)
}

func (m *mulberry32) nextIntn(n int) int {
	return int(m.nextUint32() % uint32(n))
}

func TestFrameHeaderExact48BAnd200FrameRandomStream(t *testing.T) {
	if HeaderBytes != 48 {
		t.Fatalf("HeaderBytes = %d, want 48", HeaderBytes)
	}
	sample, err := EncodeFrame(Frame{
		Op:        OpSendSSO,
		Flags:     FlagIsResponse | FlagNoReply, // 0x05
		Status:    ErrCodeNotReady,              // -1012
		RequestID: 0x0102030405060708,
		Seq:       0x1122334455667788,
		Cmd:       "MessageSvc.PbSendMsg",
		Meta:      map[string]any{"timeout_ms": float64(5000)},
		Body:      []byte{0xde, 0xad, 0xbe, 0xef},
	})
	if err != nil {
		t.Fatalf("EncodeFrame failed: %v", err)
	}
	if string(sample[0:4]) != "AMS1" {
		t.Fatalf("magic = %q, want AMS1", string(sample[0:4]))
	}
	if got := binary.LittleEndian.Uint16(sample[4:6]); got != 1 {
		t.Fatalf("version = %d, want 1", got)
	}
	if got := binary.LittleEndian.Uint16(sample[6:8]); got != OpSendSSO {
		t.Fatalf("op = 0x%x, want 0x%x", got, OpSendSSO)
	}
	if got := binary.LittleEndian.Uint32(sample[8:12]); got != 0x05 {
		t.Fatalf("flags = 0x%x, want 0x05", got)
	}
	if got := int32(binary.LittleEndian.Uint32(sample[12:16])); got != -1012 {
		t.Fatalf("status = %d, want -1012", got)
	}
	if got := binary.LittleEndian.Uint64(sample[16:24]); got != 0x0102030405060708 {
		t.Fatalf("request_id = 0x%x", got)
	}
	if got := binary.LittleEndian.Uint64(sample[24:32]); got != 0x1122334455667788 {
		t.Fatalf("seq = 0x%x", got)
	}
	if got := binary.LittleEndian.Uint32(sample[32:36]); got != 20 {
		t.Fatalf("cmd_len = %d, want 20", got)
	}
	if got := binary.LittleEndian.Uint32(sample[40:44]); got != 4 {
		t.Fatalf("body_len = %d, want 4", got)
	}
	if got := binary.LittleEndian.Uint32(sample[44:48]); got != 0 {
		t.Fatalf("reserved = %d, want 0", got)
	}

	// 200 帧随机切分粘包流往返
	rng := newMulberry32(20261216)
	dec := NewFrameDecoder(RoleClient)
	dec.SetAuthenticated(true)

	expected := make([]Frame, 0, 200)
	var stream bytes.Buffer
	for i := 0; i < 200; i++ {
		cmd := ""
		if rng.nextIntn(10) >= 3 {
			cmd = fmt.Sprintf("Cmd.Test_%d", i)
		}
		meta := map[string]any{}
		if rng.nextIntn(10) >= 2 {
			meta["idx"] = float64(i)
			meta["ok"] = rng.nextIntn(2) == 1
		}
		bodyLen := rng.nextIntn(512)
		body := make([]byte, bodyLen)
		for j := 0; j < bodyLen; j++ {
			body[j] = byte(rng.nextIntn(256))
		}
		item := Frame{
			Op:        OpRecvPacket,
			Flags:     uint32(rng.nextIntn(16)),
			Status:    int32(i%3) - 1,
			RequestID: uint64(i + 1),
			Seq:       uint64(i * 3),
			Cmd:       cmd,
			Meta:      meta,
			Body:      body,
		}
		raw, err := EncodeFrame(item)
		if err != nil {
			t.Fatalf("encode frame %d: %v", i, err)
		}
		expected = append(expected, item)
		stream.Write(raw)
	}

	rawStream := stream.Bytes()
	got := make([]Frame, 0, 200)
	for off := 0; off < len(rawStream); {
		step := 1 + rng.nextIntn(64)
		end := off + step
		if end > len(rawStream) {
			end = len(rawStream)
		}
		chunkFrames, err := dec.Push(rawStream[off:end])
		if err != nil {
			t.Fatalf("Push at offset %d failed: %v", off, err)
		}
		got = append(got, chunkFrames...)
		off = end
	}

	if len(got) != len(expected) {
		t.Fatalf("decoded %d frames, want %d", len(got), len(expected))
	}
	if dec.Buffered() != 0 {
		t.Fatalf("decoder still has %d buffered bytes", dec.Buffered())
	}
	for i := range expected {
		if got[i].Op != expected[i].Op || got[i].Flags != expected[i].Flags ||
			got[i].Status != expected[i].Status || got[i].RequestID != expected[i].RequestID ||
			got[i].Seq != expected[i].Seq || got[i].Cmd != expected[i].Cmd {
			t.Fatalf("frame %d header mismatch: got=%+v want=%+v", i, got[i], expected[i])
		}
		if !bytes.Equal(got[i].Body, expected[i].Body) {
			t.Fatalf("frame %d body mismatch", i)
		}
		if len(got[i].Meta) != len(expected[i].Meta) {
			t.Fatalf("frame %d meta len mismatch: got=%v want=%v", i, got[i].Meta, expected[i].Meta)
		}
		for k, v := range expected[i].Meta {
			if got[i].Meta[k] != v {
				t.Fatalf("frame %d meta[%s] = %v, want %v", i, k, got[i].Meta[k], v)
			}
		}
	}
}

func TestFrameIllegalHeadersAndPreauthWhitelist(t *testing.T) {
	baseFrame, err := EncodeFrame(Frame{Op: OpHello, Meta: map[string]any{"ok": true}})
	if err != nil {
		t.Fatalf("EncodeFrame base: %v", err)
	}
	baseHdr := baseFrame[:HeaderBytes]

	// 8 类非法帧头：魔数/版本/未知 flags/cmd超限/meta超限/body超限/uint32回绕/reserved非零
	badCases := []struct {
		name   string
		mutate func([]byte)
		want   error
	}{
		{"bad_magic", func(b []byte) { copy(b[0:4], "QHP1") }, ErrProtocol},
		{"bad_version", func(b []byte) { binary.LittleEndian.PutUint16(b[4:6], 2) }, ErrProtocol},
		{"unknown_flags", func(b []byte) { binary.LittleEndian.PutUint32(b[8:12], 0x10) }, ErrProtocol},
		{"cmd_too_large", func(b []byte) { binary.LittleEndian.PutUint32(b[32:36], MaxCmdLen+1) }, ErrFrameTooLarge},
		{"meta_too_large", func(b []byte) { binary.LittleEndian.PutUint32(b[36:40], MaxMetaLen+1) }, ErrFrameTooLarge},
		{"body_too_large", func(b []byte) { binary.LittleEndian.PutUint32(b[40:44], MaxBodyLen+1) }, ErrFrameTooLarge},
		{"uint32_wrap", func(b []byte) {
			binary.LittleEndian.PutUint32(b[32:36], 0xffffffff)
			binary.LittleEndian.PutUint32(b[40:44], 16)
		}, ErrFrameTooLarge},
		{"nonzero_reserved", func(b []byte) { binary.LittleEndian.PutUint32(b[44:48], 1) }, ErrProtocol},
	}
	for _, tc := range badCases {
		buf := append([]byte(nil), baseHdr...)
		tc.mutate(buf)
		_, derr := DecodeHeader(buf, RoleClient, true)
		if !errors.Is(derr, tc.want) {
			t.Fatalf("case %s: err = %v, want %v", tc.name, derr, tc.want)
		}
	}

	// 开源版严禁放行已剔除的 0x0012 操作码
	if OpAllowedOnChannel(0x0012, ChannelCtrl) || OpAllowedOnChannel(0x0012, ChannelRecv) {
		t.Fatalf("0x0012 must not be allowed on any channel")
	}

	// 客户端未认证白名单：仅允许 HELLO / AUTH_OK / ERROR
	cDec := NewFrameDecoder(RoleClient)
	for _, op := range []uint16{OpHello, OpAuthOK, OpError} {
		raw, _ := EncodeFrame(Frame{Op: op})
		got, err := cDec.Push(raw)
		if err != nil || len(got) != 1 {
			t.Fatalf("client preauth should allow op 0x%04x, got len=%d err=%v", op, len(got), err)
		}
	}
	for _, op := range []uint16{OpRecvPacket, OpAuthReq, OpStateUpdate, OpSendSSO} {
		raw, _ := EncodeFrame(Frame{Op: op})
		if _, err := NewFrameDecoder(RoleClient).Push(raw); !errors.Is(err, ErrAuthRequired) {
			t.Fatalf("client preauth should reject op 0x%04x with ErrAuthRequired, got %v", op, err)
		}
	}

	// 服务端未认证白名单：仅允许 AUTH_REQ
	rawAuthReq, _ := EncodeFrame(Frame{Op: OpAuthReq})
	if got, err := NewFrameDecoder(RoleServer).Push(rawAuthReq); err != nil || len(got) != 1 {
		t.Fatalf("server preauth should allow AUTH_REQ: len=%d err=%v", len(got), err)
	}
	for _, op := range []uint16{OpHello, OpAuthOK, OpSendSSO, OpPing} {
		raw, _ := EncodeFrame(Frame{Op: op})
		if _, err := NewFrameDecoder(RoleServer).Push(raw); !errors.Is(err, ErrAuthRequired) {
			t.Fatalf("server preauth should reject op 0x%04x with ErrAuthRequired, got %v", op, err)
		}
	}

	// 未认证态强制 cmd_len==0 && body_len==0 && meta_len<=8192
	bigMeta, _ := EncodeFrame(Frame{Op: OpAuthReq, Meta: map[string]any{"s": strings.Repeat("a", int(PreauthMetaMax))}})
	if _, err := NewFrameDecoder(RoleServer).Push(bigMeta); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("preauth oversized meta: err = %v, want ErrFrameTooLarge", err)
	}
	preauthWithCmd, _ := EncodeFrame(Frame{Op: OpAuthReq, Cmd: "x"})
	if _, err := NewFrameDecoder(RoleServer).Push(preauthWithCmd); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("preauth non-empty cmd: err = %v, want ErrFrameTooLarge", err)
	}
	preauthWithBody, _ := EncodeFrame(Frame{Op: OpAuthReq, Body: []byte{1}})
	if _, err := NewFrameDecoder(RoleServer).Push(preauthWithBody); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("preauth non-empty body: err = %v, want ErrFrameTooLarge", err)
	}

	// cmd 包含 NUL 字节拒绝（编码侧与解码侧均须拦截）
	if _, err := EncodeFrame(Frame{Op: OpSendSSO, Cmd: "a\x00b"}); !errors.Is(err, ErrProtocol) {
		t.Fatalf("EncodeFrame with NUL cmd: err = %v, want ErrProtocol", err)
	}
	nulFrame, _ := EncodeFrame(Frame{Op: OpSendSSO, Cmd: "ab"})
	nulFrame[HeaderBytes+1] = 0
	sDec := NewFrameDecoder(RoleServer)
	sDec.SetAuthenticated(true)
	if _, err := sDec.Push(nulFrame); !errors.Is(err, ErrProtocol) {
		t.Fatalf("DecodeFrame with NUL cmd: err = %v, want ErrProtocol", err)
	}

	// meta 必须为 JSON Object，拒绝数组/标量/null/畸形 JSON
	badMetas := []string{"[1,2,3]", `"hello"`, "123", "true", "null", "{bad"}
	for _, bm := range badMetas {
		raw := make([]byte, HeaderBytes+len(bm))
		_ = EncodeHeader(Header{
			Version: ProtoVersion,
			Op:      OpStateUpdate,
			MetaLen: uint32(len(bm)),
		}, raw[:HeaderBytes])
		copy(raw[HeaderBytes:], bm)
		d := NewFrameDecoder(RoleClient)
		d.SetAuthenticated(true)
		if _, err := d.Push(raw); !errors.Is(err, ErrProtocol) {
			t.Fatalf("bad meta %s: err = %v, want ErrProtocol", bm, err)
		}
	}
}

func TestFrameDecoderPreauthStickyAuthOKStateUpdate(t *testing.T) {
	authOK, err := EncodeFrame(Frame{
		Op:   OpAuthOK,
		Meta: map[string]any{"server_mac_hex": strings.Repeat("a", 64), "ready": true},
	})
	if err != nil {
		t.Fatalf("encode AUTH_OK: %v", err)
	}
	stateUpd, err := EncodeFrame(Frame{
		Op:   OpStateUpdate,
		Meta: map[string]any{"state": "Ready", "uin": float64(10001)},
	})
	if err != nil {
		t.Fatalf("encode STATE_UPDATE: %v", err)
	}

	// AUTH_OK 与 STATE_UPDATE 在同一个包中粘包到达
	combined := append(append([]byte(nil), authOK...), stateUpd...)
	dec := NewChannelFrameDecoder(RoleClient, ChannelCtrl)

	first, err := dec.Push(combined)
	if err != nil {
		t.Fatalf("preauth Push failed on sticky AUTH_OK+STATE_UPDATE: %v", err)
	}
	if len(first) != 1 || first[0].Op != OpAuthOK {
		t.Fatalf("preauth Push returned %+v, want single AUTH_OK", first)
	}
	if dec.Buffered() != len(stateUpd) {
		t.Fatalf("Buffered = %d, want %d", dec.Buffered(), len(stateUpd))
	}

	// 校验 AUTH_OK 后切换已认证态再 Drain 吐出后续 STATE_UPDATE
	dec.SetAuthenticated(true)
	rest, err := dec.Drain()
	if err != nil {
		t.Fatalf("Drain after SetAuthenticated(true) failed: %v", err)
	}
	if len(rest) != 1 || rest[0].Op != OpStateUpdate {
		t.Fatalf("Drain returned %+v, want single STATE_UPDATE", rest)
	}
	if metaString(rest[0].Meta, "state") != "Ready" {
		t.Fatalf("unexpected state meta: %+v", rest[0].Meta)
	}
}

func TestAuthTranscript97BAndDomainSeparation(t *testing.T) {
	var token, sn, cn [32]byte
	_, _ = rand.Read(token[:])
	_, _ = rand.Read(sn[:])
	_, _ = rand.Read(cn[:])

	genHex := "00000193f1a2b3c4"
	genU64, err := ParseGenHex(genHex)
	if err != nil {
		t.Fatalf("ParseGenHex: %v", err)
	}

	tr, err := BuildAuthTranscript(RoleClient, 4321, genU64, ChannelCtrl, sn, cn)
	if err != nil {
		t.Fatalf("BuildAuthTranscript: %v", err)
	}
	if len(tr) != 97 {
		t.Fatalf("transcript len = %d, want 97", len(tr))
	}
	if string(tr[0:20]) != "AMS1-AUTH-CLIENT-v1\x00" {
		t.Fatalf("domain prefix = %q", string(tr[0:20]))
	}
	if got := binary.LittleEndian.Uint32(tr[20:24]); got != 4321 {
		t.Fatalf("pid = %d, want 4321", got)
	}
	if got := binary.LittleEndian.Uint64(tr[24:32]); got != 0x00000193f1a2b3c4 {
		t.Fatalf("gen = 0x%x", got)
	}
	if tr[32] != 0x01 {
		t.Fatalf("channel byte = 0x%02x, want 0x01", tr[32])
	}
	if !bytes.Equal(tr[33:65], sn[:]) || !bytes.Equal(tr[65:97], cn[:]) {
		t.Fatalf("nonce slice mismatch in 97B transcript")
	}

	snHex := hex.EncodeToString(sn[:])
	cnHex := hex.EncodeToString(cn[:])
	cMac, err := ComputeClientMACHex(token, 4321, genHex, ChannelCtrl, snHex, cnHex)
	if err != nil {
		t.Fatalf("ComputeClientMACHex: %v", err)
	}
	sMac, err := ComputeServerMACHex(token, 4321, genHex, ChannelCtrl, snHex, cnHex)
	if err != nil {
		t.Fatalf("ComputeServerMACHex: %v", err)
	}
	if cMac == sMac {
		t.Fatalf("client MAC must differ from server MAC (domain separation)")
	}
	if !VerifyMACHex(cMac, cMac) || VerifyMACHex(cMac, sMac) || VerifyMACHex(cMac, "zz") {
		t.Fatalf("VerifyMACHex contract failed")
	}

	recvMac, err := ComputeClientMACHex(token, 4321, genHex, ChannelRecv, snHex, cnHex)
	if err != nil || recvMac == cMac {
		t.Fatalf("cross-channel MAC must differ: err=%v", err)
	}
	otherGenMac, err := ComputeClientMACHex(token, 4321, "00000193f1a2b3c5", ChannelCtrl, snHex, cnHex)
	if err != nil || otherGenMac == cMac {
		t.Fatalf("different gen MAC must differ: err=%v", err)
	}

	// 拒绝全零 gen、大写 gen、非法长度、pid=0
	for _, badGen := range []string{"0000000000000000", "ABCDEF0123456789", "1234", "00000193f1a2b3cg"} {
		if _, err := BuildAuthTranscriptFromHex(RoleClient, 4321, badGen, ChannelCtrl, snHex, cnHex); err == nil {
			t.Fatalf("expected error for bad gen %q", badGen)
		}
	}
	if _, err := BuildAuthTranscript(RoleClient, 0, genU64, ChannelCtrl, sn, cn); err == nil {
		t.Fatalf("expected error for pid=0")
	}
	if _, err := BuildAuthTranscript(RoleClient, 4321, 0, ChannelCtrl, sn, cn); err == nil {
		t.Fatalf("expected error for gen=0")
	}
}

func TestAuthGateRateLimitAndTTL(t *testing.T) {
	tokenHex, err := GenerateAuthTokenHex()
	if err != nil {
		t.Fatalf("GenerateAuthTokenHex: %v", err)
	}
	key, _ := DecodeHex32(tokenHex)
	genHex := "00000193aabb0001"
	genU64, _ := ParseGenHex(genHex)
	gate, err := NewAuthGate(8888, genHex, tokenHex, 5*time.Second)
	if err != nil {
		t.Fatalf("NewAuthGate: %v", err)
	}
	defer gate.Zero()

	t0 := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	// 先建立一个合法已认证会话 connID=1
	srvNonce1, err := gate.OnAccept(ChannelCtrl, 1, t0)
	if err != nil {
		t.Fatalf("OnAccept valid: %v", err)
	}
	cliNonce1, _ := GenerateNonce32()
	cliMAC1, _ := ComputeMAC(key, RoleClient, 8888, genU64, ChannelCtrl, srvNonce1, cliNonce1)
	if _, evict, err := gate.OnAuthReq(ChannelCtrl, 1, cliNonce1, cliMAC1, t0.Add(10*time.Millisecond)); err != nil || evict != 0 {
		t.Fatalf("OnAuthReq valid: err=%v evict=%d", err, evict)
	}

	// 10s 内连续 5 次认证失败：均不得驱逐 activeConn=1，且第 5 次后触发 2s 冷却 ErrRateLimited
	var badMAC [32]byte
	for i := 0; i < 5; i++ {
		now := t0.Add(time.Duration(i+1) * time.Second)
		cid := uint64(10 + i)
		if _, err := gate.OnAccept(ChannelCtrl, cid, now); err != nil {
			t.Fatalf("attempt %d OnAccept: %v", i+1, err)
		}
		_, evict, err := gate.OnAuthReq(ChannelCtrl, cid, cliNonce1, badMAC, now.Add(5*time.Millisecond))
		if !errors.Is(err, ErrAuthFailed) || evict != 0 {
			t.Fatalf("attempt %d expected ErrAuthFailed without eviction, got err=%v evict=%d", i+1, err, evict)
		}
		if gate.ActiveConn(ChannelCtrl) != 1 {
			t.Fatalf("activeConn evicted by bad auth attempt %d", i+1)
		}
	}

	// 处于 2s 冷却期内：OnAccept 必须返回 ErrRateLimited
	cooldownTime := t0.Add(5*time.Second + 500*time.Millisecond)
	if _, err := gate.OnAccept(ChannelCtrl, 99, cooldownTime); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("during cooldown expected ErrRateLimited, got %v", err)
	}

	// 冷却期结束后恢复正常受理，且超时未完成认证的 pending 槽返回 ErrAuthTimeout
	afterCooldown := t0.Add(7*time.Second + 100*time.Millisecond)
	if _, err := gate.OnAccept(ChannelCtrl, 100, afterCooldown); err != nil {
		t.Fatalf("after cooldown OnAccept failed: %v", err)
	}
	if _, _, err := gate.OnAuthReq(ChannelCtrl, 100, cliNonce1, cliMAC1, afterCooldown.Add(6*time.Second)); !errors.Is(err, ErrAuthTimeout) {
		t.Fatalf("expired auth slot expected ErrAuthTimeout, got %v", err)
	}

	// recv 通道仍独立不受 ctrl 冷却影响，但单通道超过 4 个 pending 槽也返回 ErrRateLimited
	for i := uint64(1); i <= MaxPendingAuthPerChannel; i++ {
		if _, err := gate.OnAccept(ChannelRecv, 200+i, t0); err != nil {
			t.Fatalf("recv slot %d failed: %v", i, err)
		}
	}
	if _, err := gate.OnAccept(ChannelRecv, 299, t0); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("5th pending slot expected ErrRateLimited, got %v", err)
	}
}

func TestTransportMutualAuthEvictionZeroPlaintextAndSSO(t *testing.T) {
	mem := NewMemoryNetwork()
	ctrlEP := "mem.ctrl"
	recvEP := "mem.recv"
	ctrlLn, err := mem.Listen(ctrlEP)
	if err != nil {
		t.Fatalf("listen ctrl: %v", err)
	}
	recvLn, err := mem.Listen(recvEP)
	if err != nil {
		t.Fatalf("listen recv: %v", err)
	}

	tokenHex, _ := GenerateAuthTokenHex()
	tokenRaw, _ := DecodeHex32(tokenHex)
	genHex := "00000193aabbccdd"
	pid := uint32(5555)

	var wireMu sync.Mutex
	var wireLog []byte

	srv, err := NewServer(ServerConfig{
		PID:          pid,
		GenHex:       genHex,
		AuthTokenHex: tokenHex,
		Ready:        true,
		UIN:          10001,
		OnRawChunk: func(_ Channel, raw []byte) {
			wireMu.Lock()
			wireLog = append(wireLog, raw...)
			wireMu.Unlock()
		},
		OnAuthOKExtra: func(ch Channel) []Frame {
			if ch == ChannelCtrl {
				// 验证 AUTH_OK + STATE_UPDATE 同包粘包被客户端无损解出
				return []Frame{{
					Op:   OpStateUpdate,
					Meta: map[string]any{"state": "Ready", "sticky": true},
				}}
			}
			return nil
		},
		OnSendSSO: func(s *Server, f Frame) {
			switch f.Cmd {
			case "Fast.Err":
				_ = s.SendCtrl(Frame{
					Op:        OpSendAck,
					Flags:     FlagIsResponse,
					RequestID: f.RequestID,
					Status:    ErrCodeNotReady,
					Meta:      map[string]any{"code": "ERR_NOT_READY"},
				})
			case "Slow.Ack":
				return
			case "NoReply.Cmd":
				_ = s.SendCtrl(Frame{
					Op:        OpSendAck,
					Flags:     FlagIsResponse,
					RequestID: f.RequestID,
					Seq:       88,
					Status:    StatusOK,
				})
			case "Slow.Reply":
				_ = s.SendCtrl(Frame{
					Op:        OpSendAck,
					Flags:     FlagIsResponse,
					RequestID: f.RequestID,
					Seq:       78,
					Status:    StatusOK,
				})
			case "Fallback.Seq":
				_ = s.SendCtrl(Frame{
					Op:        OpSendAck,
					Flags:     FlagIsResponse,
					RequestID: f.RequestID,
					Seq:       77,
					Status:    StatusOK,
				})
				_ = s.SendRecv(Frame{
					Op:        OpSendReply,
					Flags:     FlagIsResponse,
					RequestID: 0, // 强制走 cmd\x00seq 二级索引回退
					Seq:       77,
					Cmd:       f.Cmd,
					Body:      []byte("fallback-ok"),
				})
			case "Unmatched.Push":
				_ = s.SendCtrl(Frame{
					Op:        OpSendAck,
					Flags:     FlagIsResponse,
					RequestID: f.RequestID,
					Seq:       91,
					Status:    StatusOK,
				})
				// 先推一个无法匹配任何 pending 的 SEND_REPLY，必须降级到 OnRecvPacket
				_ = s.SendRecv(Frame{
					Op:        OpSendReply,
					Flags:     FlagIsResponse,
					RequestID: 0,
					Seq:       99999,
					Cmd:       "Push.Orphan",
					Body:      []byte("orphan"),
				})
				_ = s.SendRecv(Frame{
					Op:        OpSendReply,
					Flags:     FlagIsResponse,
					RequestID: f.RequestID,
					Seq:       91,
					Cmd:       f.Cmd,
					Body:      []byte("matched"),
				})
			default:
				_ = s.SendCtrl(Frame{
					Op:        OpSendAck,
					Flags:     FlagIsResponse,
					RequestID: f.RequestID,
					Seq:       76,
					Status:    StatusOK,
				})
				_ = s.SendRecv(Frame{
					Op:        OpSendReply,
					Flags:     FlagIsResponse,
					RequestID: f.RequestID,
					Seq:       76,
					Cmd:       f.Cmd,
					Body:      []byte("ok"),
				})
			}
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Start(ctrlLn, recvLn); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer srv.Close()

	stickySeen := make(chan map[string]any, 4)
	recvPackets := make(chan Frame, 4)
	t1Closed := make(chan string, 1)

	t1, err := NewTransport(TransportOptions{
		CtrlEndpoint:     ctrlEP,
		RecvEndpoint:     recvEP,
		PID:              pid,
		GenHex:           genHex,
		AuthTokenHex:     tokenHex,
		Dialer:           mem,
		DisableHeartbeat: true,
		MaxPendingRPC:    3,
		OnStateUpdate: func(meta map[string]any) {
			stickySeen <- meta
		},
		OnRecvPacket: func(f Frame) {
			recvPackets <- f
		},
		OnChannelClosed: func(_ Channel, reason string) {
			select {
			case t1Closed <- reason:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("NewTransport t1: %v", err)
	}
	defer t1.Close()

	ctx := context.Background()
	authRes, err := t1.Connect(ctx)
	if err != nil {
		t.Fatalf("t1.Connect: %v", err)
	}
	if !authRes.Ready || authRes.UIN != 10001 || authRes.MsfKind != "core" {
		t.Fatalf("unexpected AuthResult: %+v", authRes)
	}

	// 验证粘包 STATE_UPDATE 在 Connect() 时即已被无损派发
	select {
	case st := <-stickySeen:
		if !metaBool(st, "sticky") {
			t.Fatalf("expected sticky state_update, got %+v", st)
		}
	case <-time.After(time.Second):
		t.Fatalf("sticky STATE_UPDATE after AUTH_OK was not delivered")
	}

	// 恶意未认证连接（错误 MAC）绝不可驱逐 t1
	badConn, err := mem.DialContext(ctx, ctrlEP)
	if err != nil {
		t.Fatalf("dial bad client: %v", err)
	}
	badDec := NewChannelFrameDecoder(RoleClient, ChannelCtrl)
	buf := make([]byte, 4096)
	n, err := badConn.Read(buf)
	if err != nil {
		t.Fatalf("bad client read HELLO: %v", err)
	}
	frames, err := badDec.Push(buf[:n])
	if err != nil || len(frames) != 1 || frames[0].Op != OpHello {
		t.Fatalf("bad client expected HELLO: frames=%+v err=%v", frames, err)
	}
	badReq, _ := EncodeFrame(Frame{
		Op: OpAuthReq,
		Meta: map[string]any{
			"client_nonce_hex": strings.Repeat("11", 32),
			"channel":          "ctrl",
			"client_mac_hex":   strings.Repeat("ff", 32),
		},
	})
	_, _ = badConn.Write(badReq)
	n, _ = badConn.Read(buf)
	if n > 0 {
		errFrames, _ := badDec.Push(buf[:n])
		if len(errFrames) != 1 || errFrames[0].Op != OpError || errFrames[0].Status != ErrCodeAuthFailed {
			t.Fatalf("bad client expected ERR_AUTH_FAILED, got %+v", errFrames)
		}
	}
	_ = badConn.Close()

	// t1 仍完好可用：验证 requestID 匹配、cmd\x00seq 回退、NoReply、未命中降级、错误码与两段超时
	r1, err := t1.SendSSO(ctx, "Echo.Test", []byte("hi"), nil)
	if err != nil || string(r1.Body) != "ok" {
		t.Fatalf("Echo.Test: resp=%+v err=%v", r1, err)
	}
	r2, err := t1.SendSSO(ctx, "Fallback.Seq", nil, nil)
	if err != nil || string(r2.Body) != "fallback-ok" {
		t.Fatalf("Fallback.Seq: resp=%+v err=%v", r2, err)
	}
	rNoReply, err := t1.SendSSO(ctx, "NoReply.Cmd", nil, &SendSSOOptions{NoReply: true})
	if err != nil || rNoReply.Seq != 88 {
		t.Fatalf("NoReply.Cmd: resp=%+v err=%v", rNoReply, err)
	}
	rUnm, err := t1.SendSSO(ctx, "Unmatched.Push", nil, nil)
	if err != nil || string(rUnm.Body) != "matched" {
		t.Fatalf("Unmatched.Push: resp=%+v err=%v", rUnm, err)
	}
	select {
	case orphan := <-recvPackets:
		if orphan.Cmd != "Push.Orphan" || string(orphan.Body) != "orphan" {
			t.Fatalf("unexpected orphan recv_packet: %+v", orphan)
		}
	case <-time.After(time.Second):
		t.Fatalf("unmatched SEND_REPLY did not fall back to OnRecvPacket")
	}

	if _, err := t1.SendSSO(ctx, "Fast.Err", nil, nil); !errors.Is(err, ErrNotReady) {
		t.Fatalf("Fast.Err: got %v, want ErrNotReady", err)
	}
	if _, err := t1.SendSSO(ctx, "Slow.Ack", nil, &SendSSOOptions{AckTimeout: 50 * time.Millisecond}); !errors.Is(err, ErrAckTimeout) {
		t.Fatalf("Slow.Ack: got %v, want ErrAckTimeout", err)
	}
	if _, err := t1.SendSSO(ctx, "Slow.Reply", nil, &SendSSOOptions{AckTimeout: 200 * time.Millisecond, ReplyTimeout: 50 * time.Millisecond}); !errors.Is(err, ErrReplyTimeout) {
		t.Fatalf("Slow.Reply: got %v, want ErrReplyTimeout", err)
	}

	// 验证 MaxPendingRPC (3) 超限返回 ErrQueueFull
	var wg sync.WaitGroup
	blockCtx, blockCancel := context.WithCancel(ctx)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = t1.SendSSO(blockCtx, "Slow.Ack", nil, &SendSSOOptions{AckTimeout: 2 * time.Second})
		}()
	}
	deadline := time.Now().Add(time.Second)
	for t1.PendingCount() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := t1.SendSSO(ctx, "Echo.Test", nil, nil); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("expected ErrQueueFull when at MaxPendingRPC, got %v", err)
	}
	blockCancel()
	wg.Wait()
	if t1.PendingCount() != 0 {
		t.Fatalf("PendingCount = %d after cancel, want 0", t1.PendingCount())
	}

	// 合法重连 t2 通过双向认证后先收 AUTH_OK 再原子驱逐 t1
	t2, err := NewTransport(TransportOptions{
		CtrlEndpoint:     ctrlEP,
		RecvEndpoint:     recvEP,
		PID:              pid,
		GenHex:           genHex,
		AuthTokenHex:     tokenHex,
		Dialer:           mem,
		DisableHeartbeat: true,
	})
	if err != nil {
		t.Fatalf("NewTransport t2: %v", err)
	}
	defer t2.Close()

	if _, err := t2.Connect(ctx); err != nil {
		t.Fatalf("t2.Connect: %v", err)
	}
	select {
	case <-t1Closed:
	case <-time.After(time.Second):
		t.Fatalf("t1 was not evicted after legitimate reconnect t2")
	}

	// 验证 DiagDump 与 Detach 控制 RPC
	diag, err := t2.DiagDump(ctx, true)
	if err != nil || metaString(diag, "msf_kind") != "core" {
		t.Fatalf("DiagDump: diag=%+v err=%v", diag, err)
	}
	det, err := t2.Detach(ctx, 500*time.Millisecond)
	if err != nil || !det.OK {
		t.Fatalf("Detach: det=%+v err=%v", det, err)
	}
	_ = t2.Close()

	// 线上零明文 token 断言（ASCII 64B 与原始 32B 均绝不可出现在原始字节流中）
	wireMu.Lock()
	snapshot := append([]byte(nil), wireLog...)
	wireMu.Unlock()
	if len(snapshot) == 0 {
		t.Fatalf("expected non-empty wire capture")
	}
	if bytes.Contains(snapshot, []byte(tokenHex)) || bytes.Contains(snapshot, []byte(strings.ToUpper(tokenHex))) {
		t.Fatalf("SECURITY VIOLATION: plaintext hex auth_token appeared on wire")
	}
	if bytes.Contains(snapshot, tokenRaw[:]) {
		t.Fatalf("SECURITY VIOLATION: raw 32B auth_token appeared on wire")
	}
}

func TestTransportRejectsSpoofedServerMAC(t *testing.T) {
	mem := NewMemoryNetwork()
	ctrlLn, _ := mem.Listen("spoof.ctrl")
	recvLn, _ := mem.Listen("spoof.recv")
	tokenHex, _ := GenerateAuthTokenHex()

	srv, err := NewServer(ServerConfig{
		PID:            12,
		GenHex:         "0000000000000009",
		AuthTokenHex:   tokenHex,
		SpoofServerMAC: true,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	_ = srv.Start(ctrlLn, recvLn)
	defer srv.Close()

	tr, err := NewTransport(TransportOptions{
		CtrlEndpoint:     "spoof.ctrl",
		RecvEndpoint:     "spoof.recv",
		PID:              12,
		GenHex:           "0000000000000009",
		AuthTokenHex:     tokenHex,
		Dialer:           mem,
		AuthTimeout:      time.Second,
		DisableHeartbeat: true,
	})
	if err != nil {
		t.Fatalf("NewTransport: %v", err)
	}
	defer tr.Close()

	_, err = tr.Connect(context.Background())
	if !errors.Is(err, ErrAuthFailed) || !strings.Contains(err.Error(), "server_mac") {
		t.Fatalf("expected server_mac ErrAuthFailed, got %v", err)
	}
	if tr.IsConnected() {
		t.Fatalf("transport must not be connected after spoofed server_mac")
	}
}

func TestTransportDisconnectSettlesAllPendingRPC(t *testing.T) {
	mem := NewMemoryNetwork()
	ctrlLn, _ := mem.Listen("disc.ctrl")
	recvLn, _ := mem.Listen("disc.recv")
	tokenHex, _ := GenerateAuthTokenHex()

	srv, err := NewServer(ServerConfig{
		PID:          3030,
		GenHex:       "0000019300003030",
		AuthTokenHex: tokenHex,
		Ready:        true,
		OnSendSSO: func(s *Server, f Frame) {
			// 一半停留在等待 SEND_ACK，一半发送 SEND_ACK 后停留在等待 SEND_REPLY
			if f.RequestID%2 == 0 {
				_ = s.SendCtrl(Frame{
					Op:        OpSendAck,
					Flags:     FlagIsResponse,
					RequestID: f.RequestID,
					Seq:       1000 + f.RequestID,
					Status:    StatusOK,
				})
			}
		},
		OnDiagDump: func(_ *Server, _ Frame) Frame {
			// 永不回复，测试 pendingCtrl 断连结算
			return Frame{Op: OpPing} // 忽略
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	_ = srv.Start(ctrlLn, recvLn)
	defer srv.Close()

	tr, err := NewTransport(TransportOptions{
		CtrlEndpoint:     "disc.ctrl",
		RecvEndpoint:     "disc.recv",
		PID:              3030,
		GenHex:           "0000019300003030",
		AuthTokenHex:     tokenHex,
		Dialer:           mem,
		DisableHeartbeat: true,
	})
	if err != nil {
		t.Fatalf("NewTransport: %v", err)
	}
	defer tr.Close()

	if _, err := tr.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	const total = 64
	errCh := make(chan error, total)
	for i := 0; i < total; i++ {
		go func(idx int) {
			_, err := tr.SendSSO(context.Background(), fmt.Sprintf("Hang.%d", idx), []byte("x"), &SendSSOOptions{
				AckTimeout:   10 * time.Second,
				ReplyTimeout: 10 * time.Second,
			})
			errCh <- err
		}(i)
	}

	waitDeadline := time.Now().Add(2 * time.Second)
	for tr.PendingCount() < total && time.Now().Before(waitDeadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if tr.PendingCount() != total {
		t.Fatalf("PendingCount = %d, want %d before disconnect", tr.PendingCount(), total)
	}

	// 强制关闭服务端触发断连
	_ = srv.Close()

	settled := 0
	timeout := time.After(2 * time.Second)
	for settled < total {
		select {
		case err := <-errCh:
			if !errors.Is(err, ErrClosed) {
				t.Fatalf("pending RPC %d settled with %v, want ErrClosed", settled, err)
			}
			settled++
		case <-timeout:
			t.Fatalf("only %d/%d pending RPCs settled after disconnect", settled, total)
		}
	}
	if tr.PendingCount() != 0 {
		t.Fatalf("PendingCount = %d after disconnect, want 0", tr.PendingCount())
	}
}

func TestTransportHeartbeatMissedPongsDisconnect(t *testing.T) {
	mem := NewMemoryNetwork()
	ctrlLn, _ := mem.Listen("hb.ctrl")
	recvLn, _ := mem.Listen("hb.recv")
	tokenHex, _ := GenerateAuthTokenHex()

	// 仅在 recv 通道丢弃 PING，ctrl 正常响应 PONG；验证双通道独立心跳连续丢 2 次即触发断连
	srv, err := NewServer(ServerConfig{
		PID:          4040,
		GenHex:       "0000019300004040",
		AuthTokenHex: tokenHex,
		Ready:        true,
		DropPing:     map[Channel]bool{ChannelRecv: true},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	_ = srv.Start(ctrlLn, recvLn)
	defer srv.Close()

	type closedEvent struct {
		ch     Channel
		reason string
	}
	closedCh := make(chan closedEvent, 1)
	tr, err := NewTransport(TransportOptions{
		CtrlEndpoint:      "hb.ctrl",
		RecvEndpoint:      "hb.recv",
		PID:               4040,
		GenHex:            "0000019300004040",
		AuthTokenHex:      tokenHex,
		Dialer:            mem,
		HeartbeatInterval: 25 * time.Millisecond,
		PingTimeout:       30 * time.Millisecond,
		MaxMissedPongs:    2,
		OnChannelClosed: func(ch Channel, reason string) {
			select {
			case closedCh <- closedEvent{ch: ch, reason: reason}:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("NewTransport: %v", err)
	}
	defer tr.Close()

	if _, err := tr.Connect(context.Background()); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	select {
	case ev := <-closedCh:
		if ev.ch != ChannelRecv || ev.reason != "heartbeat_timeout" {
			t.Fatalf("closedEvent = %+v, want {ChannelRecv, heartbeat_timeout}", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("expected heartbeat_timeout disconnect on recv channel")
	}
}

func TestTransportRealOSEndpoint(t *testing.T) {
	tokenHex, _ := GenerateAuthTokenHex()
	genHex, _ := GenerateGenHex()
	pid := uint32(os.Getpid())

	var ctrlEP, recvEP string
	if runtime.GOOS == "windows" {
		var rnd [4]byte
		_, _ = rand.Read(rnd[:])
		prefix := "bftest-" + hex.EncodeToString(rnd[:])
		var err error
		ctrlEP, recvEP, err = BuildEndpoints("windows", "", prefix, fmt.Sprintf("%d", pid), genHex)
		if err != nil {
			t.Fatalf("BuildEndpoints windows: %v", err)
		}
	} else {
		dir, err := os.MkdirTemp("/tmp", "bf-ams-")
		if err != nil {
			t.Fatalf("MkdirTemp: %v", err)
		}
		defer os.RemoveAll(dir)
		ctrlEP, recvEP, err = BuildEndpoints("linux", dir, "", fmt.Sprintf("%d", pid), genHex)
		if err != nil {
			t.Fatalf("BuildEndpoints linux: %v", err)
		}
	}

	ctrlLn, err := ListenEndpoint(ctrlEP)
	if err != nil {
		t.Fatalf("ListenEndpoint ctrl (%s): %v", ctrlEP, err)
	}
	recvLn, err := ListenEndpoint(recvEP)
	if err != nil {
		_ = ctrlLn.Close()
		t.Fatalf("ListenEndpoint recv (%s): %v", recvEP, err)
	}

	srv, err := NewServer(ServerConfig{
		PID:          pid,
		GenHex:       genHex,
		AuthTokenHex: tokenHex,
		Ready:        true,
		UIN:          12345,
		OnSendSSO: func(s *Server, f Frame) {
			_ = s.SendCtrl(Frame{Op: OpSendAck, Flags: FlagIsResponse, RequestID: f.RequestID, Seq: 501})
			_ = s.SendRecv(Frame{Op: OpSendReply, Flags: FlagIsResponse, RequestID: f.RequestID, Seq: 501, Cmd: f.Cmd, Body: append([]byte("echo:"), f.Body...)})
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	_ = srv.Start(ctrlLn, recvLn)
	defer srv.Close()

	tr, err := NewTransport(TransportOptions{
		CtrlEndpoint:     ctrlEP,
		RecvEndpoint:     recvEP,
		PID:              pid,
		GenHex:           genHex,
		AuthTokenHex:     tokenHex,
		DisableHeartbeat: true,
	})
	if err != nil {
		t.Fatalf("NewTransport: %v", err)
	}
	defer tr.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	authRes, err := tr.Connect(ctx)
	if err != nil {
		t.Fatalf("real OS endpoint Connect failed: %v", err)
	}
	if authRes.UIN != 12345 || !authRes.Ready {
		t.Fatalf("unexpected AuthResult: %+v", authRes)
	}

	// 并发验证全双工 Named Pipe / UDS 无阻塞收发
	var wg sync.WaitGroup
	var failed atomic.Int32
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			msg := fmt.Sprintf("payload-%d", idx)
			resp, err := tr.SendSSO(ctx, "OS.Echo", []byte(msg), nil)
			if err != nil || string(resp.Body) != "echo:"+msg {
				failed.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if failed.Load() != 0 {
		t.Fatalf("%d concurrent real OS pipe/socket SSO calls failed", failed.Load())
	}
}

func TestHandoffSpawnTemplateTTLZeroAndExclusiveIO(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	// Linux spawn 模式（pid=0 -> __PID__ 模板）+ sun_path <= 107B 校验
	tpl, err := BuildHandoffPayload(HandoffBuildOptions{
		PID:        0,
		Arch:       "x64",
		RuntimeDir: "/tmp/bf-test-1000/msf",
		GOOS:       "linux",
		TTL:        30 * time.Second,
		Now:        now,
	})
	if err != nil {
		t.Fatalf("BuildHandoffPayload spawn linux: %v", err)
	}
	if tpl.SchemaVersion != 1 || tpl.PID != 0 {
		t.Fatalf("unexpected header: %+v", tpl)
	}
	if !strings.Contains(tpl.CtrlEndpoint, "/bf-msf.__PID__.") ||
		!strings.Contains(tpl.RecvEndpoint, "/bf-msf.__PID__.") ||
		!strings.HasSuffix(tpl.SessionPath, "/session-__PID__.json") {
		t.Fatalf("spawn template endpoints mismatch: %+v", tpl)
	}
	if len(tpl.CtrlEndpoint) > UnixSunPathMaxBytes || len(tpl.RecvEndpoint) > UnixSunPathMaxBytes {
		t.Fatalf("endpoint exceeds 107B sun_path limit")
	}

	// ResolveSpawnPID 替换全部 __PID__
	resolved, err := tpl.ResolveSpawnPID(4194304)
	if err != nil {
		t.Fatalf("ResolveSpawnPID: %v", err)
	}
	if resolved.PID != 4194304 || strings.Contains(resolved.CtrlEndpoint, SpawnPIDPlaceholder) ||
		strings.Contains(resolved.RecvEndpoint, SpawnPIDPlaceholder) || strings.Contains(resolved.SessionPath, SpawnPIDPlaceholder) {
		t.Fatalf("ResolveSpawnPID did not replace all placeholders: %+v", resolved)
	}

	// 超长 Linux runtimeDir 触发 sun_path > 107B 预检拒绝
	longDir := "/tmp/" + strings.Repeat("x", 80) + "/msf"
	if FitsUnixSunPath(longDir, "") {
		t.Fatalf("FitsUnixSunPath should reject >107B dir")
	}
	if _, err := BuildHandoffPayload(HandoffBuildOptions{
		PID:        100,
		RuntimeDir: longDir,
		GOOS:       "linux",
	}); !errors.Is(err, ErrSunPathTooLong) {
		t.Fatalf("expected ErrSunPathTooLong, got %v", err)
	}

	// 排他 0600 写 + 重写拒绝 + 读后删除
	dir := t.TempDir()
	winPayload, err := BuildHandoffPayload(HandoffBuildOptions{
		PID:        2345,
		Arch:       "x64",
		RuntimeDir: dir,
		GOOS:       runtime.GOOS,
		TTL:        30 * time.Second,
		Now:        now,
	})
	if err != nil {
		t.Fatalf("BuildHandoffPayload: %v", err)
	}
	hPath := HandoffFilePath(dir, winPayload.PID, winPayload.Nonce)
	if err := WriteHandoffExclusive(hPath, winPayload); err != nil {
		t.Fatalf("WriteHandoffExclusive: %v", err)
	}
	// 第二次排他写必须失败
	if err := WriteHandoffExclusive(hPath, winPayload); err == nil {
		t.Fatalf("second WriteHandoffExclusive to existing path should fail")
	}

	readBack, err := ReadAndDeleteHandoff(hPath, now.Add(5*time.Second))
	if err != nil {
		t.Fatalf("ReadAndDeleteHandoff: %v", err)
	}
	if readBack.AuthTokenHex != winPayload.AuthTokenHex || readBack.Gen != winPayload.Gen {
		t.Fatalf("handoff roundtrip mismatch")
	}
	// 文件读后必须已被删除
	if _, statErr := os.Stat(hPath); !os.IsNotExist(statErr) {
		t.Fatalf("handoff file still exists after ReadAndDeleteHandoff: %v", statErr)
	}

	// 过期 handoff 读后也必须删除且返回 ErrHandoffExpired
	if err := WriteHandoffExclusive(hPath, winPayload); err != nil {
		t.Fatalf("rewrite handoff: %v", err)
	}
	if _, err := ReadAndDeleteHandoff(hPath, now.Add(31*time.Second)); !errors.Is(err, ErrHandoffExpired) {
		t.Fatalf("expired handoff expected ErrHandoffExpired, got %v", err)
	}
	if _, statErr := os.Stat(hPath); !os.IsNotExist(statErr) {
		t.Fatalf("expired handoff file must still be deleted")
	}

	// Zero() 缓冲区原地清零验证
	raw, err := readBack.MarshalZeroable()
	if err != nil || len(raw) == 0 {
		t.Fatalf("MarshalZeroable: err=%v", err)
	}
	readBack.Zero()
	for i, b := range raw {
		if b != 0 {
			t.Fatalf("rawBuf byte %d not zeroed after Zero(): 0x%02x", i, b)
		}
	}
	if readBack.AuthTokenHex != "" || readBack.Nonce != "" {
		t.Fatalf("sensitive fields not cleared by Zero()")
	}
}

func TestSessionAtomicPersistenceAndPrecision(t *testing.T) {
	dir := t.TempDir()
	tokenHex, _ := GenerateAuthTokenHex()
	genHex, _ := GenerateGenHex()
	// 超过 2^53 (IEEE-754 float64 精确整数上限) 的 64 位 Windows FILETIME 十进制字符串
	const bigFiletime = "133845219876543219"

	rec := &SessionRecord{
		PID:              6789,
		Gen:              genHex,
		Arch:             "x64",
		ProcessStartTime: bigFiletime,
		CtrlEndpoint:     `\\.\pipe\breezeflow.msf.6789.` + genHex + `.ctrl`,
		RecvEndpoint:     `\\.\pipe\breezeflow.msf.6789.` + genHex + `.recv`,
		AuthTokenHex:     strings.ToUpper(tokenHex),
	}
	sPath := SessionFilePath(dir, rec.PID)
	if err := WriteSessionAtomic(sPath, rec); err != nil {
		t.Fatalf("WriteSessionAtomic: %v", err)
	}

	// 验证落盘后无残留临时文件，且 JSON 中 process_start_time 严格为字符串字面量
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "session-6789.json" {
		t.Fatalf("unexpected files in dir after atomic write: %+v err=%v", entries, err)
	}
	rawJSON, _ := os.ReadFile(sPath)
	if !strings.Contains(string(rawJSON), `"process_start_time":"`+bigFiletime+`"`) {
		t.Fatalf("process_start_time not encoded as exact decimal string: %s", string(rawJSON))
	}

	// 原子覆盖更新
	rec2 := *rec
	rec2.Gen = "00000193ffeeddcc"
	if err := WriteSessionAtomic(sPath, &rec2); err != nil {
		t.Fatalf("second WriteSessionAtomic: %v", err)
	}

	ctx := context.Background()
	got, err := ReadValidSession(ctx, sPath, func(_ context.Context, pid uint32, st string) (bool, error) {
		return pid == 6789 && st == bigFiletime, nil
	})
	if err != nil || got == nil {
		t.Fatalf("ReadValidSession: got=%+v err=%v", got, err)
	}
	if got.ProcessStartTime != bigFiletime || got.Gen != rec2.Gen || got.AuthTokenHex != strings.ToLower(tokenHex) {
		t.Fatalf("session roundtrip mismatch: %+v", got)
	}

	// ScanValidSessions 与 WaitForSessionByGen
	scanned, err := ScanValidSessions(ctx, dir, func(_ context.Context, _ uint32, _ string) (bool, error) { return true, nil }, 0)
	if err != nil || len(scanned) != 1 || scanned[0].PID != 6789 {
		t.Fatalf("ScanValidSessions: scanned=%+v err=%v", scanned, err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	found, err := WaitForSessionByGen(waitCtx, dir, rec2.Gen, func(_ context.Context, _ uint32, _ string) (bool, error) { return true, nil }, 10*time.Millisecond)
	if err != nil || found == nil || found.Gen != rec2.Gen {
		t.Fatalf("WaitForSessionByGen: found=%+v err=%v", found, err)
	}

	// 数值类型 process_start_time（非字符串）必须被拒绝并自动清理
	badPath := SessionFilePath(dir, 9999)
	badJSON, _ := json.Marshal(map[string]any{
		"schema_version":     1,
		"pid":                9999,
		"gen":                genHex,
		"arch":               "x64",
		"process_start_time": 133845219876543219, // 非法数字类型
		"ctrl_endpoint":      rec.CtrlEndpoint,
		"recv_endpoint":      rec.RecvEndpoint,
		"auth_token_hex":     tokenHex,
	})
	_ = os.WriteFile(badPath, badJSON, 0o600)
	if badRec, err := ReadValidSession(ctx, badPath, nil); err != nil || badRec != nil {
		t.Fatalf("numeric process_start_time must be rejected: rec=%+v err=%v", badRec, err)
	}
	if _, statErr := os.Stat(badPath); !os.IsNotExist(statErr) {
		t.Fatalf("corrupt numeric session file should be auto-removed")
	}

	// 进程已退出时自动清理陈旧 session 文件
	deadRec, err := ReadValidSession(ctx, sPath, func(_ context.Context, _ uint32, _ string) (bool, error) {
		return false, nil
	})
	if err != nil || deadRec != nil {
		t.Fatalf("dead session should return nil: rec=%+v err=%v", deadRec, err)
	}
	if _, statErr := os.Stat(sPath); !os.IsNotExist(statErr) {
		t.Fatalf("stale session file should be auto-removed")
	}
}

func TestTransportRecvFailureClosesCtrl(t *testing.T) {
	mem := NewMemoryNetwork()
	ctrlLn, err := mem.Listen("onlyctrl.ctrl")
	if err != nil {
		t.Fatalf("listen ctrl: %v", err)
	}
	dummyRecvLn, err := mem.Listen("onlyctrl.unused")
	if err != nil {
		t.Fatalf("listen unused: %v", err)
	}
	tokenHex, _ := GenerateAuthTokenHex()
	srv, err := NewServer(ServerConfig{
		PID:          7070,
		GenHex:       "0000019300007070",
		AuthTokenHex: tokenHex,
		Ready:        true,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	_ = srv.Start(ctrlLn, dummyRecvLn)
	defer srv.Close()

	tr, err := NewTransport(TransportOptions{
		CtrlEndpoint:     "onlyctrl.ctrl",
		RecvEndpoint:     "onlyctrl.missing",
		PID:              7070,
		GenHex:           "0000019300007070",
		AuthTokenHex:     tokenHex,
		Dialer:           mem,
		DisableHeartbeat: true,
	})
	if err != nil {
		t.Fatalf("NewTransport: %v", err)
	}
	defer tr.Close()

	if _, err := tr.Connect(context.Background()); err == nil {
		t.Fatalf("expected Connect to fail when recv endpoint is missing")
	}
	if tr.IsConnected() {
		t.Fatalf("transport must not report connected")
	}
	// 等待服务端感知 ctrl 连接已被客户端关闭
	deadline := time.Now().Add(time.Second)
	for srv.ActiveConnID(ChannelCtrl) != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if srv.ActiveConnID(ChannelCtrl) != 0 {
		t.Fatalf("ctrl connection was not closed after recv failure")
	}
}

func TestTransportDetachBusyDiagBodyAndSeqPending(t *testing.T) {
	mem := NewMemoryNetwork()
	ctrlLn, _ := mem.Listen("extra.ctrl")
	recvLn, _ := mem.Listen("extra.recv")
	tokenHex, _ := GenerateAuthTokenHex()

	srv, err := NewServer(ServerConfig{
		PID:          8080,
		GenHex:       "0000019300008080",
		AuthTokenHex: tokenHex,
		Ready:        true,
		OnDetach: func(_ *Server, f Frame) Frame {
			return Frame{
				Op:        OpDetachBusy,
				Flags:     FlagIsResponse,
				RequestID: f.RequestID,
				Meta:      map[string]any{"active_refs": float64(3), "retry_after_ms": float64(250)},
			}
		},
		OnDiagDump: func(_ *Server, f Frame) Frame {
			return Frame{
				Op:        OpDiagDump,
				Flags:     FlagIsResponse,
				RequestID: f.RequestID,
				Body:      []byte(`{"from_body":true,"hooks":2}`),
			}
		},
		OnSendSSO: func(s *Server, f Frame) {
			// 带 FlagSeqPending 的 SEND_ACK 不应建立 cmd\x00seq 二级索引
			_ = s.SendCtrl(Frame{
				Op:        OpSendAck,
				Flags:     FlagIsResponse | FlagSeqPending,
				RequestID: f.RequestID,
				Seq:       555,
				Status:    StatusOK,
			})
			// 发送 requestID=0, seq=555 的 SEND_REPLY：因未建二级索引，必须降级到 OnRecvPacket 而非误匹配
			_ = s.SendRecv(Frame{
				Op:        OpSendReply,
				Flags:     FlagIsResponse,
				RequestID: 0,
				Seq:       555,
				Cmd:       f.Cmd,
				Body:      []byte("should-not-match-seq-pending"),
			})
			// 再发带正确 requestID 的回复正常结算
			_ = s.SendRecv(Frame{
				Op:        OpSendReply,
				Flags:     FlagIsResponse,
				RequestID: f.RequestID,
				Seq:       555,
				Cmd:       f.Cmd,
				Body:      []byte("exact-reqid"),
			})
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	_ = srv.Start(ctrlLn, recvLn)
	defer srv.Close()

	fallbackRecv := make(chan Frame, 2)
	tr, err := NewTransport(TransportOptions{
		CtrlEndpoint:     "extra.ctrl",
		RecvEndpoint:     "extra.recv",
		PID:              8080,
		GenHex:           "0000019300008080",
		AuthTokenHex:     tokenHex,
		Dialer:           mem,
		DisableHeartbeat: true,
		OnRecvPacket: func(f Frame) {
			fallbackRecv <- f
		},
	})
	if err != nil {
		t.Fatalf("NewTransport: %v", err)
	}
	defer tr.Close()

	ctx := context.Background()
	if _, err := tr.Connect(ctx); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	det, err := tr.Detach(ctx, 500*time.Millisecond)
	if err != nil || det.OK || det.ActiveRefs != 3 || det.RetryAfterMs != 250 {
		t.Fatalf("Detach busy mismatch: det=%+v err=%v", det, err)
	}

	diag, err := tr.DiagDump(ctx, true)
	if err != nil || !metaBool(diag, "from_body") || metaInt64(diag, "hooks", 0) != 2 {
		t.Fatalf("DiagDump body fallback mismatch: diag=%+v err=%v", diag, err)
	}

	resp, err := tr.SendSSO(ctx, "SeqPending.Test", nil, nil)
	if err != nil || string(resp.Body) != "exact-reqid" {
		t.Fatalf("SeqPending.Test: resp=%+v err=%v", resp, err)
	}
	select {
	case f := <-fallbackRecv:
		if string(f.Body) != "should-not-match-seq-pending" {
			t.Fatalf("unexpected fallback recv frame: %+v", f)
		}
	case <-time.After(time.Second):
		t.Fatalf("SEQ_PENDING frame wrongly registered secondary index")
	}
}

func TestAuthTranscriptAndDecoderProperties(t *testing.T) {
	// 100 轮随机属性测试：97B 抄本域分离 / 跨通道分离 / 恒定时间验证不变量
	rng := newMulberry32(99887766)
	for i := 0; i < 100; i++ {
		var key, sn, cn [32]byte
		for j := 0; j < 32; j++ {
			key[j] = byte(rng.nextUint32())
			sn[j] = byte(rng.nextUint32())
			cn[j] = byte(rng.nextUint32())
		}
		pid := rng.nextUint32()
		if pid == 0 {
			pid = 1
		}
		genU64 := (uint64(rng.nextUint32()) << 32) | uint64(rng.nextUint32())
		if genU64 == 0 {
			genU64 = 1
		}
		cCtrl, err := ComputeMAC(key, RoleClient, pid, genU64, ChannelCtrl, sn, cn)
		if err != nil {
			t.Fatalf("iter %d client ctrl MAC: %v", i, err)
		}
		sCtrl, err := ComputeMAC(key, RoleServer, pid, genU64, ChannelCtrl, sn, cn)
		if err != nil {
			t.Fatalf("iter %d server ctrl MAC: %v", i, err)
		}
		cRecv, err := ComputeMAC(key, RoleClient, pid, genU64, ChannelRecv, sn, cn)
		if err != nil {
			t.Fatalf("iter %d client recv MAC: %v", i, err)
		}
		if VerifyMAC(cCtrl, sCtrl) {
			t.Fatalf("iter %d client/server MAC collision", i)
		}
		if VerifyMAC(cCtrl, cRecv) {
			t.Fatalf("iter %d ctrl/recv MAC collision", i)
		}
		if !VerifyMAC(cCtrl, cCtrl) {
			t.Fatalf("iter %d self verify failed", i)
		}
	}

	// 预认证解帧缓冲区超限防 OOM，且超限后重置状态
	preDec := NewFrameDecoder(RoleServer)
	oversize := make([]byte, HeaderBytes+int(PreauthMetaMax)*2+1)
	if _, err := preDec.Push(oversize); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("preauth buffer cap expected ErrFrameTooLarge, got %v", err)
	}
	if preDec.Buffered() != 0 {
		t.Fatalf("decoder must reset buffer after overflow")
	}

	// 已认证通道白名单拒绝跨通道操作码（如在 recv 上发送 ctrl 专用 SEND_SSO）
	recvDec := NewChannelFrameDecoder(RoleServer, ChannelRecv)
	recvDec.SetAuthenticated(true)
	wrongChFrame, _ := EncodeFrame(Frame{Op: OpSendSSO, Cmd: "Wrong.Chan"})
	if _, err := recvDec.Push(wrongChFrame); !errors.Is(err, ErrWrongChannel) {
		t.Fatalf("expected ErrWrongChannel for SEND_SSO on recv, got %v", err)
	}
}

func TestTransportConcurrentConnectAndErrorPrefix(t *testing.T) {
	// 验证 ErrorFromFrame 仅标准化 BF_ERR_ 前缀
	perr := ErrorFromFrame(Frame{
		Op:     OpError,
		Status: ErrCodeNotReady,
		Meta:   map[string]any{"code": "BF_ERR_NOT_READY", "reason": "msf_init"},
	}, "ERR_INTERNAL")
	if perr.Code != "ERR_NOT_READY" || !errors.Is(perr, ErrNotReady) {
		t.Fatalf("ErrorFromFrame BF_ERR_ normalization failed: %+v", perr)
	}

	// 验证并发调用 Connect() 严格防重入：仅允许首个调用成功，其余并发调用立即被拒绝
	mem := NewMemoryNetwork()
	ctrlLn, _ := mem.Listen("reentry.ctrl")
	recvLn, _ := mem.Listen("reentry.recv")
	tokenHex, _ := GenerateAuthTokenHex()

	srv, err := NewServer(ServerConfig{
		PID:          9090,
		GenHex:       "0000019300009090",
		AuthTokenHex: tokenHex,
		Ready:        true,
		OnSendSSO: func(s *Server, f Frame) {
			_ = s.SendCtrl(Frame{Op: OpSendAck, Flags: FlagIsResponse, RequestID: f.RequestID, Seq: 1})
			_ = s.SendRecv(Frame{Op: OpSendReply, Flags: FlagIsResponse, RequestID: f.RequestID, Seq: 1, Cmd: f.Cmd, Body: []byte("alive")})
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	_ = srv.Start(ctrlLn, recvLn)
	defer srv.Close()

	gateCh := make(chan struct{})
	var dialCount atomic.Int32
	slowDialer := DialFunc(func(ctx context.Context, endpoint string) (net.Conn, error) {
		if dialCount.Add(1) == 1 {
			<-gateCh
		}
		return mem.DialContext(ctx, endpoint)
	})

	tr, err := NewTransport(TransportOptions{
		CtrlEndpoint:     "reentry.ctrl",
		RecvEndpoint:     "reentry.recv",
		PID:              9090,
		GenHex:           "0000019300009090",
		AuthTokenHex:     tokenHex,
		Dialer:           slowDialer,
		AuthTimeout:      2 * time.Second,
		DisableHeartbeat: true,
	})
	if err != nil {
		t.Fatalf("NewTransport: %v", err)
	}
	defer tr.Close()

	firstErrCh := make(chan error, 1)
	go func() {
		_, cerr := tr.Connect(context.Background())
		firstErrCh <- cerr
	}()

	// 等待首个 Connect 进入 dial 阶段（已持有 connecting=true）
	waitStart := time.Now().Add(time.Second)
	for dialCount.Load() == 0 && time.Now().Before(waitStart) {
		time.Sleep(2 * time.Millisecond)
	}
	if _, err := tr.Connect(context.Background()); err == nil {
		t.Fatalf("concurrent Connect() must be rejected while connecting")
	}

	close(gateCh)
	if err := <-firstErrCh; err != nil {
		t.Fatalf("first Connect() failed: %v", err)
	}
	if _, err := tr.Connect(context.Background()); err == nil {
		t.Fatalf("second Connect() after active must be rejected")
	}

	// 验证握手后连接未被超时监控协程毒化，可正常收发
	resp, err := tr.SendSSO(context.Background(), "Alive.Check", nil, nil)
	if err != nil || string(resp.Body) != "alive" {
		t.Fatalf("post-connect SendSSO failed: resp=%+v err=%v", resp, err)
	}
}
