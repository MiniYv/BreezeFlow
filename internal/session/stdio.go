package session

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
)

type stdioEndpoint struct {
	command string
	args    []string
	max     int

	mu     sync.Mutex
	closed bool
	cur    *stdioConn
}

type stdioConn struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	closed sync.Once
	def    Conn
}

func StartStdio(command string, maxFrame int) (Endpoint, error) {
	parts := strings.Fields(command)
	if len(parts) == 0 {
		return nil, fmt.Errorf("session: empty stdio command")
	}
	return &stdioEndpoint{command: parts[0], args: parts[1:], max: maxFrame}, nil
}

func (e *stdioEndpoint) Accept(ctx context.Context) (Conn, error) {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil, fmt.Errorf("session: endpoint closed")
	}
	if e.cur != nil && e.cur.alive() {
		c := e.cur.def
		e.mu.Unlock()
		return c, nil
	}
	cmd := exec.Command(e.command, e.args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		e.mu.Unlock()
		return nil, fmt.Errorf("session: stdio stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		e.mu.Unlock()
		return nil, fmt.Errorf("session: stdio stdout: %w", err)
	}
	cmd.Stderr = cmd.Stdout // 子进程诊断与协议共用 stdout，交由上层按帧过滤
	if err := cmd.Start(); err != nil {
		e.mu.Unlock()
		return nil, fmt.Errorf("session: start %s: %w", e.command, err)
	}
	sc := &stdioConn{cmd: cmd, stdin: stdin, stdout: stdout}
	sc.def = &stdioDef{inner: NewFrameConn(sc, e.command, e.max)}
	e.cur = sc
	e.mu.Unlock()

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
		return sc.def, nil
	}
}

func (e *stdioEndpoint) Addr() string { return "stdio:" + e.command }

func (e *stdioEndpoint) Close() error {
	e.mu.Lock()
	e.closed = true
	cur := e.cur
	e.cur = nil
	e.mu.Unlock()
	if cur != nil {
		return cur.Close()
	}
	return nil
}

func (c *stdioConn) Read(p []byte) (int, error)  { return c.stdout.Read(p) }
func (c *stdioConn) Write(p []byte) (int, error) { return c.stdin.Write(p) }

func (c *stdioConn) Close() error {
	var err error
	c.closed.Do(func() {
		_ = c.stdin.Close()
		_ = c.stdout.Close()
		if c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
		_, _ = c.cmd.Process.Wait()
	})
	return err
}

func (c *stdioConn) alive() bool { return c.cmd.ProcessState == nil }

type stdioDef struct {
	inner Conn
}

func (d *stdioDef) ReadFrame() ([]byte, error)    { return d.inner.ReadFrame() }
func (d *stdioDef) WriteFrame(f []byte) error     { return d.inner.WriteFrame(f) }
func (d *stdioDef) Close() error                  { return d.inner.Close() }
func (d *stdioDef) Remote() string                { return d.inner.Remote() }
