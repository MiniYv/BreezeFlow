//go:build linux

package qq

// goqipc_linux.go — the server end of the goq unix socket.
//
// obrtd listens on a unix domain socket and waits for goq (inside QQ) to dial
// it; the roles are the reverse of the old bridge flow, where the module dialed
// obrtd over TCP. The wire/1 framing is identical to the Windows named pipe.

import (
	"fmt"
	"net"
	"os"

	"obrt/internal/session"
)

// goqSupported is true only where a by-name transport exists.
const goqSupported = true

// goqPipePath returns the unix socket path goq dials. The default lives in
// /tmp (short-lived, world-writable); BF_GOQ_SOCK overrides it with a dataDir
// path when the deployment runs QQ and obrtd under the same private directory.
func goqPipePath() string {
	if p := os.Getenv("BF_GOQ_SOCK"); p != "" {
		return p
	}
	return "/tmp/breezeflow-goq.sock"
}

// acceptGoqPipe listens on the goq socket and blocks until goq connects. A
// leftover socket file from a previous run makes Listen fail with EADDRINUSE,
// so it is removed first (the listener is the only owner of that path). Closing
// the listener after Accept leaves the file behind, which the next call removes
// again — the same one-accept-per-call shape as the Windows named pipe.
func acceptGoqPipe() (session.Conn, error) {
	path := goqPipePath()
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("qq: remove stale goq socket %s: %w", path, err)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("qq: listen goq socket %s: %w", path, err)
	}
	// Best-effort: owner-only. goq runs as the same user as obrtd, so a wider
	// mode only invites another local user to impersonate the daemon.
	_ = os.Chmod(path, 0o600)
	c, err := ln.Accept()
	if err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("qq: accept goq socket %s: %w", path, err)
	}
	// The listener fd is not needed once the conn is accepted; the socket file
	// survives close and is cleaned up by the next acceptGoqPipe call.
	_ = ln.Close()
	return session.NewFrameConn(c, path, goqMaxFrame), nil
}
