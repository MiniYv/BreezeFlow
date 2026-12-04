package manager

import (
	"testing"
	"time"
)

func TestBridgeRetryDelayRemainsCappedForLongFailures(t *testing.T) {
	for _, failures := range []int{3, 12, 100, 1000} {
		d := bridgeRetryDelay(failures)
		if d < 15*time.Second || d > 18*time.Second {
			t.Fatalf("failure %d delay=%s, want capped 15s with jitter", failures, d)
		}
	}
}
