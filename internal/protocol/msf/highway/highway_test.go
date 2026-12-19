package highway

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"obrt/internal/protocol/msf/pb"
)

const (
	publicTestIP1 = "1.1.1.1"
	publicTestIP2 = "8.8.8.8"
	publicTestIP3 = "9.9.9.9"
	publicTestIP4 = "1.0.0.1"
)

func makeHighwayAck(t *testing.T, resp RespDataHighwayHead) []byte {
	t.Helper()
	head := EncodeRespDataHighwayHead(resp)
	frame, err := EncodeFrame(head, nil, nil)
	if err != nil {
		t.Fatalf("EncodeFrame failed: %v", err)
	}
	return frame
}

func make0x6ff501Resp(t *testing.T, sig, key []byte, groups []struct {
	serviceType uint32
	v4          []ServerEndpoint
	v6          []struct {
		raw  [16]byte
		port uint32
	}
}) []byte {
	t.Helper()
	return pb.NewWriter().Message(1281, func(sub *pb.Writer) {
		sub.BytesField(1, sig).BytesField(2, key)
		for _, g := range groups {
			sub.Message(3, func(grp *pb.Writer) {
				grp.Varint(1, uint64(g.serviceType))
				for _, s := range g.v4 {
					ipU32, err := IPv4ToUint32LE(s.IP)
					if err != nil {
						t.Fatalf("IPv4ToUint32LE(%s): %v", s.IP, err)
					}
					grp.Message(2, func(a *pb.Writer) {
						a.Varint(1, 1).Fixed32(2, ipU32).Varint(3, uint64(s.Port))
					})
				}
				for _, s6 := range g.v6 {
					grp.Message(5, func(a6 *pb.Writer) {
						a6.Varint(1, 2).BytesField(2, s6.raw[:]).Varint(3, uint64(s6.port))
					})
				}
			})
		}
	}).Bytes()
}

func makeOIDBResp(cmd, subType uint32, body []byte, result int32, errMsg string) []byte {
	w := pb.NewWriter().
		Varint(1, uint64(cmd)).
		Varint(2, uint64(subType)).
		Int32(3, result).
		BytesField(4, body)
	if errMsg != "" {
		w.String(5, errMsg)
	}
	return w.Bytes()
}

// ============================================================================
// 1. Sha1Stream FIPS 180-4 向量、边界、100 组随机分片与 1 MiB 不变量
// ============================================================================

func TestSha1Stream_FIPS1804AndBlockBoundaries(t *testing.T) {
	vectors := []struct {
		input string
		hex   string
	}{
		{"", "da39a3ee5e6b4b0d3255bfef95601890afd80709"},
		{"abc", "a9993e364706816aba3e25717850c26c9cd0d89d"},
		{"abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq", "84983e441c3bd26ebaae4aa1f95129e5e54670f1"},
	}
	for _, vec := range vectors {
		s := NewSha1Stream()
		s.Update([]byte(vec.input))
		got := s.Final(false)
		if hex.EncodeToString(got[:]) != vec.hex {
			t.Fatalf("FIPS vector %q mismatch: got %x want %s", vec.input, got, vec.hex)
		}
		// 零值 Sha1Stream 也应自动初始化
		var zero Sha1Stream
		zero.Update([]byte(vec.input))
		if gotZero := zero.Final(false); gotZero != got {
			t.Fatalf("zero-value Sha1Stream mismatch for %q", vec.input)
		}
	}

	for _, length := range []int{0, 1, 55, 56, 57, 63, 64, 65, 119, 120, 127, 128, 129, 1024} {
		buf := make([]byte, length)
		for i := range buf {
			buf[i] = byte((i*131 + 17) & 0xff)
		}
		s := NewSha1Stream()
		s.Update(buf)
		std := sha1.Sum(buf)
		if got := s.Final(false); got != std {
			t.Fatalf("length=%d mismatch: got %x want %x", length, got, std)
		}
	}

	// 非法 blockSize 与 Finish 后禁止继续 Update
	for _, bad := range []int{-64, 0, 1, 63, 65} {
		if _, err := NewSha1BlockDigestAccumulator(bad); err == nil {
			t.Fatalf("expected error for invalid blockSize=%d", bad)
		}
	}
	acc := NewDefaultSha1BlockDigestAccumulator()
	_ = acc.Finish(nil)
	if err := acc.Update([]byte("after-finish")); err == nil {
		t.Fatal("expected error updating finished accumulator")
	}

	// 热路径零堆分配不变量：固定 [80]uint32 工作区在 Update/Hash/Final 期间 0 allocs/op
	s := NewSha1Stream()
	chunk := make([]byte, 4096)
	allocs := testing.AllocsPerRun(50, func() {
		s.Update(chunk)
		_ = s.Hash(true)
		_ = s.Final(false)
	})
	if allocs != 0 {
		t.Fatalf("Sha1Stream hot path allocated %.1f times/op, want 0", allocs)
	}
}

func TestSha1Stream_Property100RandomChunksAndInvariants(t *testing.T) {
	seed := uint32(0x51a1cafe)
	nextU32 := func() uint32 {
		seed = seed*1664525 + 1013904223
		return seed
	}

	const block = 256 // 4 * 64B，密集覆盖所有块边界
	boundaryLens := []int{0, 1, 63, 64, 65, block - 1, block, block + 1, block*2 - 1, block * 2, block*2 + 1, block*3 + 19}

	for round := 0; round < 100; round++ {
		var length int
		if round < len(boundaryLens) {
			length = boundaryLens[round]
		} else {
			length = int(nextU32() % (block*4 + 77))
		}
		data := make([]byte, length)
		for i := range data {
			data[i] = byte(nextU32() & 0xff)
		}

		whole, err := ComputeSha1Blocks(data, block)
		if err != nil {
			t.Fatalf("round=%d ComputeSha1Blocks error: %v", round, err)
		}
		expectedCount := 1
		if length > 0 {
			expectedCount = (length + block - 1) / block
		}
		if len(whole) != expectedCount {
			t.Fatalf("round=%d len=%d: got %d blocks want %d", round, length, len(whole), expectedCount)
		}
		stdFinal := sha1.Sum(data)
		if !bytes.Equal(whole[len(whole)-1], stdFinal[:]) {
			t.Fatalf("round=%d final sha1 mismatch", round)
		}

		// 任意随机切片喂入必须与一次性喂入逐字节一致，且期间调用 Hash/Final 不破坏状态
		acc, err := NewSha1BlockDigestAccumulator(block)
		if err != nil {
			t.Fatalf("NewSha1BlockDigestAccumulator: %v", err)
		}
		streamCheck := NewSha1Stream()
		pos := 0
		for pos < length {
			step := 1 + int(nextU32()%97)
			end := pos + step
			if end > length {
				end = length
			}
			piece := data[pos:end]
			if err := acc.Update(piece); err != nil {
				t.Fatalf("round=%d acc.Update: %v", round, err)
			}
			streamCheck.Update(piece)

			// 故意插入空切片，验证不提前落盘 pendingBoundaryState
			if err := acc.Update(nil); err != nil {
				t.Fatalf("round=%d acc.Update(nil): %v", round, err)
			}

			le := streamCheck.Hash(true)
			be := streamCheck.Hash(false)
			_ = streamCheck.Final(false)
			for w := 0; w < 5; w++ {
				if binary.LittleEndian.Uint32(le[w*4:w*4+4]) != binary.BigEndian.Uint32(be[w*4:w*4+4]) {
					t.Fatalf("round=%d word %d LE/BE mismatch", round, w)
				}
			}
			pos = end
		}

		gotStream := acc.Finish(nil)
		if len(gotStream) != len(whole) {
			t.Fatalf("round=%d chunking invariance len mismatch: %d vs %d", round, len(gotStream), len(whole))
		}
		for i := range whole {
			if !bytes.Equal(gotStream[i], whole[i]) {
				t.Fatalf("round=%d block %d chunking invariance mismatch", round, i)
			}
		}
		if gotFinal := streamCheck.Final(false); gotFinal != stdFinal {
			t.Fatalf("round=%d streamCheck final mutated", round)
		}

		// 每个中间块严格等于前 (k+1)*block 字节的未 finalize Little-Endian 状态
		for k := 0; k < len(whole)-1; k++ {
			ref := NewSha1Stream()
			ref.Update(data[:(k+1)*block])
			wantLE := ref.Hash(true)
			if !bytes.Equal(whole[k], wantLE[:]) {
				t.Fatalf("round=%d intermediate block %d mismatch", round, k)
			}
		}
	}
}

func TestSha1Stream_Real1MiBBoundariesAndStreamFileDigests(t *testing.T) {
	sizes := []struct {
		size      int
		wantCount int
	}{
		{Sha1BlockSize / 2, 1},    // 0.5 MiB
		{Sha1BlockSize, 1},        // 1 MiB (恰好边界 -> 仅 1 项)
		{Sha1BlockSize + 1, 2},    // 1 MiB + 1 B -> 2 项
		{Sha1BlockSize * 2, 2},    // 2 MiB -> 2 项
		{Sha1BlockSize*2 + 37, 3}, // 2 MiB + 37 B -> 3 项
	}

	tmpDir := t.TempDir()
	for _, tc := range sizes {
		buf := make([]byte, tc.size)
		for i := 0; i < tc.size; i++ {
			buf[i] = byte((i*31 + (i >> 8) + 7) & 0xff)
		}
		expectedBlocks, err := ComputeSha1Blocks(buf, Sha1BlockSize)
		if err != nil {
			t.Fatalf("size=%d ComputeSha1Blocks: %v", tc.size, err)
		}
		if len(expectedBlocks) != tc.wantCount {
			t.Fatalf("size=%d want %d blocks got %d", tc.size, tc.wantCount, len(expectedBlocks))
		}

		// 验证 StreamFileDigests(io.Reader)
		sd, err := StreamFileDigests(bytes.NewReader(buf))
		if err != nil {
			t.Fatalf("size=%d StreamFileDigests: %v", tc.size, err)
		}
		wantMD5 := md5.Sum(buf)
		wantSHA1 := sha1.Sum(buf)
		if sd.Size != int64(tc.size) || sd.MD5 != wantMD5 || sd.SHA1 != wantSHA1 || sd.MD510M != wantMD5 {
			t.Fatalf("size=%d StreamFileDigests mismatch", tc.size)
		}
		if len(sd.SHA1Blocks) != tc.wantCount {
			t.Fatalf("size=%d StreamFileDigests blocks=%d want %d", tc.size, len(sd.SHA1Blocks), tc.wantCount)
		}
		for i := range expectedBlocks {
			if !bytes.Equal(sd.SHA1Blocks[i], expectedBlocks[i]) {
				t.Fatalf("size=%d StreamFileDigests block %d mismatch", tc.size, i)
			}
		}

		// 验证 ComputeFileDigests 本地文件单遍路径（<=1MiB 优化路径 & >1MiB 流式路径）
		fp := filepath.Join(tmpDir, "blob-"+strconv.Itoa(tc.size)+".bin")
		if err := os.WriteFile(fp, buf, 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		fd, err := ComputeFileDigests(fp, nil)
		if err != nil {
			t.Fatalf("size=%d ComputeFileDigests: %v", tc.size, err)
		}
		if fd.Size != sd.Size || fd.MD5 != sd.MD5 || fd.SHA1 != sd.SHA1 || len(fd.SHA1Blocks) != len(sd.SHA1Blocks) {
			t.Fatalf("size=%d ComputeFileDigests vs StreamFileDigests mismatch", tc.size)
		}
		for i := range expectedBlocks {
			if !bytes.Equal(fd.SHA1Blocks[i], expectedBlocks[i]) {
				t.Fatalf("size=%d ComputeFileDigests block %d mismatch", tc.size, i)
			}
		}
	}

	// 验证 MD5_10M 精确截断在 10,002,432 B（使用流式合成零大内存 reader）
	const extra = 123
	total := MD510MLimit + extra
	pr := &patternReader{remaining: total}
	sd, err := StreamFileDigestsWithOptions(pr, DigestOptions{
		IncludeSha1Blocks: false,
		MaxFileBytes:      MaxFileBytes,
	})
	if err != nil {
		t.Fatalf("StreamFileDigests 10M: %v", err)
	}
	if sd.Size != total {
		t.Fatalf("got size=%d want %d", sd.Size, total)
	}
	ref10M := md5.New()
	_, _ = io.Copy(ref10M, &patternReader{remaining: MD510MLimit})
	var want10M [16]byte
	copy(want10M[:], ref10M.Sum(nil))
	if sd.MD510M != want10M {
		t.Fatalf("MD5_10M mismatch: got %x want %x", sd.MD510M, want10M)
	}
	if sd.MD510M == sd.MD5 {
		t.Fatal("MD5_10M must differ from full MD5 when file exceeds 10,002,432 bytes")
	}
}

type patternReader struct {
	pos       int64
	remaining int64
}

func (p *patternReader) Read(dst []byte) (int, error) {
	if p.remaining <= 0 {
		return 0, io.EOF
	}
	n := len(dst)
	if int64(n) > p.remaining {
		n = int(p.remaining)
	}
	for i := 0; i < n; i++ {
		dst[i] = byte((p.pos + int64(i)) * 73)
	}
	p.pos += int64(n)
	p.remaining -= int64(n)
	return n, nil
}

// ============================================================================
// 2. Highway 二进制帧溢出/截断/魔数校验与 Protobuf 头部往返
// ============================================================================

func TestHighwayFrameAndHeads(t *testing.T) {
	reqHead := ReqDataHighwayHead{
		MsgBaseHead: DataHighwayHead{
			Version:    1,
			UIN:        "10001",
			Command:    DefaultCommand,
			Seq:        7,
			RetryTimes: 0,
			AppID:      DefaultAppID,
			DataFlag:   DefaultDataFlag,
			CommandID:  1004,
			BuildVer:   []byte{1, 2},
			LocaleID:   2052,
			HasLocale:  true,
		},
		MsgSegHead: &SegHead{
			ServiceID:     0,
			HasServiceID:  true,
			FileSize:      123456,
			DataOffset:    4096,
			DataLength:    1024,
			ServiceTicket: []byte{1, 2, 3},
			MD5:           bytes.Repeat([]byte{0xaa}, 16),
			FileMD5:       bytes.Repeat([]byte{0xbb}, 16),
			CacheAddr:     0x01020304,
			HasCacheAddr:  true,
			CachePort:     4135,
			HasCachePort:  true,
		},
		BytesReqExtendInfo: []byte("ext-payload"),
		Timestamp:          42,
		HasTimestamp:       true,
		MsgLoginSigHead:    &LoginSigHead{LoginSigType: 8, LoginSig: []byte{9, 8}},
	}

	// 验证 SegHead 字段号精确性（f7 绝不占用）
	segRaw := EncodeSegHead(*reqHead.MsgSegHead)
	segMap, err := pb.Decode(segRaw)
	if err != nil {
		t.Fatalf("pb.Decode(segRaw): %v", err)
	}
	if segMap.Has(7) {
		t.Fatal("SegHead field 7 must not be populated")
	}
	if b8, ok := segMap.Bytes(8); !ok || len(b8) != 16 {
		t.Fatal("SegHead field 8 (md5) invalid")
	}
	if b9, ok := segMap.Bytes(9); !ok || len(b9) != 16 {
		t.Fatal("SegHead field 9 (fileMd5) invalid")
	}
	if v10, ok := segMap.Uint32(10); !ok || v10 != 0x01020304 {
		t.Fatal("SegHead field 10 (cacheAddr) invalid")
	}
	if v13, ok := segMap.Uint32(13); !ok || v13 != 4135 {
		t.Fatal("SegHead field 13 (cachePort) invalid")
	}

	headBuf := EncodeReqDataHighwayHead(reqHead)
	bodyBuf := []byte{0xde, 0xad, 0xbe, 0xef}
	frame, err := EncodeFrame(headBuf, bodyBuf, nil)
	if err != nil {
		t.Fatalf("EncodeFrame: %v", err)
	}
	if frame[0] != FrameStart || frame[len(frame)-1] != FrameEnd {
		t.Fatalf("invalid frame delimiters: start=0x%x end=0x%x", frame[0], frame[len(frame)-1])
	}

	frameCopy := append([]byte(nil), frame...)
	dec, err := DecodeFrame(frameCopy, nil)
	if err != nil {
		t.Fatalf("DecodeFrame: %v", err)
	}
	if dec.BytesConsumed != len(frame) || !bytes.Equal(dec.Head, headBuf) || !bytes.Equal(dec.Body, bodyBuf) {
		t.Fatal("DecodeFrame roundtrip mismatch")
	}
	// 修改原缓冲不得污染解码结果
	frameCopy[9] ^= 0xff
	if !bytes.Equal(dec.Head, headBuf) {
		t.Fatal("DecodeFrame head aliased input buffer")
	}

	decReq, err := DecodeReqDataHighwayHead(dec.Head)
	if err != nil {
		t.Fatalf("DecodeReqDataHighwayHead: %v", err)
	}
	if decReq.MsgBaseHead.UIN != "10001" || decReq.MsgBaseHead.CommandID != 1004 ||
		decReq.MsgSegHead == nil || decReq.MsgSegHead.FileSize != 123456 ||
		decReq.MsgSegHead.DataOffset != 4096 || string(decReq.BytesReqExtendInfo) != "ext-payload" ||
		decReq.MsgLoginSigHead == nil || !bytes.Equal(decReq.MsgLoginSigHead.LoginSig, []byte{9, 8}) {
		t.Fatalf("DecodeReqDataHighwayHead mismatch: %+v", decReq)
	}

	respEnc := EncodeRespDataHighwayHead(RespDataHighwayHead{
		ErrorCode:          0,
		AllowRetry:         1,
		IsReset:            0,
		BytesRspExtendInfo: []byte("ok"),
		Range:              99,
		HasRange:           true,
	})
	respDec, err := DecodeRespDataHighwayHead(respEnc)
	if err != nil {
		t.Fatalf("DecodeRespDataHighwayHead: %v", err)
	}
	if respDec.ErrorCode != 0 || respDec.AllowRetry != 1 || respDec.Range != 99 || string(respDec.BytesRspExtendInfo) != "ok" {
		t.Fatalf("DecodeRespDataHighwayHead mismatch: %+v", respDec)
	}

	// 畸形/截断/魔数/uint32 溢出/超限/尾随字节
	badFrames := [][]byte{
		make([]byte, 9),                                              // < 10B 截断
		{0x27, 0, 0, 0, 0, 0, 0, 0, 0, 0x29},                         // 起始魔数错
		{0x28, 0, 0, 0, 0, 0, 0, 0, 0, 0x2a},                         // 结束魔数错
		{0x28, 0xff, 0xff, 0xff, 0xff, 0, 0, 0, 0, 0x29},             // headLen 溢出
		{0x28, 0, 0, 0, 0, 0xff, 0xff, 0xff, 0xff, 0x29},             // bodyLen 溢出
		{0x28, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x29}, // 双段 uint32 溢出
		{0x28, 0, 0, 0, 5, 0, 0, 0, 0, 1, 2, 0x29},                   // 载荷截断
	}
	for idx, bf := range badFrames {
		if _, err := DecodeFrame(bf, nil); !errors.Is(err, ErrFrame) {
			t.Fatalf("case %d: expected ErrFrame, got %v", idx, err)
		}
	}
	// 自定义单段上限溢出测试（故意传超大上限后验证无符号减法拦截截断）
	if _, err := DecodeFrame([]byte{0x28, 0x7f, 0xff, 0xff, 0xff, 0x7f, 0xff, 0xff, 0xff, 0x29}, &FrameOptions{
		MaxHeadLen: 0xffffffff,
		MaxBodyLen: 0xffffffff,
	}); !errors.Is(err, ErrFrame) {
		t.Fatalf("expected ErrFrame on sum overflow, got %v", err)
	}
	if _, err := EncodeFrame(make([]byte, 17), nil, &FrameOptions{MaxHeadLen: 16}); !errors.Is(err, ErrFrame) {
		t.Fatalf("expected ErrFrame for headLen > maxHeadLen, got %v", err)
	}
	if _, err := EncodeFrame(nil, make([]byte, 17), &FrameOptions{MaxBodyLen: 16}); !errors.Is(err, ErrFrame) {
		t.Fatalf("expected ErrFrame for bodyLen > maxBodyLen, got %v", err)
	}

	validSmall, _ := EncodeFrame([]byte{1}, []byte{2}, nil)
	withTrail := append(append([]byte(nil), validSmall...), 0x99)
	if _, err := DecodeFrame(withTrail, nil); !errors.Is(err, ErrFrame) {
		t.Fatalf("expected ErrFrame on trailing byte, got %v", err)
	}
	okTrail, err := DecodeFrame(withTrail, &FrameOptions{AllowTrailing: true})
	if err != nil || okTrail.BytesConsumed != len(validSmall) {
		t.Fatalf("AllowTrailing failed: err=%v consumed=%d", err, okTrail.BytesConsumed)
	}
}

// ============================================================================
// 3. HttpConn.0x6ff_501 编解码、节点优选与单飞会话缓存
// ============================================================================

func TestHttpConn0x6ff501AndSessionCache(t *testing.T) {
	ipU32, err := IPv4ToUint32LE("203.205.254.1")
	if err != nil {
		t.Fatalf("IPv4ToUint32LE: %v", err)
	}
	if Uint32LEToIPv4(ipU32) != "203.205.254.1" {
		t.Fatalf("Uint32LEToIPv4 roundtrip mismatch")
	}
	for _, badIP := range []string{"1..1.1", "0x7f.0.0.1", "0177.0.0.1", "256.1.1.1", "1.2.3"} {
		if _, err := IPv4ToUint32LE(badIP); !errors.Is(err, ErrFrame) {
			t.Fatalf("IPv4ToUint32LE(%q) expected ErrFrame, got %v", badIP, err)
		}
	}

	reqRaw := EncodeHttpConn0x6ff501Request(SessionRequest{UIN: 123456})
	reqMap, err := pb.Decode(reqRaw)
	if err != nil {
		t.Fatalf("pb.Decode req: %v", err)
	}
	subReq, err := reqMap.Message(1281)
	if err != nil || subReq == nil {
		t.Fatalf("missing f1281: %v", err)
	}
	if uin, _ := subReq.Uint64(1); uin != 123456 {
		t.Fatalf("got uin=%d want 123456", uin)
	}
	if subReq.Has(8) {
		t.Fatal("0x6ff_501 serviceTypes must be in field 7, not field 8")
	}
	sts, err := subReq.RepeatedUint64(7)
	if err != nil || len(sts) != 4 || sts[0] != 1 || sts[1] != 5 || sts[2] != 10 || sts[3] != 21 {
		t.Fatalf("unexpected serviceTypes f7: %v (err=%v)", sts, err)
	}

	var v6Raw [16]byte
	v6Bytes, _ := hex.DecodeString("26064700470000000000000000001111")
	copy(v6Raw[:], v6Bytes)

	respRaw := make0x6ff501Resp(t, []byte("sig-token"), []byte("key-token"), []struct {
		serviceType uint32
		v4          []ServerEndpoint
		v6          []struct {
			raw  [16]byte
			port uint32
		}
	}{
		{
			serviceType: 1,
			v4:          []ServerEndpoint{{IP: publicTestIP1, Port: 80}},
			v6: []struct {
				raw  [16]byte
				port uint32
			}{{raw: v6Raw, port: 443}},
		},
		{
			serviceType: 10,
			v4: []ServerEndpoint{
				{IP: publicTestIP2, Port: 443},
				{IP: publicTestIP3, Port: 80},
			},
		},
	})

	baseTime := time.Unix(1700000000, 0)
	sess, err := DecodeHttpConn0x6ff501Response(respRaw, baseTime, DefaultSessionTTL)
	if err != nil {
		t.Fatalf("DecodeHttpConn0x6ff501Response: %v", err)
	}
	if string(sess.SigSession) != "sig-token" || string(sess.SessionKey) != "key-token" {
		t.Fatalf("unexpected session tokens")
	}
	if len(sess.Servers) != 4 {
		t.Fatalf("got %d servers want 4", len(sess.Servers))
	}
	// 验证优先选 serviceType == 10 && !https
	preferred := SelectPreferredEndpoints(sess.Servers)
	if len(preferred) != 4 {
		t.Fatalf("preferred len=%d want 4", len(preferred))
	}
	if preferred[0].IP != publicTestIP3 || preferred[0].ServiceType != 10 || preferred[0].Protocol != "http" {
		t.Fatalf("expected st=10 non-https first, got %+v", preferred[0])
	}

	// 缺失 1281 或空 sigSession 必须报 ErrSession
	if _, err := DecodeHttpConn0x6ff501Response(nil, baseTime, DefaultSessionTTL); !errors.Is(err, ErrSession) {
		t.Fatalf("expected ErrSession on empty resp, got %v", err)
	}
	emptySig := pb.NewWriter().Message(1281, func(s *pb.Writer) { s.BytesField(1, nil) }).Bytes()
	if _, err := DecodeHttpConn0x6ff501Response(emptySig, baseTime, DefaultSessionTTL); !errors.Is(err, ErrSession) {
		t.Fatalf("expected ErrSession on empty sigSession, got %v", err)
	}

	// 并发单飞合并 + TTL 过期 + 主动失效
	var mu sync.Mutex
	now := baseTime
	var calls atomic.Int32
	gate := make(chan struct{})
	client := NewClient(ClientConfig{
		GetSelfUIN: func() uint64 { return 10001 },
		Now: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return now
		},
		SendSSO: func(_ context.Context, cmd string, _ []byte) ([]byte, error) {
			if cmd != CmdHttpConnSession {
				t.Fatalf("unexpected cmd: %s", cmd)
			}
			c := calls.Add(1)
			if c == 1 {
				<-gate
			}
			return make0x6ff501Resp(t, []byte("sig-"+strconv.Itoa(int(c))), []byte("k"), []struct {
				serviceType uint32
				v4          []ServerEndpoint
				v6          []struct {
					raw  [16]byte
					port uint32
				}
			}{{serviceType: 10, v4: []ServerEndpoint{{IP: publicTestIP1, Port: 80}}}}), nil
		},
	})

	var wg sync.WaitGroup
	results := make([]string, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			s, serr := client.GetSession(context.Background(), false)
			if serr != nil {
				t.Errorf("GetSession[%d]: %v", idx, serr)
				return
			}
			results[idx] = string(s.SigSession)
		}(i)
	}
	time.Sleep(15 * time.Millisecond)
	close(gate)
	wg.Wait()

	if calls.Load() != 1 {
		t.Fatalf("singleflight failed: calls=%d want 1", calls.Load())
	}
	for i, r := range results {
		if r != "sig-1" {
			t.Fatalf("results[%d]=%q want sig-1", i, r)
		}
	}

	mu.Lock()
	now = now.Add(DefaultSessionTTL - time.Millisecond)
	mu.Unlock()
	s2, err := client.GetSession(context.Background(), false)
	if err != nil || string(s2.SigSession) != "sig-1" || calls.Load() != 1 {
		t.Fatalf("expected cache hit before TTL: err=%v calls=%d", err, calls.Load())
	}

	mu.Lock()
	now = now.Add(time.Millisecond)
	mu.Unlock()
	s3, err := client.GetSession(context.Background(), false)
	if err != nil || string(s3.SigSession) != "sig-2" || calls.Load() != 2 {
		t.Fatalf("expected refresh at TTL expiry: err=%v calls=%d", err, calls.Load())
	}

	client.InvalidateSession()
	s4, err := client.GetSession(context.Background(), false)
	if err != nil || string(s4.SigSession) != "sig-3" || calls.Load() != 3 {
		t.Fatalf("expected refresh after invalidate: err=%v calls=%d", err, calls.Load())
	}
}

func TestSessionCache_ForceRefreshBeatsLateStaleInflightAndSameTickFromCache(t *testing.T) {
	baseTime := time.Unix(1700002000, 0)

	// 1. 协程 A (forceRefresh=false) 晚于协程 B (forceRefresh=true) 完成时，绝不得用旧票据覆写新缓存
	enteredA := make(chan struct{})
	releaseA := make(chan struct{})
	var reqCount atomic.Int32
	raceClient := NewClient(ClientConfig{
		GetSelfUIN: func() uint64 { return 10001 },
		Now:        func() time.Time { return baseTime },
		SendSSO: func(_ context.Context, _ string, _ []byte) ([]byte, error) {
			idx := reqCount.Add(1)
			if idx == 1 {
				close(enteredA)
				<-releaseA
				return make0x6ff501Resp(t, []byte("sig-stale"), []byte("k"), []struct {
					serviceType uint32
					v4          []ServerEndpoint
					v6          []struct {
						raw  [16]byte
						port uint32
					}
				}{{serviceType: 10, v4: []ServerEndpoint{{IP: publicTestIP1, Port: 80}}}}), nil
			}
			return make0x6ff501Resp(t, []byte("sig-fresh"), []byte("k"), []struct {
				serviceType uint32
				v4          []ServerEndpoint
				v6          []struct {
					raw  [16]byte
					port uint32
				}
			}{{serviceType: 10, v4: []ServerEndpoint{{IP: publicTestIP1, Port: 80}}}}), nil
		},
	})

	doneA := make(chan error, 1)
	go func() {
		_, err := raceClient.GetSession(context.Background(), false)
		doneA <- err
	}()
	<-enteredA

	// 协程 B 并发强制刷新，抢先完成
	fresh, err := raceClient.GetSession(context.Background(), true)
	if err != nil || string(fresh.SigSession) != "sig-fresh" {
		t.Fatalf("forceRefresh failed: err=%v sess=%+v", err, fresh)
	}

	// 放行迟到的协程 A，等待其退出
	close(releaseA)
	if err := <-doneA; err != nil {
		t.Fatalf("stale call A failed: %v", err)
	}

	// 随后读取缓存必须仍为 sig-fresh，且不触发第 3 次 SSO 请求
	cached, err := raceClient.GetSession(context.Background(), false)
	if err != nil || string(cached.SigSession) != "sig-fresh" || reqCount.Load() != 2 {
		t.Fatalf("stale inflight overwrote fresh cache: got=%q calls=%d err=%v", string(cached.SigSession), reqCount.Load(), err)
	}

	// 2. Windows 粗粒度时钟同 tick（时钟完全不推进）下：预热后调 UploadWithSession 必须识别 fromCache=true 并自动刷新一次
	payload := bytes.Repeat([]byte{0x33}, 2500)
	var sameTickFetches atomic.Int32
	sameTickClient := NewClient(ClientConfig{
		GetSelfUIN: func() uint64 { return 10001 },
		Now:        func() time.Time { return baseTime }, // 固定不变，模拟同 tick CreatedAt == before
		SendSSO: func(_ context.Context, _ string, _ []byte) ([]byte, error) {
			n := sameTickFetches.Add(1)
			return make0x6ff501Resp(t, []byte("tick-sig-"+strconv.Itoa(int(n))), []byte("k"), []struct {
				serviceType uint32
				v4          []ServerEndpoint
				v6          []struct {
					raw  [16]byte
					port uint32
				}
			}{{serviceType: 10, v4: []ServerEndpoint{{IP: publicTestIP1, Port: 80}}}}), nil
		},
		Transport: func(_ context.Context, _ string, frame []byte, _ TransportMeta) ([]byte, error) {
			dec, _ := DecodeFrame(frame, nil)
			rh, _ := DecodeReqDataHighwayHead(dec.Head)
			if string(rh.MsgSegHead.ServiceTicket) == "tick-sig-1" {
				return makeHighwayAck(t, RespDataHighwayHead{ErrorCode: 323, AllowRetry: 0}), nil
			}
			return makeHighwayAck(t, RespDataHighwayHead{}), nil
		},
	})
	if _, err := sameTickClient.GetSession(context.Background(), false); err != nil {
		t.Fatalf("warmup sameTickClient: %v", err)
	}
	res, err := sameTickClient.UploadWithSession(context.Background(), UploadParams{
		ReaderAt:           bytes.NewReader(payload),
		FileSize:           int64(len(payload)),
		CommandID:          1004,
		ChunkSize:          2048,
		MaxRetriesPerChunk: 0,
		HasMaxRetries:      true,
	})
	if err != nil || res.ChunksUploaded != 2 || sameTickFetches.Load() != 2 {
		t.Fatalf("same-tick cached session did not auto-refresh: err=%v fetches=%d res=%+v", err, sameTickFetches.Load(), res)
	}

	// 3. 冷启动（非缓存命中 fromCache=false）首片失败绝不重复拉取第二次会话
	var coldFetches atomic.Int32
	coldClient := NewClient(ClientConfig{
		GetSelfUIN: func() uint64 { return 10001 },
		Now:        func() time.Time { return baseTime },
		SendSSO: func(_ context.Context, _ string, _ []byte) ([]byte, error) {
			coldFetches.Add(1)
			return make0x6ff501Resp(t, []byte("cold-sig"), []byte("k"), []struct {
				serviceType uint32
				v4          []ServerEndpoint
				v6          []struct {
					raw  [16]byte
					port uint32
				}
			}{{serviceType: 10, v4: []ServerEndpoint{{IP: publicTestIP1, Port: 80}}}}), nil
		},
		Transport: func(_ context.Context, _ string, _ []byte, _ TransportMeta) ([]byte, error) {
			return makeHighwayAck(t, RespDataHighwayHead{ErrorCode: 323, AllowRetry: 0}), nil
		},
	})
	if _, err := coldClient.UploadWithSession(context.Background(), UploadParams{
		ReaderAt:           bytes.NewReader(payload),
		FileSize:           int64(len(payload)),
		CommandID:          1004,
		MaxRetriesPerChunk: 0,
		HasMaxRetries:      true,
	}); !errors.Is(err, ErrUpload) {
		t.Fatalf("expected ErrUpload on cold session failure, got %v", err)
	}
	if coldFetches.Load() != 1 {
		t.Fatalf("cold session failure must not trigger redundant refresh, fetches=%d", coldFetches.Load())
	}
}

// ============================================================================
// 4. SSRF 防护、真实 httptest 端到端回归、isReset、节点切换与 sigSession 刷新
// ============================================================================

func TestUpload_SSRFBlocksPrivateAndMalformedEndpoints(t *testing.T) {
	payload := bytes.Repeat([]byte{0x42}, 4096)
	forbidden := []string{
		"127.0.0.1",
		"169.254.169.254",
		"10.0.0.1",
		"172.16.0.1",
		"192.168.1.1",
		"100.64.0.1",
		"0.0.0.0",
		"198.51.100.1",
		"::1",
		"::ffff:127.0.0.1",
		"fe80::1",
		"fc00::1",
		"2001:db8::1",
		"0177.0.0.1",
		"127.1",
		"0x7f.0.0.1",
		"fe80::1%eth0",
		"example.com",
	}

	var transportCalls atomic.Int32
	for _, ip := range forbidden {
		_, err := Upload(context.Background(), UploadParams{
			ReaderAt:  bytes.NewReader(payload),
			FileSize:  int64(len(payload)),
			UIN:       10001,
			CommandID: 1004,
			Ticket:    []byte("t"),
			Endpoint:  &ServerEndpoint{IP: ip, Port: 80},
			Transport: func(_ context.Context, _ string, _ []byte, _ TransportMeta) ([]byte, error) {
				transportCalls.Add(1)
				return makeHighwayAck(t, RespDataHighwayHead{}), nil
			},
		})
		if !errors.Is(err, ErrSSRF) {
			t.Fatalf("expected ErrSSRF for %q, got %v", ip, err)
		}
	}
	if transportCalls.Load() != 0 {
		t.Fatalf("SSRF blocked requests must never invoke transport, got %d calls", transportCalls.Load())
	}

	// 非法端口与协议
	for _, ep := range []ServerEndpoint{
		{IP: publicTestIP1, Port: 0},
		{IP: publicTestIP1, Port: 70000},
		{IP: publicTestIP1, Port: 80, Protocol: "ftp"},
	} {
		if _, err := ValidateEndpoint(ep, 10001, EndpointPolicy{}); !errors.Is(err, ErrSSRF) {
			t.Fatalf("ValidateEndpoint(%+v) expected ErrSSRF, got %v", ep, err)
		}
	}
}

func TestUpload_HTTPTestEndToEndAndRedirectBlocked(t *testing.T) {
	payload := make([]byte, 5000)
	for i := range payload {
		payload[i] = byte((i*17 + 3) & 0xff)
	}
	expectedDigests, err := StreamFileDigests(bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("StreamFileDigests: %v", err)
	}

	var (
		mu             sync.Mutex
		assembled      []byte
		seenSeqs       []uint32
		seenCacheAddrs []uint32
		seenCachePorts []uint32
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("unexpected method: %s", r.Method)
		}
		if r.URL.Path != "/cgi-bin/httpconn" || r.URL.Query().Get("htcmd") != "0x6FF0087" || r.URL.Query().Get("uin") != "10001" {
			t.Errorf("unexpected URL: %s", r.URL.String())
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/octet-stream" {
			t.Errorf("unexpected Content-Type: %q", ct)
		}
		raw, rerr := io.ReadAll(r.Body)
		if rerr != nil {
			t.Errorf("read body: %v", rerr)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		dec, derr := DecodeFrame(raw, nil)
		if derr != nil {
			t.Errorf("DecodeFrame: %v", derr)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		reqHead, herr := DecodeReqDataHighwayHead(dec.Head)
		if herr != nil {
			t.Errorf("DecodeReqDataHighwayHead: %v", herr)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		chunkMD5 := md5.Sum(dec.Body)
		if !bytes.Equal(reqHead.MsgSegHead.MD5, chunkMD5[:]) || !bytes.Equal(reqHead.MsgSegHead.FileMD5, expectedDigests.MD5[:]) {
			t.Errorf("MD5 mismatch in chunk")
		}

		mu.Lock()
		seenSeqs = append(seenSeqs, reqHead.MsgBaseHead.Seq)
		seenCacheAddrs = append(seenCacheAddrs, reqHead.MsgSegHead.CacheAddr)
		seenCachePorts = append(seenCachePorts, reqHead.MsgSegHead.CachePort)
		assembled = append(assembled, dec.Body...)
		chunkNum := len(seenSeqs)
		mu.Unlock()

		ack := makeHighwayAck(t, RespDataHighwayHead{
			MsgSegHead: &SegHead{
				CacheAddr:    0x0a0b0c0d,
				HasCacheAddr: true,
				CachePort:    8081,
				HasCachePort: true,
			},
			BytesRspExtendInfo: []byte("ack-" + strconv.Itoa(chunkNum)),
		})
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(ack)
	}))
	defer srv.Close()

	host, portStr, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatalf("SplitHostPort: %v", err)
	}
	port, _ := strconv.Atoi(portStr)

	// 默认 AllowPrivate=false 必须拦截本地 httptest 地址
	if _, err := Upload(context.Background(), UploadParams{
		ReaderAt:  bytes.NewReader(payload),
		FileSize:  int64(len(payload)),
		UIN:       10001,
		CommandID: 71,
		Ticket:    []byte("tkt"),
		Endpoint:  &ServerEndpoint{IP: host, Port: port, Protocol: "http"},
	}); !errors.Is(err, ErrSSRF) {
		t.Fatalf("default policy must block localhost httptest, got %v", err)
	}

	// 测试显式开启 AllowPrivate=true 走真实 netsec.NewWebhookHTTPClient 端到端上传
	tmpFile := filepath.Join(t.TempDir(), "upload.bin")
	if err := os.WriteFile(tmpFile, payload, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	res, err := Upload(context.Background(), UploadParams{
		FilePath:  tmpFile,
		UIN:       10001,
		CommandID: 71,
		Ticket:    []byte("ticket-1"),
		Endpoint:  &ServerEndpoint{IP: host, Port: port, Protocol: "http"},
		ChunkSize: 2048,
		StartSeq:  100,
		Policy:    EndpointPolicy{AllowPrivate: true},
	})
	if err != nil {
		t.Fatalf("Upload httptest failed: %v", err)
	}
	if res.ChunksUploaded != 3 || !bytes.Equal(assembled, payload) || string(res.RspExtendInfo) != "ack-3" {
		t.Fatalf("Upload httptest result mismatch: chunks=%d ext=%q", res.ChunksUploaded, string(res.RspExtendInfo))
	}
	if len(seenSeqs) != 3 || seenSeqs[0] != 100 || seenSeqs[1] != 101 || seenSeqs[2] != 102 {
		t.Fatalf("unexpected seqs: %v", seenSeqs)
	}
	// 验证 sticky cacheAddr / cachePort 从第 2 片开始透传
	if seenCacheAddrs[0] != 0 || seenCacheAddrs[1] != 0x0a0b0c0d || seenCachePorts[1] != 8081 {
		t.Fatalf("sticky cache not propagated: addrs=%v ports=%v", seenCacheAddrs, seenCachePorts)
	}

	// 验证 HTTP 302 重定向被严禁跟随
	var redirectTargetHits atomic.Int32
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirectTargetHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(makeHighwayAck(t, RespDataHighwayHead{}))
	}))
	defer targetSrv.Close()

	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL, http.StatusFound)
	}))
	defer redirSrv.Close()

	rHost, rPortStr, _ := net.SplitHostPort(strings.TrimPrefix(redirSrv.URL, "http://"))
	rPort, _ := strconv.Atoi(rPortStr)
	_, err = Upload(context.Background(), UploadParams{
		ReaderAt:  bytes.NewReader(payload),
		FileSize:  int64(len(payload)),
		UIN:       10001,
		CommandID: 71,
		Ticket:    []byte("tkt"),
		Endpoint:  &ServerEndpoint{IP: rHost, Port: rPort, Protocol: "http"},
		Policy:    EndpointPolicy{AllowPrivate: true},
	})
	if !errors.Is(err, ErrUpload) {
		t.Fatalf("expected ErrUpload on 302 redirect, got %v", err)
	}
	if redirectTargetHits.Load() != 0 {
		t.Fatalf("redirect target must never be contacted, got %d hits", redirectTargetHits.Load())
	}

	// 验证超过 MaxRespBytes (1 MiB) 的恶意响应体被安全截断拒绝
	bigRespSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(bytes.Repeat([]byte{'A'}, int(MaxRespBytes)+64))
	}))
	defer bigRespSrv.Close()
	bHost, bPortStr, _ := net.SplitHostPort(strings.TrimPrefix(bigRespSrv.URL, "http://"))
	bPort, _ := strconv.Atoi(bPortStr)
	_, err = Upload(context.Background(), UploadParams{
		ReaderAt:  bytes.NewReader(payload),
		FileSize:  int64(len(payload)),
		UIN:       10001,
		CommandID: 71,
		Ticket:    []byte("tkt"),
		Endpoint:  &ServerEndpoint{IP: bHost, Port: bPort, Protocol: "http"},
		Policy:    EndpointPolicy{AllowPrivate: true},
	})
	if !errors.Is(err, ErrUpload) {
		t.Fatalf("expected ErrUpload on oversized response body, got %v", err)
	}
}

func TestUpload_RetriesIsResetFailoverAndSessionRefresh(t *testing.T) {
	payload := bytes.Repeat([]byte{0x5a}, 3000)

	// 1. allowRetry=1 重试成功
	attempts := 0
	_, err := Upload(context.Background(), UploadParams{
		ReaderAt:  bytes.NewReader(payload),
		FileSize:  int64(len(payload)),
		UIN:       10001,
		CommandID: 71,
		Ticket:    []byte("t"),
		Endpoint:  &ServerEndpoint{IP: publicTestIP1, Port: 80},
		ChunkSize: 8192,
		Transport: func(_ context.Context, _ string, _ []byte, _ TransportMeta) ([]byte, error) {
			attempts++
			if attempts == 1 {
				return makeHighwayAck(t, RespDataHighwayHead{ErrorCode: 5, AllowRetry: 1}), nil
			}
			return makeHighwayAck(t, RespDataHighwayHead{}), nil
		},
	})
	if err != nil || attempts != 2 {
		t.Fatalf("allowRetry=1 failed: err=%v attempts=%d", err, attempts)
	}

	// 2. allowRetry=0 立即失败
	noRetryAttempts := 0
	_, err = Upload(context.Background(), UploadParams{
		ReaderAt:  bytes.NewReader(payload),
		FileSize:  int64(len(payload)),
		UIN:       10001,
		CommandID: 71,
		Ticket:    []byte("t"),
		Endpoint:  &ServerEndpoint{IP: publicTestIP1, Port: 80},
		ChunkSize: 8192,
		Transport: func(_ context.Context, _ string, _ []byte, _ TransportMeta) ([]byte, error) {
			noRetryAttempts++
			return makeHighwayAck(t, RespDataHighwayHead{ErrorCode: 9, AllowRetry: 0}), nil
		},
	})
	var hwErr *Error
	if !errors.As(err, &hwErr) || hwErr.Code != ErrCodeUpload || hwErr.ErrorCode != 9 || noRetryAttempts != 1 {
		t.Fatalf("allowRetry=0 mismatch: err=%v attempts=%d", err, noRetryAttempts)
	}

	// 3. 第 2 片 isReset=1 回退 offset=0 并清空 chunksUploaded 与 stickyCache，重传成功
	resetFlowCalls := 0
	var seenOffsets []int64
	res, err := Upload(context.Background(), UploadParams{
		ReaderAt:  bytes.NewReader(payload),
		FileSize:  int64(len(payload)),
		UIN:       10001,
		CommandID: 71,
		Ticket:    []byte("t"),
		Endpoint:  &ServerEndpoint{IP: publicTestIP1, Port: 80},
		ChunkSize: 2048,
		Transport: func(_ context.Context, _ string, frame []byte, meta TransportMeta) ([]byte, error) {
			resetFlowCalls++
			seenOffsets = append(seenOffsets, meta.Offset)
			dec, _ := DecodeFrame(frame, nil)
			rh, _ := DecodeReqDataHighwayHead(dec.Head)
			if resetFlowCalls == 1 {
				return makeHighwayAck(t, RespDataHighwayHead{ErrorCode: 1, AllowRetry: 1}), nil
			}
			if resetFlowCalls == 2 {
				return makeHighwayAck(t, RespDataHighwayHead{
					MsgSegHead: &SegHead{CacheAddr: 0x11223344, HasCacheAddr: true, CachePort: 9000, HasCachePort: true},
				}), nil
			}
			if resetFlowCalls == 3 {
				if rh.MsgSegHead.CacheAddr != 0x11223344 {
					t.Errorf("expected sticky cache before reset")
				}
				return makeHighwayAck(t, RespDataHighwayHead{ErrorCode: 2, IsReset: 1}), nil
			}
			if resetFlowCalls == 4 && rh.MsgSegHead.CacheAddr != 0 {
				t.Errorf("sticky cache must be cleared after isReset")
			}
			return makeHighwayAck(t, RespDataHighwayHead{}), nil
		},
	})
	if err != nil || resetFlowCalls != 5 || res.ChunksUploaded != 2 {
		t.Fatalf("isReset recovery failed: err=%v calls=%d chunks=%v offsets=%v", err, resetFlowCalls, res, seenOffsets)
	}

	// 4. 连续 isReset=1 最多回退 2 次（共 3 次尝试后终止）
	resetCapAttempts := 0
	_, err = Upload(context.Background(), UploadParams{
		ReaderAt:           bytes.NewReader(payload),
		FileSize:           int64(len(payload)),
		UIN:                10001,
		CommandID:          71,
		Ticket:             []byte("t"),
		Endpoint:           &ServerEndpoint{IP: publicTestIP1, Port: 80},
		ChunkSize:          8192,
		MaxRetriesPerChunk: 0,
		HasMaxRetries:      true,
		Transport: func(_ context.Context, _ string, _ []byte, _ TransportMeta) ([]byte, error) {
			resetCapAttempts++
			return makeHighwayAck(t, RespDataHighwayHead{ErrorCode: 7, IsReset: 1}), nil
		},
	})
	if !errors.Is(err, ErrUpload) || resetCapAttempts != 3 {
		t.Fatalf("isReset cap mismatch: err=%v attempts=%d want 3", err, resetCapAttempts)
	}

	// 5. offset==0 失败切换备用安全节点（忽略私网，最多试 3 个节点）
	var triedHosts []string
	_, err = Upload(context.Background(), UploadParams{
		ReaderAt:  bytes.NewReader(payload),
		FileSize:  int64(len(payload)),
		UIN:       10001,
		CommandID: 1002,
		Ticket:    []byte("tkt"),
		Endpoints: []ServerEndpoint{
			{IP: "127.0.0.1", Port: 80},
			{IP: publicTestIP1, Port: 80},
			{IP: publicTestIP2, Port: 80},
			{IP: publicTestIP3, Port: 80},
			{IP: publicTestIP4, Port: 80},
		},
		MaxRetriesPerChunk: 0,
		HasMaxRetries:      true,
		Transport: func(_ context.Context, _ string, _ []byte, meta TransportMeta) ([]byte, error) {
			triedHosts = append(triedHosts, meta.Endpoint.IP)
			return makeHighwayAck(t, RespDataHighwayHead{ErrorCode: 323, AllowRetry: 0}), nil
		},
	})
	if !errors.Is(err, ErrUpload) {
		t.Fatalf("expected ErrUpload after 3 endpoint failovers, got %v", err)
	}
	if len(triedHosts) != 3 || triedHosts[0] != publicTestIP1 || triedHosts[1] != publicTestIP2 || triedHosts[2] != publicTestIP3 {
		t.Fatalf("unexpected failover hosts: %v", triedHosts)
	}

	// 6. offset > 0 失败时绝不切换备用节点
	var midFailHosts []string
	_, err = Upload(context.Background(), UploadParams{
		ReaderAt:  bytes.NewReader(payload),
		FileSize:  int64(len(payload)),
		UIN:       10001,
		CommandID: 1002,
		Ticket:    []byte("tkt"),
		Endpoints: []ServerEndpoint{
			{IP: publicTestIP1, Port: 80},
			{IP: publicTestIP2, Port: 80},
		},
		ChunkSize:          2048,
		MaxRetriesPerChunk: 0,
		HasMaxRetries:      true,
		Transport: func(_ context.Context, _ string, _ []byte, meta TransportMeta) ([]byte, error) {
			midFailHosts = append(midFailHosts, meta.Endpoint.IP)
			if meta.Offset > 0 {
				return makeHighwayAck(t, RespDataHighwayHead{ErrorCode: 500, AllowRetry: 0}), nil
			}
			return makeHighwayAck(t, RespDataHighwayHead{}), nil
		},
	})
	if !errors.Is(err, ErrUpload) {
		t.Fatalf("expected ErrUpload on offset>0 failure, got %v", err)
	}
	if len(midFailHosts) != 2 || midFailHosts[0] != publicTestIP1 || midFailHosts[1] != publicTestIP1 {
		t.Fatalf("must not failover when offset > 0: hosts=%v", midFailHosts)
	}

	// 7. 旧缓存 sigSession 在双端点均于 offset==0 失败后自动刷新一次重试成功
	now := time.Unix(1700001000, 0)
	sessionFetches := 0
	var seenTickets []string
	client := NewClient(ClientConfig{
		GetSelfUIN: func() uint64 { return 10001 },
		Now:        func() time.Time { return now },
		SendSSO: func(_ context.Context, cmd string, _ []byte) ([]byte, error) {
			sessionFetches++
			return make0x6ff501Resp(t, []byte("sig-"+strconv.Itoa(sessionFetches)), []byte("k"), []struct {
				serviceType uint32
				v4          []ServerEndpoint
				v6          []struct {
					raw  [16]byte
					port uint32
				}
			}{{
				serviceType: 10,
				v4: []ServerEndpoint{
					{IP: publicTestIP1, Port: 80},
					{IP: publicTestIP2, Port: 80},
				},
			}}), nil
		},
		Transport: func(_ context.Context, _ string, frame []byte, _ TransportMeta) ([]byte, error) {
			dec, _ := DecodeFrame(frame, nil)
			rh, _ := DecodeReqDataHighwayHead(dec.Head)
			tkt := string(rh.MsgSegHead.ServiceTicket)
			seenTickets = append(seenTickets, tkt)
			if tkt == "sig-1" {
				return makeHighwayAck(t, RespDataHighwayHead{ErrorCode: 323, AllowRetry: 0}), nil
			}
			return makeHighwayAck(t, RespDataHighwayHead{}), nil
		},
	})
	// 预热旧会话，推进时钟模拟命中旧缓存
	if _, err := client.GetSession(context.Background(), false); err != nil {
		t.Fatalf("warmup GetSession: %v", err)
	}
	now = now.Add(time.Minute)

	upRes, err := client.UploadWithSession(context.Background(), UploadParams{
		ReaderAt:           bytes.NewReader(payload),
		FileSize:           int64(len(payload)),
		CommandID:          1004,
		ChunkSize:          2048,
		MaxRetriesPerChunk: 0,
		HasMaxRetries:      true,
	})
	if err != nil {
		t.Fatalf("UploadWithSession auto refresh failed: %v", err)
	}
	if sessionFetches != 2 || upRes.ChunksUploaded != 2 {
		t.Fatalf("expected 2 session fetches and 2 chunks, got fetches=%d chunks=%d", sessionFetches, upRes.ChunksUploaded)
	}
	wantTickets := []string{"sig-1", "sig-1", "sig-2", "sig-2"}
	if strings.Join(seenTickets, ",") != strings.Join(wantTickets, ",") {
		t.Fatalf("seenTickets=%v want %v", seenTickets, wantTickets)
	}

	// 8. 额外边界不变量：
	// (a) 空文件拒绝
	if _, err := Upload(context.Background(), UploadParams{
		ReaderAt:  bytes.NewReader(nil),
		FileSize:  0,
		UIN:       10001,
		CommandID: 71,
		Ticket:    []byte("t"),
		Endpoint:  &ServerEndpoint{IP: publicTestIP1, Port: 80},
	}); !errors.Is(err, ErrUpload) {
		t.Fatalf("expected ErrUpload for empty file, got %v", err)
	}

	// (b) RefreshSession 若返回私网节点，必须被 SSRF 策略拦截（不绕过 AllowPrivate=false）
	refreshCalled := 0
	_, err = Upload(context.Background(), UploadParams{
		ReaderAt:           bytes.NewReader(payload),
		FileSize:           int64(len(payload)),
		UIN:                10001,
		CommandID:          1004,
		Ticket:             []byte("old"),
		Endpoint:           &ServerEndpoint{IP: publicTestIP1, Port: 80},
		MaxRetriesPerChunk: 0,
		HasMaxRetries:      true,
		Transport: func(_ context.Context, _ string, _ []byte, _ TransportMeta) ([]byte, error) {
			return makeHighwayAck(t, RespDataHighwayHead{ErrorCode: 323, AllowRetry: 0}), nil
		},
		RefreshSession: func(_ context.Context) ([]byte, []ServerEndpoint, error) {
			refreshCalled++
			return []byte("new"), []ServerEndpoint{{IP: "127.0.0.1", Port: 80}}, nil
		},
	})
	if !errors.Is(err, ErrSSRF) || refreshCalled != 1 {
		t.Fatalf("refreshed private endpoint must trigger ErrSSRF once: err=%v calls=%d", err, refreshCalled)
	}

	// (c) offset > 0 失败绝不触发 RefreshSession
	midRefreshCalled := 0
	_, err = Upload(context.Background(), UploadParams{
		ReaderAt:           bytes.NewReader(payload),
		FileSize:           int64(len(payload)),
		UIN:                10001,
		CommandID:          1004,
		Ticket:             []byte("old"),
		Endpoint:           &ServerEndpoint{IP: publicTestIP1, Port: 80},
		ChunkSize:          2048,
		MaxRetriesPerChunk: 0,
		HasMaxRetries:      true,
		Transport: func(_ context.Context, _ string, _ []byte, meta TransportMeta) ([]byte, error) {
			if meta.Offset > 0 {
				return makeHighwayAck(t, RespDataHighwayHead{ErrorCode: 500, AllowRetry: 0}), nil
			}
			return makeHighwayAck(t, RespDataHighwayHead{}), nil
		},
		RefreshSession: func(_ context.Context) ([]byte, []ServerEndpoint, error) {
			midRefreshCalled++
			return []byte("new"), nil, nil
		},
	})
	if !errors.Is(err, ErrUpload) || midRefreshCalled != 0 {
		t.Fatalf("must not refresh session when offset > 0: err=%v refreshCalls=%d", err, midRefreshCalled)
	}

	// (d) 公网 IPv6 端点 URL 格式化校验
	checkedV6, err := ValidateEndpoint(ServerEndpoint{IP: "2606:4700:4700::1111", Port: 443}, 10001, EndpointPolicy{})
	if err != nil {
		t.Fatalf("ValidateEndpoint public IPv6 failed: %v", err)
	}
	if checkedV6.URL != "https://[2606:4700:4700::1111]:443/cgi-bin/httpconn?htcmd=0x6FF0087&uin=10001" {
		t.Fatalf("unexpected IPv6 URL: %s", checkedV6.URL)
	}
}

// ============================================================================
// 5. NTV2 常量映射、HighwayExt、CommonElem #53 与 rkey 防跨源泄露校验
// ============================================================================

func TestNTV2SpecsExtCommonElemAndOIDB(t *testing.T) {
	specs := []struct {
		kind     MediaKind
		chat     ChatType
		upCmd    string
		dlCmd    string
		cid      uint32
		thumbCid uint32
		biz      uint32
		elemBiz  uint32
	}{
		{MediaKindImage, ChatTypeC2C, CmdC2CPicUpload, CmdC2CPicDownload, 1003, 0, 1, 10},
		{MediaKindImage, ChatTypeGroup, CmdGroupPicUpload, CmdGroupPicDownload, 1004, 0, 1, 20},
		{MediaKindRecord, ChatTypeC2C, CmdC2CPttUpload, CmdC2CPttDownload, 1007, 0, 3, 12},
		{MediaKindRecord, ChatTypeGroup, CmdGroupPttUpload, CmdGroupPttDownload, 1008, 0, 3, 22},
		{MediaKindVideo, ChatTypeC2C, CmdC2CVideoUpload, CmdC2CVideoDownload, 1001, 1005, 2, 11},
		{MediaKindVideo, ChatTypeGroup, CmdGroupVideoUpload, CmdGroupVideoDownload, 1002, 1006, 2, 21},
	}
	for _, tc := range specs {
		got, err := GetNTV2MediaSpec(tc.kind, tc.chat)
		if err != nil {
			t.Fatalf("GetNTV2MediaSpec(%s,%d): %v", tc.kind, tc.chat, err)
		}
		if got.UploadCmd != tc.upCmd || got.DownloadCmd != tc.dlCmd ||
			got.HighwayCmdID != tc.cid || got.ThumbHighwayCmdID != tc.thumbCid ||
			got.BusinessType != tc.biz || got.ElemBusinessType != tc.elemBiz {
			t.Fatalf("spec(%s,%d) mismatch: %+v", tc.kind, tc.chat, got)
		}
	}
	if _, err := GetNTV2MediaSpec(MediaKindFile, ChatTypeGroup); err == nil {
		t.Fatal("expected error for unsupported MediaKindFile in GetNTV2MediaSpec")
	}

	// NTV2RichMediaHighwayExt 编解码往返（主文件 bodyIndex=0 与缩略图 bodyIndex=1）
	msgInfoDual := pb.NewWriter().
		Message(1, func(b *pb.Writer) {
			b.Message(1, func(idx *pb.Writer) { idx.String(2, "uuid-video-main") })
		}).
		Message(1, func(b *pb.Writer) {
			b.Message(1, func(idx *pb.Writer) { idx.String(2, "uuid-video-thumb") }).Bool(5, true)
		}).Bytes()

	if IsMsgInfoBodyFileExist(msgInfoDual, 0) || !IsMsgInfoBodyFileExist(msgInfoDual, 1) {
		t.Fatal("IsMsgInfoBodyFileExist mismatch")
	}

	blocks := [][]byte{bytes.Repeat([]byte{0x11}, 20), bytes.Repeat([]byte{0x22}, 20), bytes.Repeat([]byte{0x33}, 20)}
	extRaw := BuildNTV2HighwayExtendInfo(NTV2HighwayExtParams{
		UKey:       "uk-vid",
		MsgInfoRaw: msgInfoDual,
		SHA1Blocks: blocks,
		Endpoints: []ServerEndpoint{
			{IP: publicTestIP1, Port: 80, Family: 4},
			{IP: publicTestIP2, Port: 443, Family: 4},
		},
		BodyIndex: 0,
	})
	extDec, err := DecodeNTV2HighwayExtendInfo(extRaw)
	if err != nil {
		t.Fatalf("DecodeNTV2HighwayExtendInfo: %v", err)
	}
	if extDec.FileUUID != "uuid-video-main" || extDec.UKey != "uk-vid" ||
		len(extDec.Endpoints) != 2 || len(extDec.MsgInfoBodies) != 2 ||
		extDec.BlockSize != Sha1BlockSize || len(extDec.FileSHA1s) != 3 {
		t.Fatalf("NTV2HighwayExt mismatch: %+v", extDec)
	}
	for i := range blocks {
		if !bytes.Equal(extDec.FileSHA1s[i], blocks[i]) {
			t.Fatalf("fileSha1[%d] mismatch", i)
		}
	}

	extThumbRaw := BuildNTV2HighwayExtendInfo(NTV2HighwayExtParams{
		UKey:       "uk-thumb",
		MsgInfoRaw: msgInfoDual,
		SHA1:       bytes.Repeat([]byte{0x44}, 20),
		Endpoints:  []ServerEndpoint{{IP: publicTestIP1, Port: 80, Family: 4}},
		BodyIndex:  1,
	})
	extThumb, err := DecodeNTV2HighwayExtendInfo(extThumbRaw)
	if err != nil || extThumb.FileUUID != "uuid-video-thumb" || len(extThumb.FileSHA1s) != 1 {
		t.Fatalf("thumb ext mismatch: err=%v ext=%+v", err, extThumb)
	}

	// CommonElem #53 往返（NTV2 与 file）
	ntElemRaw, err := BuildUploadedMediaElem(UploadedMediaElemInput{
		Kind:         MediaKindImage,
		BusinessType: 20,
		MsgInfoRaw:   msgInfoDual,
	})
	if err != nil {
		t.Fatalf("BuildUploadedMediaElem(image): %v", err)
	}
	ntElem, err := DecodeCommonElem53(ntElemRaw)
	if err != nil || ntElem.ServiceType != CommonElemServiceNTV2 || ntElem.BusinessType != 20 || !bytes.Equal(ntElem.PbElem, msgInfoDual) {
		t.Fatalf("DecodeCommonElem53(image) mismatch: err=%v elem=%+v", err, ntElem)
	}

	fileElemRaw, err := BuildUploadedMediaElem(UploadedMediaElemInput{
		Kind:     MediaKindFile,
		FileName: "a.txt",
		FileID:   "/a.txt",
	})
	if err != nil {
		t.Fatalf("BuildUploadedMediaElem(file): %v", err)
	}
	fileElem, err := DecodeCommonElem53(fileElemRaw)
	if err != nil || fileElem.ServiceType != CommonElemServiceFile || fileElem.BusinessType != 0 {
		t.Fatalf("DecodeCommonElem53(file) mismatch: err=%v elem=%+v", err, fileElem)
	}
	innerFile, err := pb.Decode(fileElem.PbElem)
	if err != nil {
		t.Fatalf("decode file inner: %v", err)
	}
	if fn, _ := innerFile.String(1); fn != "a.txt" {
		t.Fatalf("file inner name=%q want a.txt", fn)
	}
	if fid, _ := innerFile.String(2); fid != "/a.txt" {
		t.Fatalf("file inner id=%q want /a.txt", fid)
	}

	// NTV2 Upload / Download & 0x9067_202 rkey 线格式验证
	upCmd, _, upPkt, err := EncodeNTV2UploadRequest(NTV2UploadRequest{
		Kind:     MediaKindImage,
		ChatType: ChatTypeGroup,
		PeerID:   800001,
		File: NTV2UploadFileInfo{
			FileSize:  12,
			MD5Hex:    strings.Repeat("00", 16),
			SHA1Hex:   strings.Repeat("11", 20),
			FileName:  "a.png",
			PicFormat: 1001,
		},
	})
	if err != nil || upCmd != CmdGroupPicUpload {
		t.Fatalf("EncodeNTV2UploadRequest: cmd=%s err=%v", upCmd, err)
	}
	upOuter, _ := pb.Decode(upPkt)
	upBodyBytes, _ := upOuter.Bytes(4)
	upInner, _ := pb.Decode(upBodyBytes)
	if !upInner.Has(2) || upInner.Has(3) {
		t.Fatal("NTV2 upload body must use field 2, not field 3")
	}

	upRespBody := pb.NewWriter().Message(2, func(up *pb.Writer) {
		up.String(1, "main-ukey").Varint(2, 3600).
			Message(10, func(sf *pb.Writer) { sf.Varint(1, 100).String(2, "thumb-ukey-f10") })
	}).Bytes()
	upDec, err := DecodeNTV2UploadResponse(MediaKindVideo, ChatTypeGroup, makeOIDBResp(0x11ea, 100, upRespBody, 0, ""))
	if err != nil || upDec.UKey != "main-ukey" || upDec.SubFileUKeys[100] != "thumb-ukey-f10" {
		t.Fatalf("DecodeNTV2UploadResponse mismatch: err=%v dec=%+v", err, upDec)
	}

	// NTV2 Download 请求线格式验证（f3, store_id=5）
	dlCmd, _, dlPkt, err := EncodeNTV2DownloadRequest(NTV2DownloadRequest{
		Kind:     MediaKindRecord,
		ChatType: ChatTypeGroup,
		PeerID:   800001,
		FileUUID: "uuid-ptt-1",
	})
	if err != nil || dlCmd != CmdGroupPttDownload {
		t.Fatalf("EncodeNTV2DownloadRequest: cmd=%s err=%v", dlCmd, err)
	}
	dlOuter, _ := pb.Decode(dlPkt)
	dlBodyBytes, _ := dlOuter.Bytes(4)
	dlInner, _ := pb.Decode(dlBodyBytes)
	if dlInner.Has(2) || !dlInner.Has(3) {
		t.Fatal("NTV2 download body must use field 3, not field 2")
	}
	dlSub, _ := dlInner.Message(3)
	dlNode, _ := dlSub.Message(1)
	if storeID, _ := dlNode.Uint32(3); storeID != 5 {
		t.Fatalf("NTV2 download store_id=%d want 5", storeID)
	}

	// rkey 0x9067_202 请求线格式与倒序响应解析
	rkReqOuter, _ := pb.Decode(EncodeGetRkeyRequest())
	if isUID, _ := rkReqOuter.Uint32(12); isUID != 1 {
		t.Fatalf("0x9067_202 must set isUid=1 (f12), got %d", isUID)
	}
	rkResp := makeOIDBResp(0x9067, 202, pb.NewWriter().Message(4, func(r *pb.Writer) {
		r.Message(1, func(i *pb.Writer) { i.String(1, "&rkey=G_FIRST").Varint(2, 600).Varint(5, 20) })
		r.Message(1, func(i *pb.Writer) { i.String(1, "&rkey=P_SECOND").Varint(2, 600).Varint(5, 10) })
	}).Bytes(), 0, "")
	rkDec, err := DecodeGetRkeyResponse(rkResp, time.Unix(1700000000, 0))
	if err != nil || rkDec.GroupKey != "&rkey=G_FIRST" || rkDec.PrivateKey != "&rkey=P_SECOND" {
		t.Fatalf("DecodeGetRkeyResponse mismatch: err=%v dec=%+v", err, rkDec)
	}
}

func TestRkeyDomainLeakPrevention(t *testing.T) {
	trusted := []string{
		"https://multimedia.nt.qq.com.cn/download?appid=1407",
		"https://sub.nt.qq.com.cn:443/download",
		"https://nt.qq.com.cn/download",
		"https://a.b.nt.qq.com.cn/download?appid=1407&notrkey=1#frag",
	}
	for _, u := range trusted {
		if !IsTrustedNTV2MediaURL(u) {
			t.Fatalf("expected trusted URL: %s", u)
		}
		if !NeedsNTV2Rkey(u) {
			t.Fatalf("expected NeedsNTV2Rkey=true for %s", u)
		}
	}

	// 跨源、明文 HTTP、带凭据、非 443 端口、非 /download 路径、路径穿越、控制字符、IP 字面量均必须拒绝
	untrusted := []string{
		"http://multimedia.nt.qq.com.cn/download?x=1",
		"https://evil.example/download?x=1",
		"https://multimedia.nt.qq.com.cn.evil.example/download?x=1",
		"https://evilnt.qq.com.cn/download?x=1",
		"https://user:pass@multimedia.nt.qq.com.cn/download?x=1",
		"https://user@multimedia.nt.qq.com.cn/download?x=1",
		"https://multimedia.nt.qq.com.cn:8443/download?x=1",
		"https://" + publicTestIP1 + "/download?x=1",
		"https://multimedia.nt.qq.com.cn/other?x=1",
		"https://multimedia.nt.qq.com.cn/download/extra?x=1",
		"https://multimedia.nt.qq.com.cn/a/../download?x=1",
		"https://multimedia.nt.qq.com.cn//download?x=1",
		"https://multimedia.nt.qq.com.cn/download\n",
		"https://.nt.qq.com.cn/download",
		"https://nt.qq.com.cn./download",
		"https:multimedia.nt.qq.com.cn/download",
	}
	for _, bad := range untrusted {
		if IsTrustedNTV2MediaURL(bad) {
			t.Fatalf("must reject untrusted URL: %q", bad)
		}
		if NeedsNTV2Rkey(bad) {
			t.Fatalf("NeedsNTV2Rkey must be false for %q", bad)
		}
		if got := AppendRkeyToURL(bad, "&rkey=SECRET"); got != bad {
			t.Fatalf("AppendRkeyToURL leaked rkey onto %q -> %q", bad, got)
		}
	}

	// 正常追加与保留 fragment，且不覆盖已有 rkey
	got := AppendRkeyToURL("https://multimedia.nt.qq.com.cn/download?appid=1407&notrkey=1#frag", "&rkey=GRP1")
	want := "https://multimedia.nt.qq.com.cn/download?appid=1407&notrkey=1&rkey=GRP1#frag"
	if got != want {
		t.Fatalf("AppendRkeyToURL got %q want %q", got, want)
	}
	keep := "https://multimedia.nt.qq.com.cn/download?appid=1407&rkey=KEEP#frag"
	if gotKeep := AppendRkeyToURL(keep, "&rkey=NEW"); gotKeep != keep {
		t.Fatalf("AppendRkeyToURL overwrote existing rkey: got %q", gotKeep)
	}

	// NTV2 下载响应：受信任域名自动拼 rkey，非白名单域名绝不拼 rkey，私网 IP 直接 SSRF 拦截
	okDlResp := makeOIDBResp(0x11c4, 200, pb.NewWriter().
		Message(1, func(rh *pb.Writer) {
			rh.Message(1, func(c *pb.Writer) { c.Varint(1, 2).Varint(2, 200) }).String(3, "success")
		}).
		Message(3, func(d *pb.Writer) {
			d.String(1, "&rkey=OK").Message(3, func(i *pb.Writer) {
				i.String(1, "multimedia.nt.qq.com.cn").String(2, "/download?appid=1407&fileid=f1")
			})
		}).Bytes(), 0, "")
	v3Dl, err := DecodeNTV2DownloadResponse(MediaKindImage, ChatTypeGroup, okDlResp)
	if err != nil || v3Dl.URL != "https://multimedia.nt.qq.com.cn/download?appid=1407&fileid=f1&rkey=OK" {
		t.Fatalf("DecodeNTV2DownloadResponse trusted failed: err=%v res=%+v", err, v3Dl)
	}

	evilDlResp := makeOIDBResp(0x11c4, 200, pb.NewWriter().
		Message(3, func(d *pb.Writer) {
			d.String(1, "&rkey=SECRET").Message(3, func(i *pb.Writer) {
				i.String(1, "evil.example").String(2, "/download?x=1")
			})
		}).Bytes(), 0, "")
	evilDl, err := DecodeNTV2DownloadResponse(MediaKindImage, ChatTypeGroup, evilDlResp)
	if err != nil || evilDl.URL != "https://evil.example/download?x=1" {
		t.Fatalf("DecodeNTV2DownloadResponse leaked rkey to evil host: err=%v res=%+v", err, evilDl)
	}

	privDlResp := makeOIDBResp(0x11c4, 200, pb.NewWriter().
		Message(3, func(d *pb.Writer) {
			d.String(1, "&rkey=SECRET").Message(3, func(i *pb.Writer) {
				i.String(1, "127.0.0.1").String(2, "/download?x=1")
			})
		}).Bytes(), 0, "")
	if _, err := DecodeNTV2DownloadResponse(MediaKindImage, ChatTypeGroup, privDlResp); !errors.Is(err, ErrSSRF) {
		t.Fatalf("expected ErrSSRF for private download host, got %v", err)
	}
}
