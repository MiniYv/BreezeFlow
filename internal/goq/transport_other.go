//go:build !windows && !linux

package main

// transport_other.go — placeholder so the package builds on any GOOS while the
// by-name transport is only implemented for the two real targets.

import (
	"fmt"
	"io"
)

func dialPipe(name string) (io.ReadWriteCloser, error) {
	return nil, fmt.Errorf("goq: dialPipe(%q) not implemented (stage 1)", name)
}
