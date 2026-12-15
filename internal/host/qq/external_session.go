//go:build !linux

package qq

// external_session.go — acceptExternal: the non-Linux counterpart of the
// Windows pipe accept. A legacy external injector (the removed LD_PRELOAD
// bridge.js) dials this TCP listener and speaks wire/1. On Linux the goq unix
// socket replaces this path (see external_session_linux.go).

import (
	"context"
	"fmt"
	"net"
	"time"

	"obrt/internal/session"
)

func (s *Source) acceptExternal(ctx context.Context) (session.Conn, error) {
	s.mu.Lock()
	addr := s.cfg.SessionAddr
	timeout := s.cfg.AttachTimeout
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	s.mu.Unlock()
	if addr == "" {
		addr = "127.0.0.1:6700"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("qq: session listen %s: %w", addr, err)
	}
	defer ln.Close()
	if s.cfg.Log != nil {
		s.cfg.Log.Infof("session listener ready on %s (external injector)", addr)
	}

	acceptCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	type result struct {
		c   net.Conn
		err error
	}
	ch := make(chan result, 1)
	go func() {
		c, aerr := ln.Accept()
		ch <- result{c: c, err: aerr}
	}()
	select {
	case <-acceptCtx.Done():
		return nil, fmt.Errorf("qq: external bridge did not connect in %v", timeout)
	case r := <-ch:
		if r.err != nil {
			return nil, fmt.Errorf("qq: session accept: %w", r.err)
		}
		s.mu.Lock()
		s.busy = true
		s.mu.Unlock()
		if s.cfg.Log != nil {
			s.cfg.Log.Infof("external bridge connected from %s", r.c.RemoteAddr())
		}
		return &trackedConn{Conn: session.NewFrameConn(r.c, r.c.RemoteAddr().String(), s.cfg.MaxFrameBytes), src: s}, nil
	}
}
