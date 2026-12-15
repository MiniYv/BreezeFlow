//go:build linux

package qq

import (
	"context"
	"testing"
	"time"
)

// TestGoqGateBlocksUntilCancel proves the Linux external source hands the
// qqLink capture reader a gate that only unblocks on cancellation: the goq IPC
// client (not the reader) owns the actual connection, so ReadFrame must not
// compete for frames.
func TestGoqGateBlocksUntilCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	g := &goqGate{ctx: ctx}

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = g.ReadFrame()
	}()
	select {
	case <-done:
		t.Fatal("ReadFrame returned before cancellation")
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("ReadFrame did not unblock after cancellation")
	}
	if err := g.WriteFrame(nil); err != nil {
		t.Fatalf("WriteFrame should be a no-op, got %v", err)
	}
	if err := g.Close(); err != nil {
		t.Fatalf("Close should be a no-op, got %v", err)
	}
	if got := g.Remote(); got != goqPipePath() {
		t.Fatalf("Remote() = %q, want %q", got, goqPipePath())
	}
}
