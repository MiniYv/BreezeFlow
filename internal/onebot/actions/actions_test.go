package actions

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"obrt/internal/model"
	"obrt/internal/qzone"
)

type fakeDeps struct {
	sent      []model.SendRequest
	forwarded []model.ForwardRequest
	deleted   []model.DeleteRequest
	poked     []model.PokeRequest
	liked     []model.LikeRequest
	records   map[int32]model.MessageRecord
	online    bool
	sendErr   error
	format    string
	admin     []groupCall
	injected  []model.Event
}

// groupCall records one group-admin call with every interface argument resolved,
// so a test can assert the action converted its params correctly.
type groupCall struct {
	op       string
	groupID  int64
	userID   int64
	name     string
	flag     string
	reason   string
	duration int32
	enable   bool
	dismiss  bool
	reject   bool
}

func (f *fakeDeps) SelfID() int64 { return 10001 }

func (f *fakeDeps) Identity() (int64, string) { return 10001, "tester" }

func (f *fakeDeps) Runtime() (bool, bool, int64) { return f.online, f.online, 42 }

func (f *fakeDeps) Send(_ context.Context, req model.SendRequest) (model.SendResult, error) {
	if f.sendErr != nil {
		return model.SendResult{}, f.sendErr
	}
	f.sent = append(f.sent, req)
	return model.SendResult{MessageID: 900 + int32(len(f.sent)), Seq: int64(len(f.sent))}, nil
}

func (f *fakeDeps) SendForward(_ context.Context, req model.ForwardRequest) (model.SendResult, error) {
	f.forwarded = append(f.forwarded, req)
	return model.SendResult{MessageID: 990 + int32(len(f.forwarded))}, nil
}

func (f *fakeDeps) Delete(_ context.Context, req model.DeleteRequest) error {
	f.deleted = append(f.deleted, req)
	return nil
}

func (f *fakeDeps) Poke(_ context.Context, req model.PokeRequest) error {
	f.poked = append(f.poked, req)
	return nil
}

func (f *fakeDeps) Like(_ context.Context, req model.LikeRequest) (model.LikeResult, error) {
	f.liked = append(f.liked, req)
	return model.LikeResult{Succ: req.Times}, nil
}

func (f *fakeDeps) ReplyTarget(id int32) (int64, bool) { return 0, false }

func (f *fakeDeps) Friends(context.Context) ([]model.Friend, error) {
	return []model.Friend{{UIN: 10002, Nickname: "bob", Remark: "friend"}}, nil
}

func (f *fakeDeps) Groups(context.Context, bool) ([]model.Group, error) {
	return []model.Group{{Code: 30001, Name: "group"}}, nil
}

func (f *fakeDeps) GroupMembers(context.Context, int64, bool) ([]model.GroupMember, error) {
	return []model.GroupMember{{UIN: 10002, Nickname: "bob", Role: "member"}}, nil
}

func (f *fakeDeps) GroupMember(context.Context, int64, int64, bool) (model.GroupMember, error) {
	return model.GroupMember{UIN: 10002, Nickname: "bob", Role: "admin"}, nil
}

func (f *fakeDeps) FetchForward(context.Context, model.MessageRecord) ([]map[string]any, error) {
	return []map[string]any{}, nil
}

func (f *fakeDeps) Lookup(id int32) (model.MessageRecord, bool) {
	rec, ok := f.records[id]
	return rec, ok
}

func (f *fakeDeps) SetMemberCard(_ context.Context, groupID, userID int64, card string) error {
	f.admin = append(f.admin, groupCall{op: "card", groupID: groupID, userID: userID, name: card})
	return nil
}

func (f *fakeDeps) UserNick(context.Context, int64) (string, error) { return "", nil }

func (f *fakeDeps) History(context.Context, int64, int) ([]map[string]any, error) {
	return nil, nil
}
func (f *fakeDeps) PrivateHistory(context.Context, int64, int) ([]map[string]any, error) {
	return nil, nil
}

func (f *fakeDeps) KickMember(_ context.Context, groupID, userID int64, rejectAdd bool) error {
	f.admin = append(f.admin, groupCall{op: "kick", groupID: groupID, userID: userID, reject: rejectAdd})
	return nil
}

func (f *fakeDeps) BanMember(_ context.Context, groupID, userID int64, durationSec int32) error {
	f.admin = append(f.admin, groupCall{op: "ban", groupID: groupID, userID: userID, duration: durationSec})
	return nil
}

func (f *fakeDeps) WholeBan(_ context.Context, groupID int64, enable bool) error {
	f.admin = append(f.admin, groupCall{op: "whole_ban", groupID: groupID, enable: enable})
	return nil
}

func (f *fakeDeps) RenameGroup(_ context.Context, groupID int64, name string) error {
	f.admin = append(f.admin, groupCall{op: "rename", groupID: groupID, name: name})
	return nil
}

func (f *fakeDeps) SetGroupAdmin(_ context.Context, groupID, userID int64, enable bool) error {
	f.admin = append(f.admin, groupCall{op: "admin", groupID: groupID, userID: userID, enable: enable})
	return nil
}

func (f *fakeDeps) LeaveGroup(_ context.Context, groupID int64, dismiss bool) error {
	f.admin = append(f.admin, groupCall{op: "leave", groupID: groupID, dismiss: dismiss})
	return nil
}

func (f *fakeDeps) HandleGroupRequest(_ context.Context, flag string, approve bool, reason string) error {
	f.admin = append(f.admin, groupCall{op: "request", flag: flag, enable: approve, reason: reason})
	return nil
}

func (f *fakeDeps) MediaURL(path string) (string, bool) {
	if path == "" {
		return "", false
	}
	return "http://127.0.0.1:30013/media/" + path, true
}

func (f *fakeDeps) MessageFormat() string {
	if f.format == "" {
		return "array"
	}
	return f.format
}

func (f *fakeDeps) AppVersion() string         { return "test" }
func (f *fakeDeps) InjectEvent(ev model.Event) { f.injected = append(f.injected, ev) }
func (f *fakeDeps) HasAction(string) bool      { return true }

func newRegistry(deps Deps) *Registry { return Build(deps) }

func call(t *testing.T, r *Registry, action string, params map[string]any) model.ActionResult {
	t.Helper()
	raw := map[string]json.RawMessage{}
	for k, v := range params {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal param %s: %v", k, err)
		}
		raw[k] = b
	}
	entry, ok := r.Resolve(action)
	if !ok {
		t.Fatalf("action %s not registered", action)
	}
	return r.Execute(context.Background(), entry, raw)
}

func TestQQAvatarActionRegisteredAndDisabled(t *testing.T) {
	r := newRegistry(&fakeDeps{online: true})
	res := call(t, r, "set_qq_avatar", map[string]any{"file": "/tmp/avatar.png"})
	if res.Retcode != model.RetFailed || res.Wording != "当前消息源不支持修改 QQ 头像" {
		t.Fatalf("avatar: %+v", res)
	}
}

func TestQzoneActionsRegisteredAndDisabled(t *testing.T) {
	r := newRegistry(&fakeDeps{online: true})
	for _, name := range []string{"get_qzone_msg_list", "get_qzone_msg_detail", "get_qzone_profile", "send_qzone_msg", "send_qzone_msg_full", "upload_qzone_image", "delete_qzone_msg", "set_qzone_like", "comment_qzone", "reply_qzone_comment", "set_qzone_msg_right"} {
		res := call(t, r, name, nil)
		if res.Retcode != model.RetFailed {
			t.Fatalf("%s should report disabled provider: %+v", name, res)
		}
	}
}

func TestInfoActions(t *testing.T) {
	deps := &fakeDeps{online: true}
	r := newRegistry(deps)

	st := call(t, r, "get_status", nil)
	if st.Status != "ok" {
		t.Fatalf("get_status: %+v", st)
	}
	data := st.Data.(statusPayload)
	if !data.Online || data.Time != 42 {
		t.Fatalf("status payload: %+v", data)
	}

	login := call(t, r, "get_login_info", nil)
	m := login.Data.(map[string]any)
	if m["user_id"].(int64) != 10001 || m["nickname"] != "tester" {
		t.Fatalf("login: %+v", m)
	}

	ver := call(t, r, "get_version_info", nil)
	vm := ver.Data.(map[string]any)
	if vm["app_name"] != "BreezeFlow" || vm["protocol_version"] != "v11" {
		t.Fatalf("version: %+v", vm)
	}

	if yes := call(t, r, "can_send_image", nil).Data.(map[string]any)["yes"]; yes != true {
		t.Fatalf("can_send_image: %+v", yes)
	}
}

func TestSendGroupRequiresID(t *testing.T) {
	r := newRegistry(&fakeDeps{online: true})
	res := call(t, r, "send_group_msg", map[string]any{
		"message": "hi",
	})
	if res.Retcode != model.RetBadRequest {
		t.Fatalf("want 1400, got %+v", res)
	}
}

func TestSendMsgRouting(t *testing.T) {
	deps := &fakeDeps{online: true}
	r := newRegistry(deps)

	res := call(t, r, "send_msg", map[string]any{"message": "hi"})
	if res.Retcode != model.RetBadRequest {
		t.Fatalf("missing target must be 1400: %+v", res)
	}

	res = call(t, r, "send_msg", map[string]any{
		"message_type": "group", "group_id": 20001, "message": "hi",
	})
	if res.Status != "ok" || len(deps.sent) != 1 || deps.sent[0].GroupID != 20001 {
		t.Fatalf("group send failed: %+v sent=%+v", res, deps.sent)
	}

	res = call(t, r, "send_msg", map[string]any{
		"message_type": "private", "user_id": 10002, "group_id": 20001, "message": "hi",
	})
	if res.Status != "ok" || deps.sent[1].TempGroupID != 20001 || deps.sent[1].PeerID != 10002 {
		t.Fatalf("temp send failed: %+v", deps.sent[1])
	}

	res = call(t, r, "send_msg", map[string]any{
		"group_id": "", "user_id": 10003, "message": "hi",
	})
	if res.Status != "ok" || deps.sent[2].GroupID != 0 || deps.sent[2].PeerID != 10003 {
		t.Fatalf("empty group_id must fall back to private: %+v", deps.sent[2])
	}
}

func TestSendOfflineAndTimeout(t *testing.T) {
	offline := &fakeDeps{online: false}
	r := newRegistry(offline)
	offline.sendErr = nil
	res := call(t, r, "send_group_msg", map[string]any{"group_id": 1, "message": "x"})
	if res.Status != "ok" {
		t.Fatalf("engine does the offline check; actions must pass through: %+v", res)
	}

	timeout := &fakeDeps{online: true, sendErr: model.ErrHostTimeout}
	r2 := newRegistry(timeout)
	res = call(t, r2, "send_group_msg", map[string]any{"group_id": 1, "message": "x"})
	if res.Retcode != model.RetInternal {
		t.Fatalf("timeout must map to 1200: %+v", res)
	}
}

func TestSendInvalidMessage(t *testing.T) {
	r := newRegistry(&fakeDeps{online: true})
	res := call(t, r, "send_group_msg", map[string]any{"group_id": 1, "message": 12})
	if res.Retcode != model.RetBadRequest {
		t.Fatalf("numeric message must be 1400: %+v", res)
	}
}

func TestGetAndDeleteMessage(t *testing.T) {
	payload, _ := json.Marshal(map[string]any{"post_type": "message", "self_id": 1, "message_id": 5})
	deps := &fakeDeps{online: true, records: map[int32]model.MessageRecord{
		5: {MessageID: 5, GroupID: 20001, PeerID: 0, Seq: 9, Payload: payload},
	}}
	r := newRegistry(deps)

	got := call(t, r, "get_msg", map[string]any{"message_id": 5})
	if got.Status != "ok" {
		t.Fatalf("get_msg: %+v", got)
	}
	body := got.Data.(map[string]any)
	if body["real_id"].(int32) != 5 {
		t.Fatalf("real_id: %+v", body)
	}
	if _, exists := body["post_type"]; exists {
		t.Fatal("post_type must be stripped")
	}

	miss := call(t, r, "get_msg", map[string]any{"message_id": 6})
	if miss.Status == "ok" || miss.Retcode != model.RetFailed {
		t.Fatalf("missing message must fail instead of returning blank payload: %+v", miss)
	}

	del := call(t, r, "delete_msg", map[string]any{"message_id": 5})
	if del.Status != "ok" || len(deps.deleted) != 1 || deps.deleted[0].Seq != 9 || deps.deleted[0].MessageID != 5 {
		t.Fatalf("delete: %+v deleted=%+v", del, deps.deleted)
	}

	delMiss := call(t, r, "delete_msg", map[string]any{"message_id": 6})
	if delMiss.Retcode != model.RetFailed {
		t.Fatalf("delete missing must be 100: %+v", delMiss)
	}
}

// A sent message is indexed before its echo fills the payload: get_msg must
// still answer with a minimal event so a quote lookup succeeds.
func TestInjectMessageUsesQueryableMessageID(t *testing.T) {
	deps := &fakeDeps{online: true}
	r := newRegistry(deps)
	res := call(t, r, "inject_message", map[string]any{
		"user_id": 10002, "group_id": 20001,
		"message": "[CQ:at,qq=10001] hello",
	})
	if res.Retcode != 0 {
		t.Fatalf("inject: %+v", res)
	}
	if len(deps.injected) != 1 {
		t.Fatalf("inject event count: %d", len(deps.injected))
	}
	ev := deps.injected[0]
	want := model.MessageID(ev.CanonicalSeq(), model.SessionKey(ev.GroupID, ev.PeerID), ev.MessageNamespace())
	got := res.Data.(map[string]any)["message_id"]
	if got != want {
		t.Fatalf("inject id=%v want queryable id=%d", got, want)
	}
	if len(ev.Elements) != 2 || ev.Elements[0].Type != model.ElemAt || ev.Elements[0].UIN != 10001 {
		t.Fatalf("CQ @ parsed incorrectly: %+v", ev.Elements)
	}
}

func TestGetMsgWithoutPayload(t *testing.T) {
	deps := &fakeDeps{online: true, records: map[int32]model.MessageRecord{
		7: {MessageID: 7, GroupID: 20001, PeerID: 0, UserID: 10002, Seq: 9, Time: 1700000000},
	}}
	r := newRegistry(deps)

	got := call(t, r, "get_msg", map[string]any{"message_id": 7})
	if got.Status != "ok" {
		t.Fatalf("get_msg without payload: %+v", got)
	}
	body := got.Data.(map[string]any)
	if body["message_type"] != "group" || body["group_id"] != int64(20001) {
		t.Fatalf("minimal group payload: %+v", body)
	}
	if body["real_id"].(int32) != 7 {
		t.Fatalf("real_id: %+v", body)
	}
	if _, exists := body["post_type"]; exists {
		t.Fatal("post_type must be stripped")
	}
}

func TestPokeRouting(t *testing.T) {
	deps := &fakeDeps{online: true}
	r := newRegistry(deps)

	// A private nudge uses the same number for peer and target.
	res := call(t, r, "send_poke", map[string]any{"user_id": 10002})
	if res.Status != "ok" || len(deps.poked) != 1 {
		t.Fatalf("private poke: %+v poked=%+v", res, deps.poked)
	}
	if p := deps.poked[0]; p.PeerID != 10002 || p.TargetID != 10002 || p.GroupID != 0 {
		t.Fatalf("private poke addresses: %+v", p)
	}

	// A group nudge carries the group and the member separately.
	res = call(t, r, "send_poke", map[string]any{"group_id": 30001, "user_id": 10003})
	if res.Status != "ok" || len(deps.poked) != 2 {
		t.Fatalf("group poke: %+v poked=%+v", res, deps.poked)
	}
	if p := deps.poked[1]; p.GroupID != 30001 || p.TargetID != 10003 {
		t.Fatalf("group poke addresses: %+v", p)
	}

	if res := call(t, r, "send_poke", map[string]any{}); res.Retcode != model.RetBadRequest {
		t.Fatalf("poke without a target must be 1400: %+v", res)
	}
	if res := call(t, r, "send_poke", map[string]any{"group_id": 30001}); res.Retcode != model.RetBadRequest {
		t.Fatalf("group poke without a member must be 1400: %+v", res)
	}
}

func TestLikeTimesBound(t *testing.T) {
	deps := &fakeDeps{online: true}
	r := newRegistry(deps)

	res := call(t, r, "send_like", map[string]any{"user_id": 10002})
	if res.Status != "ok" || len(deps.liked) != 1 || deps.liked[0].Times != 1 {
		t.Fatalf("like default must be one: %+v liked=%+v", res, deps.liked)
	}
	if got := res.Data.(map[string]any)["succ_count"]; got != 1 {
		t.Fatalf("succ_count: %+v", got)
	}

	if res := call(t, r, "send_like", map[string]any{"user_id": 10002, "times": likeMaxTimes + 1}); res.Retcode != model.RetBadRequest {
		t.Fatalf("times over the cap must be 1400: %+v", res)
	}
	if res := call(t, r, "send_like", map[string]any{}); res.Retcode != model.RetBadRequest {
		t.Fatalf("like without user_id must be 1400: %+v", res)
	}
}

// strangerDeps adds the optional stranger-profile capability to fakeDeps.
type strangerDeps struct {
	*fakeDeps
	info model.StrangerInfo
	err  error
}

func (s *strangerDeps) StrangerInfo(context.Context, int64) (model.StrangerInfo, error) {
	return s.info, s.err
}

func TestStrangerInfoReportsRealSex(t *testing.T) {
	deps := &strangerDeps{fakeDeps: &fakeDeps{online: true}, info: model.StrangerInfo{Nickname: "alice", Sex: "female", Age: 24}}
	r := newRegistry(deps)

	res := call(t, r, "get_stranger_info", map[string]any{"user_id": 10002})
	if res.Status != "ok" {
		t.Fatalf("get_stranger_info: %+v", res)
	}
	m := res.Data.(map[string]any)
	if m["sex"] != "female" || m["age"] != 24 || m["nickname"] != "alice" {
		t.Fatalf("stranger payload: %+v", m)
	}

	// Without the optional capability the action still answers, with unknown sex.
	res = call(t, newRegistry(&fakeDeps{online: true}), "get_stranger_info", map[string]any{"user_id": 10002})
	if res.Status != "ok" || res.Data.(map[string]any)["sex"] != "unknown" {
		t.Fatalf("fallback sex must be unknown: %+v", res)
	}
}

func TestActionFailureMapping(t *testing.T) {
	deps := &fakeDeps{online: true, sendErr: errors.New("boom")}
	r := newRegistry(deps)
	res := call(t, r, "send_group_msg", map[string]any{"group_id": 1, "message": "x"})
	if res.Retcode != model.RetFailed {
		t.Fatalf("generic host error must map to 100: %+v", res)
	}
}

// fakeQzoneProvider records the host uin passed to Comment, stubbing the rest.
type fakeQzoneProvider struct {
	commentHost     string
	commented       bool
	cookiesByDomain map[string]map[string]string
	cookieCalls     []string
}

func (p *fakeQzoneProvider) CookiesForDomain(_ context.Context, domain string) (map[string]string, error) {
	p.cookieCalls = append(p.cookieCalls, domain)
	return p.cookiesByDomain[domain], nil
}

func (p *fakeQzoneProvider) List(context.Context, string, int, int) (qzone.Response, error) {
	return qzone.Response{}, nil
}
func (p *fakeQzoneProvider) Detail(context.Context, string, string, int, int) (qzone.Response, error) {
	return qzone.Response{}, nil
}
func (p *fakeQzoneProvider) Profile(context.Context, string) (qzone.Response, error) {
	return qzone.Response{}, nil
}
func (p *fakeQzoneProvider) PublishText(context.Context, string, int, []string) (qzone.Response, error) {
	return qzone.Response{}, nil
}
func (p *fakeQzoneProvider) PublishFull(context.Context, string, int, []string, []string) (qzone.Response, error) {
	return qzone.Response{}, nil
}
func (p *fakeQzoneProvider) PublishScheduled(context.Context, string, int, []string, []string, int64) (qzone.Response, error) {
	return qzone.Response{}, nil
}
func (p *fakeQzoneProvider) UploadImage(context.Context, string) (qzone.Response, error) {
	return qzone.Response{}, nil
}
func (p *fakeQzoneProvider) Delete(context.Context, string) (qzone.Response, error) {
	return qzone.Response{}, nil
}
func (p *fakeQzoneProvider) Like(context.Context, string, string, int64, bool) (qzone.Response, error) {
	return qzone.Response{}, nil
}
func (p *fakeQzoneProvider) Comment(_ context.Context, host, _, _, _ string) (qzone.Response, error) {
	p.commentHost = host
	p.commented = true
	return qzone.Response{}, nil
}
func (p *fakeQzoneProvider) Reply(context.Context, string, string, string, string, string, string, string) (qzone.Response, error) {
	return qzone.Response{}, nil
}
func (p *fakeQzoneProvider) Rights(context.Context, string, int, []string) (qzone.Response, error) {
	return qzone.Response{}, nil
}
func (p *fakeQzoneProvider) CookieString(context.Context) (string, string, error) {
	return "", "", nil
}
func (p *fakeQzoneProvider) Visitors(context.Context, bool, int, int, int, int, int, int, string) (qzone.Response, error) {
	return qzone.Response{}, nil
}
func (p *fakeQzoneProvider) FriendFeeds(context.Context, int, int, string) (qzone.Response, error) {
	return qzone.Response{}, nil
}
func (p *fakeQzoneProvider) HomeFeeds(context.Context, string, string) (qzone.Response, error) {
	return qzone.Response{}, nil
}
func (p *fakeQzoneProvider) PublicFeeds(context.Context, string) (qzone.Response, error) {
	return qzone.Response{}, nil
}

// qzoneTestDeps exposes a Qzone provider on top of the fake deps.
type qzoneTestDeps struct {
	*fakeDeps
	prov *fakeQzoneProvider
}

func (q *qzoneTestDeps) QzoneProvider() qzone.Provider { return q.prov }

func TestCommentQzoneDefaultsTargetToSelf(t *testing.T) {
	prov := &fakeQzoneProvider{}
	deps := &qzoneTestDeps{fakeDeps: &fakeDeps{online: true}, prov: prov}
	r := newRegistry(deps)

	res := call(t, r, "comment_qzone", map[string]any{"tid": "abc", "content": "hi"})
	if res.Retcode != 0 {
		t.Fatalf("comment_qzone without target_uin must succeed: %+v", res)
	}
	if !prov.commented || prov.commentHost != "10001" {
		t.Fatalf("target must default to self 10001, got host=%q commented=%v", prov.commentHost, prov.commented)
	}
}
