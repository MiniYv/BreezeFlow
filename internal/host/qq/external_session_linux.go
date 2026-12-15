//go:build linux

package qq

// external_session_linux.go — the Linux external-inject source is the goq unix
// socket. goq (inside QQ) dials BF_GOQ_SOCK once at goq_boot; the shared goq
// client accept loop (StartGoqServer) owns that connection and serves both
// commands and events. The Source therefore returns a gate that only blocks the
// qqLink capture reader until the runtime stops — the napi capture stream that
// reader polls does not exist on this platform. Injection is done externally by
// start.sh (gdb dlopen); obrtd must not try to inject.

import (
	"context"

	"obrt/internal/session"
)

func (s *Source) acceptExternal(ctx context.Context) (session.Conn, error) {
	// Start the accept loop before goq dials. Idempotent: the goq client is a
	// package singleton, and NewService reaches the same StartGoqServer.
	StartGoqServer()
	return &goqGate{ctx: ctx}, nil
}

// goqGate satisfies session.Conn for the qqLink capture reader, which the goq
// path no longer needs: events and commands ride goq IPC, so the reader merely
// waits here. WriteFrame drops the vestigial napi poll; Close is a no-op.
type goqGate struct {
	ctx context.Context
}

func (g *goqGate) ReadFrame() ([]byte, error) {
	<-g.ctx.Done()
	return nil, g.ctx.Err()
}

func (g *goqGate) WriteFrame([]byte) error { return nil }

func (g *goqGate) Close() error { return nil }

func (g *goqGate) Remote() string { return goqPipePath() }
