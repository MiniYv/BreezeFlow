// Package highway 实现腾讯 NTQQ Highway 二进制分块上传协议、FIPS 180-4 Sha1Stream
// 1 MiB 中间态分块哈希、SSRF 守卫与 NTV2 RichMedia 富媒体协议编解码。
package highway

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
)

const (
	// Sha1BlockSize 为腾讯 Highway NTV2RichMediaHighwayExt.hash.fileSha1 要求的分块步长（1 MiB = 16384 * 64 B）。
	Sha1BlockSize = 1024 * 1024
	// Sha1DigestBytes 为 SHA-1 摘要及内部链接状态字节数。
	Sha1DigestBytes = 20

	sha1CompressBlockBytes = 64

	sha1InitH0 uint32 = 0x67452301
	sha1InitH1 uint32 = 0xefcdab89
	sha1InitH2 uint32 = 0x98badcfe
	sha1InitH3 uint32 = 0x10325476
	sha1InitH4 uint32 = 0xc3d2e1f0
)

// Sha1Stream 为纯 Go FIPS 180-4 增量流式 SHA-1 状态机，复用固定 [80]uint32 工作区，
// 支持在不破坏当前流状态的前提下导出未 finalize 的内部链接变量 (h0..h4) 与最终摘要。
type Sha1Stream struct {
	initialized bool
	h           [5]uint32
	block       [sha1CompressBlockBytes]byte
	blockLen    int
	totalBytes  uint64
	w           [80]uint32
}

// NewSha1Stream 创建并初始化一个新的 Sha1Stream。
func NewSha1Stream() *Sha1Stream {
	s := &Sha1Stream{}
	s.Reset()
	return s
}

func (s *Sha1Stream) ensureInit() {
	if !s.initialized {
		s.Reset()
	}
}

// Reset 重置内部状态到 FIPS 180-4 初始向量。
func (s *Sha1Stream) Reset() {
	s.h[0] = sha1InitH0
	s.h[1] = sha1InitH1
	s.h[2] = sha1InitH2
	s.h[3] = sha1InitH3
	s.h[4] = sha1InitH4
	s.blockLen = 0
	s.totalBytes = 0
	s.initialized = true
}

func (s *Sha1Stream) compressBlock(src []byte) {
	// 边界检查消除提示：压缩块固定为 64 字节。
	_ = src[63]
	w := &s.w
	for i := 0; i < 16; i++ {
		w[i] = binary.BigEndian.Uint32(src[i*4 : i*4+4])
	}
	for i := 16; i < 80; i++ {
		w[i] = bits.RotateLeft32(w[i-3]^w[i-8]^w[i-14]^w[i-16], 1)
	}

	a, b, c, d, e := s.h[0], s.h[1], s.h[2], s.h[3], s.h[4]

	for i := 0; i < 20; i++ {
		f := (b & c) | ((^b) & d)
		temp := bits.RotateLeft32(a, 5) + f + e + 0x5a827999 + w[i]
		e = d
		d = c
		c = bits.RotateLeft32(b, 30)
		b = a
		a = temp
	}
	for i := 20; i < 40; i++ {
		f := b ^ c ^ d
		temp := bits.RotateLeft32(a, 5) + f + e + 0x6ed9eba1 + w[i]
		e = d
		d = c
		c = bits.RotateLeft32(b, 30)
		b = a
		a = temp
	}
	for i := 40; i < 60; i++ {
		f := (b & c) | (b & d) | (c & d)
		temp := bits.RotateLeft32(a, 5) + f + e + 0x8f1bbcdc + w[i]
		e = d
		d = c
		c = bits.RotateLeft32(b, 30)
		b = a
		a = temp
	}
	for i := 60; i < 80; i++ {
		f := b ^ c ^ d
		temp := bits.RotateLeft32(a, 5) + f + e + 0xca62c1d6 + w[i]
		e = d
		d = c
		c = bits.RotateLeft32(b, 30)
		b = a
		a = temp
	}

	s.h[0] += a
	s.h[1] += b
	s.h[2] += c
	s.h[3] += d
	s.h[4] += e
}

// Update 向 SHA-1 流中增量喂入数据。
func (s *Sha1Stream) Update(data []byte) {
	s.ensureInit()
	n := len(data)
	if n == 0 {
		return
	}
	s.totalBytes += uint64(n)

	pos := 0
	if s.blockLen > 0 {
		need := sha1CompressBlockBytes - s.blockLen
		if n < need {
			copy(s.block[s.blockLen:], data)
			s.blockLen += n
			return
		}
		copy(s.block[s.blockLen:], data[:need])
		s.compressBlock(s.block[:])
		s.blockLen = 0
		pos = need
	}

	for pos+sha1CompressBlockBytes <= n {
		s.compressBlock(data[pos : pos+sha1CompressBlockBytes])
		pos += sha1CompressBlockBytes
	}

	if pos < n {
		s.blockLen = copy(s.block[:], data[pos:])
	}
}

// Write 实现 io.Writer 接口，直接委托给 Update。
func (s *Sha1Stream) Write(p []byte) (int, error) {
	s.Update(p)
	return len(p), nil
}

func writeStateWords(h [5]uint32, littleEndian bool) [Sha1DigestBytes]byte {
	var out [Sha1DigestBytes]byte
	if littleEndian {
		binary.LittleEndian.PutUint32(out[0:4], h[0])
		binary.LittleEndian.PutUint32(out[4:8], h[1])
		binary.LittleEndian.PutUint32(out[8:12], h[2])
		binary.LittleEndian.PutUint32(out[12:16], h[3])
		binary.LittleEndian.PutUint32(out[16:20], h[4])
	} else {
		binary.BigEndian.PutUint32(out[0:4], h[0])
		binary.BigEndian.PutUint32(out[4:8], h[1])
		binary.BigEndian.PutUint32(out[8:12], h[2])
		binary.BigEndian.PutUint32(out[12:16], h[3])
		binary.BigEndian.PutUint32(out[16:20], h[4])
	}
	return out
}

// Hash 导出当前未 finalize 的 20 字节内部状态向量 (h0..h4)，不破坏当前流状态。
// littleEndian=true 为小端字节序（腾讯 Highway 中间块格式）；false 为大端字节序。
func (s *Sha1Stream) Hash(littleEndian bool) [Sha1DigestBytes]byte {
	s.ensureInit()
	return writeStateWords(s.h, littleEndian)
}

// Final 执行标准 FIPS 180-4 填充与最终化，输出 20 字节 SHA-1 摘要；
// 通过保存并恢复 h0..h4 保证不破坏当前流状态，可随时继续 Update。
func (s *Sha1Stream) Final(littleEndian bool) [Sha1DigestBytes]byte {
	s.ensureInit()
	savedH := s.h

	var pad [128]byte
	remLen := s.blockLen
	if remLen > 0 {
		copy(pad[:remLen], s.block[:remLen])
	}
	pad[remLen] = 0x80

	padLen := 64
	if remLen >= 56 {
		padLen = 128
	}
	totalBits := s.totalBytes << 3
	binary.BigEndian.PutUint64(pad[padLen-8:padLen], totalBits)

	s.compressBlock(pad[:64])
	if padLen == 128 {
		s.compressBlock(pad[64:128])
	}
	out := writeStateWords(s.h, littleEndian)

	s.h = savedH
	return out
}

// Sha1BlockDigestAccumulator 按固定块步长（默认 1 MiB）收集严格早于 EOF 的
// 未 finalize SHA-1 中间链接状态（20B Little-Endian），并在末尾追加整文件 finalized
// SHA-1（20B Big-Endian）。借助 pendingBoundaryState 延迟落盘，保证任意切片边界
// 喂入结果逐字节一致。
type Sha1BlockDigestAccumulator struct {
	blockSize            int
	sha1                 Sha1Stream
	blocks               [][Sha1DigestBytes]byte
	bytesInBlock         int
	hasPending           bool
	pendingBoundaryState [Sha1DigestBytes]byte
	finished             bool
}

// NewSha1BlockDigestAccumulator 创建指定分块步长的累积器；blockSize 必须为正的 64 字节整数倍。
func NewSha1BlockDigestAccumulator(blockSize int) (*Sha1BlockDigestAccumulator, error) {
	if blockSize <= 0 || blockSize%sha1CompressBlockBytes != 0 {
		return nil, fmt.Errorf("highway: Sha1BlockDigestAccumulator blockSize 必须为正的 64 字节整数倍 (got %d)", blockSize)
	}
	acc := &Sha1BlockDigestAccumulator{
		blockSize: blockSize,
	}
	acc.sha1.Reset()
	return acc, nil
}

// NewDefaultSha1BlockDigestAccumulator 使用标准 1 MiB 步长创建累积器。
func NewDefaultSha1BlockDigestAccumulator() *Sha1BlockDigestAccumulator {
	acc := &Sha1BlockDigestAccumulator{
		blockSize: Sha1BlockSize,
	}
	acc.sha1.Reset()
	return acc
}

// Update 增量喂入数据切片。只有确认块边界之后仍有后续字节到达时，才将暂存的
// pendingBoundaryState 落盘到 blocks 列表，杜绝恰好落在 EOF 的多余中间态。
func (a *Sha1BlockDigestAccumulator) Update(chunk []byte) error {
	if a.finished {
		return errors.New("highway: Sha1BlockDigestAccumulator 已完成，不能继续 Update")
	}
	pos := 0
	n := len(chunk)
	for pos < n {
		if a.hasPending {
			a.blocks = append(a.blocks, a.pendingBoundaryState)
			a.hasPending = false
		}
		take := a.blockSize - a.bytesInBlock
		if rem := n - pos; rem < take {
			take = rem
		}
		a.sha1.Update(chunk[pos : pos+take])
		pos += take
		a.bytesInBlock += take
		if a.bytesInBlock == a.blockSize {
			a.pendingBoundaryState = a.sha1.Hash(true)
			a.hasPending = true
			a.bytesInBlock = 0
		}
	}
	return nil
}

// Write 实现 io.Writer 接口。
func (a *Sha1BlockDigestAccumulator) Write(p []byte) (int, error) {
	if err := a.Update(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Finish 结束流并返回最终的 fileSha1 列表（每项为独立 20 字节拷贝）。
// 若调用方已有外部（如 crypto/sha1）算出的 20 字节整文件 SHA-1，可通过 externalFinalSha1
// 直接传入避免重复 finalize。
func (a *Sha1BlockDigestAccumulator) Finish(externalFinalSha1 []byte) [][]byte {
	if !a.finished {
		a.finished = true
		// 丢弃恰好落在 EOF 的 pendingBoundaryState（例如体积为 N * 1 MiB 时保留 N-1 个中间态 + 1 个终态）。
		a.hasPending = false
		var tail [Sha1DigestBytes]byte
		if len(externalFinalSha1) == Sha1DigestBytes {
			copy(tail[:], externalFinalSha1)
		} else {
			tail = a.sha1.Final(false)
		}
		a.blocks = append(a.blocks, tail)
	}
	out := make([][]byte, len(a.blocks))
	for i := range a.blocks {
		cp := make([]byte, Sha1DigestBytes)
		copy(cp, a.blocks[i][:])
		out[i] = cp
	}
	return out
}

// ComputeSha1Blocks 一次性计算内存缓冲的 Highway fileSha1 数组，结果与流式
// Sha1BlockDigestAccumulator 逐字节完全一致。
func ComputeSha1Blocks(data []byte, blockSize int) ([][]byte, error) {
	acc, err := NewSha1BlockDigestAccumulator(blockSize)
	if err != nil {
		return nil, err
	}
	if err := acc.Update(data); err != nil {
		return nil, err
	}
	return acc.Finish(nil), nil
}
