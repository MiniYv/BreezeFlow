package ams

import (
	"context"
	"fmt"
	"net"
	"sync"
)

// Dialer 抽象到 AMS1 端点的流式连接建立能力（默认按平台走 Windows Named Pipe 或 Unix Domain Socket，
// 测试或自环回验证可注入基于 net.Pipe() 的 MemoryNetwork）。
type Dialer interface {
	DialContext(ctx context.Context, endpoint string) (net.Conn, error)
}

// DialFunc 将普通函数适配为 Dialer 接口。
type DialFunc func(ctx context.Context, endpoint string) (net.Conn, error)

// DialContext 调用底层拨号函数。
func (f DialFunc) DialContext(ctx context.Context, endpoint string) (net.Conn, error) {
	return f(ctx, endpoint)
}

type memAddr string

func (a memAddr) Network() string { return "mempipe" }
func (a memAddr) String() string  { return string(a) }

type memListener struct {
	addr      memAddr
	acceptCh  chan net.Conn
	closeCh   chan struct{}
	closeOnce sync.Once
	onClose   func()
}

func (l *memListener) Accept() (net.Conn, error) {
	select {
	case <-l.closeCh:
		return nil, net.ErrClosed
	case c, ok := <-l.acceptCh:
		if !ok {
			return nil, net.ErrClosed
		}
		return c, nil
	}
}

func (l *memListener) Close() error {
	l.closeOnce.Do(func() {
		close(l.closeCh)
		if l.onClose != nil {
			l.onClose()
		}
		// 排空队列中尚未 Accept 的连接，防止对端阻塞
		for {
			select {
			case c := <-l.acceptCh:
				_ = c.Close()
			default:
				return
			}
		}
	})
	return nil
}

func (l *memListener) Addr() net.Addr { return l.addr }

// MemoryNetwork 是基于标准库 net.Pipe() 的纯内存双通道传输网，零文件/零 OS 管道副作用，
// 同时实现 Listen 与 Dialer 接口，适用于单测和跨平台自环回验证。
type MemoryNetwork struct {
	mu        sync.RWMutex
	listeners map[string]*memListener
}

// NewMemoryNetwork 创建纯内存 net.Pipe() 传输网络。
func NewMemoryNetwork() *MemoryNetwork {
	return &MemoryNetwork{
		listeners: make(map[string]*memListener),
	}
}

// Listen 在内存网络中注册指定端点的监听器。
func (m *MemoryNetwork) Listen(endpoint string) (net.Listener, error) {
	if endpoint == "" {
		return nil, fmt.Errorf("ams: 内存端点名不能为空")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.listeners[endpoint]; exists {
		return nil, fmt.Errorf("ams: 内存端点已在监听: %s", endpoint)
	}
	ln := &memListener{
		addr:     memAddr(endpoint),
		acceptCh: make(chan net.Conn, 16),
		closeCh:  make(chan struct{}),
	}
	ln.onClose = func() {
		m.mu.Lock()
		if cur, ok := m.listeners[endpoint]; ok && cur == ln {
			delete(m.listeners, endpoint)
		}
		m.mu.Unlock()
	}
	m.listeners[endpoint] = ln
	return ln, nil
}

// DialContext 通过 net.Pipe() 连接内存网络中已注册的端点。
func (m *MemoryNetwork) DialContext(ctx context.Context, endpoint string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	ln, ok := m.listeners[endpoint]
	m.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("ams: 内存端点未监听: %s", endpoint)
	}

	clientConn, serverConn := net.Pipe()
	select {
	case <-ctx.Done():
		_ = clientConn.Close()
		_ = serverConn.Close()
		return nil, ctx.Err()
	case <-ln.closeCh:
		_ = clientConn.Close()
		_ = serverConn.Close()
		return nil, net.ErrClosed
	case ln.acceptCh <- serverConn:
		return clientConn, nil
	}
}
