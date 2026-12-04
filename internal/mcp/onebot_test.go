package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

// fakeExec answers the two actions the adapter uses: bf_list_actions and any
// tool call. It records the raw request so the test can prove the adapter builds
// a correct OneBot envelope.
type fakeExec struct {
	catalog []map[string]any
	raw     []byte
	err     error
}

func (f *fakeExec) ExecuteAction(_ context.Context, _ string, raw []byte) (map[string]any, error) {
	f.raw = raw
	if f.err != nil {
		return nil, f.err
	}
	var probe struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, err
	}
	if probe.Action == "bf_list_actions" {
		return map[string]any{
			"status": "ok", "retcode": 0,
			"data": map[string]any{"actions": f.catalog},
		}, nil
	}
	return map[string]any{"status": "ok", "retcode": 0,
		"data": map[string]any{"echo": probe.Action}}, nil
}

func catalogRow(name, summary, category, returns string, params ...map[string]any) map[string]any {
	list := make([]any, 0, len(params))
	for _, p := range params {
		list = append(list, p)
	}
	return map[string]any{"name": name, "summary": summary, "category": category,
		"returns": returns, "params": list}
}

func param(name, typ string, required bool, desc string) map[string]any {
	return map[string]any{"name": name, "type": typ, "required": required, "desc": desc}
}

func TestQzoneToolComesFromCatalogAndCallsOneBot(t *testing.T) {
	exec := &fakeExec{catalog: []map[string]any{
		catalogRow("get_qzone_profile", "获取 QQ 空间资料", "QQ空间", "资料对象", param("uin", "string", false, "QQ 号，不填使用当前账号")),
	}}
	o := NewOneBot(exec, "qq")
	tools, err := o.Tools(context.Background())
	if err != nil || len(tools) != 1 || tools[0].Name != "get_qzone_profile" {
		t.Fatalf("qzone tools: tools=%v err=%v", tools, err)
	}
	if _, err := o.Call(context.Background(), "get_qzone_profile", json.RawMessage(`{"uin":"test-account"}`)); err != nil {
		t.Fatalf("qzone call: %v", err)
	}
	var probe struct {
		Action string         `json:"action"`
		Params map[string]any `json:"params"`
	}
	if err := json.Unmarshal(exec.raw, &probe); err != nil || probe.Action != "get_qzone_profile" || probe.Params["uin"] != "test-account" {
		t.Fatalf("qzone envelope: raw=%s err=%v", exec.raw, err)
	}
}

func TestToolsComeFromCatalog(t *testing.T) {
	t.Parallel()
	exec := &fakeExec{catalog: []map[string]any{
		catalogRow("send_group_msg", "send to a group", "message", "{message_id}",
			param("group_id", "integer", true, "target group"),
			param("message", "array", true, "segments")),
		catalogRow("get_login_info", "current account", "info", "{user_id}"),
	}}
	o := NewOneBot(exec, "qq")
	tools, err := o.Tools(context.Background())
	if err != nil {
		t.Fatalf("tools: %v", err)
	}
	if len(tools) != 2 {
		t.Fatalf("expected two tools, got %d", len(tools))
	}
	if tools[0].Name != "send_group_msg" || tools[1].Name != "get_login_info" {
		t.Fatalf("tool order/name: %v %v", tools[0].Name, tools[1].Name)
	}
	props := tools[0].InputSchema["properties"].(map[string]any)
	if len(props) != 2 {
		t.Fatalf("properties: %v", props)
	}
	req := tools[0].InputSchema["required"].([]string)
	if len(req) != 2 {
		t.Fatalf("required: %v", req)
	}
}

// The catalog is fetched on every discovery call: adding an action at runtime
// must appear without restarting anything.
func TestToolsReflectCatalogChanges(t *testing.T) {
	t.Parallel()
	exec := &fakeExec{catalog: []map[string]any{catalogRow("a", "first", "x", "")}}
	o := NewOneBot(exec, "qq")
	first, err := o.Tools(context.Background())
	if err != nil {
		t.Fatalf("tools: %v", err)
	}
	if len(first) != 1 {
		t.Fatalf("first: %d", len(first))
	}
	exec.catalog = append(exec.catalog, catalogRow("b", "second", "x", ""))
	second, err := o.Tools(context.Background())
	if err != nil {
		t.Fatalf("tools: %v", err)
	}
	if len(second) != 2 {
		t.Fatalf("a new action must appear without a restart: %d", len(second))
	}
}

func TestCallBuildsOneBotEnvelope(t *testing.T) {
	t.Parallel()
	exec := &fakeExec{}
	o := NewOneBot(exec, "qq")
	out, err := o.Call(context.Background(), "send_group_msg", json.RawMessage(`{"group_id":10003}`))
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if out["status"] != "ok" {
		t.Fatalf("result: %v", out)
	}
	var probe struct {
		Action string         `json:"action"`
		Params map[string]any `json:"params"`
	}
	if err := json.Unmarshal(exec.raw, &probe); err != nil {
		t.Fatalf("envelope: %v", err)
	}
	if probe.Action != "send_group_msg" {
		t.Fatalf("action: %s", probe.Action)
	}
	if probe.Params["group_id"].(float64) != 10003 {
		t.Fatalf("params: %v", probe.Params)
	}
}

func TestCallWithEmptyArguments(t *testing.T) {
	t.Parallel()
	exec := &fakeExec{}
	o := NewOneBot(exec, "qq")
	if _, err := o.Call(context.Background(), "get_status", nil); err != nil {
		t.Fatalf("nil arguments must be accepted: %v", err)
	}
	var probe struct {
		Params map[string]any `json:"params"`
	}
	if err := json.Unmarshal(exec.raw, &probe); err != nil {
		t.Fatalf("envelope: %v", err)
	}
	if probe.Params == nil {
		t.Fatal("params must be an empty object")
	}
}

func TestCallRejectsNonObjectArguments(t *testing.T) {
	t.Parallel()
	o := NewOneBot(&fakeExec{}, "qq")
	if _, err := o.Call(context.Background(), "x", json.RawMessage(`[1,2]`)); err == nil {
		t.Fatal("array arguments must be rejected")
	}
}

func TestCallEmptyName(t *testing.T) {
	t.Parallel()
	o := NewOneBot(&fakeExec{}, "qq")
	if _, err := o.Call(context.Background(), "", nil); !errors.Is(err, ErrUnknownTool) {
		t.Fatalf("empty name: %v", err)
	}
}

func TestToolsFailsWhenExecutorFails(t *testing.T) {
	t.Parallel()
	o := NewOneBot(&fakeExec{err: errors.New("pipe down")}, "qq")
	if _, err := o.Tools(context.Background()); err == nil {
		t.Fatal("a broken executor must surface an error")
	}
}

func TestToolsFailsOnBadCatalog(t *testing.T) {
	t.Parallel()
	o := NewOneBot(&badCatalogExec{}, "qq")
	if _, err := o.Tools(context.Background()); err == nil {
		t.Fatal("a catalog without actions must fail")
	}
}

type badCatalogExec struct{}

func (badCatalogExec) ExecuteAction(context.Context, string, []byte) (map[string]any, error) {
	return map[string]any{"status": "ok", "data": map[string]any{}}, nil
}

// SchemaFromParams maps the action layer's type words onto JSON schema types.
func TestSchemaTypeMapping(t *testing.T) {
	t.Parallel()
	schema := SchemaFromParams([]Param{
		{Name: "i", Type: "integer"},
		{Name: "s", Type: "string"},
		{Name: "b", Type: "bool"},
		{Name: "a", Type: "array"},
		{Name: "o", Type: "object"},
		{Name: "u", Type: "unknown"},
	})
	props := schema["properties"].(map[string]any)
	want := map[string]string{"i": "integer", "s": "string", "b": "boolean",
		"a": "array", "o": "object", "u": "string"}
	for k, v := range want {
		got := props[k].(map[string]any)["type"]
		if got != v {
			t.Fatalf("%s: want %s got %v", k, v, got)
		}
	}
}

