package session

import (
	"context"
	"fmt"
	"net"
	"os"
	"sync"
)

type Endpoint interface {
	Accept(ctx context.Context) (Conn, error)
	Addr() string
	Close() error
}

type tcpEndpoint struct {
	ln  net.Listener
	max int
}

func ListenTCP(addr string, maxFrame int) (Endpoint, error) {
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("session: listen %s: %w", addr, err)
	}
	return &tcpEndpoint{ln: ln, max: maxFrame}, nil
}

func (e *tcpEndpoint) Accept(ctx context.Context) (Conn, error) {
	type result struct {
		c   net.Conn
		err error
	}
	ch := make(chan result, 1)
	go func() {
		c, err := e.ln.Accept()
		ch <- result{c: c, err: err}
	}()
	select {
	case <-ctx.Done():
		_ = e.ln.Close()
		<-ch
		return nil, ctx.Err()
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		return NewFrameConn(netConn(r.c), r.c.RemoteAddr().String(), e.max), nil
	}
}

func (e *tcpEndpoint) Addr() string { return e.ln.Addr().String() }

func (e *tcpEndpoint) Close() error { return e.ln.Close() }

type unixEndpoint struct {
	ln   net.Listener
	max  int
	path string
	once sync.Once
}

func ListenUnix(path string, maxFrame int) (Endpoint, error) {
	if path == "" {
		return nil, fmt.Errorf("session: empty unix socket path")
	}
	if fi, err := os.Stat(path); err == nil && fi.Mode()&os.ModeSocket != 0 {
		if rmErr := os.Remove(path); rmErr != nil {
			return nil, fmt.Errorf("session: remove stale socket %s: %w", path, rmErr)
		}
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("session: listen unix %s: %w", path, err)
	}
	return &unixEndpoint{ln: ln, max: maxFrame, path: path}, nil
}

func (e *unixEndpoint) Accept(ctx context.Context) (Conn, error) {
	type result struct {
		c   net.Conn
		err error
	}
	ch := make(chan result, 1)
	go func() {
		c, err := e.ln.Accept()
		ch <- result{c: c, err: err}
	}()
	select {
	case <-ctx.Done():
		_ = e.ln.Close()
		<-ch
		return nil, ctx.Err()
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		return NewFrameConn(netConn(r.c), e.path, e.max), nil
	}
}

func (e *unixEndpoint) Addr() string { return e.path }

func (e *unixEndpoint) Close() error {
	var err error
	e.once.Do(func() {
		err = e.ln.Close()
		_ = os.Remove(e.path)
	})
	return err
}
