package milky

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"obrt/internal/model"
)

type stubBackend struct {
	uin      int64
	nick     string
	lastSend model.SendRequest
	lastDel  model.DeleteRequest
	lastPoke model.PokeRequest
	groups   []model.Group
	friends  []model.Friend
}

func (s *stubBackend) SelfID() int64                              { return s.uin }
func (s *stubBackend) Identity() (int64, string)                  { return s.uin, s.nick }
func (s *stubBackend) StatusTuple() (bool, bool, int64)           { return true, true, 42 }
func (s *stubBackend) AppVersion() string                         { return "0.4.0" }
func (s *stubBackend) SubscribeRaw(int) (<-chan model.Event, func()) { return nil, func() {} }
func (s *stubBackend) Send(_ context.Context, req model.SendRequest) (model.SendResult, error) {
	s.lastSend = req
	return model.SendResult{MessageID: 101, Seq: 9001}, nil
}
func (s *stubBackend) Delete(_ context.Context, req model.DeleteRequest) error {
	s.lastDel = req
	return nil
}
func (s *stubBackend) Poke(_ context.Context, req model.PokeRequest) error {
	s.lastPoke = req
	return nil
}
func (s *stubBackend) Like(_ context.Context, req model.LikeRequest) (model.LikeResult, error) {
	return model.LikeResult{Succ: req.Times}, nil
}
func (s *stubBackend) UserNick(context.Context, int64) (string, error) { return "Alice", nil }
func (s *stubBackend) Friends(context.Context) ([]model.Friend, error) { return s.friends, nil }
func (s *stubBackend) Groups(context.Context, bool) ([]model.Group, error) { return s.groups, nil }
func (s *stubBackend) GroupMembers(context.Context, int64, bool) ([]model.GroupMember, error) {
	return []model.GroupMember{{UIN: 20002, Nickname: "Alice", Card: "A", Role: "admin"}}, nil
}
func (s *stubBackend) GroupMember(context.Context, int64, int64, bool) (model.GroupMember, error) {
	return model.GroupMember{UIN: 20002, Nickname: "Alice", Card: "A", Role: "admin"}, nil
}
func (s *stubBackend) KickMember(context.Context, int64, int64, bool) error          { return nil }
func (s *stubBackend) BanMember(context.Context, int64, int64, int32) error          { return nil }
func (s *stubBackend) WholeBan(context.Context, int64, bool) error                   { return nil }
func (s *stubBackend) RenameGroup(context.Context, int64, string) error              { return nil }
func (s *stubBackend) SetMemberCard(context.Context, int64, int64, string) error     { return nil }
func (s *stubBackend) SetGroupAdmin(context.Context, int64, int64, bool) error       { return nil }
func (s *stubBackend) LeaveGroup(context.Context, int64, bool) error                 { return nil }
func (s *stubBackend) HandleGroupRequest(context.Context, string, bool, string) error { return nil }
func (s *stubBackend) HistoryEvents(context.Context, int64, int) ([]model.Event, error) {
	return []model.Event{{
		Kind:     model.KindGroupMessage,
		GroupID:  888001,
		UserID:   20002,
		Seq:      50,
		Time:     time.Unix(1730000000, 0),
		Elements: []model.Element{{Type: model.ElemText, Text: "hist"}},
	}}, nil
}
func (s *stubBackend) PrivateHistoryEvents(context.Context, int64, int) ([]model.Event, error) {
	return nil, nil
}
func (s *stubBackend) Lookup(int32) (model.MessageRecord, bool)       { return model.MessageRecord{}, false }
func (s *stubBackend) MediaURL(string) (string, bool)                 { return "", false }
func (s *stubBackend) PSKey(context.Context, string) (string, error)  { return "abc123", nil }

func TestSegmentsRoundTrip(t *testing.T) {
	in := []Segment{
		{Type: "text", Data: map[string]any{"text": "hi "}},
		{Type: "mention", Data: map[string]any{"user_id": float64(20002)}},
		{Type: "mention_all", Data: map[string]any{}},
		{Type: "face", Data: map[string]any{"face_id": "14"}},
		{Type: "reply", Data: map[string]any{"message_seq": float64(77)}},
	}
	els := ToModelElements(in)
	if len(els) != 5 {
		t.Fatalf("got %d elements, want 5", len(els))
	}
	out := FromModelElements(els)
	if len(out) != 5 || out[1].Type != "mention" || out[2].Type != "mention_all" || out[4].Type != "reply" {
		t.Fatalf("unexpected round-trip segments: %+v", out)
	}
}

func TestProjectGroupMessageEvent(t *testing.T) {
	ev := model.Event{
		Kind:      model.KindGroupMessage,
		Time:      time.Unix(1730000000, 0),
		SelfUIN:   10001,
		GroupID:   888001,
		GroupName: "TestGroup",
		UserID:    20002,
		Nick:      "Alice",
		Card:      "AliceCard",
		Role:      "admin",
		Seq:       321,
		Elements:  []model.Element{{Type: model.ElemText, Text: "hello milky"}},
	}
	env, ok := ProjectEvent(ev, 10001)
	if !ok {
		t.Fatal("expected event projection to succeed")
	}
	if env.EventType != "message_receive" || env.SelfID != 10001 {
		t.Fatalf("unexpected envelope: %+v", env)
	}
	raw, _ := json.Marshal(env)
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	data := m["data"].(map[string]any)
	if data["message_scene"] != "group" || int64(data["peer_id"].(float64)) != 888001 {
		t.Fatalf("unexpected data: %+v", data)
	}
}

func TestDispatcherCoreActions(t *testing.T) {
	be := &stubBackend{
		uin:     10001,
		nick:    "Bot",
		groups:  []model.Group{{Code: 888001, Name: "TestGroup"}},
		friends: []model.Friend{{UIN: 20002, Nickname: "Alice", Remark: "Ali"}},
	}
	d := NewDispatcher(be)

	res := d.Execute(context.Background(), "get_impl_info", nil)
	if res.Status != "ok" || res.Retcode != 0 {
		t.Fatalf("get_impl_info failed: %+v", res)
	}

	sendBody := []byte(`{"group_id":888001,"message":[{"type":"text","data":{"text":"hello"}}]}`)
	res = d.Execute(context.Background(), "send_group_message", sendBody)
	if res.Status != "ok" || be.lastSend.GroupID != 888001 || len(be.lastSend.Elements) != 1 {
		t.Fatalf("send_group_message failed: %+v last=%+v", res, be.lastSend)
	}

	res = d.Execute(context.Background(), "recall_group_message", []byte(`{"group_id":888001,"message_seq":9001}`))
	if res.Status != "ok" || be.lastDel.GroupID != 888001 || be.lastDel.Seq != 9001 {
		t.Fatalf("recall_group_message failed: %+v last=%+v", res, be.lastDel)
	}

	res = d.Execute(context.Background(), "send_group_nudge", []byte(`{"group_id":888001,"user_id":20002}`))
	if res.Status != "ok" || be.lastPoke.GroupID != 888001 || be.lastPoke.TargetID != 20002 {
		t.Fatalf("send_group_nudge failed: %+v last=%+v", res, be.lastPoke)
	}

	res = d.Execute(context.Background(), "get_group_list", nil)
	if res.Status != "ok" {
		t.Fatalf("get_group_list failed: %+v", res)
	}
}
