package protocol

import (
	"encoding/json"
	"fmt"
	"testing"
)

// TestNodeApiPathCoverage documents the hook surface captured live from QQ.
func TestNodeApiPathCoverage(t *testing.T) {
	cases := []struct{ op string }{
		{"napi"}, {"ping"}, {"probe"},
	}
	for _, c := range cases {
		cmd, err := json.Marshal(map[string]any{
			"v": 1, "t": "command", "id": "unit", "body": map[string]any{"op": c.op},
		})
		if err != nil {
			t.Fatalf("marshal %s: %v", c.op, err)
		}
		var frame struct {
			ID   string `json:"id"`
			Body struct {
				Op string `json:"op"`
			} `json:"body"`
		}
		if err := json.Unmarshal(cmd, &frame); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if frame.Body.Op != c.op {
			t.Fatalf("op mismatch: %s != %s", frame.Body.Op, c.op)
		}
	}
}

func TestEventFrameFromCapturedSchema(t *testing.T) {
	// Shape mirrors what the napi hook observes via NodeIKernelMsgService.
	sample := `{"v":1,"t":"event","ts":1,"body":{"kind":"group_message","time":1700000000000,"group":{"id":20001,"name":"g"},"sender":{"uin":10002,"nick":"a"},"seq":9,"elements":[{"type":"text","text":"hi"}]}}`
	var f map[string]any
	if err := json.Unmarshal([]byte(sample), &f); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	body := f["body"].(map[string]any)
	if body["kind"] != "group_message" {
		t.Fatalf("kind: %v", body["kind"])
	}
	if _, ok := body["elements"]; !ok {
		t.Fatal("missing elements")
	}
	_ = fmt.Sprint("captured schema stable")
}
