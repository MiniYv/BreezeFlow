//go:build windows

package qq

// SessionConn is the minimal framed connection contract for injectors.
type SessionConn interface {
	ReadFrame() ([]byte, error)
	WriteFrame([]byte) error
	Close() error
}
