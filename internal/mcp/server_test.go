package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// host is a test double that records calls and can fail on demand.
type host struct {
	mu      sync.Mutex
	tools   []Tool
	calls   []string
	lastArg json.RawMessage
	failOn  string
	delay   time.Duration
}

func (h *host) Tools(context.Context) ([]Tool, error) { return h.tools, nil }

func (h *host) Call(ctx context.Context, name string, args json.RawMessage) (map[string]any, error) {
	h.mu.Lock()
	h.calls = append(h.calls, name)
	h.lastArg = args
	delay := h.delay
	failOn := h.failOn
	h.mu.Unlock()

	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if name == failOn {
		return nil, errors.New("tool failed")
	}
	return map[string]any{"status": "ok", "retcode": 0, "data": map[string]any{"echo": name}}, nil
}

func newServer(h Host) *Server { return New(h, "test", "0.0.1") }

func decode(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode %q: %v", raw, err)
	}
	return out
}

func TestInitialize(t *testing.T) {
	t.Parallel()
	s := newServer(&host{})
	out := decode(t, s.Handle(context.Background(),
		[]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)))
	if out["jsonrpc"] != "2.0" {
		t.Fatalf("jsonrpc: %v", out["jsonrpc"])
	}
	result := out["result"].(map[string]any)
	if result["protocolVersion"] != ProtocolVersion {
		t.Fatalf("protocolVersion: %v", result["protocolVersion"])
	}
	caps := result["capabilities"].(map[string]any)
	if _, ok := caps["tools"]; !ok {
		t.Fatal("tools capability missing")
	}
	info := result["serverInfo"].(map[string]any)
	if info["name"] != "test" || info["version"] != "0.0.1" {
		t.Fatalf("serverInfo: %v", info)
	}
}

func TestNotificationHasNoResponse(t *testing.T) {
	t.Parallel()
	s := newServer(&host{})
	out := s.Handle(context.Background(), []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	if out != nil {
		t.Fatalf("notification must not answer, got %q", out)
	}
}

func TestPing(t *testing.T) {
	t.Parallel()
	s := newServer(&host{})
	out := decode(t, s.Handle(context.Background(), []byte(`{"jsonrpc":"2.0","id":7,"method":"ping"}`)))
	if _, ok := out["result"]; !ok {
		t.Fatalf("ping must return a result: %v", out)
	}
}

func TestToolsListEmpty(t *testing.T) {
	t.Parallel()
	s := newServer(&host{})
	out := decode(t, s.Handle(context.Background(), []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)))
	tools := out["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 0 {
		t.Fatalf("expected an empty list, got %d", len(tools))
	}
}

func TestToolsListCarriesSchema(t *testing.T) {
	t.Parallel()
	h := &host{tools: []Tool{
		ToolFromDoc("send_group_msg", "send a group message", "message", "{message_id}",
			[]Param{{Name: "group_id", Type: "integer", Required: true, Desc: "target group"}}),
	}}
	s := newServer(h)
	out := decode(t, s.Handle(context.Background(), []byte(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)))
	tools := out["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("expected one tool, got %d", len(tools))
	}
	tool := tools[0].(map[string]any)
	if tool["name"] != "send_group_msg" {
		t.Fatalf("name: %v", tool["name"])
	}
	schema := tool["inputSchema"].(map[string]any)
	props := schema["properties"].(map[string]any)
	gid, ok := props["group_id"].(map[string]any)
	if !ok || gid["type"] != "integer" {
		t.Fatalf("group_id schema: %v", props["group_id"])
	}
	req := schema["required"].([]any)
	if len(req) != 1 || req[0] != "group_id" {
		t.Fatalf("required: %v", req)
	}
}

func TestToolsCallForwarding(t *testing.T) {
	t.Parallel()
	h := &host{}
	s := newServer(h)
	out := decode(t, s.Handle(context.Background(),
		[]byte(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_login_info","arguments":{"a":1}}}`)))
	result := out["result"].(map[string]any)
	if result["isError"] == true {
		t.Fatalf("unexpected error result: %v", result)
	}
	content := result["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("content blocks: %d", len(content))
	}
	block := content[0].(map[string]any)
	if block["type"] != "text" {
		t.Fatalf("content type: %v", block["type"])
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(block["text"].(string)), &body); err != nil {
		t.Fatalf("content text is not JSON: %v", err)
	}
	if body["status"] != "ok" {
		t.Fatalf("body: %v", body)
	}
	if len(h.calls) != 1 || h.calls[0] != "get_login_info" {
		t.Fatalf("host calls: %v", h.calls)
	}
	if string(h.lastArg) != `{"a":1}` {
		t.Fatalf("arguments not forwarded verbatim: %s", h.lastArg)
	}
}

func TestToolsCallMissingName(t *testing.T) {
	t.Parallel()
	s := newServer(&host{})
	out := decode(t, s.Handle(context.Background(),
		[]byte(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"arguments":{}}}`)))
	errObj, ok := out["error"].(map[string]any)
	if !ok {
		t.Fatalf("expected an error object: %v", out)
	}
	if int(errObj["code"].(float64)) != CodeInvalidParams {
		t.Fatalf("code: %v", errObj["code"])
	}
}

func TestToolsCallBadParams(t *testing.T) {
	t.Parallel()
	s := newServer(&host{})
	out := decode(t, s.Handle(context.Background(),
		[]byte(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":"not-an-object"}`)))
	if _, ok := out["error"]; !ok {
		t.Fatalf("expected an error: %v", out)
	}
}

func TestToolsCallToolFailureIsResult(t *testing.T) {
	t.Parallel()
	h := &host{failOn: "send_group_msg"}
	s := newServer(h)
	out := decode(t, s.Handle(context.Background(),
		[]byte(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"send_group_msg","arguments":{}}}`)))
	result := out["result"].(map[string]any)
	if result["isError"] != true {
		t.Fatalf("a failed tool must set isError: %v", result)
	}
	text := result["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "tool failed") {
		t.Fatalf("failure text: %s", text)
	}
}

func TestToolsCallTimeout(t *testing.T) {
	t.Parallel()
	h := &host{delay: 200 * time.Millisecond}
	s := newServer(h)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	out := decode(t, s.Handle(ctx,
		[]byte(`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"slow","arguments":{}}}`)))
	result, ok := out["result"].(map[string]any)
	if !ok {
		t.Fatalf("timeout must still answer a result: %v", out)
	}
	if result["isError"] != true {
		t.Fatalf("timeout must be an error result: %v", result)
	}
}

func TestParseError(t *testing.T) {
	t.Parallel()
	s := newServer(&host{})
	out := decode(t, s.Handle(context.Background(), []byte(`{bad`)))
	errObj := out["error"].(map[string]any)
	if int(errObj["code"].(float64)) != CodeParseError {
		t.Fatalf("code: %v", errObj["code"])
	}
}

func TestInvalidRequest(t *testing.T) {
	t.Parallel()
	s := newServer(&host{})
	out := decode(t, s.Handle(context.Background(), []byte(`{"id":1,"method":"ping"}`)))
	errObj := out["error"].(map[string]any)
	if int(errObj["code"].(float64)) != CodeInvalidRequest {
		t.Fatalf("code: %v", errObj["code"])
	}
}

func TestUnknownMethod(t *testing.T) {
	t.Parallel()
	s := newServer(&host{})
	out := decode(t, s.Handle(context.Background(), []byte(`{"jsonrpc":"2.0","id":9,"method":"tools/unknown"}`)))
	errObj := out["error"].(map[string]any)
	if int(errObj["code"].(float64)) != CodeMethodNotFound {
		t.Fatalf("code: %v", errObj["code"])
	}
}

func TestIDIsEchoedVerbatim(t *testing.T) {
	t.Parallel()
	s := newServer(&host{})
	out := decode(t, s.Handle(context.Background(), []byte(`{"jsonrpc":"2.0","id":"abc-1","method":"ping"}`)))
	if out["id"] != "abc-1" {
		t.Fatalf("id must round-trip: %v", out["id"])
	}
}

func TestConcurrentCalls(t *testing.T) {
	t.Parallel()
	h := &host{}
	s := newServer(h)
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out := s.Handle(context.Background(),
				[]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_status","arguments":{}}}`))
			if len(out) == 0 {
				t.Error("empty response")
			}
		}()
	}
	wg.Wait()
	if len(h.calls) != 32 {
		t.Fatalf("every call must reach the host: %d", len(h.calls))
	}
}
