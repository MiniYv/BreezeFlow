package session

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

func TestFrameConnRoundTrip(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	client := NewFrameConn(a, "a", 1024)
	server := NewFrameConn(b, "b", 1024)

	done := make(chan error, 1)
	go func() {
		done <- client.WriteFrame([]byte(`{"x":1}`))
	}()
	frame, err := server.ReadFrame()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(frame) != `{"x":1}` {
		t.Fatalf("frame: %q", frame)
	}
	if err := <-done; err != nil {
		t.Fatalf("write: %v", err)
	}
}

func TestFrameLimits(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	c := NewFrameConn(a, "a", 16)
	if err := c.WriteFrame([]byte("0123456789012345678")); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversized write must fail: %v", err)
	}
	if err := c.WriteFrame(nil); err == nil {
		t.Fatal("empty frame must fail")
	}
	if DefaultMaxFrameBytes != 1<<20 || MaxFrameBytesCap != 128<<20 {
		t.Fatal("frame limits drifted from contract")
	}
	if clampMaxFrameBytes(-1) != DefaultMaxFrameBytes {
		t.Fatal("clamp default")
	}
}

func TestBadLengthRejected(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	reader := NewFrameConn(b, "b", 1024)
	go func() {
		_, _ = a.Write([]byte{0, 0, 0, 1, 'x'})
	}()
	if _, err := reader.ReadFrame(); !errors.Is(err, ErrBadLength) {
		t.Fatalf("want ErrBadLength, got %v", err)
	}
}

func TestFakeAndSupervisor(t *testing.T) {
	fake := NewFake()
	sup := NewSupervisor(fake, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	handled := make(chan string, 1)
	go func() {
		defer close(done)
		_ = sup.Run(ctx, func(_ context.Context, c Conn) error {
			frame, err := c.ReadFrame()
			if err != nil {
				return err
			}
			handled <- string(frame)
			return nil
		})
	}()

	host, server := NewPipePair("unit")
	if err := fake.Push(server); err != nil {
		t.Fatalf("push: %v", err)
	}
	if err := host.WriteFrame([]byte("ping")); err != nil {
		t.Fatalf("write: %v", err)
	}
	select {
	case got := <-handled:
		if got != "ping" {
			t.Fatalf("handler got %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("handler never ran")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("supervisor did not stop")
	}
	if sup.Stats().Accepted != 1 {
		t.Fatalf("accepted stat: %+v", sup.Stats())
	}
}

func TestFakePushAfterClose(t *testing.T) {
	fake := NewFake()
	_ = fake.Close()
	host, server := NewPipePair("x")
	defer host.Close()
	if err := fake.Push(server); err == nil {
		t.Fatal("push after close must fail")
	}
	if _, err := fake.Accept(context.Background()); !errors.Is(err, io.EOF) {
		t.Fatalf("accept after close: %v", err)
	}
}

func TestBackoffGrowthAndCap(t *testing.T) {
	b := NewBackoff()
	b.Min = 10 * time.Millisecond
	b.Max = 80 * time.Millisecond
	b.Factor = 2
	b.Jitter = 0

	d1 := b.Next()
	d2 := b.Next()
	d3 := b.Next()
	d4 := b.Next()
	if !(d1 < d2 && d2 < d3) {
		t.Fatalf("backoff must grow: %v %v %v", d1, d2, d3)
	}
	if d4 > b.Max {
		t.Fatalf("backoff exceeds max: %v", d4)
	}
	b.Reset()
	if got := b.Next(); got != b.Min {
		t.Fatalf("reset must return to min, got %v", got)
	}
}

func TestStdioEndpointRequiresCommand(t *testing.T) {
	if _, err := StartStdio("   ", 1024); err == nil {
		t.Fatal("empty command must fail")
	}
}
