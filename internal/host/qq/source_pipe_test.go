package qq

import (
	"context"
	"errors"
	"testing"
	"time"

	"obrt/internal/session"
)

type retainedPipeConn struct {
	session.Conn
	closed bool
}

func (c *retainedPipeConn) Close() error { c.closed = true; return nil }

func TestWaitPipeConnRetainsSuccessfulConnection(t *testing.T) {
	want := &retainedPipeConn{}
	calls := 0
	got := waitPipeConn(context.Background(), time.Second, func() (session.Conn, error) {
		calls++
		return want, nil
	})
	if got != want || want.closed || calls != 1 {
		t.Fatalf("connection was discarded: got=%v closed=%v calls=%d", got, want.closed, calls)
	}
}

func TestWaitPipeConnHonorsCancellationAndDeadline(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0
	dial := func() (session.Conn, error) { calls++; return nil, errors.New("busy") }
	if waitPipeConn(ctx, time.Second, dial) != nil || calls != 0 {
		t.Fatal("cancelled wait attempted a connection")
	}
	if waitPipeConn(context.Background(), 0, dial) != nil || calls != 1 {
		t.Fatal("expired wait did not stop after its first failed dial")
	}
}
