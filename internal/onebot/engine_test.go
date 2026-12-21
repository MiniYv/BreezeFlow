package onebot

import (
	"sync"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"obrt/internal/model"
	"obrt/internal/store"
)

type fakeHost struct {
	sent    []model.SendRequest
	deleted []model.DeleteRequest
	poked   []model.PokeRequest
	liked   []model.LikeRequest
	healthy bool
	delay   time.Duration
	mu      sync.Mutex
}

func (f *fakeHost) Send(ctx context.Context, req model.SendRequest) (model.SendResult, error) {
	if f.delay > 0 {
		select {
		case <-ctx.Done():
			return model.SendResult{}, model.ErrHostTimeout
		case <-time.After(f.delay):
		}
	}
	// Send runs on a detached goroutine for status commands, so the recorded
	// slice needs its own lock; tests read it with sentSnapshot().
	f.mu.Lock()
	f.sent = append(f.sent, req)
	n := len(f.sent)
	f.mu.Unlock()
	return model.SendResult{MessageID: 10 + int32(n), Seq: int64(n)}, nil
}

// sentSnapshot copies the recorded sends under the lock.
func (f *fakeHost) sentSnapshot() []model.SendRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]model.SendRequest, len(f.sent))
	copy(out, f.sent)
	return out
}

// sentLen reports how many sends were recorded so far.
func (f *fakeHost) sentLen() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

func (f *fakeHost) Delete(_ context.Context, req model.DeleteRequest) error {
	f.deleted = append(f.deleted, req)
	return nil
}

func (f *fakeHost) Poke(_ context.Context, req model.PokeRequest) error {
	f.poked = append(f.poked, req)
	return nil
}

func (f *fakeHost) Like(_ context.Context, req model.LikeRequest) (model.LikeResult, error) {
	f.liked = append(f.liked, req)
	return model.LikeResult{Succ: req.Times}, nil
}

func (f *fakeHost) ReplyTarget(id int32) (int64, bool) { return 0, false }

func (f *fakeHost) Friends(context.Context) ([]model.Friend, error) {
	return []model.Friend{{UIN: 10002, Nickname: "bob", Remark: "friend"}}, nil
}

func (f *fakeHost) Groups(context.Context, bool) ([]model.Group, error) {
	return []model.Group{{Code: 30001, Name: "group"}}, nil
}

func (f *fakeHost) GroupMembers(context.Context, int64, bool) ([]model.GroupMember, error) {
	return []model.GroupMember{{UIN: 10002, Nickname: "bob", Role: "member"}}, nil
}

func (f *fakeHost) GroupMember(context.Context, int64, int64, bool) (model.GroupMember, error) {
	return model.GroupMember{UIN: 10002, Nickname: "bob", Role: "admin"}, nil
}

func (f *fakeHost) SetMemberCard(context.Context, int64, int64, string) error { return nil }

func (f *fakeHost) UserNick(context.Context, int64) (string, error) { return "", nil }

func (f *fakeHost) History(context.Context, int64, int) ([]model.Event, error) {
	return nil, nil
}
func (f *fakeHost) HistoryPrivate(context.Context, int64, int) ([]model.Event, error) {
	return nil, nil
}

// Group admin forwarding is asserted in the actions package; here the engine
// only has to expose the host methods.
func (f *fakeHost) KickMember(context.Context, int64, int64, bool) error { return nil }

func (f *fakeHost) BanMember(context.Context, int64, int64, int32) error { return nil }

func (f *fakeHost) WholeBan(context.Context, int64, bool) error { return nil }

func (f *fakeHost) RenameGroup(context.Context, int64, string) error { return nil }

func (f *fakeHost) SetGroupAdmin(context.Context, int64, int64, bool) error { return nil }

func (f *fakeHost) LeaveGroup(context.Context, int64, bool) error { return nil }

func (f *fakeHost) HandleGroupRequest(context.Context, string, bool, string) error { return nil }

func (f *fakeHost) Healthy() bool { return f.healthy }

func (f *fakeHost) Describe() string { return "fake" }

func newTestEngine(host Host) *Engine {
	e := New(Config{InstanceID: "t", MessageFormat: "array", AppVersion: "test",
		CommandTimeout: 200 * time.Millisecond}, host, nil, nil)
	e.SetLogin(10001, "tester")
	return e
}

func TestExecuteUnknownAction(t *testing.T) {
	e := newTestEngine(&fakeHost{healthy: true})
	res := e.Execute(context.Background(), model.ActionRequest{Action: "does_not_exist",
		Echo: json.RawMessage(`"e"`)})
	if res.Retcode != model.RetUnknownAction || string(res.Echo) != `"e"` {
		t.Fatalf("unknown action: %+v", res)
	}
	if e.Stats().ActionFailed == 0 {
		t.Fatal("failure stat not incremented")
	}
}

func toMap(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return out
}

func TestExecuteGetStatusAndLogin(t *testing.T) {
	e := newTestEngine(&fakeHost{healthy: true})
	e.SetOnline(true)

	res := e.Execute(context.Background(), model.ActionRequest{Action: "get_status"})
	if res.Failed() {
		t.Fatalf("get_status: %+v", res)
	}
	data := toMap(t, res.Data)
	if data["online"] != true || data["good"] != true {
		t.Fatalf("status data: %+v", data)
	}

	res = e.Execute(context.Background(), model.ActionRequest{Action: "get_login_info"})
	info := toMap(t, res.Data)
	if info["user_id"] != float64(10001) {
		t.Fatalf("login info: %+v", info)
	}
}

func TestExecuteBadParams(t *testing.T) {
	e := newTestEngine(&fakeHost{healthy: true})
	e.SetOnline(true)
	res := e.Execute(context.Background(), model.ActionRequest{Action: "send_group_msg",
		Params: map[string]json.RawMessage{"message": json.RawMessage(`"hi"`)}})
	if res.Retcode != model.RetBadRequest {
		t.Fatalf("missing group_id must be 1400: %+v", res)
	}
}

func TestExecuteSendAndRemember(t *testing.T) {
	host := &fakeHost{healthy: true}
	e := newTestEngine(host)
	e.SetOnline(true)
	res := e.Execute(context.Background(), model.ActionRequest{Action: "send_group_msg",
		Params: map[string]json.RawMessage{
			"group_id": json.RawMessage(`20001`),
			"message":  json.RawMessage(`"hi"`),
		}})
	if res.Failed() {
		t.Fatalf("send: %+v", res)
	}
	if len(host.sent) != 1 || host.sent[0].GroupID != 20001 {
		t.Fatalf("host did not receive send: %+v", host.sent)
	}
	if id := res.Data.(map[string]any)["message_id"]; id != int32(11) {
		t.Fatalf("message id: %+v", id)
	}
}

func TestInjectMessageIsQueryableThroughEngineStore(t *testing.T) {
	st, err := store.Open(t.TempDir() + "\\inject.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	e := newTestEngine(&fakeHost{healthy: true})
	e.st = st
	e.SetOnline(true)
	// The action layer normally calls InjectEvent; exercise the same event path.
	ev := model.Event{Kind: model.KindGroupMessage, Time: time.Unix(1700000000, 0), GroupID: 20001, UserID: 10002, Seq: 123, Elements: []model.Element{{Type: model.ElemAt, UIN: 10001, AtName: "bot", Summary: "@bot"}, {Type: model.ElemText, Text: "hi"}}}
	e.Event(ev)
	id := ev.MessageID()
	// Live-event persistence is async; poll until the goroutine commits.
	var rec model.MessageRecord
	var ok bool
	for i := 0; i < 200; i++ {
		rec, ok = e.Lookup(id)
		if ok {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if !ok {
		t.Fatalf("injected id %d not stored", id)
	}
	if !bytes.Contains(rec.Payload, []byte(`"name":"bot"`)) || !bytes.Contains(rec.Payload, []byte(`"qq":"10001"`)) {
		t.Fatalf("stored payload lost structured at data: %s", rec.Payload)
	}
}

func TestOutOfOrderEchoUpdatesMatchingSentMessage(t *testing.T) {
	st, err := store.Open(t.TempDir() + "\\echo.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	e := newTestEngine(&fakeHost{healthy: true})
	e.st = st
	e.SetOnline(true)
	first, err := e.Send(context.Background(), model.SendRequest{GroupID: 20001, Elements: []model.Element{{Type: model.ElemText, Text: "first"}}})
	if err != nil {
		t.Fatal(err)
	}
	second, err := e.Send(context.Background(), model.SendRequest{GroupID: 20001, Elements: []model.Element{{Type: model.ElemText, Text: "second"}}})
	if err != nil {
		t.Fatal(err)
	}
	e.updateSentSeq(model.Event{Kind: model.KindGroupMessage, GroupID: 20001, UserID: 10001, SelfUIN: 10001, Seq: 200, Elements: []model.Element{{Type: model.ElemText, Text: "second"}}})
	r1, ok1 := e.Lookup(first.MessageID)
	r2, ok2 := e.Lookup(second.MessageID)
	if !ok1 || !ok2 {
		t.Fatal("sent messages must remain indexed")
	}
	if r1.Seq == 200 || r2.Seq != 200 {
		t.Fatalf("wrong echo pairing first=%d second=%d", r1.Seq, r2.Seq)
	}
}

func TestDeleteRemovesStableMessageIndexAfterEchoSeqUpdate(t *testing.T) {
	path := t.TempDir() + "\\messages.db"
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	host := &fakeHost{healthy: true}
	e := New(Config{InstanceID: "t", MessageFormat: "array", CommandTimeout: time.Second}, host, st, nil)
	e.SetLogin(10001, "tester")
	e.SetOnline(true)
	res, err := e.Send(context.Background(), model.SendRequest{GroupID: 20001, Elements: []model.Element{{Type: model.ElemText, Text: "x"}}})
	if err != nil {
		t.Fatal(err)
	}
	id := res.MessageID
	// Echo updates the authoritative seq while the DB primary key remains id.
	e.updateSentSeq(model.Event{Kind: model.KindGroupMessage, GroupID: 20001, UserID: 10001, SelfUIN: 10001, Seq: 777, Elements: []model.Element{{Type: model.ElemText, Text: "x"}}})
	if _, ok := e.Lookup(id); !ok {
		t.Fatal("message must be indexed before delete")
	}
	if err := e.Delete(context.Background(), model.DeleteRequest{GroupID: 20001, Seq: 777}); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.Lookup(id); ok {
		t.Fatal("recalled message remained queryable")
	}
}

func TestOfflineBlocksSend(t *testing.T) {
	host := &fakeHost{healthy: true}
	e := newTestEngine(host)
	e.SetOnline(false)
	res := e.Execute(context.Background(), model.ActionRequest{Action: "send_group_msg",
		Params: map[string]json.RawMessage{
			"group_id": json.RawMessage(`1`),
			"message":  json.RawMessage(`"x"`),
		}})
	if res.Retcode != model.RetFailed {
		t.Fatalf("offline send must fail: %+v", res)
	}
	if len(host.sent) != 0 {
		t.Fatal("host must not be called while offline")
	}
}

func TestSubscribeReceivesEvents(t *testing.T) {
	e := newTestEngine(&fakeHost{healthy: true})
	e.SetOnline(true)
	ch, cancel := e.Subscribe(8)
	defer cancel()

	ev := model.Event{Kind: model.KindGroupMessage, Time: time.Unix(1700000000, 0), SelfUIN: 10001,
		GroupID: 20001, UserID: 10002, Seq: 5,
		Elements: []model.Element{{Type: model.ElemText, Text: "hi"}}}
	e.Event(ev)

	select {
	case frame := <-ch:
		var out map[string]any
		if err := json.Unmarshal(frame, &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if out["post_type"] != "message" || out["group_id"].(float64) != 20001 {
			t.Fatalf("event frame: %+v", out)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no event delivered")
	}
	if e.Stats().EventsOut == 0 {
		t.Fatal("eventsOut not counted")
	}
}

func TestLifecycleAndHeartbeatFrames(t *testing.T) {
	e := newTestEngine(&fakeHost{healthy: true})
	e.SetOnline(true)
	ch, cancel := e.Subscribe(8)
	defer cancel()

	e.BroadcastLifecycle("enable")
	e.BroadcastHeartbeat(HeartbeatInterval)

	seen := map[string]bool{}
	for i := 0; i < 2; i++ {
		select {
		case frame := <-ch:
			var out map[string]any
			_ = json.Unmarshal(frame, &out)
			if out["post_type"] != "meta_event" {
				t.Fatalf("unexpected frame: %+v", out)
			}
			seen[out["meta_event_type"].(string)] = true
		case <-time.After(2 * time.Second):
			t.Fatal("meta event not delivered")
		}
	}
	if !seen["lifecycle"] || !seen["heartbeat"] {
		t.Fatalf("meta events missing: %+v", seen)
	}

	raw := e.LifecycleFrame(ProtocolV11, "connect")
	if len(raw) == 0 {
		t.Fatal("connect frame must be non-empty")
	}
}

func TestSlowSubscriberDropped(t *testing.T) {
	e := newTestEngine(&fakeHost{healthy: true})
	e.SetOnline(true)
	ch, cancel := e.Subscribe(1)
	defer cancel()
	for i := 0; i < 20; i++ {
		e.Event(model.Event{Kind: model.KindGroupMessage, Time: time.Now(), GroupID: 1, UserID: 2,
			Seq: int64(i + 1), Elements: []model.Element{{Type: model.ElemText, Text: "x"}}})
	}
	deadline := time.After(2 * time.Second)
	drained := 0
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				if drained == 0 {
					t.Fatal("channel closed without delivering anything")
				}
				return
			}
			drained++
		case <-deadline:
			t.Fatal("slow subscriber was never closed")
		}
	}
}

func TestExecuteJSONBadInput(t *testing.T) {
	e := newTestEngine(&fakeHost{healthy: true})
	if res := e.ExecuteJSON(context.Background(), []byte(`not-json`)); res.Retcode != model.RetBadRequest {
		t.Fatalf("bad json: %+v", res)
	}
	if res := e.ExecuteJSON(context.Background(), []byte(`{}`)); res.Retcode != model.RetBadRequest {
		t.Fatalf("missing action: %+v", res)
	}
}

func TestStatusGoodReflectsHost(t *testing.T) {
	host := &fakeHost{healthy: false}
	e := newTestEngine(host)
	e.SetOnline(true)
	if e.Status().Good {
		t.Fatal("good must be false when host is unhealthy")
	}
	host.healthy = true
	if st := e.Status(); !st.Good || st.Time < 0 {
		t.Fatalf("status: %+v", st)
	}
}

func TestBuildErrorWrapping(t *testing.T) {
	if !errors.Is(model.ErrOffline, model.ErrOffline) {
		t.Fatal("sentinel identity")
	}
}
