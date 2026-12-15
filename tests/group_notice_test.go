package tests

import (
	"context"
	"encoding/json"
	"testing"

	"obrt/internal/model"
	"obrt/internal/onebot/actions"
)

// noticeDeps is the shared base stub for this package: it satisfies actions.Deps
// outright and adds the group-notice capability plus recorded ban/admin calls.
// Other family stubs embed it and layer their own capability on top.
type noticeDeps struct {
	shutList []int64
	notices  []int64
	sent     []sentNotice
	banDur   []int32
	adminSet []bool

	shutRes   []map[string]any
	shutErr   error
	noticeRes   []map[string]any
	noticeErr   error
	noticeCount []int32
	noticeID    string
	sendErr     error
}

type sentNotice struct {
	groupID int64
	opt     model.GroupNoticeOptions
}

func (d *noticeDeps) SelfID() int64                { return 10001 }
func (d *noticeDeps) Identity() (int64, string)    { return 10001, "tester" }
func (d *noticeDeps) Runtime() (bool, bool, int64) { return true, true, 1 }
func (d *noticeDeps) ReplyTarget(int32) (int64, bool) {
	return 0, false
}
func (d *noticeDeps) MessageFormat() string { return "array" }
func (d *noticeDeps) AppVersion() string    { return "test" }
func (d *noticeDeps) HasAction(string) bool { return true }
func (d *noticeDeps) InjectEvent(model.Event) {
}
func (d *noticeDeps) UserNick(context.Context, int64) (string, error) { return "", nil }
func (d *noticeDeps) Send(context.Context, model.SendRequest) (model.SendResult, error) {
	return model.SendResult{}, nil
}
func (d *noticeDeps) SendForward(context.Context, model.ForwardRequest) (model.SendResult, error) {
	return model.SendResult{}, nil
}
func (d *noticeDeps) Delete(context.Context, model.DeleteRequest) error { return nil }
func (d *noticeDeps) Poke(context.Context, model.PokeRequest) error     { return nil }
func (d *noticeDeps) Like(context.Context, model.LikeRequest) (model.LikeResult, error) {
	return model.LikeResult{}, nil
}
func (d *noticeDeps) Friends(context.Context) ([]model.Friend, error) { return nil, nil }
func (d *noticeDeps) Groups(context.Context, bool) ([]model.Group, error) {
	return nil, nil
}
func (d *noticeDeps) GroupMembers(context.Context, int64, bool) ([]model.GroupMember, error) {
	return nil, nil
}
func (d *noticeDeps) GroupMember(context.Context, int64, int64, bool) (model.GroupMember, error) {
	return model.GroupMember{}, nil
}
func (d *noticeDeps) KickMember(context.Context, int64, int64, bool) error { return nil }
func (d *noticeDeps) RenameGroup(context.Context, int64, string) error     { return nil }
func (d *noticeDeps) SetMemberCard(context.Context, int64, int64, string) error {
	return nil
}
func (d *noticeDeps) WholeBan(context.Context, int64, bool) error { return nil }
func (d *noticeDeps) LeaveGroup(context.Context, int64, bool) error {
	return nil
}
func (d *noticeDeps) HandleGroupRequest(context.Context, string, bool, string) error {
	return nil
}
func (d *noticeDeps) History(context.Context, int64, int) ([]map[string]any, error) {
	return nil, nil
}
func (d *noticeDeps) PrivateHistory(context.Context, int64, int) ([]map[string]any, error) {
	return nil, nil
}
func (d *noticeDeps) Lookup(int32) (model.MessageRecord, bool) { return model.MessageRecord{}, false }
func (d *noticeDeps) FetchForward(context.Context, model.MessageRecord) ([]map[string]any, error) {
	return nil, nil
}
func (d *noticeDeps) MediaURL(string) (string, bool) { return "", false }

func (d *noticeDeps) BanMember(_ context.Context, _ int64, _ int64, dur int32) error {
	d.banDur = append(d.banDur, dur)
	return nil
}

func (d *noticeDeps) SetGroupAdmin(_ context.Context, _ int64, _ int64, enable bool) error {
	d.adminSet = append(d.adminSet, enable)
	return nil
}

func (d *noticeDeps) GroupShutList(_ context.Context, groupID int64) ([]map[string]any, error) {
	d.shutList = append(d.shutList, groupID)
	return d.shutRes, d.shutErr
}

func (d *noticeDeps) GroupNotice(_ context.Context, groupID int64, count int32) ([]map[string]any, error) {
	d.notices = append(d.notices, groupID)
	d.noticeCount = append(d.noticeCount, count)
	return d.noticeRes, d.noticeErr
}

func (d *noticeDeps) SendGroupNotice(_ context.Context, groupID int64, opt model.GroupNoticeOptions) (string, error) {
	d.sent = append(d.sent, sentNotice{groupID: groupID, opt: opt})
	return d.noticeID, d.sendErr
}

func run(t *testing.T, r *actions.Registry, action string, params map[string]any) model.ActionResult {
	t.Helper()
	raw := map[string]json.RawMessage{}
	for k, v := range params {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal %s: %v", k, err)
		}
		raw[k] = b
	}
	entry, ok := r.Resolve(action)
	if !ok {
		t.Fatalf("action %s not registered", action)
	}
	return r.Execute(context.Background(), entry, raw)
}

func TestGroupNoticeActionsRegistered(t *testing.T) {
	r := actions.Build(&noticeDeps{})
	for _, name := range []string{"get_group_shut_list", "_get_group_notice", "_send_group_notice"} {
		if _, ok := r.Resolve(name); !ok {
			t.Fatalf("action %s not registered", name)
		}
	}
}

func TestGroupNoticeUnsupportedWithoutCapability(t *testing.T) {
	// A deps with no group-notice capability answers unsupported instead of
	// crashing. Build with nil so no capability type asserts true.
	r := actions.Build(nil)
	for _, tc := range []struct {
		action string
		params map[string]any
	}{
		{"get_group_shut_list", map[string]any{"group_id": 30001}},
		{"_get_group_notice", map[string]any{"group_id": 30001}},
		{"_send_group_notice", map[string]any{"group_id": 30001, "content": "hi"}},
	} {
		if res := run(t, r, tc.action, tc.params); res.Retcode != model.RetFailed {
			t.Fatalf("%s without capability: want 100, got %+v", tc.action, res)
		}
	}
}

func TestGroupShutListBadParams(t *testing.T) {
	d := &noticeDeps{}
	r := actions.Build(d)
	for _, params := range []map[string]any{
		{},
		{"group_id": "abc"},
		{"group_id": 0},
		{"group_id": -1},
	} {
		if res := run(t, r, "get_group_shut_list", params); res.Retcode != model.RetBadRequest {
			t.Fatalf("get_group_shut_list %v: want 1400, got %+v", params, res)
		}
	}
	if len(d.shutList) != 0 {
		t.Fatalf("bad params reached the host: %+v", d.shutList)
	}
}

func TestGroupShutListOK(t *testing.T) {
	d := &noticeDeps{shutRes: []map[string]any{
		{"user_id": int64(10002), "nickname": "bob", "shut_up_time": int64(1700000000)},
	}}
	r := actions.Build(d)
	res := run(t, r, "get_group_shut_list", map[string]any{"group_id": 30001})
	if res.Retcode != 0 {
		t.Fatalf("get_group_shut_list: %+v", res)
	}
	if len(d.shutList) != 1 || d.shutList[0] != 30001 {
		t.Fatalf("host got wrong group_id: %+v", d.shutList)
	}
}

func TestGetGroupNoticeBadParams(t *testing.T) {
	d := &noticeDeps{}
	r := actions.Build(d)
	for _, params := range []map[string]any{
		{},
		{"group_id": "abc"},
		{"group_id": 0},
	} {
		if res := run(t, r, "_get_group_notice", params); res.Retcode != model.RetBadRequest {
			t.Fatalf("_get_group_notice %v: want 1400, got %+v", params, res)
		}
	}
}

func TestGetGroupNoticeOK(t *testing.T) {
	d := &noticeDeps{noticeRes: []map[string]any{
		{"sender_id": int64(10002), "publish_time": int64(1700000000), "message": map[string]any{"text": "hello"}},
	}}
	r := actions.Build(d)
	res := run(t, r, "_get_group_notice", map[string]any{"group_id": 30001})
	if res.Retcode != 0 {
		t.Fatalf("_get_group_notice: %+v", res)
	}
	if len(d.notices) != 1 || d.notices[0] != 30001 {
		t.Fatalf("host got wrong group_id: %+v", d.notices)
	}
}

func TestSendGroupNoticeBadParams(t *testing.T) {
	d := &noticeDeps{}
	r := actions.Build(d)
	for _, params := range []map[string]any{
		{},
		{"group_id": 30001},
		{"group_id": 30001, "content": ""},
		{"group_id": 30001, "content": "   "},
		{"group_id": 30001, "content": 12},
		{"group_id": "abc", "content": "hi"},
	} {
		if res := run(t, r, "_send_group_notice", params); res.Retcode != model.RetBadRequest {
			t.Fatalf("_send_group_notice %v: want 1400, got %+v", params, res)
		}
	}
	if len(d.sent) != 0 {
		t.Fatalf("bad params reached the host: %+v", d.sent)
	}
}

func TestSendGroupNoticeOK(t *testing.T) {
	d := &noticeDeps{}
	r := actions.Build(d)
	res := run(t, r, "_send_group_notice", map[string]any{
		"group_id": 30001, "content": "hello world", "image": "/tmp/pic.png",
	})
	if res.Retcode != 0 {
		t.Fatalf("_send_group_notice: %+v", res)
	}
	if len(d.sent) != 1 {
		t.Fatalf("host call missing: %+v", d.sent)
	}
	got := d.sent[0]
	if got.groupID != 30001 || got.opt.Content != "hello world" || got.opt.Image != "/tmp/pic.png" {
		t.Fatalf("host got wrong args: %+v", got)
	}
}

func TestSetGroupBanDurationBounds(t *testing.T) {
	d := &noticeDeps{}
	r := actions.Build(d)
	if res := run(t, r, "set_group_ban", map[string]any{"group_id": 30001, "user_id": 10002, "duration": -1}); res.Retcode != model.RetBadRequest {
		t.Fatalf("negative duration: want 1400, got %+v", res)
	}
	if res := run(t, r, "set_group_ban", map[string]any{"group_id": 30001, "user_id": 10002, "duration": 1 << 31}); res.Retcode != model.RetBadRequest {
		t.Fatalf("over-cap duration: want 1400, got %+v", res)
	}
	if len(d.banDur) != 0 {
		t.Fatalf("bad duration reached the host: %+v", d.banDur)
	}
	if res := run(t, r, "set_group_ban", map[string]any{"group_id": 30001, "user_id": 10002, "duration": 0}); res.Retcode != 0 {
		t.Fatalf("zero duration must lift the ban: %+v", res)
	}
	if len(d.banDur) != 1 || d.banDur[0] != 0 {
		t.Fatalf("zero duration not passed through: %+v", d.banDur)
	}
}

func TestSetGroupAdminValidation(t *testing.T) {
	d := &noticeDeps{}
	r := actions.Build(d)
	if res := run(t, r, "set_group_admin", map[string]any{"group_id": 30001, "user_id": 10002}); res.Retcode != model.RetBadRequest {
		t.Fatalf("missing enable: want 1400, got %+v", res)
	}
	if res := run(t, r, "set_group_admin", map[string]any{"group_id": 30001, "user_id": 10002, "enable": "maybe"}); res.Retcode != model.RetBadRequest {
		t.Fatalf("bad enable: want 1400, got %+v", res)
	}
	if len(d.adminSet) != 0 {
		t.Fatalf("bad params reached the host: %+v", d.adminSet)
	}
	if res := run(t, r, "set_group_admin", map[string]any{"group_id": 30001, "user_id": 10002, "enable": true}); res.Retcode != 0 {
		t.Fatalf("grant admin: %+v", res)
	}
	if len(d.adminSet) != 1 || !d.adminSet[0] {
		t.Fatalf("enable not passed through: %+v", d.adminSet)
	}
}
