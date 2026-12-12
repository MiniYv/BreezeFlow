//go:build linux

package main

// transport_linux.go — open the IPC stream by name on Linux.
//
// Stage 0 relies on the shell handing over an already-open fd (BootCtx.
// PipeHandle). Stage 1 will connect to a unix domain socket at `name`, matching
// the same wire/1 framing so the obrtd side is unchanged.

import (
	"fmt"
	"io"
)

func dialPipe(name string) (io.ReadWriteCloser, error) {
	return nil, fmt.Errorf("goq: dialPipe(%q) not implemented (stage 1)", name)
}
