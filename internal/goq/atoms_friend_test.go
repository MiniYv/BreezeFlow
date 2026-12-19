package main

import (
	"testing"
	"time"
)

func TestEffectivePullDirtyWindow(t *testing.T) {
	a := &friendAtom{}
	now := time.Now()
	if a.effectivePull(false, now) {
		t.Fatal("pull=false should stay local before any invalidation")
	}
	if !a.effectivePull(true, now) {
		t.Fatal("explicit pull=true must always stay true")
	}
	a.markBuddyDirty(now)
	if !a.effectivePull(false, now.Add(time.Second)) {
		t.Fatal("pull=false must upgrade to server pull inside the dirty window")
	}
	if a.effectivePull(false, now.Add(buddyDirtyWindow+time.Second)) {
		t.Fatal("pull=false must expire after the dirty window")
	}
}

func TestListFillUpgradesPullInWindow(t *testing.T) {
	a := &friendAtom{}
	a.markBuddyDirty(time.Now())
	got := false
	out := a.listFill(false, func(p bool) (any, bool) {
		got = p
		return "fresh", false
	})()
	if !got || out != "fresh" {
		t.Fatalf("fill used pull=%v out=%v, want pull=true fresh", got, out)
	}
}

func TestListFillDiscardsRacedPullFalse(t *testing.T) {
	a := &friendAtom{}
	a.buddyDirtyGen.Store(1)
	out := a.listFill(false, func(p bool) (any, bool) {
		if p {
			t.Fatal("expected local pull before invalidation")
		}
		a.buddyDirtyGen.Add(1)
		return "stale", false
	})()
	if out != nil {
		t.Fatalf("raced pull=false result must be dropped, got %v", out)
	}
}

func TestInvalidateArmsDirtyWindow(t *testing.T) {
	a := &friendAtom{}
	a.profileCache.Store("buddy:false:0", map[string]any{})
	a.profileCache.Store("friendsCat:false", map[string]any{})
	a.invalidateBuddyCaches()
	if !a.effectivePull(false, time.Now()) {
		t.Fatal("invalidateBuddyCaches must arm forced pull")
	}
	if _, ok := a.profileCache.Load("buddy:false:0"); ok {
		t.Fatal("buddy cache should be cleared")
	}
}
