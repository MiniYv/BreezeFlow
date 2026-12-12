//go:build windows

package qq

// goqipc_windows.go — the server end of the goq named pipe.
//
// obrtd creates the pipe and waits for goq to dial it; the roles are the
// reverse of the hook pipe, where the DLL owns the server side. The pipe is
// opened with FILE_FLAG_OVERLAPPED and wrapped in os.File so the runtime poller
// can serve concurrent ReadFrame (the serve loop) and WriteFrame (send). A
// synchronous PIPE_WAIT handle cannot have a pending read and a pending write
// at once: the serve loop's read would block send's write, deadlocking the
// request/response exchange.

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"

	"obrt/internal/session"
)

// goqSupported is true only where a by-name transport exists.
const goqSupported = true

// goqPipePath is the full pipe path goq dials.
func goqPipePath() string { return PipePrefix + goqPipeBase }

// acceptGoqPipe creates one pipe instance and blocks until goq connects. The
// returned connection speaks wire/1 via session framing, identical to the hook
// pipe.
func acceptGoqPipe() (session.Conn, error) {
	path, err := windows.UTF16PtrFromString(goqPipePath())
	if err != nil {
		return nil, fmt.Errorf("qq: encode goq pipe name: %w", err)
	}
	h, err := windows.CreateNamedPipe(path,
		windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE,
		windows.PIPE_UNLIMITED_INSTANCES,
		4096, 4096, 0, nil)
	if err != nil {
		return nil, fmt.Errorf("qq: create goq pipe: %w", err)
	}
	// Overlapped ConnectNamedPipe: a client may connect between CreateNamedPipe
	// and this call (ERROR_PIPE_CONNECTED) or while it is pending (ERROR_IO_PENDING).
	var ov windows.Overlapped
	err = windows.ConnectNamedPipe(h, &ov)
	if err == windows.ERROR_IO_PENDING {
		var done uint32
		err = windows.GetOverlappedResult(h, &ov, &done, true)
	}
	if err != nil && err != windows.ERROR_PIPE_CONNECTED {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("qq: connect goq pipe: %w", err)
	}
	f := os.NewFile(uintptr(h), goqPipePath())
	if f == nil {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("qq: wrap goq pipe handle")
	}
	return session.NewFrameConn(f, goqPipePath(), goqMaxFrame), nil
}
