package permission

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestRefreshDefaultsAndBackoffSequence(t *testing.T) {
	d := DefaultRefreshConfig()
	if d.Debounce != 500*time.Millisecond || d.MinInterval != 30*time.Second ||
		d.BackoffBase != 5*time.Second || d.BackoffMax != 60*time.Second {
		t.Fatalf("unexpected defaults: %+v", d)
	}
	c := NewRefreshCoordinator(RefreshOptions{Config: d, Manual: true})
	defer c.Close()
	want := []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second, 60 * time.Second, 60 * time.Second}
	for i, w := range want {
		if got := c.backoff(d, i+1); got != w {
			t.Fatalf("backoff(%d)=%v want %v", i+1, got, w)
		}
	}
}

func TestRefreshDebounceCoalesceAndMinInterval(t *testing.T) {
	clock := newFakeClock()
	var calls atomic.Int32
	started := make(chan string, 16)
	block := make(chan struct{})
	c := NewRefreshCoordinator(RefreshOptions{
		Config: RefreshConfig{Debounce: 100 * time.Millisecond, MinInterval: time.Second,
			BackoffBase: time.Second, BackoffMax: 4 * time.Second},
		Fetch: func(ctx context.Context, key string) error {
			calls.Add(1)
			started <- key
			<-block
			return nil
		},
		Now: clock.Now, Manual: true,
	})
	defer c.Close()

	c.Trigger("friends")
	clock.Advance(40 * time.Millisecond)
	c.Trigger("friends")
	clock.Advance(40 * time.Millisecond)
	c.Trigger("friends")
	if next := c.RunDue(clock.Now()); next.IsZero() {
		t.Fatal("debounced refresh should have a future due time")
	}
	select {
	case k := <-started:
		t.Fatalf("fetch ran before debounce expired: %s", k)
	default:
	}
	clock.Advance(100 * time.Millisecond)
	c.RunDue(clock.Now())
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("debounced fetch did not start")
	}
	if calls.Load() != 1 {
		t.Fatalf("expected one coalesced call, got %d", calls.Load())
	}
	// Triggers while in flight only keep the dirty flag; no second fetch starts.
	c.Trigger("friends")
	c.Trigger("friends")
	c.RunDue(clock.Now().Add(time.Second))
	if calls.Load() != 1 {
		t.Fatalf("singleflight violated: calls=%d", calls.Load())
	}
	close(block)
	waitFor(t, "first refresh settle", func() bool { return !c.Stats("friends").InFlight })
	// Min interval applies after the last attempt even when dirty remained.
	if next := c.RunDue(clock.Now().Add(200 * time.Millisecond)); next.IsZero() {
		t.Fatal("dirty dataset should remain scheduled after finish")
	}
	if calls.Load() != 1 {
		t.Fatalf("min interval violated: calls=%d", calls.Load())
	}
	clock.Advance(1100 * time.Millisecond)
	c.RunDue(clock.Now())
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("dirty dataset was not refreshed after cooldown")
	}
	waitFor(t, "second refresh settle", func() bool { return !c.Stats("friends").InFlight })
	if calls.Load() != 2 {
		t.Fatalf("expected two total calls, got %d", calls.Load())
	}
}

func TestRefreshSingleflight(t *testing.T) {
	clock := newFakeClock()
	var calls atomic.Int32
	started := make(chan string, 8)
	block := make(chan struct{})
	c := NewRefreshCoordinator(RefreshOptions{
		Config: RefreshConfig{Debounce: 10 * time.Millisecond, MinInterval: 10 * time.Millisecond,
			BackoffBase: 50 * time.Millisecond, BackoffMax: 100 * time.Millisecond},
		Fetch: func(ctx context.Context, key string) error {
			calls.Add(1)
			started <- key
			<-block
			return nil
		},
		Now: clock.Now, Manual: true,
	})
	defer c.Close()
	c.Trigger("groups")
	clock.Advance(10 * time.Millisecond)
	c.RunDue(clock.Now())
	<-started
	for i := 0; i < 3; i++ {
		c.Trigger("groups")
	}
	c.RunDue(clock.Now().Add(time.Second))
	if calls.Load() != 1 {
		t.Fatalf("singleflight violated: calls=%d", calls.Load())
	}
	close(block)
	waitFor(t, "first refresh settle", func() bool { return !c.Stats("groups").InFlight })
	clock.Advance(100 * time.Millisecond)
	c.RunDue(clock.Now())
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("second refresh did not start")
	}
	waitFor(t, "second refresh settle", func() bool { return !c.Stats("groups").InFlight })
	if calls.Load() != 2 {
		t.Fatalf("expected exactly two calls, got %d", calls.Load())
	}
}

func TestRefreshFailureBackoffAndRecovery(t *testing.T) {
	clock := newFakeClock()
	var calls atomic.Int32
	c := NewRefreshCoordinator(RefreshOptions{
		Config: RefreshConfig{Debounce: 10 * time.Millisecond, MinInterval: 20 * time.Millisecond,
			BackoffBase: 100 * time.Millisecond, BackoffMax: 250 * time.Millisecond},
		Fetch: func(ctx context.Context, key string) error {
			n := calls.Add(1)
			if n <= 2 {
				return errors.New("boom")
			}
			return nil
		},
		Now: clock.Now, Manual: true,
	})
	defer c.Close()
	start := clock.Now()
	c.Trigger("friends")
	clock.Advance(10 * time.Millisecond)
	c.RunDue(clock.Now())
	waitFor(t, "first failure", func() bool {
		st := c.Stats("friends")
		return !st.InFlight && st.Failures == 1
	})
	if calls.Load() != 1 {
		t.Fatalf("calls=%d want 1", calls.Load())
	}
	// First failure backs off 100ms from the attempt at start+10ms.
	c.Trigger("friends")
	if next := c.RunDue(start.Add(50 * time.Millisecond)); next.IsZero() {
		t.Fatal("backed off dataset should be scheduled")
	}
	if calls.Load() != 1 {
		t.Fatalf("retried before backoff: calls=%d", calls.Load())
	}
	clock.Advance(60 * time.Millisecond)
	c.RunDue(start.Add(110 * time.Millisecond))
	waitFor(t, "second failure", func() bool {
		st := c.Stats("friends")
		return !st.InFlight && st.Failures == 2
	})
	if calls.Load() != 2 {
		t.Fatalf("calls=%d want 2", calls.Load())
	}
	// Second failure backs off 200ms from the attempt at start+110ms.
	c.Trigger("friends")
	if next := c.RunDue(start.Add(200 * time.Millisecond)); next.IsZero() {
		t.Fatal("second backoff should be scheduled")
	}
	if calls.Load() != 2 {
		t.Fatalf("retried before second backoff: calls=%d", calls.Load())
	}
	clock.Advance(110 * time.Millisecond)
	c.RunDue(start.Add(310 * time.Millisecond))
	waitFor(t, "recovery", func() bool {
		st := c.Stats("friends")
		return !st.InFlight && st.Failures == 0
	})
	if calls.Load() != 3 {
		t.Fatalf("calls=%d want 3", calls.Load())
	}
	// Success clears backoff; the next refresh only waits for the min interval.
	c.Trigger("friends")
	if next := c.RunDue(start.Add(190 * time.Millisecond)); next.IsZero() {
		t.Fatal("recovered dataset should be scheduled by debounce/min interval")
	}
	clock.Advance(30 * time.Millisecond)
	c.RunDue(start.Add(200 * time.Millisecond))
	waitFor(t, "post-recovery refresh", func() bool { return !c.Stats("friends").InFlight })
	if calls.Load() != 4 {
		t.Fatalf("calls=%d want 4", calls.Load())
	}
}

func TestRefreshPerDatasetPolicy(t *testing.T) {
	clock := newFakeClock()
	started := make(chan string, 8)
	c := NewRefreshCoordinator(RefreshOptions{
		Config: RefreshConfig{Debounce: 100 * time.Millisecond, MinInterval: time.Second,
			BackoffBase: time.Second, BackoffMax: 4 * time.Second},
		Policies: map[string]RefreshConfig{
			"members": {Debounce: 5 * time.Millisecond, MinInterval: 50 * time.Millisecond,
				BackoffBase: 20 * time.Millisecond, BackoffMax: 100 * time.Millisecond},
		},
		Fetch: func(ctx context.Context, key string) error {
			started <- key
			return nil
		},
		Now: clock.Now, Manual: true,
	})
	defer c.Close()
	c.Trigger("friends")
	c.Trigger("members")
	clock.Advance(6 * time.Millisecond)
	c.RunDue(clock.Now())
	select {
	case key := <-started:
		if key != "members" {
			t.Fatalf("unexpected fetch %q", key)
		}
	case <-time.After(time.Second):
		t.Fatal("members dataset did not refresh with its own debounce")
	}
	select {
	case key := <-started:
		t.Fatalf("friends refreshed too early: %s", key)
	case <-time.After(20 * time.Millisecond):
	}
	clock.Advance(100 * time.Millisecond)
	c.RunDue(clock.Now())
	select {
	case key := <-started:
		if key != "friends" {
			t.Fatalf("unexpected fetch %q", key)
		}
	case <-time.After(time.Second):
		t.Fatal("friends dataset did not refresh after its debounce")
	}
}
