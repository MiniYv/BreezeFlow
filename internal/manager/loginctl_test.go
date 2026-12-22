package manager

import (
	"testing"
	"time"
)

// Pin the 15s first-line gate that keeps login-wait logs quiet at startup.
// Throttled itself lives in obs and is exercised there, not here.
func TestLoginWaitDue(t *testing.T) {
	start := time.Unix(0, 0)
	if loginWaitDue(start, start.Add(14*time.Second)) {
		t.Fatal("first wait line must be held for 15s")
	}
	if !loginWaitDue(start, start.Add(15*time.Second)) {
		t.Fatal("wait line must print at 15s")
	}
	if !loginWaitDue(start, start.Add(60*time.Second)) {
		t.Fatal("later waits must keep printing")
	}
}
