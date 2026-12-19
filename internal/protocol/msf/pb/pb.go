package pb

import (
	"encoding/binary"
	"fmt"
	"math"
)

const (
	MaxBytes       = 16 << 20
	MaxDepth       = 64
	MaxFields      = 65536
	MaxFieldNumber = 0x1fffffff
)

type WireType uint8

const (
	WireVarint  WireType = 0
	WireFixed64 WireType = 1
	WireBytes   WireType = 2
	WireFixed32 WireType = 5
)

type DecodeError struct {
	Msg string
}

func (e *DecodeError) Error() string {
	if e == nil {
		return "pb: decode error"
	}
	return "pb: " + e.Msg
}

type Field struct {
	Number   uint32
	WireType WireType
	Varint   uint64
	Fixed64  uint64
	Fixed32  uint32
	Bytes    []byte
}

// DecodeOptions configures safety bounds for DecodeWithOptions.
// Zero or negative values fall back to package defaults.
type DecodeOptions struct {
	MaxBytes  int
	MaxDepth  int
	MaxFields int
}

func normalizeOptions(opts DecodeOptions) DecodeOptions {
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = MaxBytes
	}
	if opts.MaxDepth <= 0 {
		opts.MaxDepth = MaxDepth
	}
	if opts.MaxFields <= 0 {
		opts.MaxFields = MaxFields
	}
	return opts
}

func defaultOptions() DecodeOptions {
	return DecodeOptions{
		MaxBytes:  MaxBytes,
		MaxDepth:  MaxDepth,
		MaxFields: MaxFields,
	}
}

// Writer incrementally encodes Protobuf wire fields into an internal byte buffer.
type Writer struct {
	buf []byte
}

func NewWriter() *Writer {
	return &Writer{buf: make([]byte, 0, 64)}
}

func (w *Writer) Bytes() []byte {
	out := make([]byte, len(w.buf))
	copy(out, w.buf)
	return out
}

func (w *Writer) Reset() {
	w.buf = w.buf[:0]
}

func assertValidField(field uint32) {
	if field == 0 || field > MaxFieldNumber {
		panic(fmt.Sprintf("pb: invalid field number %d", field))
	}
}

func (w *Writer) appendVarint(v uint64) {
	for v >= 0x80 {
		w.buf = append(w.buf, byte(v&0x7f)|0x80)
		v >>= 7
	}
	w.buf = append(w.buf, byte(v))
}

func (w *Writer) writeTag(field uint32, wt WireType) {
	assertValidField(field)
	w.appendVarint(uint64(field)<<3 | uint64(wt))
}

func (w *Writer) Varint(field uint32, v uint64) *Writer {
	w.writeTag(field, WireVarint)
	w.appendVarint(v)
	return w
}

func (w *Writer) Int32(field uint32, v int32) *Writer {
	// Protobuf 规范：负数 int32 须按 64 位二补码编码为 10 字节 varint
	return w.Varint(field, uint64(int64(v)))
}

func (w *Writer) Int64(field uint32, v int64) *Writer {
	return w.Varint(field, uint64(v))
}

func (w *Writer) Sint32(field uint32, v int32) *Writer {
	encoded := (uint32(v) << 1) ^ uint32(v>>31)
	return w.Varint(field, uint64(encoded))
}

func (w *Writer) Sint64(field uint32, v int64) *Writer {
	encoded := (uint64(v) << 1) ^ uint64(v>>63)
	return w.Varint(field, encoded)
}

func (w *Writer) Bool(field uint32, v bool) *Writer {
	if v {
		return w.Varint(field, 1)
	}
	return w.Varint(field, 0)
}

func (w *Writer) Fixed32(field uint32, v uint32) *Writer {
	w.writeTag(field, WireFixed32)
	var tmp [4]byte
	binary.LittleEndian.PutUint32(tmp[:], v)
	w.buf = append(w.buf, tmp[:]...)
	return w
}

func (w *Writer) Fixed64(field uint32, v uint64) *Writer {
	w.writeTag(field, WireFixed64)
	var tmp [8]byte
	binary.LittleEndian.PutUint64(tmp[:], v)
	w.buf = append(w.buf, tmp[:]...)
	return w
}

func (w *Writer) Float32(field uint32, v float32) *Writer {
	return w.Fixed32(field, math.Float32bits(v))
}

func (w *Writer) Float64(field uint32, v float64) *Writer {
	return w.Fixed64(field, math.Float64bits(v))
}

func (w *Writer) BytesField(field uint32, b []byte) *Writer {
	w.writeTag(field, WireBytes)
	w.appendVarint(uint64(len(b)))
	w.buf = append(w.buf, b...)
	return w
}

func (w *Writer) String(field uint32, s string) *Writer {
	w.writeTag(field, WireBytes)
	w.appendVarint(uint64(len(s)))
	w.buf = append(w.buf, s...)
	return w
}

func (w *Writer) Message(field uint32, fn func(*Writer)) *Writer {
	if fn == nil {
		return w.BytesField(field, nil)
	}
	sub := NewWriter()
	fn(sub)
	return w.BytesField(field, sub.buf)
}

func (w *Writer) PackedVarints(field uint32, vals []uint64) *Writer {
	if len(vals) == 0 {
		return w
	}
	sub := NewWriter()
	for _, v := range vals {
		sub.appendVarint(v)
	}
	return w.BytesField(field, sub.buf)
}

// Map holds decoded Protobuf wire fields preserving order and allowing lookup
// by field number.
type Map struct {
	fields []Field
	byNum  map[uint32][]Field
	depth  int
	opts   DecodeOptions
}

func readVarint(raw []byte, start int) (uint64, int, error) {
	var val uint64
	var shift uint
	pos := start
	for i := 0; i < 10; i++ {
		if pos >= len(raw) {
			return 0, pos, &DecodeError{Msg: fmt.Sprintf("truncated varint at offset %d", start)}
		}
		b := raw[pos]
		pos++
		val |= uint64(b&0x7f) << shift
		if b&0x80 == 0 {
			// 第 10 字节（shift = 63）仅允许 0x00/0x01，严格拒绝 0x02..0x7f 高位溢出截断
			if i == 9 && b > 0x01 {
				return 0, pos, &DecodeError{Msg: fmt.Sprintf("varint overflows uint64 at offset %d", start)}
			}
			return val, pos, nil
		}
		shift += 7
	}
	return 0, pos, &DecodeError{Msg: fmt.Sprintf("varint exceeds 10 bytes at offset %d", start)}
}

func decodeInternal(data []byte, depth int, opts DecodeOptions) (*Map, error) {
	if depth < 0 || depth > opts.MaxDepth {
		return nil, &DecodeError{Msg: fmt.Sprintf("nesting depth %d exceeds maxDepth (%d)", depth, opts.MaxDepth)}
	}
	if len(data) > opts.MaxBytes {
		return nil, &DecodeError{Msg: fmt.Sprintf("payload length %d exceeds maxBytes (%d)", len(data), opts.MaxBytes)}
	}

	m := &Map{
		byNum: make(map[uint32][]Field),
		depth: depth,
		opts:  opts,
	}

	pos := 0
	fieldCount := 0
	maxBytesU64 := uint64(opts.MaxBytes)

	for pos < len(data) {
		fieldCount++
		if fieldCount > opts.MaxFields {
			return nil, &DecodeError{Msg: fmt.Sprintf("field count exceeds maxFields (%d)", opts.MaxFields)}
		}

		tagStart := pos
		tagVal, nextPos, err := readVarint(data, pos)
		if err != nil {
			return nil, err
		}
		pos = nextPos

		if tagVal > 0xffffffff {
			return nil, &DecodeError{Msg: fmt.Sprintf("invalid tag %d exceeds uint32 at offset %d", tagVal, tagStart)}
		}
		tag := uint32(tagVal)
		wt := WireType(tag & 7)
		fieldNo := tag >> 3
		if fieldNo == 0 || fieldNo > MaxFieldNumber {
			return nil, &DecodeError{Msg: fmt.Sprintf("invalid field number %d at offset %d", fieldNo, tagStart)}
		}

		f := Field{Number: fieldNo, WireType: wt}
		switch wt {
		case WireVarint:
			v, np, verr := readVarint(data, pos)
			if verr != nil {
				return nil, verr
			}
			f.Varint = v
			pos = np
		case WireFixed64:
			if len(data)-pos < 8 {
				return nil, &DecodeError{Msg: fmt.Sprintf("truncated fixed64 at offset %d", pos)}
			}
			f.Fixed64 = binary.LittleEndian.Uint64(data[pos : pos+8])
			pos += 8
		case WireBytes:
			lv, np, lerr := readVarint(data, pos)
			if lerr != nil {
				return nil, lerr
			}
			pos = np
			if lv > maxBytesU64 {
				return nil, &DecodeError{Msg: fmt.Sprintf("length-delimited field %d exceeds maxBytes (%d)", fieldNo, lv)}
			}
			n := int(lv)
			if n > len(data)-pos {
				return nil, &DecodeError{Msg: fmt.Sprintf("truncated length-delimited field %d: need %d, have %d", fieldNo, n, len(data)-pos)}
			}
			f.Bytes = data[pos : pos+n : pos+n]
			pos += n
		case WireFixed32:
			if len(data)-pos < 4 {
				return nil, &DecodeError{Msg: fmt.Sprintf("truncated fixed32 at offset %d", pos)}
			}
			f.Fixed32 = binary.LittleEndian.Uint32(data[pos : pos+4])
			pos += 4
		default:
			return nil, &DecodeError{Msg: fmt.Sprintf("unsupported wire type %d at offset %d", wt, tagStart)}
		}

		m.fields = append(m.fields, f)
		m.byNum[fieldNo] = append(m.byNum[fieldNo], f)
	}

	return m, nil
}

func Decode(data []byte) (*Map, error) {
	return decodeInternal(data, 0, defaultOptions())
}

func DecodeWithDepth(data []byte, depth int) (*Map, error) {
	return decodeInternal(data, depth, defaultOptions())
}

func DecodeWithOptions(data []byte, opts DecodeOptions) (*Map, error) {
	return decodeInternal(data, 0, normalizeOptions(opts))
}

func (m *Map) Fields() []Field {
	if m == nil || len(m.fields) == 0 {
		return nil
	}
	out := make([]Field, len(m.fields))
	copy(out, m.fields)
	return out
}

func (m *Map) All(field uint32) []Field {
	if m == nil {
		return nil
	}
	list := m.byNum[field]
	if len(list) == 0 {
		return nil
	}
	out := make([]Field, len(list))
	copy(out, list)
	return out
}

func (m *Map) Has(field uint32) bool {
	if m == nil {
		return false
	}
	return len(m.byNum[field]) > 0
}

func (m *Map) lastVarint(field uint32) (uint64, bool) {
	if m == nil {
		return 0, false
	}
	list := m.byNum[field]
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].WireType == WireVarint {
			return list[i].Varint, true
		}
	}
	return 0, false
}

func (m *Map) Uint64(field uint32) (uint64, bool) {
	return m.lastVarint(field)
}

func (m *Map) Uint32(field uint32) (uint32, bool) {
	v, ok := m.lastVarint(field)
	if !ok {
		return 0, false
	}
	return uint32(v), true
}

func (m *Map) Int64(field uint32) (int64, bool) {
	v, ok := m.lastVarint(field)
	if !ok {
		return 0, false
	}
	return int64(v), true
}

func (m *Map) Int32(field uint32) (int32, bool) {
	v, ok := m.lastVarint(field)
	if !ok {
		return 0, false
	}
	return int32(v), true
}

func (m *Map) Sint64(field uint32) (int64, bool) {
	v, ok := m.lastVarint(field)
	if !ok {
		return 0, false
	}
	return int64((v >> 1) ^ -(v & 1)), true
}

func (m *Map) Sint32(field uint32) (int32, bool) {
	v, ok := m.lastVarint(field)
	if !ok {
		return 0, false
	}
	u := uint32(v)
	return int32((u >> 1) ^ -(u & 1)), true
}

func (m *Map) Bool(field uint32) (bool, bool) {
	v, ok := m.lastVarint(field)
	if !ok {
		return false, false
	}
	return v != 0, true
}

func (m *Map) Fixed32(field uint32) (uint32, bool) {
	if m == nil {
		return 0, false
	}
	list := m.byNum[field]
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].WireType == WireFixed32 {
			return list[i].Fixed32, true
		}
	}
	return 0, false
}

func (m *Map) Fixed64(field uint32) (uint64, bool) {
	if m == nil {
		return 0, false
	}
	list := m.byNum[field]
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].WireType == WireFixed64 {
			return list[i].Fixed64, true
		}
	}
	return 0, false
}

func (m *Map) Bytes(field uint32) ([]byte, bool) {
	if m == nil {
		return nil, false
	}
	list := m.byNum[field]
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].WireType == WireBytes {
			return list[i].Bytes, true
		}
	}
	return nil, false
}

func (m *Map) String(field uint32) (string, bool) {
	b, ok := m.Bytes(field)
	if !ok {
		return "", false
	}
	return string(b), true
}

func (m *Map) Message(field uint32) (*Map, error) {
	b, ok := m.Bytes(field)
	if !ok {
		return nil, nil
	}
	return decodeInternal(b, m.depth+1, m.opts)
}

func (m *Map) Messages(field uint32) ([]*Map, error) {
	if m == nil {
		return nil, nil
	}
	list := m.byNum[field]
	if len(list) == 0 {
		return nil, nil
	}
	var out []*Map
	for _, f := range list {
		if f.WireType != WireBytes {
			continue
		}
		sub, err := decodeInternal(f.Bytes, m.depth+1, m.opts)
		if err != nil {
			return nil, err
		}
		out = append(out, sub)
	}
	return out, nil
}

func (m *Map) RepeatedUint64(field uint32) ([]uint64, error) {
	if m == nil {
		return nil, nil
	}
	list := m.byNum[field]
	if len(list) == 0 {
		return nil, nil
	}
	var out []uint64
	for _, f := range list {
		switch f.WireType {
		case WireVarint:
			if len(out)+1 > m.opts.MaxFields {
				return nil, &DecodeError{Msg: fmt.Sprintf("repeated uint64 exceeds maxFields (%d)", m.opts.MaxFields)}
			}
			out = append(out, f.Varint)
		case WireBytes:
			pos := 0
			for pos < len(f.Bytes) {
				if len(out)+1 > m.opts.MaxFields {
					return nil, &DecodeError{Msg: fmt.Sprintf("packed uint64 exceeds maxFields (%d)", m.opts.MaxFields)}
				}
				v, np, err := readVarint(f.Bytes, pos)
				if err != nil {
					return nil, err
				}
				out = append(out, v)
				pos = np
			}
		}
	}
	return out, nil
}

func (m *Map) RepeatedBytes(field uint32) [][]byte {
	if m == nil {
		return nil
	}
	list := m.byNum[field]
	if len(list) == 0 {
		return nil
	}
	var out [][]byte
	for _, f := range list {
		if f.WireType == WireBytes {
			out = append(out, f.Bytes)
		}
	}
	return out
}

func (m *Map) RepeatedStrings(field uint32) []string {
	raws := m.RepeatedBytes(field)
	if len(raws) == 0 {
		return nil
	}
	out := make([]string, len(raws))
	for i, b := range raws {
		out[i] = string(b)
	}
	return out
}
