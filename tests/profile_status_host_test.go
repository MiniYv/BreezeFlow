package tests

import (
	"strings"
	"testing"

	"obrt/internal/host/qq"
)

func TestProfileStatusHostBridgeSource(t *testing.T) {
	src := qq.BridgeSource()
	for _, key := range []string{
		"getOnLineDev: function", "setStatus: function",
		"sendShowInputStatusReq: function", "setLongNick: function",
		"modifyProfile: function", "modifyDesktopMiniProfile",
	} {
		if !strings.Contains(src, key) {
			t.Fatalf("bridge source missing %q", key)
		}
	}
	if strings.Contains(src, "{{") {
		t.Fatal("bridge source has unresolved template markers")
	}
}
