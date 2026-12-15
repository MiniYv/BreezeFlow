//go:build linux

package main

// transport_linux.go — open the IPC stream by name on Linux.
//
// The shell passes the unix socket path through BootCtx.PipeName; goq dials it
// as a client and speaks the same wire/1 framing over it. A net.Conn already
// satisfies io.ReadWriteCloser, so no adapter is needed. This is the reverse of
// the old bridge flow, where the module dialed obrtd over TCP: now obrtd owns
// the listener and goq is the client.

import (
	"fmt"
	"io"
	"net"
)

func dialPipe(name string) (io.ReadWriteCloser, error) {
	c, err := net.Dial("unix", name)
	if err != nil {
		return nil, fmt.Errorf("goq: dial unix socket %q: %w", name, err)
	}
	return c, nil
}
