package pb

import (
	"bytes"
	"errors"
	"math"
	"strings"
	"testing"
)

type lcg struct {
	state uint32
}

func newLCG(seed uint32) *lcg {
	return &lcg{state: seed}
}

func (r *lcg) next() uint32 {
	r.state = r.state*1664525 + 1013904223
	return r.state
}

func (r *lcg) nextU64() uint64 {
	return uint64(r.next())<<32 | uint64(r.next())
}

func requireDecodeErr(t *testing.T, err error, substr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected *DecodeError containing %q, got nil", substr)
	}
	var de *DecodeError
	if !errors.As(err, &de) {
		t.Fatalf("expected *DecodeError, got %T: %v", err, err)
	}
	if substr != "" && !strings.Contains(de.Error(), substr) {
		t.Fatalf("expected error containing %q, got %q", substr, de.Error())
	}
}

func TestRoundTripAllWireTypesAndBoundaries(t *testing.T) {
	w := NewWriter()
	w.Varint(1, 0xffffffff).
		Varint(2, math.MaxUint64).
		Int32(3, math.MinInt32).
		Int32(4, -1).
		Int64(5, math.MinInt64).
		Int64(6, math.MaxInt64).
		Sint32(7, -1).
		Sint32(8, math.MaxInt32).
		Sint32(9, math.MinInt32).
		Sint64(10, math.MinInt64).
		Sint64(11, math.MaxInt64).
		Bool(12, true).
		Bool(13, false).
		Fixed32(14, 0xdeadbeef).
		Fixed64(15, 0x0102030405060708).
		BytesField(16, []byte{1, 2}).
		BytesField(16, []byte{3, 4, 5}).
		String(17, "你好-MSF").
		String(17, "second").
		Message(18, func(sub *Writer) {
			sub.String(1, "inner").Varint(2, 42)
		}).
		PackedVarints(19, []uint64{1, 300, math.MaxUint64}).
		Varint(19, 7).
		Varint(999, 77)

	raw := w.Bytes()
	// 确认负数 int32 按 64 位二补码编码为 10 字节 varint
	negOneEncoded := NewWriter().Int32(1, -1).Bytes()
	wantNegOne := []byte{0x08, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01}
	if !bytes.Equal(negOneEncoded, wantNegOne) {
		t.Fatalf("int32(-1) wire mismatch: got %x, want %x", negOneEncoded, wantNegOne)
	}

	m, err := Decode(raw)
	if err != nil {
		t.Fatalf("Decode failed: %v", err)
	}

	if v, ok := m.Uint32(1); !ok || v != 0xffffffff {
		t.Fatalf("f1 got (%d,%v), want (0xffffffff,true)", v, ok)
	}
	if v, ok := m.Uint64(2); !ok || v != math.MaxUint64 {
		t.Fatalf("f2 got (%d,%v), want (MaxUint64,true)", v, ok)
	}
	if v, ok := m.Int32(3); !ok || v != math.MinInt32 {
		t.Fatalf("f3 got (%d,%v), want (MinInt32,true)", v, ok)
	}
	if v, ok := m.Int32(4); !ok || v != -1 {
		t.Fatalf("f4 got (%d,%v), want (-1,true)", v, ok)
	}
	if v, ok := m.Int64(5); !ok || v != math.MinInt64 {
		t.Fatalf("f5 got (%d,%v), want (MinInt64,true)", v, ok)
	}
	if v, ok := m.Int64(6); !ok || v != math.MaxInt64 {
		t.Fatalf("f6 got (%d,%v), want (MaxInt64,true)", v, ok)
	}
	if v, ok := m.Sint64(7); !ok || v != -1 {
		t.Fatalf("f7 got (%d,%v), want (-1,true)", v, ok)
	}
	if v, ok := m.Sint64(8); !ok || v != math.MaxInt32 {
		t.Fatalf("f8 got (%d,%v), want (MaxInt32,true)", v, ok)
	}
	if v, ok := m.Sint64(9); !ok || v != math.MinInt32 {
		t.Fatalf("f9 got (%d,%v), want (MinInt32,true)", v, ok)
	}
	if v, ok := m.Sint64(10); !ok || v != math.MinInt64 {
		t.Fatalf("f10 got (%d,%v), want (MinInt64,true)", v, ok)
	}
	if v, ok := m.Sint64(11); !ok || v != math.MaxInt64 {
		t.Fatalf("f11 got (%d,%v), want (MaxInt64,true)", v, ok)
	}
	if v, ok := m.Bool(12); !ok || !v {
		t.Fatalf("f12 got (%v,%v), want (true,true)", v, ok)
	}
	if v, ok := m.Bool(13); !ok || v {
		t.Fatalf("f13 got (%v,%v), want (false,true)", v, ok)
	}
	if v, ok := m.Fixed32(14); !ok || v != 0xdeadbeef {
		t.Fatalf("f14 got (%x,%v), want (deadbeef,true)", v, ok)
	}
	if v, ok := m.Fixed64(15); !ok || v != 0x0102030405060708 {
		t.Fatalf("f15 got (%x,%v), want (0102030405060708,true)", v, ok)
	}
	if b, ok := m.Bytes(16); !ok || !bytes.Equal(b, []byte{3, 4, 5}) {
		t.Fatalf("f16 last bytes got (%x,%v)", b, ok)
	}
	if rb := m.RepeatedBytes(16); len(rb) != 2 || !bytes.Equal(rb[0], []byte{1, 2}) || !bytes.Equal(rb[1], []byte{3, 4, 5}) {
		t.Fatalf("f16 repeated bytes mismatch: %v", rb)
	}
	if s, ok := m.String(17); !ok || s != "second" {
		t.Fatalf("f17 got (%q,%v)", s, ok)
	}
	if rs := m.RepeatedStrings(17); len(rs) != 2 || rs[0] != "你好-MSF" || rs[1] != "second" {
		t.Fatalf("f17 repeated strings mismatch: %v", rs)
	}
	sub, err := m.Message(18)
	if err != nil || sub == nil {
		t.Fatalf("f18 Message failed: %v", err)
	}
	if s, ok := sub.String(1); !ok || s != "inner" {
		t.Fatalf("f18.1 got (%q,%v)", s, ok)
	}
	if subs, err := m.Messages(18); err != nil || len(subs) != 1 {
		t.Fatalf("f18 Messages failed: len=%d err=%v", len(subs), err)
	}
	rep, err := m.RepeatedUint64(19)
	if err != nil {
		t.Fatalf("f19 RepeatedUint64 failed: %v", err)
	}
	wantRep := []uint64{1, 300, math.MaxUint64, 7}
	if len(rep) != len(wantRep) {
		t.Fatalf("f19 len=%d want %d", len(rep), len(wantRep))
	}
	for i := range wantRep {
		if rep[i] != wantRep[i] {
			t.Fatalf("f19[%d]=%d want %d", i, rep[i], wantRep[i])
		}
	}
	if !m.Has(999) || m.Has(998) {
		t.Fatalf("Has mismatch")
	}
	if len(m.All(16)) != 2 {
		t.Fatalf("All(16) len=%d want 2", len(m.All(16)))
	}
	if len(m.Fields()) != 23 {
		t.Fatalf("Fields() len=%d want 23", len(m.Fields()))
	}

	// Absent message returns (nil, nil)
	if absent, err := m.Message(12345); err != nil || absent != nil {
		t.Fatalf("absent Message got (%v,%v), want (nil,nil)", absent, err)
	}

	// Writer.Reset independence
	w.Reset()
	w.Varint(1, 5)
	if bytes.Equal(raw, w.Bytes()) {
		t.Fatalf("Reset must not alias prior Bytes() slice")
	}
}

func TestExhaustive10ByteVarintAndWireRejection(t *testing.T) {
	// 穷举第 10 字节 0x00..0xff
	prefix := []byte{0x08, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}
	for b := 0; b <= 0xff; b++ {
		if b <= 0x01 {
			buf := append(append([]byte{}, prefix...), byte(b))
			m, err := Decode(buf)
			if err != nil {
				t.Fatalf("10th byte 0x%02x must be valid, got err: %v", b, err)
			}
			got, ok := m.Uint64(1)
			want := uint64(0x7fffffffffffffff)
			if b == 1 {
				want = math.MaxUint64
			}
			if !ok || got != want {
				t.Fatalf("10th byte 0x%02x got (%x,%v), want (%x,true)", b, got, ok, want)
			}
		} else if b <= 0x7f {
			buf := append(append([]byte{}, prefix...), byte(b))
			_, err := Decode(buf)
			requireDecodeErr(t, err, "overflows uint64")
		} else {
			// 第 10 字节 >= 0x80：即使后面紧跟 0x01 也必须报超过 10 字节
			buf := append(append([]byte{}, prefix...), byte(b), 0x01)
			_, err := Decode(buf)
			requireDecodeErr(t, err, "exceeds 10 bytes")
		}
	}

	// packed varint 同样拒绝第 10 字节溢出
	badPacked := append([]byte{0x0a, 10, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, 0x02)
	m, err := Decode(badPacked)
	if err != nil {
		t.Fatalf("outer packed field decode failed unexpectedly: %v", err)
	}
	_, err = m.RepeatedUint64(1)
	requireDecodeErr(t, err, "overflows uint64")

	// 拒绝 wire type 3 / 4 / 6 / 7
	for _, wt := range []byte{3, 4, 6, 7} {
		_, err := Decode([]byte{(1 << 3) | wt})
		requireDecodeErr(t, err, "unsupported wire type")
	}

	// 拒绝 fieldNo == 0 与 tag > uint32 (fieldNo > MaxFieldNumber)
	_, err = Decode([]byte{0x00, 0x01})
	requireDecodeErr(t, err, "invalid field number")
	_, err = Decode([]byte{0x80, 0x80, 0x80, 0x80, 0x10})
	requireDecodeErr(t, err, "exceeds uint32")

	// 拒绝截断的 varint / fixed32 / fixed64 / bytes
	_, err = Decode([]byte{0x08, 0x80})
	requireDecodeErr(t, err, "truncated varint")
	_, err = Decode([]byte{(1 << 3) | 5, 1, 2, 3})
	requireDecodeErr(t, err, "truncated fixed32")
	_, err = Decode([]byte{(1 << 3) | 1, 1, 2, 3, 4, 5, 6, 7})
	requireDecodeErr(t, err, "truncated fixed64")
	_, err = Decode([]byte{(1 << 3) | 2, 0x05, 1, 2})
	requireDecodeErr(t, err, "truncated length-delimited")
}

func TestBombProtectionLimits(t *testing.T) {
	// 深度炸弹：默认 MaxDepth=64 允许 64 层，第 65 层必须拒绝
	payload := NewWriter().Varint(1, 9).Bytes()
	for i := 0; i < MaxDepth+1; i++ {
		payload = NewWriter().BytesField(1, payload).Bytes()
	}
	cur, err := Decode(payload)
	if err != nil {
		t.Fatalf("root decode failed: %v", err)
	}
	for d := 1; d <= MaxDepth; d++ {
		cur, err = cur.Message(1)
		if err != nil {
			t.Fatalf("depth %d should succeed, got: %v", d, err)
		}
	}
	_, err = cur.Message(1)
	requireDecodeErr(t, err, "exceeds maxDepth")

	// DecodeWithDepth 边界校验
	if _, err := DecodeWithDepth([]byte{}, -1); err == nil {
		t.Fatalf("negative depth must fail")
	}
	if _, err := DecodeWithDepth([]byte{}, MaxDepth+1); err == nil {
		t.Fatalf("depth > MaxDepth must fail")
	}
	mAtMax, err := DecodeWithDepth(NewWriter().BytesField(1, nil).Bytes(), MaxDepth)
	if err != nil {
		t.Fatalf("depth == MaxDepth should succeed: %v", err)
	}
	_, err = mAtMax.Message(1)
	requireDecodeErr(t, err, "exceeds maxDepth")

	// 字段数炸弹
	tooMany := bytes.Repeat([]byte{0x08, 0x01}, 5)
	_, err = DecodeWithOptions(tooMany, DecodeOptions{MaxFields: 4})
	requireDecodeErr(t, err, "exceeds maxFields")

	// Packed varint 炸弹同样受 MaxFields 限制
	packedBomb := NewWriter().BytesField(1, bytes.Repeat([]byte{0x01}, 10)).Bytes()
	pm, err := DecodeWithOptions(packedBomb, DecodeOptions{MaxFields: 5})
	if err != nil {
		t.Fatalf("outer packed decode failed: %v", err)
	}
	_, err = pm.RepeatedUint64(1)
	requireDecodeErr(t, err, "exceeds maxFields")

	// 大包炸弹
	big := make([]byte, 32)
	_, err = DecodeWithOptions(big, DecodeOptions{MaxBytes: 16})
	requireDecodeErr(t, err, "exceeds maxBytes")

	// 声明长度超 maxBytes 的长度定界字段
	_, err = DecodeWithOptions([]byte{0x0a, 0xff, 0xff, 0xff, 0x0f}, DecodeOptions{MaxBytes: 16})
	requireDecodeErr(t, err, "exceeds maxBytes")
}

func TestWriterInvalidFieldPanics(t *testing.T) {
	for _, bad := range []uint32{0, MaxFieldNumber + 1} {
		func(f uint32) {
			defer func() {
				if r := recover(); r == nil {
					t.Fatalf("expected panic for invalid field %d", f)
				}
			}()
			NewWriter().Varint(f, 1)
		}(bad)
	}
}

func TestNilMapSafety(t *testing.T) {
	var m *Map
	if m.Has(1) || len(m.Fields()) != 0 || len(m.All(1)) != 0 || len(m.RepeatedBytes(1)) != 0 {
		t.Fatalf("nil Map returned non-empty")
	}
	if _, ok := m.Uint64(1); ok {
		t.Fatalf("nil Map Uint64 ok")
	}
	if _, ok := m.String(1); ok {
		t.Fatalf("nil Map String ok")
	}
	if sub, err := m.Message(1); sub != nil || err != nil {
		t.Fatalf("nil Map Message got (%v,%v)", sub, err)
	}
	if subs, err := m.Messages(1); subs != nil || err != nil {
		t.Fatalf("nil Map Messages got (%v,%v)", subs, err)
	}
	if vals, err := m.RepeatedUint64(1); vals != nil || err != nil {
		t.Fatalf("nil Map RepeatedUint64 got (%v,%v)", vals, err)
	}
}

func TestProperty200RoundTripAnd300MalformedNeverPanic(t *testing.T) {
	rng := newLCG(20261219)

	// 200 轮随机往返属性测试
	for round := 0; round < 200; round++ {
		w := NewWriter()
		u32 := rng.next()
		u64 := rng.nextU64()
		i32 := int32(rng.next())
		i64 := int64(rng.nextU64())
		s32 := int32(rng.next())
		s64 := int64(rng.nextU64())
		bval := (rng.next() & 1) == 1
		f32 := rng.next()
		f64 := rng.nextU64()
		blen := int(rng.next() % 32)
		raw := make([]byte, blen)
		for i := range raw {
			raw[i] = byte(rng.next())
		}
		reps := []uint64{u64, uint64(u32), uint64(round)}

		w.Varint(1, uint64(u32)).
			Varint(2, u64).
			Int32(3, i32).
			Int64(4, i64).
			Sint32(5, s32).
			Sint64(6, s64).
			Bool(7, bval).
			Fixed32(8, f32).
			Fixed64(9, f64).
			BytesField(10, raw).
			PackedVarints(11, reps)

		m, err := Decode(w.Bytes())
		if err != nil {
			t.Fatalf("round %d Decode failed: %v", round, err)
		}
		if got, ok := m.Uint32(1); !ok || got != u32 {
			t.Fatalf("round %d f1 mismatch", round)
		}
		if got, ok := m.Uint64(2); !ok || got != u64 {
			t.Fatalf("round %d f2 mismatch", round)
		}
		if got, ok := m.Int32(3); !ok || got != i32 {
			t.Fatalf("round %d f3 mismatch", round)
		}
		if got, ok := m.Int64(4); !ok || got != i64 {
			t.Fatalf("round %d f4 mismatch", round)
		}
		if got, ok := m.Sint64(5); !ok || got != int64(s32) {
			t.Fatalf("round %d f5 mismatch: got %d want %d", round, got, s32)
		}
		if got, ok := m.Sint64(6); !ok || got != s64 {
			t.Fatalf("round %d f6 mismatch", round)
		}
		if got, ok := m.Bool(7); !ok || got != bval {
			t.Fatalf("round %d f7 mismatch", round)
		}
		if got, ok := m.Fixed32(8); !ok || got != f32 {
			t.Fatalf("round %d f8 mismatch", round)
		}
		if got, ok := m.Fixed64(9); !ok || got != f64 {
			t.Fatalf("round %d f9 mismatch", round)
		}
		if got, ok := m.Bytes(10); !ok || !bytes.Equal(got, raw) {
			t.Fatalf("round %d f10 mismatch", round)
		}
		gotReps, err := m.RepeatedUint64(11)
		if err != nil || len(gotReps) != len(reps) {
			t.Fatalf("round %d f11 mismatch: len=%d err=%v", round, len(gotReps), err)
		}
		for i := range reps {
			if gotReps[i] != reps[i] {
				t.Fatalf("round %d f11[%d] mismatch", round, i)
			}
		}
	}

	// 300 轮随机畸形字节永不 panic 且任何错误均为 *DecodeError
	for round := 0; round < 300; round++ {
		n := int(rng.next() % 96)
		raw := make([]byte, n)
		for i := range raw {
			raw[i] = byte(rng.next())
		}
		m, err := DecodeWithOptions(raw, DecodeOptions{MaxBytes: 1024, MaxDepth: 8, MaxFields: 128})
		if err != nil {
			requireDecodeErr(t, err, "")
			continue
		}
		for _, f := range m.Fields() {
			_, _ = m.Uint64(f.Number)
			_, _ = m.Bytes(f.Number)
			if _, merr := m.Message(f.Number); merr != nil {
				requireDecodeErr(t, merr, "")
			}
			if _, rerr := m.RepeatedUint64(f.Number); rerr != nil {
				requireDecodeErr(t, rerr, "")
			}
		}
	}
}
