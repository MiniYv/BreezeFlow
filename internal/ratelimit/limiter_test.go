package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTryAcquireBurstAndRefill(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	l := New(Options{
		RatePerSecond: 2,
		BurstCapacity: 3,
		MaxBuckets:    16,
		IdleTTL:       10 * time.Second,
		NowFunc:       clock,
	})
	defer l.Close()

	for i := 0; i < 3; i++ {
		if !l.TryAcquire("peer:1", 1) {
			t.Fatalf("burst attempt %d should succeed", i+1)
		}
	}
	if l.TryAcquire("peer:1", 1) {
		t.Fatal("4th immediate attempt should fail")
	}
	if d := l.RetryAfter("peer:1", 1); d < 400*time.Millisecond || d > 600*time.Millisecond {
		t.Fatalf("unexpected retry-after: %v", d)
	}

	// Advance 500ms -> 1 token refilled at 2 req/s.
	advance(500 * time.Millisecond)
	if !l.TryAcquire("peer:1", 1) {
		t.Fatal("expected 1 refilled token after 500ms")
	}
	if l.TryAcquire("peer:1", 1) {
		t.Fatal("should be exhausted again")
	}

	// Refund returns token capped at BurstCapacity.
	l.Refund("peer:1", 10)
	for i := 0; i < 3; i++ {
		if !l.TryAcquire("peer:1", 1) {
			t.Fatalf("post-refund attempt %d should succeed", i+1)
		}
	}
	if l.TryAcquire("peer:1", 1) {
		t.Fatal("refund must not exceed BurstCapacity")
	}
}

func TestClockRollbackImmunity(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	setNow := func(ts time.Time) {
		mu.Lock()
		now = ts
		mu.Unlock()
	}

	l := New(Options{
		RatePerSecond: 1,
		BurstCapacity: 1,
		NowFunc:       clock,
	})
	defer l.Close()

	if !l.TryAcquire("k", 1) {
		t.Fatal("initial acquire failed")
	}
	if l.TryAcquire("k", 1) {
		t.Fatal("bucket should be empty")
	}

	// Simulate NTP step backwards by 1 hour.
	setNow(now.Add(-time.Hour))
	if l.TryAcquire("k", 1) {
		t.Fatal("rollback must not grant free tokens")
	}

	// Advancing just 1.1s from the rolled-back time must refill normally (not frozen for 1h!).
	setNow(clock().Add(1100 * time.Millisecond))
	if !l.TryAcquire("k", 1) {
		t.Fatal("bucket froze after clock rollback")
	}
}

func TestBoundedMaxBucketsInvariantConcurrent(t *testing.T) {
	const maxBuckets = 32
	l := New(Options{
		RatePerSecond:     100,
		BurstCapacity:     5,
		MaxBuckets:        maxBuckets,
		IdleTTL:           time.Minute,
		MaxQueuePerBucket: 16,
	})
	defer l.Close()

	var wg sync.WaitGroup
	var maxObserved atomic.Int64

	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(gid int) {
			defer wg.Done()
			for i := 0; i < 300; i++ {
				key := fmt.Sprintf("key-%d-%d", gid, i)
				_ = l.TryAcquire(key, 1)
				n := int64(l.Len())
				for {
					prev := maxObserved.Load()
					if n <= prev || maxObserved.CompareAndSwap(prev, n) {
						break
					}
				}
				if n > maxBuckets {
					t.Errorf("bucket count %d exceeded MaxBuckets %d", n, maxBuckets)
				}
			}
		}(g)
	}
	wg.Wait()

	if l.Len() > maxBuckets {
		t.Fatalf("final bucket count %d > MaxBuckets %d", l.Len(), maxBuckets)
	}
	if maxObserved.Load() > maxBuckets {
		t.Fatalf("max observed bucket count %d > MaxBuckets %d", maxObserved.Load(), maxBuckets)
	}
}

func TestLRUEvictionOrder(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := New(Options{
		RatePerSecond: 1,
		BurstCapacity: 1,
		MaxBuckets:    2,
		IdleTTL:       time.Hour,
		NowFunc:       func() time.Time { return now },
	})
	defer l.Close()

	// Insert A then B, exhaust both.
	if !l.TryAcquire("A", 1) || !l.TryAcquire("B", 1) {
		t.Fatal("initial A/B should succeed")
	}
	// Touch A so B becomes LRU.
	_ = l.TryAcquire("A", 1)
	// Insert C: must evict B (oldest), keeping A (exhausted).
	if !l.TryAcquire("C", 1) {
		t.Fatal("C should succeed")
	}
	if l.Len() != 2 {
		t.Fatalf("len=%d, want 2", l.Len())
	}
	// A should still be present and exhausted.
	if l.TryAcquire("A", 1) {
		t.Fatal("A should not have been evicted")
	}
	// B was evicted, so accessing B recreates it with fresh burst token (evicting C).
	if !l.TryAcquire("B", 1) {
		t.Fatal("evicted B should recreate with fresh burst")
	}
}

func TestAcquireQueueFullBackpressureAndCancelNoLeak(t *testing.T) {
	l := New(Options{
		RatePerSecond:     0.5, // 1 token per 2s
		BurstCapacity:     1,
		Jitter:            0,
		MaxBuckets:        8,
		MaxQueuePerBucket: 2,
	})
	defer l.Close()

	// Consume the 1 burst token.
	if err := l.Acquire(context.Background(), "slow"); err != nil {
		t.Fatalf("burst acquire failed: %v", err)
	}

	ctx1, cancel1 := context.WithCancel(context.Background())
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel1()
	defer cancel2()

	errCh := make(chan error, 2)
	go func() { errCh <- l.Acquire(ctx1, "slow") }()
	go func() { errCh <- l.Acquire(ctx2, "slow") }()

	// Wait until both waiters are queued.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		l.mu.Lock()
		b := l.buckets["slow"]
		qlen := 0
		if b != nil {
			qlen = len(b.waiters)
		}
		l.mu.Unlock()
		if qlen == 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// 3rd waiter must immediately get ErrQueueFull.
	start := time.Now()
	err := l.Acquire(context.Background(), "slow")
	if !errors.Is(err, ErrQueueFull) {
		t.Fatalf("expected ErrQueueFull, got %v", err)
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Fatalf("backpressure took too long: %v", time.Since(start))
	}

	// Cancel both waiters and confirm zero waiter/timer leak.
	cancel1()
	cancel2()
	for i := 0; i < 2; i++ {
		select {
		case e := <-errCh:
			if !errors.Is(e, context.Canceled) {
				t.Fatalf("expected context.Canceled, got %v", e)
			}
		case <-time.After(time.Second):
			t.Fatal("canceled waiter did not return")
		}
	}

	l.mu.Lock()
	b := l.buckets["slow"]
	qlen := len(b.waiters)
	proc := b.processing
	l.mu.Unlock()
	if qlen != 0 || proc {
		t.Fatalf("waiter leak detected: waiters=%d processing=%v", qlen, proc)
	}
}

func TestUpdateOptionsWakesWaitersWithoutDropping(t *testing.T) {
	l := New(Options{
		RatePerSecond:     0.1, // very slow: 10s per token
		BurstCapacity:     1,
		Jitter:            0,
		MaxQueuePerBucket: 8,
	})
	defer l.Close()

	if err := l.Acquire(context.Background(), "hot"); err != nil {
		t.Fatalf("initial acquire: %v", err)
	}

	done := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			done <- l.Acquire(ctx, "hot")
		}()
	}

	// Ensure waiters are parked.
	time.Sleep(30 * time.Millisecond)

	// Hot-update to high rate; waiters must finish quickly without being dropped.
	l.UpdateOptions(Options{
		RatePerSecond:     200,
		BurstCapacity:     5,
		Jitter:            0,
		MaxQueuePerBucket: 8,
	})

	for i := 0; i < 2; i++ {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("waiter %d failed after UpdateOptions: %v", i, err)
			}
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("waiter %d stalled after UpdateOptions", i)
		}
	}
}

func TestBusyBucketEvictionReleasesWaitersNoDeadlock(t *testing.T) {
	l := New(Options{
		RatePerSecond:     0.1,
		BurstCapacity:     1,
		Jitter:            0,
		MaxBuckets:        1,
		MaxQueuePerBucket: 4,
	})
	defer l.Close()

	if err := l.Acquire(context.Background(), "k1"); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		done <- l.Acquire(ctx, "k1")
	}()

	time.Sleep(30 * time.Millisecond)

	// Inserting k2 with MaxBuckets=1 must evict busy k1 and release its waiter.
	if err := l.Acquire(context.Background(), "k2"); err != nil {
		t.Fatalf("k2 acquire: %v", err)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("evicted waiter returned unexpected error: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("evicted waiter deadlocked")
	}
}

func TestCloseUnblocksWaitersAndRejectsNew(t *testing.T) {
	l := New(Options{
		RatePerSecond:     0.1,
		BurstCapacity:     1,
		Jitter:            0,
		MaxQueuePerBucket: 4,
	})
	if err := l.Acquire(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- l.Acquire(context.Background(), "x")
	}()
	time.Sleep(30 * time.Millisecond)

	l.Close()
	l.Close() // idempotent

	select {
	case err := <-errCh:
		if !errors.Is(err, ErrClosed) {
			t.Fatalf("want ErrClosed, got %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Close did not unblock waiter")
	}

	if err := l.Acquire(context.Background(), "y"); !errors.Is(err, ErrClosed) {
		t.Fatalf("post-close Acquire want ErrClosed, got %v", err)
	}
	if l.TryAcquire("y", 1) {
		t.Fatal("post-close TryAcquire must return false")
	}
}

func TestKeyNormalizationEmptyAndLong(t *testing.T) {
	l := New(Options{RatePerSecond: 1, BurstCapacity: 1})
	defer l.Close()

	if !l.TryAcquire("", 1) {
		t.Fatal("empty key first acquire failed")
	}
	if l.TryAcquire("__default__", 1) {
		t.Fatal("empty key must share __default__ bucket")
	}

	longPrefix := ""
	for i := 0; i < 260; i++ {
		longPrefix += "a"
	}
	if !l.TryAcquire(longPrefix+"1", 1) {
		t.Fatal("long key 1 failed")
	}
	if l.TryAcquire(longPrefix+"2", 1) {
		t.Fatal("keys sharing first 256 bytes should collapse to same bucket")
	}
}

func TestAcquireJitterAndCancelDuringJitter(t *testing.T) {
	l := New(Options{
		RatePerSecond: 10,
		BurstCapacity: 5,
		Jitter:        40 * time.Millisecond,
	})
	defer l.Close()

	// Normal jitter completes cleanly within bound.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := l.Acquire(ctx, "j1"); err != nil {
		t.Fatalf("jitter acquire failed: %v", err)
	}

	// Pre-canceled context returns immediately without consuming wait time.
	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	if err := l.Acquire(cctx, "j2"); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled Acquire want context.Canceled, got %v", err)
	}
}

func TestAcquireCancelDuringJitterRefundsToken(t *testing.T) {
	origRand := jitterRandFn
	jitterRandFn = func(n int64) int64 { return n - 1 }
	t.Cleanup(func() { jitterRandFn = origRand })

	// 1. Fast path: cancel during jitter must refund the 1 consumed token.
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	l := New(Options{
		RatePerSecond: 0.1, // 10s per token so refill cannot mask a leaked token
		BurstCapacity: 1,
		Jitter:        500 * time.Millisecond,
		NowFunc:       clock,
	})
	defer l.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err := l.Acquire(ctx, "fast-jitter")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("fast path cancel want DeadlineExceeded, got %v", err)
	}
	// Token must have been refunded immediately (clock did not advance).
	if !l.TryAcquire("fast-jitter", 1) {
		t.Fatal("fast path cancel during jitter leaked token")
	}

	// 2. Slow path: waiter gets token after timer fires, then cancels during jitter -> refunds token.
	l2 := New(Options{
		RatePerSecond:     50, // 20ms per token so AfterFunc wakes quickly while fake clock stays controlled
		BurstCapacity:     1,
		Jitter:            500 * time.Millisecond,
		MaxQueuePerBucket: 4,
		NowFunc:           clock,
	})
	defer l2.Close()

	// Exhaust burst token via TryAcquire.
	if !l2.TryAcquire("slow-jitter", 1) {
		t.Fatal("initial TryAcquire failed")
	}

	// Queue waiter 1: timeout 120ms (> 20ms timer wakeup, < 500ms jitter).
	ctx1, cancel1 := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel1()
	errCh1 := make(chan error, 1)
	go func() { errCh1 <- l2.Acquire(ctx1, "slow-jitter") }()

	// Wait until waiter 1 is queued, then advance fake clock by exactly 20ms (1.0 token).
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		l2.mu.Lock()
		b := l2.buckets["slow-jitter"]
		qlen := 0
		if b != nil {
			qlen = len(b.waiters)
		}
		l2.mu.Unlock()
		if qlen == 1 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	advance(20 * time.Millisecond)

	// Wait until waiter 1 is popped from the queue and sleeping in jitter (bucket empty).
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		l2.mu.Lock()
		b := l2.buckets["slow-jitter"]
		qlen := -1
		if b != nil {
			qlen = len(b.waiters)
		}
		l2.mu.Unlock()
		if qlen == 0 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if l2.TryAcquire("slow-jitter", 1) {
		t.Fatal("bucket should be empty while waiter 1 is in jitter")
	}

	// Wait for waiter 1 to cancel inside jitter and refund its token.
	select {
	case e1 := <-errCh1:
		if !errors.Is(e1, context.DeadlineExceeded) {
			t.Fatalf("slow path cancel want DeadlineExceeded, got %v", e1)
		}
	case <-time.After(time.Second):
		t.Fatal("slow path waiter did not return")
	}

	// Fake clock has not advanced; refunded token must be immediately available once.
	if !l2.TryAcquire("slow-jitter", 1) {
		t.Fatal("slow path cancel during jitter leaked token")
	}
	if l2.TryAcquire("slow-jitter", 1) {
		t.Fatal("expected only 1 refunded token")
	}
}
