package qq

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestProfileStatusHostServiceArgs(t *testing.T) {
	svc, calls, mu := afBridge(t, map[string]any{
		"getOnLineDev": map[string]any{
			"clients": []map[string]any{{"app_id": 1, "device_name": "PC", "device_kind": "computer"}},
		},
	})
	ctx := context.Background()

	if err := svc.SetOnlineStatus(ctx, 10, 0, 100); err != nil {
		t.Fatalf("SetOnlineStatus: %v", err)
	}
	args := afCallParams(calls, mu, "setStatus")
	if len(args) != 1 || len(args[0]) != 3 || intJSON(t, args[0][0]) != 10 || intJSON(t, args[0][1]) != 0 || intJSON(t, args[0][2]) != 100 {
		t.Fatalf("setStatus args=%v", args)
	}

	if err := svc.SetInputStatus(ctx, ChatGroup, 30001, 1); err != nil {
		t.Fatalf("SetInputStatus: %v", err)
	}
	args = afCallParams(calls, mu, "sendShowInputStatusReq")
	if len(args) != 1 || len(args[0]) != 3 || intJSON(t, args[0][0]) != 2 || intJSON(t, args[0][1]) != 1 || strJSON(t, args[0][2]) != "30001" {
		t.Fatalf("sendShowInputStatusReq args=%v", args)
	}

	if err := svc.SetSelfLongNick(ctx, "hello"); err != nil {
		t.Fatalf("SetSelfLongNick: %v", err)
	}
	args = afCallParams(calls, mu, "setLongNick")
	if len(args) != 1 || len(args[0]) != 1 || strJSON(t, args[0][0]) != "hello" {
		t.Fatalf("setLongNick args=%v", args)
	}

	if err := svc.SetQQProfile(ctx, "neo", "hi", 1, "2000-01-02"); err != nil {
		t.Fatalf("SetQQProfile: %v", err)
	}
	args = afCallParams(calls, mu, "modifyProfile")
	if len(args) != 1 || len(args[0]) != 1 {
		t.Fatalf("modifyProfile args=%v", args)
	}
	var pm map[string]any
	if err := json.Unmarshal(args[0][0], &pm); err != nil {
		t.Fatalf("modifyProfile arg: %v", err)
	}
	if pm["nick"] != "neo" || pm["longNick"] != "hi" || numAny(t, pm["sex"]) != 1 {
		t.Fatalf("modifyProfile arg: %+v", pm)
	}
	bday, _ := pm["birthday"].(map[string]any)
	if bday == nil || bday["year"] != "2000" || bday["month"] != "01" || bday["day"] != "02" {
		t.Fatalf("modifyProfile birthday: %+v", pm["birthday"])
	}

	clients, err := svc.OnlineClients(ctx)
	if err != nil {
		t.Fatalf("OnlineClients: %v", err)
	}
	if len(clients) != 1 || clients[0]["device_name"] != "PC" {
		t.Fatalf("OnlineClients payload: %+v", clients)
	}
	args = afCallParams(calls, mu, "getOnLineDev")
	if len(args) != 1 || len(args[0]) != 0 {
		t.Fatalf("getOnLineDev args=%v", args)
	}
}

func intJSON(t *testing.T, raw json.RawMessage) int {
	t.Helper()
	var v int
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("int arg %s: %v", raw, err)
	}
	return v
}

func strJSON(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("string arg %s: %v", raw, err)
	}
	return v
}

func rawJSON(args []json.RawMessage) string {
	var sb strings.Builder
	for i, a := range args {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.Write(a)
	}
	return sb.String()
}

func numAny(t *testing.T, v any) int {
	t.Helper()
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	}
	t.Fatalf("not a number: %v (%T)", v, v)
	return 0
}
