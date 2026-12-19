package state

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSingleFlightCacheCoalesceTTLLRUAndErrors(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	now := time.Unix(1000, 0)
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	cache := NewSingleFlightCache[string](SingleFlightCacheOptions{
		MaxEntries: 2,
		DefaultTTL: 100 * time.Millisecond,
		NowFunc:    nowFn,
	})

	// 1. Concurrent coalescing: 3 concurrent callers trigger loader exactly once.
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	loader := func(context.Context) (string, error) {
		n := calls.Add(1)
		if n == 1 {
			close(started)
			<-release
		}
		return fmt.Sprintf("v%d", n), nil
	}

	results := make([]string, 3)
	errs := make([]error, 3)
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = cache.GetOrLoad(context.Background(), "g:1", loader)
		}()
	}
	<-started
	// Give sibling goroutines a brief moment to join the in-flight call.
	time.Sleep(15 * time.Millisecond)
	close(release)
	wg.Wait()

	for i := 0; i < 3; i++ {
		if errs[i] != nil || results[i] != "v1" {
			t.Fatalf("caller %d got (%q, %v), want (v1, nil)", i, results[i], errs[i])
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("expected 1 coalesced call, got %d", got)
	}

	// 2. NoCache bypasses read cache and refreshes value.
	v2, err := cache.GetOrLoad(context.Background(), "g:1", loader, LoadOptions{NoCache: true})
	if err != nil || v2 != "v2" {
		t.Fatalf("NoCache got (%q, %v), want (v2, nil)", v2, err)
	}

	// 3. Read hit refreshes LRU: g:2 loaded, g:1 hit (refreshed), u:3 evicts g:2.
	if _, err := cache.GetOrLoad(context.Background(), "g:2", func(context.Context) (string, error) { return "x", nil }); err != nil {
		t.Fatal(err)
	}
	hitG1, err := cache.GetOrLoad(context.Background(), "g:1", func(context.Context) (string, error) { return "unused", nil })
	if err != nil || hitG1 != "v2" {
		t.Fatalf("expected cached v2 for g:1, got %q, %v", hitG1, err)
	}
	if _, err := cache.GetOrLoad(context.Background(), "u:3", func(context.Context) (string, error) { return "y", nil }); err != nil {
		t.Fatal(err)
	}
	if cache.Len() != 2 {
		t.Fatalf("expected cache len=2, got %d", cache.Len())
	}
	// g:2 was evicted, so loader must execute.
	reloaded, err := cache.GetOrLoad(context.Background(), "g:2", func(context.Context) (string, error) { return "reloaded", nil })
	if err != nil || reloaded != "reloaded" {
		t.Fatalf("expected g:2 reloaded, got %q, %v", reloaded, err)
	}

	// 4. TTL expiration.
	advance(200 * time.Millisecond)
	fresh, err := cache.GetOrLoad(context.Background(), "g:2", func(context.Context) (string, error) { return "fresh", nil })
	if err != nil || fresh != "fresh" {
		t.Fatalf("expected fresh after TTL, got %q, %v", fresh, err)
	}

	// 5. Errors are NEVER cached.
	boom := errors.New("boom")
	if _, err := cache.GetOrLoad(context.Background(), "err", func(context.Context) (string, error) { return "", boom }); !errors.Is(err, boom) {
		t.Fatalf("expected boom error, got %v", err)
	}
	okVal, err := cache.GetOrLoad(context.Background(), "err", func(context.Context) (string, error) { return "ok", nil })
	if err != nil || okVal != "ok" {
		t.Fatalf("error must not be cached, got (%q, %v)", okVal, err)
	}

	// 6. Prefix invalidation only removes matching keys.
	cache.Invalidate("g:")
	afterInv, err := cache.GetOrLoad(context.Background(), "g:2", func(context.Context) (string, error) { return "after-inv", nil })
	if err != nil || afterInv != "after-inv" {
		t.Fatalf("expected after-inv, got %q, %v", afterInv, err)
	}
	// "err" was not under "g:" prefix so it remains cached.
	stillErr, err := cache.GetOrLoad(context.Background(), "err", func(context.Context) (string, error) { return "should-not-run", nil })
	if err != nil || stillErr != "ok" {
		t.Fatalf("non-matching key should stay cached, got %q, %v", stillErr, err)
	}
}

func TestSingleFlightCacheInvalidatePreventsStaleBackfill(t *testing.T) {
	t.Parallel()

	cache := NewSingleFlightCache[string](SingleFlightCacheOptions{
		MaxEntries: 16,
		DefaultTTL: time.Minute,
	})

	// Case A: Invalidate while load is in-flight, followed by a fresh load before the stale load completes.
	staleStarted := make(chan struct{})
	releaseStale := make(chan struct{})
	staleDone := make(chan string, 1)

	go func() {
		v, err := cache.GetOrLoad(context.Background(), "g:100", func(context.Context) (string, error) {
			close(staleStarted)
			<-releaseStale
			return "stale-value", nil
		})
		if err != nil {
			t.Errorf("stale load unexpected err: %v", err)
		}
		staleDone <- v
	}()

	<-staleStarted
	cache.Invalidate("g:")

	// Fresh load must NOT coalesce onto the invalidated in-flight call.
	freshVal, err := cache.GetOrLoad(context.Background(), "g:100", func(context.Context) (string, error) {
		return "fresh-value", nil
	})
	if err != nil || freshVal != "fresh-value" {
		t.Fatalf("fresh load got (%q, %v), want (fresh-value, nil)", freshVal, err)
	}

	// Now allow the stale load to finish: it must return its value to its caller
	// without overwriting "fresh-value" in the cache.
	close(releaseStale)
	if got := <-staleDone; got != "stale-value" {
		t.Fatalf("stale caller got %q, want stale-value", got)
	}

	cachedVal, err := cache.GetOrLoad(context.Background(), "g:100", func(context.Context) (string, error) {
		return "should-not-reload", nil
	})
	if err != nil || cachedVal != "fresh-value" {
		t.Fatalf("stale completion polluted cache: got %q, want fresh-value", cachedVal)
	}

	// Case B: Invalidate with NO replacement load; stale completion must leave cache empty for that key.
	s2Started := make(chan struct{})
	s2Release := make(chan struct{})
	s2Done := make(chan struct{})
	go func() {
		defer close(s2Done)
		_, _ = cache.GetOrLoad(context.Background(), "u:9", func(context.Context) (string, error) {
			close(s2Started)
			<-s2Release
			return "old-u9", nil
		})
	}()
	<-s2Started
	cache.Invalidate("u:")
	close(s2Release)
	<-s2Done

	reloadedU9, err := cache.GetOrLoad(context.Background(), "u:9", func(context.Context) (string, error) {
		return "new-u9", nil
	})
	if err != nil || reloadedU9 != "new-u9" {
		t.Fatalf("invalidated load wrote back stale value: got %q", reloadedU9)
	}

	// Case C: NoCache load invalidated mid-flight also must not write back stale value.
	ncStarted := make(chan struct{})
	ncRelease := make(chan struct{})
	ncDone := make(chan struct{})
	go func() {
		defer close(ncDone)
		_, _ = cache.GetOrLoad(context.Background(), "nc:1", func(context.Context) (string, error) {
			close(ncStarted)
			<-ncRelease
			return "stale-nc", nil
		}, LoadOptions{NoCache: true})
	}()
	<-ncStarted
	cache.Invalidate("nc:")
	close(ncRelease)
	<-ncDone

	afterNC, err := cache.GetOrLoad(context.Background(), "nc:1", func(context.Context) (string, error) {
		return "fresh-nc", nil
	})
	if err != nil || afterNC != "fresh-nc" {
		t.Fatalf("invalidated NoCache load wrote back stale value: got %q", afterNC)
	}
}

func TestSingleFlightCacheContextCancelAndPanicRecovery(t *testing.T) {
	t.Parallel()

	cache := NewSingleFlightCache[string](DefaultSingleFlightCacheOptions())

	// Multi-waiter partial cancel: canceling waiter 1 must NOT abort waiter 2.
	started := make(chan struct{})
	release := make(chan struct{})
	var loadCalls atomic.Int32
	slowLoader := func(ctx context.Context) (string, error) {
		loadCalls.Add(1)
		close(started)
		select {
		case <-release:
			return "ok-shared", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}

	ctx1, cancel1 := context.WithCancel(context.Background())
	err1Ch := make(chan error, 1)
	go func() {
		_, err := cache.GetOrLoad(ctx1, "shared", slowLoader)
		err1Ch <- err
	}()
	<-started

	res2Ch := make(chan string, 1)
	err2Ch := make(chan error, 1)
	go func() {
		v, err := cache.GetOrLoad(context.Background(), "shared", slowLoader)
		res2Ch <- v
		err2Ch <- err
	}()
	time.Sleep(15 * time.Millisecond)

	// Cancel waiter 1 only; waiter 2 must still receive ok-shared.
	cancel1()
	if err := <-err1Ch; !errors.Is(err, context.Canceled) {
		t.Fatalf("waiter 1 expected context.Canceled, got %v", err)
	}
	close(release)
	if err := <-err2Ch; err != nil {
		t.Fatalf("waiter 2 should succeed after waiter 1 canceled, got %v", err)
	}
	if v := <-res2Ch; v != "ok-shared" {
		t.Fatalf("waiter 2 got %q, want ok-shared", v)
	}
	if loadCalls.Load() != 1 {
		t.Fatalf("expected 1 loader call, got %d", loadCalls.Load())
	}

	// All waiters cancel: loader ctx is canceled AND subsequent caller does NOT join dying call.
	dyingStarted := make(chan struct{})
	dyingCanceled := make(chan struct{})
	dyingExit := make(chan struct{})
	ctxOnly, cancelOnly := context.WithCancel(context.Background())
	onlyErrCh := make(chan error, 1)
	go func() {
		_, err := cache.GetOrLoad(ctxOnly, "dying", func(ctx context.Context) (string, error) {
			close(dyingStarted)
			<-ctx.Done()
			close(dyingCanceled)
			<-dyingExit
			return "", ctx.Err()
		})
		onlyErrCh <- err
	}()
	<-dyingStarted
	cancelOnly()
	if err := <-onlyErrCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	<-dyingCanceled

	// Even before dying goroutine exits, a new caller must run fresh and succeed!
	liveVal, err := cache.GetOrLoad(context.Background(), "dying", func(context.Context) (string, error) {
		return "live-fresh", nil
	})
	close(dyingExit)
	if err != nil || liveVal != "live-fresh" {
		t.Fatalf("new caller joined dying flight: got (%q, %v)", liveVal, err)
	}

	// Panic recovery cleans inflight without deadlock and does not cache.
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic to propagate")
			}
		}()
		_, _ = cache.GetOrLoad(context.Background(), "panic-key", func(context.Context) (string, error) {
			panic("loader-panic")
		})
	}()
	recoveredVal, err := cache.GetOrLoad(context.Background(), "panic-key", func(context.Context) (string, error) {
		return "after-panic", nil
	})
	if err != nil || recoveredVal != "after-panic" {
		t.Fatalf("after panic expected (after-panic, nil), got (%q, %v)", recoveredVal, err)
	}
}

func TestHistoryRequestGateConcurrencyLimitsDedupAndQueueFull(t *testing.T) {
	t.Parallel()

	gate := NewHistoryRequestGate(HistoryGateOptions{
		MaxGlobal:   3,
		MaxPerPeer:  1,
		MinInterval: 5 * time.Millisecond,
		MaxQueue:    4,
	})
	defer gate.Close()

	// 1. In-flight deduplication on same (peerKey, cursorKey).
	var dedupHits atomic.Int32
	dStarted := make(chan struct{})
	dRelease := make(chan struct{})
	var d1, d2 int
	var e1, e2 error
	var dwg sync.WaitGroup
	dwg.Add(2)
	go func() {
		defer dwg.Done()
		d1, e1 = RunHistory(context.Background(), gate, "group:1", "seq:10", func(context.Context) (int, error) {
			dedupHits.Add(1)
			close(dStarted)
			<-dRelease
			return 42, nil
		})
	}()
	<-dStarted
	go func() {
		defer dwg.Done()
		d2, e2 = RunHistory(context.Background(), gate, "group:1", "seq:10", func(context.Context) (int, error) {
			dedupHits.Add(1)
			return 99, nil
		})
	}()
	time.Sleep(15 * time.Millisecond)
	close(dRelease)
	dwg.Wait()

	if e1 != nil || e2 != nil || d1 != 42 || d2 != 42 {
		t.Fatalf("dedup mismatch: (%d,%v) (%d,%v)", d1, e1, d2, e2)
	}
	if dedupHits.Load() != 1 {
		t.Fatalf("expected 1 dedup execution, got %d", dedupHits.Load())
	}

	// 2. Global & per-peer concurrency upper bounds strictly hold.
	var (
		mu         sync.Mutex
		activeGlob int
		peakGlob   int
		activePeer = make(map[string]int)
		maxPeer    int
	)
	const jobCount = 6
	results := make([]int, jobCount)
	jobErrs := make([]error, jobCount)
	var wg sync.WaitGroup
	for i := 0; i < jobCount; i++ {
		i := i
		peer := fmt.Sprintf("group:%d", i%2)
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], jobErrs[i] = RunHistory(context.Background(), gate, peer, fmt.Sprintf("c:%d", i), func(context.Context) (int, error) {
				mu.Lock()
				activeGlob++
				if activeGlob > peakGlob {
					peakGlob = activeGlob
				}
				activePeer[peer]++
				if activePeer[peer] > maxPeer {
					maxPeer = activePeer[peer]
				}
				if activePeer[peer] > 1 {
					t.Errorf("per-peer concurrency exceeded 1 for %s: %d", peer, activePeer[peer])
				}
				if activeGlob > 3 {
					t.Errorf("global concurrency exceeded 3: %d", activeGlob)
				}
				mu.Unlock()

				time.Sleep(10 * time.Millisecond)

				mu.Lock()
				activePeer[peer]--
				activeGlob--
				mu.Unlock()
				return i, nil
			})
		}()
	}
	wg.Wait()
	for i := 0; i < jobCount; i++ {
		if jobErrs[i] != nil || results[i] != i {
			t.Fatalf("job %d got (%d, %v), want (%d, nil)", i, results[i], jobErrs[i], i)
		}
	}
	if peakGlob > 2 || maxPeer > 1 {
		t.Fatalf("concurrency bounds violated: peakGlob=%d maxPeer=%d", peakGlob, maxPeer)
	}

	// 3. Queue full immediate rejection with ErrHistoryQueueFull.
	slowGate := NewHistoryRequestGate(HistoryGateOptions{
		MaxGlobal:       1,
		MaxPerPeer:      1,
		DisableCooldown: true,
		MaxQueue:        1,
	})
	defer slowGate.Close()

	blockStarted := make(chan struct{})
	blockRelease := make(chan struct{})
	var swg sync.WaitGroup
	swg.Add(2)
	go func() {
		defer swg.Done()
		_, err := RunHistory(context.Background(), slowGate, "p:1", "1", func(context.Context) (string, error) {
			close(blockStarted)
			<-blockRelease
			return "done", nil
		})
		if err != nil {
			t.Errorf("blocker err: %v", err)
		}
	}()
	<-blockStarted

	go func() {
		defer swg.Done()
		v, err := RunHistory(context.Background(), slowGate, "p:1", "2", func(context.Context) (string, error) {
			return "ok", nil
		})
		if err != nil || v != "ok" {
			t.Errorf("queued task got (%q, %v)", v, err)
		}
	}()

	// Wait until task 2 sits in the queue.
	deadline := time.Now().Add(time.Second)
	for slowGate.QueueLen() < 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if slowGate.QueueLen() != 1 {
		t.Fatalf("expected queue len=1, got %d", slowGate.QueueLen())
	}

	_, err := RunHistory(context.Background(), slowGate, "p:1", "3", func(context.Context) (string, error) {
		return "drop", nil
	})
	if !errors.Is(err, ErrHistoryQueueFull) {
		t.Fatalf("expected ErrHistoryQueueFull, got %v", err)
	}

	close(blockRelease)
	swg.Wait()
}

func TestHistoryRequestGateCooldownSpacing(t *testing.T) {
	t.Parallel()

	const minGap = 40 * time.Millisecond
	gate := NewHistoryRequestGate(HistoryGateOptions{
		MaxGlobal:   4,
		MaxPerPeer:  1,
		MinInterval: minGap,
		MaxQueue:    16,
	})
	defer gate.Close()

	var t1, t2 time.Time
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, err := gate.Do(context.Background(), "peer:cool", "c1", func(context.Context) (any, error) {
			t1 = time.Now()
			return nil, nil
		})
		if err != nil {
			t.Errorf("task 1 err: %v", err)
		}
	}()
	// Ensure task 1 runs first.
	time.Sleep(5 * time.Millisecond)
	go func() {
		defer wg.Done()
		_, err := gate.Do(context.Background(), "peer:cool", "c2", func(context.Context) (any, error) {
			t2 = time.Now()
			return nil, nil
		})
		if err != nil {
			t.Errorf("task 2 err: %v", err)
		}
	}()
	wg.Wait()

	gap := t2.Sub(t1)
	// Allow slight OS timer jitter (5ms tolerance) while still proving cooldown took effect.
	if gap < minGap-5*time.Millisecond {
		t.Fatalf("per-peer cooldown not respected: gap=%v, want >= ~%v", gap, minGap)
	}
}

func TestHistoryRequestGateClearCloseDeterministicSettlementAndNoGoroutineLeak(t *testing.T) {
	// Not parallel so goroutine count delta stays clean and deterministic.
	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	baseGoroutines := runtime.NumGoroutine()

	// 1. Clear settles both running and queued waiters with custom error, and gate stays reusable.
	gate := NewHistoryRequestGate(HistoryGateOptions{
		MaxGlobal:       1,
		MaxPerPeer:      1,
		DisableCooldown: true,
		MaxQueue:        8,
	})

	runStarted := make(chan struct{})
	runExited := make(chan struct{})
	customReason := errors.New("account switched")

	errRun := make(chan error, 1)
	errQ1 := make(chan error, 1)
	errQ2 := make(chan error, 1)

	go func() {
		_, err := gate.Do(context.Background(), "p:1", "run", func(ctx context.Context) (any, error) {
			close(runStarted)
			<-ctx.Done()
			close(runExited)
			return nil, ctx.Err()
		})
		errRun <- err
	}()
	<-runStarted

	go func() {
		_, err := gate.Do(context.Background(), "p:1", "q1", func(context.Context) (any, error) { return "q1", nil })
		errQ1 <- err
	}()
	go func() {
		_, err := gate.Do(context.Background(), "p:1", "q2", func(context.Context) (any, error) { return "q2", nil })
		errQ2 <- err
	}()

	deadline := time.Now().Add(time.Second)
	for gate.QueueLen() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}

	gate.Clear(customReason)

	for name, ch := range map[string]chan error{"running": errRun, "q1": errQ1, "q2": errQ2} {
		select {
		case err := <-ch:
			if !errors.Is(err, customReason) {
				t.Fatalf("%s waiter got %v, want %v", name, err, customReason)
			}
		case <-time.After(time.Second):
			t.Fatalf("%s waiter did not settle deterministically on Clear", name)
		}
	}
	select {
	case <-runExited:
	case <-time.After(time.Second):
		t.Fatal("running task context was not canceled on Clear")
	}

	// Gate must remain reusable after Clear.
	afterVal, err := RunHistory(context.Background(), gate, "p:1", "after-clear", func(context.Context) (string, error) {
		return "reused", nil
	})
	if err != nil || afterVal != "reused" {
		t.Fatalf("gate should remain usable after Clear, got (%q, %v)", afterVal, err)
	}

	// 2. Close settles queued and running waiters with ErrHistoryGateClosed and rejects new calls.
	run2Started := make(chan struct{})
	run2Exited := make(chan struct{})
	closeRunErr := make(chan error, 1)
	closeQErr := make(chan error, 1)
	go func() {
		_, err := gate.Do(context.Background(), "p:2", "run2", func(ctx context.Context) (any, error) {
			close(run2Started)
			<-ctx.Done()
			close(run2Exited)
			return nil, ctx.Err()
		})
		closeRunErr <- err
	}()
	<-run2Started
	go func() {
		_, err := gate.Do(context.Background(), "p:2", "q-close", func(context.Context) (any, error) { return nil, nil })
		closeQErr <- err
	}()
	deadline = time.Now().Add(time.Second)
	for gate.QueueLen() < 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}

	gate.Close()
	gate.Close() // idempotent

	for name, ch := range map[string]chan error{"run2": closeRunErr, "q-close": closeQErr} {
		select {
		case err := <-ch:
			if !errors.Is(err, ErrHistoryGateClosed) {
				t.Fatalf("%s waiter got %v, want ErrHistoryGateClosed", name, err)
			}
		case <-time.After(time.Second):
			t.Fatalf("%s waiter hung on Close", name)
		}
	}
	<-run2Exited

	if _, err := gate.Do(context.Background(), "p:2", "after-close", func(context.Context) (any, error) { return nil, nil }); !errors.Is(err, ErrHistoryGateClosed) {
		t.Fatalf("Do after Close expected ErrHistoryGateClosed, got %v", err)
	}
	if !gate.Closed() || gate.QueueLen() != 0 || gate.InflightLen() != 0 {
		t.Fatalf("unexpected post-Close state: closed=%v queue=%d inflight=%d", gate.Closed(), gate.QueueLen(), gate.InflightLen())
	}

	// Verify no leaked goroutines.
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		runtime.GC()
		if runtime.NumGoroutine() <= baseGoroutines+2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if cur := runtime.NumGoroutine(); cur > baseGoroutines+2 {
		t.Fatalf("possible goroutine leak: before=%d after=%d", baseGoroutines, cur)
	}
}

func TestHistoryRequestGateStressConcurrencyInvariants(t *testing.T) {
	t.Parallel()

	const (
		maxGlobal  = 4
		maxPerPeer = 1
	)
	gate := NewHistoryRequestGate(HistoryGateOptions{
		MaxGlobal:       maxGlobal,
		MaxPerPeer:      maxPerPeer,
		DisableCooldown: true,
		MaxQueue:        64,
	})
	defer gate.Close()

	var (
		mu         sync.Mutex
		curGlobal  int
		peakGlobal int
		curPerPeer = make(map[string]int)
		peakPeer   int
		violated   atomic.Bool
	)

	var wg sync.WaitGroup
	for i := 0; i < 48; i++ {
		i := i
		peer := fmt.Sprintf("peer:%d", i%6)
		cursor := fmt.Sprintf("cur:%d", i%24) // exercises dedup as well
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := gate.Do(context.Background(), peer, cursor, func(context.Context) (any, error) {
				mu.Lock()
				curGlobal++
				if curGlobal > peakGlobal {
					peakGlobal = curGlobal
				}
				curPerPeer[peer]++
				if curPerPeer[peer] > peakPeer {
					peakPeer = curPerPeer[peer]
				}
				if curGlobal > maxGlobal || curPerPeer[peer] > maxPerPeer {
					violated.Store(true)
				}
				mu.Unlock()

				time.Sleep(2 * time.Millisecond)

				mu.Lock()
				curPerPeer[peer]--
				curGlobal--
				mu.Unlock()
				return i, nil
			})
			if err != nil && !errors.Is(err, ErrHistoryQueueFull) {
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()

	if violated.Load() || peakGlobal > maxGlobal || peakPeer > maxPerPeer {
		t.Fatalf("concurrency invariant violated: peakGlobal=%d (max %d) peakPeer=%d (max %d)", peakGlobal, maxGlobal, peakPeer, maxPerPeer)
	}
	if gate.ActiveGlobal() != 0 || gate.QueueLen() != 0 || gate.InflightLen() != 0 {
		t.Fatalf("residual gate state: active=%d queue=%d inflight=%d", gate.ActiveGlobal(), gate.QueueLen(), gate.InflightLen())
	}
}
