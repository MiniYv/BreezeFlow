package qq

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// profileStatusTestTransport records every bridge call the Service makes and
// answers with a canned body, so the arg marshalling is checked without a live
// bridge or a bound port.
type profileStatusTestTransport struct {
	mu   sync.Mutex
	name string
	args []json.RawMessage
}

func (t *profileStatusTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	var req struct {
		Name string            `json:"name"`
		Args []json.RawMessage `json:"args"`
	}
	body, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(body, &req)
	t.mu.Lock()
	t.name = req.Name
	t.args = req.Args
	t.mu.Unlock()
	resp := `{"ok":true,"json":"{}"}`
	if req.Name == "getOnLineDev" {
		resp = `{"ok":true,"json":"{\"clients\":[{\"app_id\":1,\"device_name\":\"PC\",\"device_kind\":\"computer\"}]}"}`
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(resp)),
		Header:     make(http.Header),
	}, nil
}

func (t *profileStatusTestTransport) call() (string, []json.RawMessage) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.name, t.args
}

func TestProfileStatusHostServiceArgs(t *testing.T) {
	tr := &profileStatusTestTransport{}
	svc := &Service{http: &http.Client{Transport: tr}}
	ctx := context.Background()

	if err := svc.SetOnlineStatus(ctx, 10, 0, 100); err != nil {
		t.Fatalf("SetOnlineStatus: %v", err)
	}
	name, args := tr.call()
	if name != "setStatus" || len(args) != 3 || intJSON(t, args[0]) != 10 || intJSON(t, args[1]) != 0 || intJSON(t, args[2]) != 100 {
		t.Fatalf("setStatus call=%s args=%s", name, rawJSON(args))
	}

	if err := svc.SetInputStatus(ctx, ChatGroup, 30001, 1); err != nil {
		t.Fatalf("SetInputStatus: %v", err)
	}
	name, args = tr.call()
	if name != "sendShowInputStatusReq" || len(args) != 3 || intJSON(t, args[0]) != 2 || intJSON(t, args[1]) != 1 || strJSON(t, args[2]) != "30001" {
		t.Fatalf("sendShowInputStatusReq call=%s args=%s", name, rawJSON(args))
	}

	if err := svc.SetSelfLongNick(ctx, "hello"); err != nil {
		t.Fatalf("SetSelfLongNick: %v", err)
	}
	name, args = tr.call()
	if name != "setLongNick" || len(args) != 1 || strJSON(t, args[0]) != "hello" {
		t.Fatalf("setLongNick call=%s args=%s", name, rawJSON(args))
	}

	if err := svc.SetQQProfile(ctx, "neo", "hi", 1, "2000-01-02"); err != nil {
		t.Fatalf("SetQQProfile: %v", err)
	}
	name, args = tr.call()
	if name != "modifyProfile" || len(args) != 1 {
		t.Fatalf("modifyProfile call=%s args=%s", name, rawJSON(args))
	}
	var pm map[string]any
	if err := json.Unmarshal(args[0], &pm); err != nil {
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
	name, args = tr.call()
	if name != "getOnLineDev" || len(args) != 0 {
		t.Fatalf("getOnLineDev call=%s args=%s", name, rawJSON(args))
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
