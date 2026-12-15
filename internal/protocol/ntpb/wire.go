// Package ntpb implements zero-dependency protobuf wire codecs for QQ NT SSO
// and OIDB packets transported over the lower-layer native MSF hook.
package ntpb

import (
	"encoding/binary"
	"fmt"
	"math"
)

// Wire types defined by the protobuf binary wire format.
const (
	WireVarint  = 0
	WireFixed64 = 1
	WireBytes   = 2
	WireFixed32 = 5
)

// Field is one decoded protobuf wire field.
type Field struct {
	Num     uint32
	Wire    uint8
	Varint  uint64
	Fixed32 uint32
	Fixed64 uint64
	Bytes   []byte
}

// Builder appends protobuf fields sequentially into a byte slice.
type Builder struct {
	buf []byte
}

// Bytes returns the encoded protobuf payload.
func (b *Builder) Bytes() []byte { return b.buf }

func (b *Builder) appendTag(num uint32, wire uint8) {
	b.buf = binary.AppendUvarint(b.buf, (uint64(num)<<3)|uint64(wire))
}

// Varint appends a uint64 varint field when v != 0.
func (b *Builder) Varint(num uint32, v uint64) {
	if v == 0 {
		return
	}
	b.VarintAlways(num, v)
}

// VarintAlways appends a uint64 varint field even when v == 0 (explicit presence).
func (b *Builder) VarintAlways(num uint32, v uint64) {
	b.appendTag(num, WireVarint)
	b.buf = binary.AppendUvarint(b.buf, v)
}

// Bool appends a bool field when v is true.
func (b *Builder) Bool(num uint32, v bool) {
	if !v {
		return
	}
	b.VarintAlways(num, 1)
}

// BoolAlways appends a bool field with explicit presence.
func (b *Builder) BoolAlways(num uint32, v bool) {
	if v {
		b.VarintAlways(num, 1)
	} else {
		b.VarintAlways(num, 0)
	}
}

// String appends a UTF-8 string field when s is non-empty.
func (b *Builder) String(num uint32, s string) {
	if s == "" {
		return
	}
	b.StringAlways(num, s)
}

// StringAlways appends a UTF-8 string field even when empty (explicit presence).
func (b *Builder) StringAlways(num uint32, s string) {
	b.appendTag(num, WireBytes)
	b.buf = binary.AppendUvarint(b.buf, uint64(len(s)))
	b.buf = append(b.buf, s...)
}

// RawBytes appends a length-delimited byte field when data is non-empty.
func (b *Builder) RawBytes(num uint32, data []byte) {
	if len(data) == 0 {
		return
	}
	b.RawBytesAlways(num, data)
}

// RawBytesAlways appends a length-delimited byte field even when empty.
func (b *Builder) RawBytesAlways(num uint32, data []byte) {
	b.appendTag(num, WireBytes)
	b.buf = binary.AppendUvarint(b.buf, uint64(len(data)))
	b.buf = append(b.buf, data...)
}

// SubMessage encodes a nested message built by fn and appends it when non-empty.
func (b *Builder) SubMessage(num uint32, fn func(*Builder)) {
	var sub Builder
	fn(&sub)
	b.RawBytes(num, sub.buf)
}

// SubMessageAlways encodes a nested message built by fn and always writes the tag.
func (b *Builder) SubMessageAlways(num uint32, fn func(*Builder)) {
	var sub Builder
	fn(&sub)
	b.RawBytesAlways(num, sub.buf)
}

// ParseFields decodes all top-level protobuf fields in data.
func ParseFields(data []byte) ([]Field, error) {
	var out []Field
	i := 0
	for i < len(data) {
		tag, n := binary.Uvarint(data[i:])
		if n <= 0 {
			return out, fmt.Errorf("ntpb: invalid tag varint at offset %d", i)
		}
		i += n
		num := uint32(tag >> 3)
		wire := uint8(tag & 0x7)
		if num == 0 {
			return out, fmt.Errorf("ntpb: zero field number at offset %d", i)
		}
		f := Field{Num: num, Wire: wire}
		switch wire {
		case WireVarint:
			v, vn := binary.Uvarint(data[i:])
			if vn <= 0 {
				return out, fmt.Errorf("ntpb: invalid varint value for field %d", num)
			}
			i += vn
			f.Varint = v
		case WireFixed64:
			if i+8 > len(data) {
				return out, fmt.Errorf("ntpb: truncated fixed64 for field %d", num)
			}
			f.Fixed64 = binary.LittleEndian.Uint64(data[i : i+8])
			i += 8
		case WireBytes:
			ln, lnN := binary.Uvarint(data[i:])
			if lnN <= 0 || ln > uint64(math.MaxInt32) {
				return out, fmt.Errorf("ntpb: invalid length for field %d", num)
			}
			i += lnN
			if uint64(len(data)-i) < ln {
				return out, fmt.Errorf("ntpb: truncated bytes for field %d (need %d, have %d)", num, ln, len(data)-i)
			}
			f.Bytes = data[i : i+int(ln)]
			i += int(ln)
		case WireFixed32:
			if i+4 > len(data) {
				return out, fmt.Errorf("ntpb: truncated fixed32 for field %d", num)
			}
			f.Fixed32 = binary.LittleEndian.Uint32(data[i : i+4])
			i += 4
		default:
			return out, fmt.Errorf("ntpb: unsupported wire type %d for field %d", wire, num)
		}
		out = append(out, f)
	}
	return out, nil
}

// FirstVarint returns the first varint (or fixed32/fixed64) value matching num.
func FirstVarint(fields []Field, num uint32) (uint64, bool) {
	for _, f := range fields {
		if f.Num != num {
			continue
		}
		switch f.Wire {
		case WireVarint:
			return f.Varint, true
		case WireFixed32:
			return uint64(f.Fixed32), true
		case WireFixed64:
			return f.Fixed64, true
		}
	}
	return 0, false
}

// FirstBytes returns the first length-delimited byte slice matching num.
func FirstBytes(fields []Field, num uint32) ([]byte, bool) {
	for _, f := range fields {
		if f.Num == num && f.Wire == WireBytes {
			return f.Bytes, true
		}
	}
	return nil, false
}

// FirstString returns the first UTF-8 string matching num.
func FirstString(fields []Field, num uint32) string {
	b, ok := FirstBytes(fields, num)
	if !ok {
		return ""
	}
	return string(b)
}

// AllBytes returns every length-delimited value matching num.
func AllBytes(fields []Field, num uint32) [][]byte {
	var out [][]byte
	for _, f := range fields {
		if f.Num == num && f.Wire == WireBytes {
			out = append(out, f.Bytes)
		}
	}
	return out
}

// AllVarints returns every varint value matching num.
func AllVarints(fields []Field, num uint32) []uint64 {
	var out []uint64
	for _, f := range fields {
		if f.Num == num && f.Wire == WireVarint {
			out = append(out, f.Varint)
		}
	}
	return out
}
