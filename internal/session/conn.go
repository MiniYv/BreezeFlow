package session

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
)

const (
	// headerBytes is the length-prefix width. The access layer owns framing, not semantics.
	headerBytes = 4
	// DefaultMaxFrameBytes bounds one JSON frame.
	DefaultMaxFrameBytes = 1 << 20
	// MaxFrameBytesCap bounds configuration mistakes.
	MaxFrameBytesCap = 128 << 20
)

var (
	// ErrBadLength means the declared length is below the minimum frame size.
	ErrBadLength = errors.New("session: bad frame length")
	// ErrTooLarge means the frame exceeds the configured limit.
	ErrTooLarge = errors.New("session: frame too large")
)

func clampMaxFrameBytes(v int) int {
	if v <= 0 {
		return DefaultMaxFrameBytes
	}
	if v > MaxFrameBytesCap {
		return MaxFrameBytesCap
	}
	return v
}

type Conn interface {
	ReadFrame() ([]byte, error)
	WriteFrame(frame []byte) error
	Close() error
	Remote() string
}

type frameConn struct {
	rw      io.ReadWriteCloser
	remote  string
	max     int
	wmu     sync.Mutex
	closeMu sync.Once
}

func NewFrameConn(rw io.ReadWriteCloser, remote string, maxFrame int) Conn {
	return &frameConn{rw: rw, remote: remote, max: clampMaxFrameBytes(maxFrame)}
}

func (c *frameConn) ReadFrame() ([]byte, error) {
	var head [headerBytes]byte
	if _, err := io.ReadFull(c.rw, head[:]); err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint32(head[:]))
	if n < 2 {
		return nil, fmt.Errorf("%w: declared length %d", ErrBadLength, n)
	}
	if n > c.max {
		return nil, fmt.Errorf("%w: declared %d > limit %d", ErrTooLarge, n, c.max)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(c.rw, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func (c *frameConn) WriteFrame(frame []byte) error {
	if len(frame) == 0 {
		return fmt.Errorf("session: empty frame")
	}
	if len(frame) > c.max {
		return fmt.Errorf("%w: %d > limit %d", ErrTooLarge, len(frame), c.max)
	}
	var head [headerBytes]byte
	binary.BigEndian.PutUint32(head[:], uint32(len(frame)))
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if _, err := c.rw.Write(head[:]); err != nil {
		return err
	}
	_, err := c.rw.Write(frame)
	return err
}

func (c *frameConn) Close() error {
	var err error
	c.closeMu.Do(func() { err = c.rw.Close() })
	return err
}

func (c *frameConn) Remote() string { return c.remote }

func netConn(c net.Conn) io.ReadWriteCloser { return c }
