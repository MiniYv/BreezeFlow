package tests

import (
	"context"
	"encoding/json"
	"testing"

	"obrt/internal/model"
	"obrt/internal/onebot/actions"
)

// baseStub satisfies the full Deps interface with no group-info capability, so
// the unsupported path can be asserted.
type baseStub struct{}

func (baseStub) SelfID() int64                { return 10001 }
func (baseStub) Identity() (int64, string)    { return 10001, "tester" }
func (baseStub) Runtime() (bool, bool, int64) { return true, true, 1 }
func (baseStub) Send(context.Context, model.SendRequest) (model.SendResult, error) {
	return model.SendResult{}, nil
}
func (baseStub) SendForward(context.Context, model.ForwardRequest) (model.SendResult, error) {
	return model.SendResult{}, nil
}
func (baseStub) Delete(context.Context, model.DeleteRequest) error { return nil }
func (baseStub) Poke(context.Context, model.PokeRequest) error     { return nil }
func (baseStub) Like(context.Context, model.LikeRequest) (model.LikeResult, error) {
	return model.LikeResult{}, nil
}
func (baseStub) ReplyTarget(int32) (int64, bool)                 { return 0, false }
func (baseStub) UserNick(context.Context, int64) (string, error) { return "", nil }
func (baseStub) Friends(context.Context) ([]model.Friend, error) { return nil, nil }
func (baseStub) Groups(context.Context, bool) ([]model.Group, error) {
	return nil, nil
}
func (baseStub) GroupMembers(context.Context, int64, bool) ([]model.GroupMember, error) {
	return nil, nil
}
func (baseStub) GroupMember(context.Context, int64, int64, bool) (model.GroupMember, error) {
	return model.GroupMember{}, nil
}
func (baseStub) KickMember(context.Context, int64, int64, bool) error { return nil }
func (baseStub) BanMember(context.Context, int64, int64, int32) error { return nil }
func (baseStub) WholeBan(context.Context, int64, bool) error          { return nil }
func (baseStub) RenameGroup(context.Context, int64, string) error     { return nil }
func (baseStub) SetMemberCard(context.Context, int64, int64, string) error {
	return nil
}
func (baseStub) SetGroupAdmin(context.Context, int64, int64, bool) error { return nil }
func (baseStub) LeaveGroup(context.Context, int64, bool) error           { return nil }
func (baseStub) HandleGroupRequest(context.Context, string, bool, string) error {
	return nil
}
func (baseStub) History(context.Context, int64, int) ([]map[string]any, error) {
	return nil, nil
}
func (baseStub) PrivateHistory(context.Context, int64, int) ([]map[string]any, error) {
	return nil, nil
}
func (baseStub) Lookup(int32) (model.MessageRecord, bool) { return model.MessageRecord{}, false }
func (baseStub) FetchForward(context.Context, model.MessageRecord) ([]map[string]any, error) {
	return nil, nil
}
func (baseStub) MediaURL(string) (string, bool) { return "", false }
func (baseStub) MessageFormat() string          { return "array" }
func (baseStub) AppVersion() string             { return "test" }
func (baseStub) InjectEvent(model.Event)        {}
func (baseStub) HasAction(string) bool          { return true }

// groupInfoStub adds the group-info capability on top of baseStub.
type groupInfoStub struct {
	baseStub
	info   model.GroupInfo
	remain model.GroupAtAllRemain
	err    error
}

func (s *groupInfoStub) GroupInfo(context.Context, int64, bool) (model.GroupInfo, error) {
	return s.info, s.err
}

func (s *groupInfoStub) GroupAtAllRemain(context.Context, int64) (model.GroupAtAllRemain, error) {
	return s.remain, s.err
}

func callAction(t *testing.T, r *actions.Registry, name string, params map[string]any) model.ActionResult {
	t.Helper()
	raw := map[string]json.RawMessage{}
	for k, v := range params {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal %s: %v", k, err)
		}
		raw[k] = b
	}
	entry, ok := r.Resolve(name)
	if !ok {
		t.Fatalf("action %s not registered", name)
	}
	return r.Execute(context.Background(), entry, raw)
}

func TestGroupInfoActionsRegistered(t *testing.T) {
	r := actions.Build(&baseStub{})
	for _, name := range []string{"get_group_info", "get_group_detail_info", "get_group_at_all_remain"} {
		if _, ok := r.Resolve(name); !ok {
			t.Fatalf("action %s not registered", name)
		}
	}
}

func TestGroupInfoUnsupported(t *testing.T) {
	r := actions.Build(&baseStub{})
	for _, name := range []string{"get_group_info", "get_group_detail_info", "get_group_at_all_remain"} {
		res := callAction(t, r, name, map[string]any{"group_id": 30001})
		if res.Retcode != model.RetFailed {
			t.Fatalf("%s without capability: %+v", name, res)
		}
	}
}

func TestGroupInfoBadRequest(t *testing.T) {
	r := actions.Build(&groupInfoStub{})
	if res := callAction(t, r, "get_group_info", nil); res.Retcode != model.RetBadRequest {
		t.Fatalf("missing group_id must be 1400: %+v", res)
	}
	if res := callAction(t, r, "get_group_info", map[string]any{"group_id": 0}); res.Retcode != model.RetBadRequest {
		t.Fatalf("zero group_id must be 1400: %+v", res)
	}
	if res := callAction(t, r, "get_group_info", map[string]any{"group_id": "not-a-number"}); res.Retcode != model.RetBadRequest {
		t.Fatalf("non-integer group_id must be 1400: %+v", res)
	}
	if res := callAction(t, r, "get_group_at_all_remain", nil); res.Retcode != model.RetBadRequest {
		t.Fatalf("missing group_id must be 1400: %+v", res)
	}
}

func TestGroupInfoPayload(t *testing.T) {
	deps := &groupInfoStub{info: model.GroupInfo{
		GroupID: 30001, GroupName: "test", GroupRemark: "r", MemberCount: 12,
		MaxMemberCount: 200, OwnerID: 10002, CreateTime: 1700000000, GroupLevel: 3,
		GroupMemo: "memo", GroupDescription: "desc", ShutUpAllTimestamp: 1700000100,
		ActiveMemberCount: 8, IsFreeze: false, IsTop: true,
		Detail: map[string]any{"raw": "extra"},
	}}
	r := actions.Build(deps)

	res := callAction(t, r, "get_group_info", map[string]any{"group_id": 30001})
	if res.Retcode != 0 {
		t.Fatalf("get_group_info: %+v", res)
	}
	m := res.Data.(map[string]any)
	if m["group_id"] != int64(30001) || m["group_name"] != "test" || m["owner_id"] != int64(10002) {
		t.Fatalf("get_group_info payload: %+v", m)
	}
	if _, ok := m["detail"]; ok {
		t.Fatalf("get_group_info must not include detail: %+v", m)
	}

	detail := callAction(t, r, "get_group_detail_info", map[string]any{"group_id": 30001})
	if detail.Retcode != 0 {
		t.Fatalf("get_group_detail_info: %+v", detail)
	}
	dm := detail.Data.(map[string]any)
	if dm["group_id"] != int64(30001) {
		t.Fatalf("detail group_id: %+v", dm)
	}
	if _, ok := dm["detail"]; !ok {
		t.Fatalf("get_group_detail_info must include detail: %+v", dm)
	}
}

func TestGroupAtAllRemainPayload(t *testing.T) {
	deps := &groupInfoStub{remain: model.GroupAtAllRemain{CanAtAll: true, RemainGroup: 5, RemainUin: 2}}
	r := actions.Build(deps)

	res := callAction(t, r, "get_group_at_all_remain", map[string]any{"group_id": 30001})
	if res.Retcode != 0 {
		t.Fatalf("get_group_at_all_remain: %+v", res)
	}
	m := res.Data.(map[string]any)
	if m["can_at_all"] != true ||
		m["remain_at_all_count_for_group"] != int64(5) ||
		m["remain_at_all_count_for_uin"] != int64(2) {
		t.Fatalf("remain payload: %+v", m)
	}
}
