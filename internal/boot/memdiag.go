package boot

import (
	"context"
	"os"
	"runtime"
	"time"

	"obrt/internal/obs"
)

// startMemDiag logs Go runtime memory stats on an interval, gated by the
// BF_OBRTD_MEMDIAG env var (a duration string, e.g. "30s"). It exists so an
// operator can watch HeapAlloc/HeapObjects/NumGC/NumGoroutine live and confirm a
// leak stops growing after a cache is bounded.
func startMemDiag(ctx context.Context, log *obs.Logger) {
	spec := os.Getenv("BF_OBRTD_MEMDIAG")
	if spec == "" {
		return
	}
	d, err := time.ParseDuration(spec)
	if err != nil || d <= 0 {
		if log != nil {
			log.Warnf("memdiag: bad BF_OBRTD_MEMDIAG %q: %v", spec, err)
		}
		return
	}
	go func() {
		t := time.NewTicker(d)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				var m runtime.MemStats
				runtime.ReadMemStats(&m)
				if log != nil {
					log.Infof("memdiag: heapAlloc=%d heapObjects=%d heapSys=%d numGC=%d goroutines=%d",
						m.HeapAlloc, m.HeapObjects, m.HeapSys, m.NumGC, runtime.NumGoroutine())
				}
			}
		}
	}()
}
