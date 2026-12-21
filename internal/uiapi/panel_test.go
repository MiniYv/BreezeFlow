package uiapi

import (
	"context"
	"net/http"
	"testing"

	"obrt/internal/ui"
)

func startSplitServer(t *testing.T) (*Server, *ui.Stub, string) {
	t.Helper()
	stub := ui.NewStub("test")
	stub.AddInstance("main", 10001, "tester")
	stub.AddInstance("qq-200002", 200002, "beta")
	srv := New(Config{Host: "127.0.0.1", Port: freePort(t), Token: "tok", Version: "test"}, stub, nil)
	if err := srv.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = srv.Stop(context.Background()) })
	wait(t, srv.Addr())
	return srv, stub, "http://" + srv.Addr()
}

func TestPatchInstanceAutoInject(t *testing.T) {
	_, _, base := startSplitServer(t)
	c := login(t, base, "tok")

	if code, out := c.do(http.MethodPatch, "/api/instances/main",
		map[string]any{"enabled": false, "autoInject": false}, true); code != http.StatusOK || out["ok"] != true {
		t.Fatalf("disable patch: %d %+v", code, out)
	}

	code, out := c.do(http.MethodGet, "/api/instances", nil, false)
	if code != http.StatusOK {
		t.Fatalf("list: %d %+v", code, out)
	}
	var mainView map[string]any
	for _, item := range out["instances"].([]any) {
		if obj := item.(map[string]any); obj["id"] == "main" {
			mainView = obj
			break
		}
	}
	if mainView == nil {
		t.Fatal("main instance missing")
	}
	if mainView["enabled"] != false || mainView["autoInject"] != false {
		t.Fatalf("disabled view = %+v", mainView)
	}
	if mainView["online"] != false {
		t.Fatalf("online should be false when disabled: %+v", mainView)
	}

	if code, out := c.do(http.MethodPatch, "/api/instances/main",
		map[string]any{"enabled": true, "autoInject": true}, true); code != http.StatusOK || out["ok"] != true {
		t.Fatalf("enable patch: %d %+v", code, out)
	}

	code, out = c.do(http.MethodGet, "/api/instances", nil, false)
	if code != http.StatusOK {
		t.Fatalf("list: %d %+v", code, out)
	}
	for _, item := range out["instances"].([]any) {
		if obj := item.(map[string]any); obj["id"] == "main" {
			if obj["enabled"] != true || obj["autoInject"] != true || obj["online"] != true {
				t.Fatalf("enabled view = %+v", obj)
			}
		}
	}
}

func TestServerInstanceBindingAPI(t *testing.T) {
	_, _, base := startSplitServer(t)
	c := login(t, base, "tok")

	body := map[string]any{
		"kind": "http", "host": "127.0.0.1", "port": 3999, "path": "/",
		"permissionGroupId": "default", "instanceId": "qq-200002", "enabled": false,
	}
	code, out := c.do(http.MethodPost, "/api/instances/main/servers", body, true)
	if code != http.StatusOK {
		t.Fatalf("create server: %d %+v", code, out)
	}
	list := out["servers"].([]any)
	if len(list) != 1 {
		t.Fatalf("servers after create: %+v", list)
	}
	spec := list[0].(map[string]any)
	if spec["instanceId"] != "qq-200002" {
		t.Fatalf("created instanceId = %v", spec["instanceId"])
	}

	code, out = c.do(http.MethodGet, "/api/instances/main/servers", nil, false)
	if code != http.StatusOK {
		t.Fatalf("list servers: %d %+v", code, out)
	}
	list = out["servers"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["instanceId"] != "qq-200002" {
		t.Fatalf("listed instanceId: %+v", list)
	}

	// Clearing the binding removes the field.
	update := map[string]any{
		"id": spec["id"], "kind": "http", "host": "127.0.0.1", "port": 3999, "path": "/",
		"permissionGroupId": "default", "instanceId": "", "enabled": false,
	}
	if code, out = c.do(http.MethodPatch, "/api/instances/main/servers/srv-1", update, true); code != http.StatusOK {
		t.Fatalf("update server: %d %+v", code, out)
	}
	list = out["servers"].([]any)
	if len(list) != 1 {
		t.Fatalf("servers after clear: %+v", list)
	}
	if id, _ := list[0].(map[string]any)["instanceId"].(string); id != "" {
		t.Fatalf("cleared instanceId still present: %+v", list[0])
	}
}

// getScopeInstance returns whichever instance the panel picked; not covered here.
func TestMissingInstancePatch(t *testing.T) {
	_, _, base := startSplitServer(t)
	c := login(t, base, "tok")

	if code, _ := c.do(http.MethodPatch, "/api/instances/missing",
		map[string]any{"autoInject": true}, true); code != http.StatusNotFound {
		t.Fatalf("patch missing must be 404, got %d", code)
	}
}
