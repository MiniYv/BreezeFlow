package manager

import (
	"testing"
)

// TestAllocPortPair covers the plan's port rule: account n gets http=3000+2n,
// ws=3001+2n; explicit collisions error instead of silently shifting.
func TestAllocPortPair(t *testing.T) {
	used := map[int]string{}

	// First account auto-assigns 3000/3001.
	h, w, err := allocPortPair(0, used, 0, 0)
	if err != nil || h != 3000 || w != 3001 {
		t.Fatalf("first account = %d/%d err=%v, want 3000/3001", h, w, err)
	}
	used[h], used[w] = "qq-100001", "qq-100001"

	// Second account auto-assigns 3002/3003.
	h, w, err = allocPortPair(1, used, 0, 0)
	if err != nil || h != 3002 || w != 3003 {
		t.Fatalf("second account = %d/%d err=%v, want 3002/3003", h, w, err)
	}
	used[h], used[w] = "qq-200002", "qq-200002"

	// A manual port that collides with an existing claim is a hard error.
	if _, _, err := allocPortPair(2, used, 3000, 3005); err == nil {
		t.Fatal("manual http collision must error, not silently change")
	}
	if _, _, err := allocPortPair(2, used, 3005, 3001); err == nil {
		t.Fatal("manual ws collision must error, not silently change")
	}

	// Explicit, non-colliding ports pass through unchanged.
	h, w, err = allocPortPair(2, used, 4000, 4001)
	if err != nil || h != 4000 || w != 4001 {
		t.Fatalf("explicit ports = %d/%d err=%v, want 4000/4001", h, w, err)
	}

	// http and ws resolving to the same port is rejected.
	if _, _, err := allocPortPair(3, used, 5000, 5000); err == nil {
		t.Fatal("http==ws port must error")
	}
}
