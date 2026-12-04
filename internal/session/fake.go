package session

import (
	"context"
	"fmt"
	"io"
	"sync"
)

type Fake struct {
	conns  chan Conn
	closed chan struct{}
	once   sync.Once
}

func NewFake() *Fake {
	return &Fake{conns: make(chan Conn, 8), closed: make(chan struct{})}
}

func (f *Fake) Accept(ctx context.Context) (Conn, error) {
	select {
	case <-f.closed:
		return nil, io.EOF
	case <-ctx.Done():
		return nil, ctx.Err()
	case c := <-f.conns:
		return c, nil
	}
}

func (f *Fake) Addr() string { return "fake" }

func (f *Fake) Close() error {
	f.once.Do(func() { close(f.closed) })
	return nil
}

func (f *Fake) Push(c Conn) error {
	select {
	case <-f.closed:
		return fmt.Errorf("session: fake endpoint closed")
	default:
	}
	select {
	case f.conns <- c:
		return nil
	case <-f.closed:
		return fmt.Errorf("session: fake endpoint closed")
	default:
		return fmt.Errorf("session: fake endpoint queue full")
	}
}

type PipeConn struct {
	in     chan []byte
	out    chan []byte
	closed chan struct{}
	once   sync.Once
	name   string
}

func NewPipePair(name string) (host *PipeConn, server *PipeConn) {
	a2b := make(chan []byte, 64)
	b2a := make(chan []byte, 64)
	host = &PipeConn{in: b2a, out: a2b, closed: make(chan struct{}), name: name + ":host"}
	server = &PipeConn{in: a2b, out: b2a, closed: make(chan struct{}), name: name + ":server"}
	return host, server
}

func (p *PipeConn) ReadFrame() ([]byte, error) {
	select {
	case <-p.closed:
		return nil, io.EOF
	case f, ok := <-p.in:
		if !ok {
			return nil, io.EOF
		}
		return f, nil
	}
}

func (p *PipeConn) WriteFrame(f []byte) error {
	cp := append([]byte(nil), f...)
	select {
	case <-p.closed:
		return io.EOF
	case p.out <- cp:
		return nil
	}
}

func (p *PipeConn) Close() error {
	p.once.Do(func() { close(p.closed) })
	return nil
}

func (p *PipeConn) Remote() string { return p.name }
