//go:build windows

package ams

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winPipeRejectRemoteClients = 0x00000008
	winPipeFirstInstance       = 0x00080000
	winPipeBufSize             = 64 * 1024
	winSecuritySQOSPresent     = 0x00100000
	winAttrReparsePoint        = 0x00000400
)

var (
	modKernel32       = windows.NewLazySystemDLL("kernel32.dll")
	procWaitNamedPipe = modKernel32.NewProc("WaitNamedPipeW")
)

type pipeAddr string

func (a pipeAddr) Network() string { return "pipe" }
func (a pipeAddr) String() string  { return string(a) }

type pipeTimeoutError struct{}

func (pipeTimeoutError) Error() string   { return "ams: pipe i/o timeout" }
func (pipeTimeoutError) Timeout() bool   { return true }
func (pipeTimeoutError) Temporary() bool { return true }
func (pipeTimeoutError) Unwrap() error   { return os.ErrDeadlineExceeded }

// DefaultDialer 返回 Windows 平台基于 golang.org/x/sys/windows 的纯 Go Overlapped Named Pipe 拨号器。
func DefaultDialer() Dialer {
	return DialFunc(dialWindowsPipe)
}

func waitNamedPipe(name *uint16, timeoutMs uint32) error {
	r1, _, err := procWaitNamedPipe.Call(uintptr(unsafe.Pointer(name)), uintptr(timeoutMs))
	runtime.KeepAlive(name)
	if r1 == 0 {
		if err != nil && err != syscall.Errno(0) {
			return err
		}
		return windows.ERROR_SEM_TIMEOUT
	}
	return nil
}

func dialWindowsPipe(ctx context.Context, endpoint string) (net.Conn, error) {
	if !strings.HasPrefix(endpoint, `\\.\pipe\`) {
		return nil, fmt.Errorf("ams: 非法 Windows Named Pipe 端点: %q", endpoint)
	}
	wpath, err := windows.UTF16PtrFromString(endpoint)
	if err != nil {
		return nil, fmt.Errorf("ams: 编码 pipe 路径失败: %w", err)
	}

	flags := uint32(windows.FILE_FLAG_OVERLAPPED | winSecuritySQOSPresent)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, err := windows.CreateFile(
			wpath,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			flags,
			0,
		)
		if err == nil {
			conn, wrapErr := newWinPipeConn(h, endpoint)
			if wrapErr != nil {
				_ = windows.CloseHandle(h)
				return nil, wrapErr
			}
			return conn, nil
		}
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) {
			return nil, fmt.Errorf("ams: 打开 Named Pipe %s 失败: %w", endpoint, err)
		}

		waitMs := uint32(50)
		if dl, ok := ctx.Deadline(); ok {
			rem := time.Until(dl)
			if rem <= 0 {
				return nil, context.DeadlineExceeded
			}
			if rem < 50*time.Millisecond {
				ms := rem.Milliseconds()
				if ms < 1 {
					ms = 1
				}
				waitMs = uint32(ms)
			}
		}
		_ = waitNamedPipe(wpath, waitMs)
	}
}

// winPipeConn 使用 FILE_FLAG_OVERLAPPED 实现全双工 Windows Named Pipe net.Conn：
// Read 与 Write 各自持独立堆分配的 OVERLAPPED 与收发缓冲区，避免 Go 协程栈迁移(copystack)导致内核写入失效栈地址，
// 支持并发全双工、独立超时与无死锁 Close。
type winPipeConn struct {
	addr          pipeAddr
	handleMu      sync.RWMutex
	h             windows.Handle
	readEvent     windows.Handle
	writeEvent    windows.Handle
	readWake      windows.Handle
	writeWake     windows.Handle
	closeEvent    windows.Handle
	readMu        sync.Mutex
	writeMu       sync.Mutex
	readOv        windows.Overlapped
	writeOv       windows.Overlapped
	readN         uint32
	writeN        uint32
	readBuf       []byte
	writeBuf      []byte
	readDeadline  atomic.Int64
	writeDeadline atomic.Int64
	closed        atomic.Bool
	closeOnce     sync.Once
}

func newWinPipeConn(h windows.Handle, endpoint string) (*winPipeConn, error) {
	mkEv := func(manualReset uint32) (windows.Handle, error) {
		return windows.CreateEvent(nil, manualReset, 0, nil)
	}
	var handles []windows.Handle
	cleanup := func() {
		for _, eh := range handles {
			if eh != 0 {
				_ = windows.CloseHandle(eh)
			}
		}
	}
	re, err := mkEv(1)
	if err != nil {
		return nil, err
	}
	handles = append(handles, re)
	we, err := mkEv(1)
	if err != nil {
		cleanup()
		return nil, err
	}
	handles = append(handles, we)
	rw, err := mkEv(0)
	if err != nil {
		cleanup()
		return nil, err
	}
	handles = append(handles, rw)
	ww, err := mkEv(0)
	if err != nil {
		cleanup()
		return nil, err
	}
	handles = append(handles, ww)
	ce, err := mkEv(1)
	if err != nil {
		cleanup()
		return nil, err
	}
	return &winPipeConn{
		addr:       pipeAddr(endpoint),
		h:          h,
		readEvent:  re,
		writeEvent: we,
		readWake:   rw,
		writeWake:  ww,
		closeEvent: ce,
		readBuf:    make([]byte, winPipeBufSize),
		writeBuf:   make([]byte, winPipeBufSize),
	}, nil
}

func deadlineToWaitMs(dlNano int64) (uint32, bool) {
	if dlNano == 0 {
		return windows.INFINITE, false
	}
	rem := time.Until(time.Unix(0, dlNano))
	if rem <= 0 {
		return 0, true
	}
	ms := rem.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	if ms > 0x7fffffff {
		ms = 0x7fffffff
	}
	return uint32(ms), false
}

func isPipeEOF(err error) bool {
	return errors.Is(err, windows.ERROR_BROKEN_PIPE) ||
		errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED) ||
		errors.Is(err, windows.ERROR_NO_DATA)
}

func (c *winPipeConn) Read(p []byte) (int, error) {
	// 确保在 Windows 内核持有异步 OVERLAPPED 与缓冲区指针期间 c 始终存活于堆上
	defer runtime.KeepAlive(c)

	c.readMu.Lock()
	defer c.readMu.Unlock()

	c.handleMu.RLock()
	defer c.handleMu.RUnlock()

	if c.closed.Load() {
		return 0, net.ErrClosed
	}
	if len(p) == 0 {
		return 0, nil
	}
	if _, expired := deadlineToWaitMs(c.readDeadline.Load()); expired {
		return 0, pipeTimeoutError{}
	}

	want := len(p)
	if want > len(c.readBuf) {
		want = len(c.readBuf)
	}
	rbuf := c.readBuf[:want]

	_ = windows.ResetEvent(c.readEvent)
	c.readOv = windows.Overlapped{HEvent: c.readEvent}
	c.readN = 0
	err := windows.ReadFile(c.h, rbuf, &c.readN, &c.readOv)
	if err == nil {
		copy(p, rbuf[:c.readN])
		return int(c.readN), nil
	}
	if isPipeEOF(err) {
		return 0, io.EOF
	}
	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		return 0, err
	}

	waitHandles := []windows.Handle{c.readEvent, c.closeEvent, c.readWake}
	for {
		waitMs, expired := deadlineToWaitMs(c.readDeadline.Load())
		if expired {
			_ = windows.CancelIoEx(c.h, &c.readOv)
			gerr := windows.GetOverlappedResult(c.h, &c.readOv, &c.readN, true)
			if gerr == nil && c.readN > 0 {
				copy(p, rbuf[:c.readN])
				return int(c.readN), nil
			}
			return 0, pipeTimeoutError{}
		}
		ev, werr := windows.WaitForMultipleObjects(waitHandles, false, waitMs)
		if werr != nil {
			_ = windows.CancelIoEx(c.h, &c.readOv)
			_ = windows.GetOverlappedResult(c.h, &c.readOv, &c.readN, true)
			return 0, werr
		}
		switch ev {
		case windows.WAIT_OBJECT_0:
			gerr := windows.GetOverlappedResult(c.h, &c.readOv, &c.readN, true)
			if gerr == nil {
				copy(p, rbuf[:c.readN])
				return int(c.readN), nil
			}
			if isPipeEOF(gerr) {
				return 0, io.EOF
			}
			if errors.Is(gerr, windows.ERROR_OPERATION_ABORTED) && c.closed.Load() {
				return 0, net.ErrClosed
			}
			if c.readN > 0 {
				copy(p, rbuf[:c.readN])
			}
			return int(c.readN), gerr
		case windows.WAIT_OBJECT_0 + 1:
			_ = windows.CancelIoEx(c.h, &c.readOv)
			gerr := windows.GetOverlappedResult(c.h, &c.readOv, &c.readN, true)
			if gerr == nil && c.readN > 0 {
				copy(p, rbuf[:c.readN])
				return int(c.readN), nil
			}
			return 0, net.ErrClosed
		case windows.WAIT_OBJECT_0 + 2:
			continue
		case uint32(windows.WAIT_TIMEOUT):
			_ = windows.CancelIoEx(c.h, &c.readOv)
			gerr := windows.GetOverlappedResult(c.h, &c.readOv, &c.readN, true)
			if gerr == nil && c.readN > 0 {
				copy(p, rbuf[:c.readN])
				return int(c.readN), nil
			}
			return 0, pipeTimeoutError{}
		default:
			_ = windows.CancelIoEx(c.h, &c.readOv)
			_ = windows.GetOverlappedResult(c.h, &c.readOv, &c.readN, true)
			return 0, fmt.Errorf("ams: WaitForMultipleObjects 异常返回: %d", ev)
		}
	}
}

func (c *winPipeConn) Write(p []byte) (int, error) {
	// 确保在 Windows 内核持有异步 OVERLAPPED 与缓冲区指针期间 c 始终存活于堆上
	defer runtime.KeepAlive(c)

	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	c.handleMu.RLock()
	defer c.handleMu.RUnlock()

	if c.closed.Load() {
		return 0, net.ErrClosed
	}
	if len(p) == 0 {
		return 0, nil
	}

	written := 0
	for written < len(p) {
		if _, expired := deadlineToWaitMs(c.writeDeadline.Load()); expired {
			return written, pipeTimeoutError{}
		}
		chunk := len(p) - written
		if chunk > len(c.writeBuf) {
			chunk = len(c.writeBuf)
		}
		wbuf := c.writeBuf[:chunk]
		copy(wbuf, p[written:written+chunk])

		_ = windows.ResetEvent(c.writeEvent)
		c.writeOv = windows.Overlapped{HEvent: c.writeEvent}
		c.writeN = 0
		err := windows.WriteFile(c.h, wbuf, &c.writeN, &c.writeOv)
		if err == nil {
			written += int(c.writeN)
			continue
		}
		if isPipeEOF(err) {
			return written, io.ErrClosedPipe
		}
		if !errors.Is(err, windows.ERROR_IO_PENDING) {
			return written, err
		}

		waitHandles := []windows.Handle{c.writeEvent, c.closeEvent, c.writeWake}
		doneChunk := false
		for !doneChunk {
			waitMs, expired := deadlineToWaitMs(c.writeDeadline.Load())
			if expired {
				_ = windows.CancelIoEx(c.h, &c.writeOv)
				gerr := windows.GetOverlappedResult(c.h, &c.writeOv, &c.writeN, true)
				if gerr == nil {
					written += int(c.writeN)
					doneChunk = true
					break
				}
				return written, pipeTimeoutError{}
			}
			ev, werr := windows.WaitForMultipleObjects(waitHandles, false, waitMs)
			if werr != nil {
				_ = windows.CancelIoEx(c.h, &c.writeOv)
				_ = windows.GetOverlappedResult(c.h, &c.writeOv, &c.writeN, true)
				return written, werr
			}
			switch ev {
			case windows.WAIT_OBJECT_0:
				gerr := windows.GetOverlappedResult(c.h, &c.writeOv, &c.writeN, true)
				if gerr == nil {
					written += int(c.writeN)
					doneChunk = true
				} else if isPipeEOF(gerr) {
					return written, io.ErrClosedPipe
				} else if errors.Is(gerr, windows.ERROR_OPERATION_ABORTED) && c.closed.Load() {
					return written, net.ErrClosed
				} else {
					return written, gerr
				}
			case windows.WAIT_OBJECT_0 + 1:
				_ = windows.CancelIoEx(c.h, &c.writeOv)
				_ = windows.GetOverlappedResult(c.h, &c.writeOv, &c.writeN, true)
				return written, net.ErrClosed
			case windows.WAIT_OBJECT_0 + 2:
				continue
			case uint32(windows.WAIT_TIMEOUT):
				_ = windows.CancelIoEx(c.h, &c.writeOv)
				gerr := windows.GetOverlappedResult(c.h, &c.writeOv, &c.writeN, true)
				if gerr == nil {
					written += int(c.writeN)
					doneChunk = true
				} else {
					return written, pipeTimeoutError{}
				}
			default:
				_ = windows.CancelIoEx(c.h, &c.writeOv)
				_ = windows.GetOverlappedResult(c.h, &c.writeOv, &c.writeN, true)
				return written, fmt.Errorf("ams: WaitForMultipleObjects 异常返回: %d", ev)
			}
		}
	}
	return written, nil
}

func (c *winPipeConn) Close() error {
	c.closeOnce.Do(func() {
		c.closed.Store(true)
		_ = windows.SetEvent(c.closeEvent)
		// 先取消在途重叠 I/O，唤醒持有 handleMu.RLock 的读/写协程，再独占关闭句柄防复用竞态
		_ = windows.CancelIoEx(c.h, nil)
		c.handleMu.Lock()
		if c.h != 0 && c.h != windows.InvalidHandle {
			_ = windows.CloseHandle(c.h)
			c.h = windows.InvalidHandle
		}
		for _, eh := range []windows.Handle{c.readEvent, c.writeEvent, c.readWake, c.writeWake, c.closeEvent} {
			if eh != 0 {
				_ = windows.CloseHandle(eh)
			}
		}
		c.readEvent, c.writeEvent, c.readWake, c.writeWake, c.closeEvent = 0, 0, 0, 0, 0
		c.handleMu.Unlock()
	})
	return nil
}

func (c *winPipeConn) LocalAddr() net.Addr  { return c.addr }
func (c *winPipeConn) RemoteAddr() net.Addr { return c.addr }

func (c *winPipeConn) SetDeadline(t time.Time) error {
	_ = c.SetReadDeadline(t)
	return c.SetWriteDeadline(t)
}

func (c *winPipeConn) SetReadDeadline(t time.Time) error {
	if t.IsZero() {
		c.readDeadline.Store(0)
	} else {
		c.readDeadline.Store(t.UnixNano())
	}
	c.handleMu.RLock()
	if !c.closed.Load() && c.readWake != 0 {
		_ = windows.SetEvent(c.readWake)
	}
	c.handleMu.RUnlock()
	return nil
}

func (c *winPipeConn) SetWriteDeadline(t time.Time) error {
	if t.IsZero() {
		c.writeDeadline.Store(0)
	} else {
		c.writeDeadline.Store(t.UnixNano())
	}
	c.handleMu.RLock()
	if !c.closed.Load() && c.writeWake != 0 {
		_ = windows.SetEvent(c.writeWake)
	}
	c.handleMu.RUnlock()
	return nil
}

// ListenEndpoint 在 Windows 上监听 Named Pipe 端点（拒绝远程客户端 PIPE_REJECT_REMOTE_CLIENTS）。
func ListenEndpoint(endpoint string) (net.Listener, error) {
	if !strings.HasPrefix(endpoint, `\\.\pipe\`) {
		return nil, fmt.Errorf("ams: 非法 Windows Named Pipe 端点: %q", endpoint)
	}
	wpath, err := windows.UTF16PtrFromString(endpoint)
	if err != nil {
		return nil, err
	}
	first, err := createPipeInstance(wpath, true)
	if err != nil {
		return nil, fmt.Errorf("ams: 创建 Named Pipe %s 失败: %w", endpoint, err)
	}
	closeEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(first)
		return nil, err
	}
	return &winPipeListener{
		endpoint:   endpoint,
		wpath:      wpath,
		nextHandle: first,
		closeEvent: closeEv,
	}, nil
}

func createPipeInstance(wpath *uint16, first bool) (windows.Handle, error) {
	openMode := uint32(windows.PIPE_ACCESS_DUPLEX | windows.FILE_FLAG_OVERLAPPED)
	if first {
		openMode |= winPipeFirstInstance
	}
	pipeMode := uint32(windows.PIPE_TYPE_BYTE | windows.PIPE_READMODE_BYTE | windows.PIPE_WAIT | winPipeRejectRemoteClients)
	h, err := windows.CreateNamedPipe(
		wpath,
		openMode,
		pipeMode,
		windows.PIPE_UNLIMITED_INSTANCES,
		winPipeBufSize,
		winPipeBufSize,
		0,
		nil,
	)
	if err != nil {
		return windows.InvalidHandle, err
	}
	return h, nil
}

type winPipeListener struct {
	endpoint   string
	wpath      *uint16
	acceptMu   sync.RWMutex
	mu         sync.Mutex
	nextHandle windows.Handle
	closeEvent windows.Handle
	closed     atomic.Bool
	closeOnce  sync.Once
}

type acceptOverlapped struct {
	ov    windows.Overlapped
	dummy uint32
}

var acceptOvPool = sync.Pool{
	New: func() any { return new(acceptOverlapped) },
}

func (l *winPipeListener) Accept() (net.Conn, error) {
	for {
		conn, retry, err := l.acceptOnce()
		if err != nil {
			return nil, err
		}
		if retry {
			continue
		}
		return conn, nil
	}
}

func (l *winPipeListener) acceptOnce() (net.Conn, bool, error) {
	l.acceptMu.RLock()
	defer l.acceptMu.RUnlock()

	if l.closed.Load() || l.closeEvent == 0 {
		return nil, false, net.ErrClosed
	}

	l.mu.Lock()
	if l.closed.Load() {
		l.mu.Unlock()
		return nil, false, net.ErrClosed
	}
	h := l.nextHandle
	l.nextHandle = windows.InvalidHandle
	l.mu.Unlock()

	if h == 0 || h == windows.InvalidHandle {
		var err error
		h, err = createPipeInstance(l.wpath, false)
		if err != nil {
			return nil, false, err
		}
	}

	accEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(h)
		return nil, false, err
	}
	// 通过 sync.Pool 获取堆分配 acceptOverlapped，确保在 ConnectNamedPipe 挂起期间永不受栈迁移影响
	ao := acceptOvPool.Get().(*acceptOverlapped)
	ao.ov = windows.Overlapped{HEvent: accEv}
	ao.dummy = 0
	defer func() {
		ao.ov = windows.Overlapped{}
		ao.dummy = 0
		acceptOvPool.Put(ao)
	}()
	defer runtime.KeepAlive(ao)

	err = windows.ConnectNamedPipe(h, &ao.ov)
	connected := false
	if err == nil || errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
		connected = true
	} else if errors.Is(err, windows.ERROR_IO_PENDING) {
		ev, werr := windows.WaitForMultipleObjects([]windows.Handle{accEv, l.closeEvent}, false, windows.INFINITE)
		if werr != nil || ev != windows.WAIT_OBJECT_0 {
			_ = windows.CancelIoEx(h, &ao.ov)
			_ = windows.GetOverlappedResult(h, &ao.ov, &ao.dummy, true)
			_ = windows.CloseHandle(accEv)
			_ = windows.CloseHandle(h)
			if l.closed.Load() {
				return nil, false, net.ErrClosed
			}
			if werr != nil {
				return nil, false, werr
			}
			return nil, false, net.ErrClosed
		}
		if gerr := windows.GetOverlappedResult(h, &ao.ov, &ao.dummy, true); gerr == nil {
			connected = true
		} else if !errors.Is(gerr, windows.ERROR_NO_DATA) {
			_ = windows.CloseHandle(accEv)
			_ = windows.CloseHandle(h)
			if l.closed.Load() {
				return nil, false, net.ErrClosed
			}
			return nil, true, nil
		}
	}
	_ = windows.CloseHandle(accEv)
	if !connected {
		_ = windows.CloseHandle(h)
		return nil, true, nil
	}

	// 立即预建下一管道实例，消除连续 Accept 间隙客户端触发 ERROR_FILE_NOT_FOUND 的竞态
	if !l.closed.Load() {
		if nextH, nerr := createPipeInstance(l.wpath, false); nerr == nil {
			l.mu.Lock()
			if l.closed.Load() {
				_ = windows.CloseHandle(nextH)
			} else {
				l.nextHandle = nextH
			}
			l.mu.Unlock()
		}
	}

	conn, wrapErr := newWinPipeConn(h, l.endpoint)
	if wrapErr != nil {
		_ = windows.CloseHandle(h)
		return nil, false, wrapErr
	}
	return conn, false, nil
}

func (l *winPipeListener) Close() error {
	l.closeOnce.Do(func() {
		l.closed.Store(true)
		if l.closeEvent != 0 {
			_ = windows.SetEvent(l.closeEvent)
		}
		// 等待所有在途 Accept 退出 WaitForMultipleObjects 后再释放 closeEvent 与预建管道句柄
		l.acceptMu.Lock()
		l.mu.Lock()
		if l.nextHandle != 0 && l.nextHandle != windows.InvalidHandle {
			_ = windows.CloseHandle(l.nextHandle)
			l.nextHandle = windows.InvalidHandle
		}
		l.mu.Unlock()
		if l.closeEvent != 0 {
			_ = windows.CloseHandle(l.closeEvent)
			l.closeEvent = 0
		}
		l.acceptMu.Unlock()
	})
	return nil
}

func (l *winPipeListener) Addr() net.Addr { return pipeAddr(l.endpoint) }

func openFileExclusive0600(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}

func checkFileOwnerAndPerms(path string, fi os.FileInfo, _ bool) error {
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("ams: 拒绝符号链接文件: %s", path)
	}
	wpath, err := windows.UTF16PtrFromString(path)
	if err == nil {
		if attrs, aerr := windows.GetFileAttributes(wpath); aerr == nil {
			if attrs&winAttrReparsePoint != 0 {
				return fmt.Errorf("ams: 拒绝重解析点文件: %s", path)
			}
		}
	}
	return nil
}

func syncParentDir(_ string) {}
