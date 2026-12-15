//go:build !windows && !linux

package qq

// goqipc_other.go — goq IPC has no by-name transport off Windows/Linux yet, so
// the client is disabled and Service.Call stays on the HTTP bridge.

import (
	"errors"

	"obrt/internal/session"
)

// goqSupported is false off Windows: newServiceGoq returns nil and never starts
// the accept loop.
const goqSupported = false

func acceptGoqPipe() (session.Conn, error) {
	return nil, errors.New("qq: goq pipe is not implemented on this platform")
}
