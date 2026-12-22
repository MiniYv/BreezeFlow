package onebot

// v12_actions_test.go -- the V12 action surface: standard names, string ids,
// V12 retcodes, and the qq.* extensions that keep the QQ-only operations
// reachable.

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"obrt/internal/model"
)

func v12Call(t *testing.T, e *Engine, body string) map[string]any {
	t.Helper()
	raw := e.ExecuteV12JSON(context.Background(), []byte(body))
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("response is not JSON: %s", raw)
	}
	return out
}

func v12Data(t *testing.T, out map[string]any) any {
	t.Helper()
	data, ok := out["data"]
	if !ok {
		t.Fatalf("response has no data field: %+v", out)
	}
	return data
}

func v12Retcode(t *testing.T, out map[string]any) int {
	t.Helper()
	code, ok := out["retcode"].(float64)
	if !ok {
		t.Fatalf("retcode is not a number: %+v", out)
	}
	return int(code)
}

func TestV12VersionAndSupportedActions(t *testing.T) {
	e := newTestEngine(&fakeHost{healthy: true})

	out := v12Call(t, e, `{"action":"get_version","params":{},"echo":"v1"}`)
	if out["status"] != "ok" || v12Retcode(t, out) != 0 {
		t.Fatalf("version: %+v", out)
	}
	data := v12Data(t, out).(map[string]any)
	if data["onebot_version"] != "12" || data["impl"] != "BreezeFlow" {
		t.Fatalf("version data: %+v", data)
	}
	if out["echo"] != "v1" {
		t.Fatalf("echo must survive: %+v", out)
	}

	supported := v12Call(t, e, `{"action":"get_supported_actions","params":{}}`)
	list := v12Data(t, supported).([]any)
	seen := map[string]bool{}
	for _, name := range list {
		seen[name.(string)] = true
	}
	for _, want := range []string{"send_message", "delete_message", "get_latest_events", "get_group_info", "qq.set_group_ban"} {
		if !seen[want] {
			t.Fatalf("supported actions missing %q: %v", want, list)
		}
	}
}

func TestV12StatusUsesBotList(t *testing.T) {
	e := newTestEngine(&fakeHost{healthy: true})
	e.SetOnline(true)

	out := v12Call(t, e, `{"action":"get_status","params":{}}`)
	data := v12Data(t, out).(map[string]any)
	bots, ok := data["bots"].([]any)
	if !ok || len(bots) != 1 {
		t.Fatalf("bots: %+v", data)
	}
	bot := bots[0].(map[string]any)
	self := bot["self"].(map[string]any)
	if self["platform"] != "qq" || self["user_id"] != "10001" {
		t.Fatalf("self: %+v", self)
	}
	if bot["online"] != true {
		t.Fatalf("online: %+v", bot)
	}
}

func TestV12SendMessageTranslatesSegments(t *testing.T) {
	host := &fakeHost{healthy: true}
	e := newTestEngine(host)
	e.SetOnline(true)

	out := v12Call(t, e, `{"action":"send_message","params":{
		"detail_type":"group","group_id":"30001",
		"message":[{"type":"text","data":{"text":"hi"}},{"type":"mention","data":{"user_id":"10002"}}]
	}}`)
	if out["status"] != "ok" {
		t.Fatalf("send: %+v", out)
	}
	data := v12Data(t, out).(map[string]any)
	if data["message_id"] != "11" {
		t.Fatalf("message_id must be a string: %+v", data)
	}
	if _, ok := data["time"].(float64); !ok {
		t.Fatalf("time must be a float: %+v", data)
	}
	if len(host.sent) != 1 || host.sent[0].GroupID != 30001 {
		t.Fatalf("host send: %+v", host.sent)
	}
	els := host.sent[0].Elements
	if len(els) != 2 || els[0].Text != "hi" || els[1].Type != model.ElemAt || els[1].UIN != 10002 {
		t.Fatalf("elements: %+v", els)
	}
}

func TestV12SendMessageRejectsUnsupported(t *testing.T) {
	e := newTestEngine(&fakeHost{healthy: true})
	e.SetOnline(true)

	out := v12Call(t, e, `{"action":"send_message","params":{"detail_type":"channel","guild_id":"1","message":"x"}}`)
	if v12Retcode(t, out) != v12UnsupportedParam || out["status"] != "failed" {
		t.Fatalf("channel should be unsupported: %+v", out)
	}

	out = v12Call(t, e, `{"action":"send_message","params":{"detail_type":"private","user_id":"1",
		"message":[{"type":"location","data":{}}]}}`)
	if v12Retcode(t, out) != v12UnsupportedSegment {
		t.Fatalf("location segment: %+v", out)
	}

	out = v12Call(t, e, `{"action":"send_message","params":{"detail_type":"group","group_id":"30001"}}`)
	if v12Retcode(t, out) != v12BadParam {
		t.Fatalf("missing message: %+v", out)
	}
}

func TestV12UnknownActionAndBadRequest(t *testing.T) {
	e := newTestEngine(&fakeHost{healthy: true})

	out := v12Call(t, e, `{"action":"no_such_action","params":{}}`)
	if v12Retcode(t, out) != v12UnsupportedAction {
		t.Fatalf("unknown action: %+v", out)
	}

	out = v12Call(t, e, `{"action":"","params":{}}`)
	if v12Retcode(t, out) != v12BadRequest {
		t.Fatalf("empty action: %+v", out)
	}
}

func TestV12GroupQueriesReturnStrings(t *testing.T) {
	e := newTestEngine(&fakeHost{healthy: true})
	e.SetOnline(true)

	out := v12Call(t, e, `{"action":"get_group_info","params":{"group_id":"30001"}}`)
	data := v12Data(t, out).(map[string]any)
	if data["group_id"] != "30001" || data["group_name"] != "group" {
		t.Fatalf("group info: %+v", data)
	}

	out = v12Call(t, e, `{"action":"get_group_info","params":{"group_id":"999"}}`)
	if v12Retcode(t, out) != v12LogicError {
		t.Fatalf("missing group: %+v", out)
	}

	out = v12Call(t, e, `{"action":"get_group_list","params":{}}`)
	list := v12Data(t, out).([]any)
	if len(list) != 1 {
		t.Fatalf("group list: %+v", list)
	}
	if item := list[0].(map[string]any); item["group_id"] != "30001" {
		t.Fatalf("group id must be a string: %+v", item)
	}
}

func TestV12ExtensionReachesRegistry(t *testing.T) {
	host := &fakeHost{healthy: true}
	e := newTestEngine(host)
	e.SetOnline(true)

	out := v12Call(t, e, `{"action":"qq.send_like","params":{"user_id":"10002","times":"3"}}`)
	if out["status"] != "ok" {
		t.Fatalf("extension call: %+v", out)
	}
	if len(host.liked) != 1 || host.liked[0].PeerID != 10002 || host.liked[0].Times != 3 {
		t.Fatalf("liked: %+v", host.liked)
	}
}

func TestV12LatestEventsReturnsProjectedBuffer(t *testing.T) {
	e := newTestEngine(&fakeHost{healthy: true})
	e.Event(model.Event{
		Kind: model.KindFriendMessage, Time: time.Unix(1700000000, 0),
		SelfUIN: 10001, UserID: 10002, PeerID: 10002, Seq: 5,
		Elements: []model.Element{{Type: model.ElemText, Text: "ping"}},
	})

	out := v12Call(t, e, `{"action":"get_latest_events","params":{"limit":10,"timeout":0}}`)
	list := v12Data(t, out).([]any)
	if len(list) != 1 {
		t.Fatalf("latest events: %+v", list)
	}
	ev := list[0].(map[string]any)
	if ev["type"] != "message" || ev["detail_type"] != "private" || ev["user_id"] != "10002" {
		t.Fatalf("event shape: %+v", ev)
	}
	if ev["id"] == "" || ev["id"] == nil {
		t.Fatalf("event id is required: %+v", ev)
	}
}

func TestV12LatestEventsLongPollTimesOut(t *testing.T) {
	e := newTestEngine(&fakeHost{healthy: true})
	started := time.Now()
	out := v12Call(t, e, `{"action":"get_latest_events","params":{"limit":1,"timeout":1}}`)
	if v12Retcode(t, out) != 0 {
		t.Fatalf("long poll: %+v", out)
	}
	if list := v12Data(t, out).([]any); len(list) != 0 {
		t.Fatalf("empty buffer should return an empty list: %+v", list)
	}
	if elapsed := time.Since(started); elapsed < 900*time.Millisecond {
		t.Fatalf("long poll returned too early: %s", elapsed)
	}
}
