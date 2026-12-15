package nativehook

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	// WireMagic is the 4-byte little-endian signature ("QHP1").
	WireMagic uint32 = 0x31504851
	// WireVersion is the supported binary frame version.
	WireVersion uint16 = 1
	// HeaderSize is the fixed 40-byte QHP1 frame header length.
	HeaderSize = 40

	MaxCmdBytes  = 4096
	MaxMsgBytes  = 65536
	MaxBodyBytes = 16 * 1024 * 1024

	FlagWantReply uint32 = 1 << 0
	FlagLoggedIn  uint32 = 1 << 2

	StatusConnectionUnavailable int32 = -39
)

// Op identifies a QHP1 frame operation.
type Op uint16

const (
	OpHello                Op = 1
	OpSendRequest          Op = 2
	OpSendAck              Op = 3
	OpSendReply            Op = 4
	OpError                Op = 5
	OpRecvPacket           Op = 6
	OpLoginState           Op = 7
	OpLoginIdentityHint    Op = 17
	OpClientMessageReceipt Op = 21
	OpClientMessageState   Op = 22
	OpLoaderAttach         Op = 100
	OpLoaderDetach         Op = 101
)

// Frame is one decoded QHP1 binary message.
type Frame struct {
	Op        Op
	RequestID uint32
	Status    int32
	Flags     uint32
	Value0    uint64
	Cmd       string
	Msg       string
	Body      []byte
}

// ValidateLengths bounds each payload segment to prevent unbounded allocations.
func ValidateLengths(cmdLen, msgLen, bodyLen int) error {
	if cmdLen < 0 || cmdLen > MaxCmdBytes {
		return fmt.Errorf("nativehook: command length %d exceeds limit %d", cmdLen, MaxCmdBytes)
	}
	if msgLen < 0 || msgLen > MaxMsgBytes {
		return fmt.Errorf("nativehook: message length %d exceeds limit %d", msgLen, MaxMsgBytes)
	}
	if bodyLen < 0 || bodyLen > MaxBodyBytes {
		return fmt.Errorf("nativehook: body length %d exceeds limit %d", bodyLen, MaxBodyBytes)
	}
	return nil
}

// EncodeFrame serializes one QHP1 frame.
func EncodeFrame(f Frame) ([]byte, error) {
	if err := ValidateLengths(len(f.Cmd), len(f.Msg), len(f.Body)); err != nil {
		return nil, err
	}
	total := HeaderSize + len(f.Cmd) + len(f.Msg) + len(f.Body)
	out := make([]byte, total)
	binary.LittleEndian.PutUint32(out[0:4], WireMagic)
	binary.LittleEndian.PutUint16(out[4:6], WireVersion)
	binary.LittleEndian.PutUint16(out[6:8], uint16(f.Op))
	binary.LittleEndian.PutUint32(out[8:12], f.RequestID)
	binary.LittleEndian.PutUint32(out[12:16], uint32(f.Status))
	binary.LittleEndian.PutUint32(out[16:20], f.Flags)
	binary.LittleEndian.PutUint32(out[20:24], uint32(len(f.Cmd)))
	binary.LittleEndian.PutUint32(out[24:28], uint32(len(f.Msg)))
	binary.LittleEndian.PutUint32(out[28:32], uint32(len(f.Body)))
	binary.LittleEndian.PutUint64(out[32:40], f.Value0)

	off := HeaderSize
	off += copy(out[off:], f.Cmd)
	off += copy(out[off:], f.Msg)
	copy(out[off:], f.Body)
	return out, nil
}

// ReadFrame reads and decodes one QHP1 frame from r.
// A malformed header or oversized length is terminal for the stream.
func ReadFrame(r io.Reader) (Frame, error) {
	var hdr [HeaderSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		if errors.Is(err, io.EOF) {
			return Frame{}, io.EOF
		}
		return Frame{}, fmt.Errorf("nativehook: read header: %w", err)
	}
	magic := binary.LittleEndian.Uint32(hdr[0:4])
	if magic != WireMagic {
		return Frame{}, fmt.Errorf("nativehook: invalid frame magic 0x%08x", magic)
	}
	ver := binary.LittleEndian.Uint16(hdr[4:6])
	if ver != WireVersion {
		return Frame{}, fmt.Errorf("nativehook: unsupported frame version %d", ver)
	}
	cmdLen := int(binary.LittleEndian.Uint32(hdr[20:24]))
	msgLen := int(binary.LittleEndian.Uint32(hdr[24:28]))
	bodyLen := int(binary.LittleEndian.Uint32(hdr[28:32]))
	if err := ValidateLengths(cmdLen, msgLen, bodyLen); err != nil {
		return Frame{}, err
	}

	payloadLen := cmdLen + msgLen + bodyLen
	var payload []byte
	if payloadLen > 0 {
		payload = make([]byte, payloadLen)
		if _, err := io.ReadFull(r, payload); err != nil {
			return Frame{}, fmt.Errorf("nativehook: read payload (%d bytes): %w", payloadLen, err)
		}
	}

	f := Frame{
		Op:        Op(binary.LittleEndian.Uint16(hdr[6:8])),
		RequestID: binary.LittleEndian.Uint32(hdr[8:12]),
		Status:    int32(binary.LittleEndian.Uint32(hdr[12:16])),
		Flags:     binary.LittleEndian.Uint32(hdr[16:20]),
		Value0:    binary.LittleEndian.Uint64(hdr[32:40]),
	}
	if cmdLen > 0 {
		f.Cmd = string(payload[:cmdLen])
	}
	if msgLen > 0 {
		f.Msg = string(payload[cmdLen : cmdLen+msgLen])
	}
	if bodyLen > 0 {
		f.Body = make([]byte, bodyLen)
		copy(f.Body, payload[cmdLen+msgLen:])
	}
	return f, nil
}
