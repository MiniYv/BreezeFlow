package tests

import (
	"strings"
	"testing"

	"obrt/internal/host/qq"
)

func TestFriendHostBridgeSource(t *testing.T) {
	src := qq.BridgeSource()
	for _, key := range []string{
		"friendApply: function", "friendDelete: function",
		"friendRemark: function", "friendsWithCategory: function",
	} {
		if !strings.Contains(src, key) {
			t.Fatalf("bridge source missing %q", key)
		}
	}
	if strings.Contains(src, "{{") {
		t.Fatal("bridge source has unresolved template markers")
	}
}
