package qq

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestBridgeNativeVideoMap(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required for bridge adapter tests")
	}
	cmd := exec.Command(node, filepath.Join("testdata", "bridge_send.test.cjs"), "bridge.js")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("native video adapter: %v\n%s", err, out)
	}
}

func TestBridgeNativeRecentMsgs(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required for bridge adapter tests")
	}
	cmd := exec.Command(node, filepath.Join("testdata", "bridge_recent.test.cjs"), "bridge.js")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("recentMsgs adapter: %v\n%s", err, out)
	}
}
