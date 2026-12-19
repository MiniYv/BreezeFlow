package actions

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"obrt/internal/model"
	"obrt/internal/qzone"
)

type spyQzoneProvider struct {
	calls atomic.Int32
}

func (s *spyQzoneProvider) bump() (qzone.Response, error) {
	s.calls.Add(1)
	return qzone.Response{Raw: map[string]any{"ok": true}}, nil
}
func (s *spyQzoneProvider) List(context.Context, string, int, int) (qzone.Response, error) {
	return s.bump()
}
func (s *spyQzoneProvider) Detail(context.Context, string, string, int) (qzone.Response, error) {
	return s.bump()
}
func (s *spyQzoneProvider) Profile(context.Context, string) (qzone.Response, error) {
	return s.bump()
}
func (s *spyQzoneProvider) PublishText(context.Context, string, int, []string) (qzone.Response, error) {
	return s.bump()
}
func (s *spyQzoneProvider) PublishFull(context.Context, string, int, []string, []string) (qzone.Response, error) {
	return s.bump()
}
func (s *spyQzoneProvider) UploadImage(context.Context, string) (qzone.Response, error) {
	return s.bump()
}
func (s *spyQzoneProvider) Delete(context.Context, string) (qzone.Response, error) {
	return s.bump()
}
func (s *spyQzoneProvider) Like(context.Context, string, string, int64, bool) (qzone.Response, error) {
	return s.bump()
}
func (s *spyQzoneProvider) Comment(context.Context, string, string, string, string) (qzone.Response, error) {
	return s.bump()
}
func (s *spyQzoneProvider) Reply(context.Context, string, string, string, string, string, string) (qzone.Response, error) {
	return s.bump()
}
func (s *spyQzoneProvider) Rights(context.Context, string, int, []string) (qzone.Response, error) {
	return s.bump()
}

type extDeps struct {
	fakeDeps
	qzoneProv        qzone.Provider
	groups           []model.Group
	groupsForceCalls int
	lastHistCount    int
	lastPrivCount    int
	historyRows      []map[string]any
	credData         CookieData
	credErr          error
	lastCredDomain   string
	mediaMap         map[string]MediaInfo
	cleanRes         CleanCacheResult
	cleanErr         error
}

func (e *extDeps) QzoneProvider() qzone.Provider { return e.qzoneProv }

func (e *extDeps) Groups(_ context.Context, force bool) ([]model.Group, error) {
	if force {
		e.groupsForceCalls++
	}
	return e.groups, nil
}

func (e *extDeps) History(_ context.Context, _ int64, count int) ([]map[string]any, error) {
	e.lastHistCount = count
	return e.historyRows, nil
}

func (e *extDeps) PrivateHistory(_ context.Context, _ int64, count int) ([]map[string]any, error) {
	e.lastPrivCount = count
	return e.historyRows, nil
}

func (e *extDeps) Credentials(_ context.Context, domain string) (CookieData, error) {
	e.lastCredDomain = domain
	if e.credErr != nil {
		return CookieData{}, e.credErr
	}
	return e.credData, nil
}

func (e *extDeps) MediaInfo(_ context.Context, ref string) (MediaInfo, bool, error) {
	info, ok := e.mediaMap[ref]
	return info, ok, nil
}

func (e *extDeps) CleanCache(context.Context) (CleanCacheResult, error) {
	if e.cleanErr != nil {
		return CleanCacheResult{}, e.cleanErr
	}
	return e.cleanRes, nil
}

func TestQzoneValidatesBeforeNetworkCall(t *testing.T) {
	spy := &spyQzoneProvider{}
	deps := &extDeps{fakeDeps: fakeDeps{online: true}, qzoneProv: spy}
	r := Build(deps)

	badCases := []struct {
		action string
		params map[string]any
	}{
		{"get_qzone_msg_list", map[string]any{"pos": -1, "num": 10}},
		{"get_qzone_msg_list", map[string]any{"num": 101}},
		{"get_qzone_msg_list", map[string]any{"num": "bad"}},
		{"get_qzone_msg_detail", map[string]any{}},
		{"get_qzone_msg_detail", map[string]any{"tid": "   "}},
		{"send_qzone_msg", map[string]any{}},
		{"send_qzone_msg", map[string]any{"content": "ok", "target_uins": "not-an-array"}},
		{"send_qzone_msg_full", map[string]any{"content": "ok", "richvals": 123}},
		{"upload_qzone_image", map[string]any{"file": ""}},
		{"delete_qzone_msg", map[string]any{}},
		{"set_qzone_like", map[string]any{"target_uin": "123"}},
		{"comment_qzone", map[string]any{"host_uin": "123", "tid": "t1"}},
		{"reply_qzone_comment", map[string]any{"host_uin": "1", "tid": "t1", "content": "hi", "comment_id": "c1", "comment_uin": "2", "reply_to": "bad"}},
		{"set_qzone_msg_right", map[string]any{"tid": "t1"}},
	}

	for _, tc := range badCases {
		res := call(t, r, tc.action, tc.params)
		if res.Retcode != model.RetBadRequest {
			t.Fatalf("%s(%v): want 1400, got %+v", tc.action, tc.params, res)
		}
	}
	if got := spy.calls.Load(); got != 0 {
		t.Fatalf("invalid qzone params triggered %d network calls", got)
	}

	okRes := call(t, r, "delete_qzone_msg", map[string]any{"tid": "tid-1"})
	if okRes.Failed() || spy.calls.Load() != 1 {
		t.Fatalf("valid qzone call failed: res=%+v calls=%d", okRes, spy.calls.Load())
	}
}

func TestMessageRequiredParamsAndHistoryBounds(t *testing.T) {
	deps := &extDeps{
		fakeDeps: fakeDeps{
			online: true,
			records: map[int32]model.MessageRecord{
				50: {MessageID: 50, GroupID: 20001, Seq: 20},
			},
		},
		historyRows: []map[string]any{
			{"message_id": 53, "message_seq": 30, "message": "c"},
			{"message_id": 52, "message_seq": 20, "message": "b"},
			{"message_id": 51, "message_seq": 10, "message": "a"},
		},
	}
	r := Build(deps)

	// send_private_msg must require user_id and reject invalid auto_escape.
	if res := call(t, r, "send_private_msg", map[string]any{"message": "hi"}); res.Retcode != model.RetBadRequest {
		t.Fatalf("send_private_msg without user_id: want 1400, got %+v", res)
	}
	if res := call(t, r, "send_private_msg", map[string]any{"user_id": 10002, "message": "hi", "auto_escape": "nope"}); res.Retcode != model.RetBadRequest {
		t.Fatalf("send_private_msg bad auto_escape: want 1400, got %+v", res)
	}
	// delete_msg must require message_id.
	if res := call(t, r, "delete_msg", map[string]any{}); res.Retcode != model.RetBadRequest {
		t.Fatalf("delete_msg without message_id: want 1400, got %+v", res)
	}

	// History count bounds: default 20, upper clamp 200, lower clamp 1.
	res := call(t, r, "get_group_msg_history", map[string]any{"group_id": 20001})
	if res.Failed() || deps.lastHistCount != 20 {
		t.Fatalf("default history count: res=%+v count=%d", res, deps.lastHistCount)
	}
	res = call(t, r, "get_group_msg_history", map[string]any{"group_id": 20001, "count": 9999})
	if res.Failed() || deps.lastHistCount != 200 {
		t.Fatalf("clamped max count: res=%+v count=%d", res, deps.lastHistCount)
	}
	res = call(t, r, "get_private_msg_history", map[string]any{"user_id": 10002, "count": -5})
	if res.Failed() || deps.lastPrivCount != 1 {
		t.Fatalf("clamped min count: res=%+v count=%d", res, deps.lastPrivCount)
	}

	// message_seq + reverseOrder compatibility.
	res = call(t, r, "get_group_msg_history", map[string]any{
		"group_id":     20001,
		"message_seq":  20,
		"count":        2,
		"reverseOrder": true,
	})
	if res.Failed() {
		t.Fatalf("history with seq+reverseOrder: %+v", res)
	}
	msgs := res.Data.(map[string]any)["messages"].([]map[string]any)
	if len(msgs) != 2 || msgs[0]["message_seq"].(float64) != 10 || msgs[1]["message_seq"].(float64) != 20 {
		t.Fatalf("unexpected filtered/reversed history: %+v", msgs)
	}

	// reverse_order snake_case.
	res = call(t, r, "get_private_msg_history", map[string]any{
		"user_id":       10002,
		"reverse_order": true,
	})
	if res.Failed() {
		t.Fatalf("private reverse_order: %+v", res)
	}
	pmsgs := res.Data.(map[string]any)["messages"].([]map[string]any)
	if len(pmsgs) != 3 || pmsgs[0]["message_seq"].(float64) != 10 {
		t.Fatalf("unexpected reversed private history: %+v", pmsgs)
	}
}

func TestGetGroupInfoAndGroupListCounts(t *testing.T) {
	deps := &extDeps{
		fakeDeps: fakeDeps{online: true},
		groups: []model.Group{
			{Code: 30001, Name: "alpha", MemberCount: 42, MaxMember: 500},
		},
	}
	r := Build(deps)

	listRes := call(t, r, "get_group_list", nil)
	if listRes.Failed() {
		t.Fatalf("get_group_list: %+v", listRes)
	}
	rows := listRes.Data.([]map[string]any)
	if len(rows) != 1 || rows[0]["member_count"].(int32) != 42 || rows[0]["max_member_count"].(int32) != 500 {
		t.Fatalf("group list counts: %+v", rows)
	}

	infoRes := call(t, r, "get_group_info", map[string]any{"group_id": 30001})
	if infoRes.Failed() {
		t.Fatalf("get_group_info: %+v", infoRes)
	}
	m := infoRes.Data.(map[string]any)
	if m["group_id"].(int64) != 30001 || m["group_name"] != "alpha" ||
		m["member_count"].(int32) != 42 || m["max_member_count"].(int32) != 500 {
		t.Fatalf("get_group_info payload: %+v", m)
	}

	if res := call(t, r, "get_group_info", map[string]any{}); res.Retcode != model.RetBadRequest {
		t.Fatalf("missing group_id: want 1400, got %+v", res)
	}
	miss := call(t, r, "get_group_info", map[string]any{"group_id": 99999})
	if miss.Retcode != model.RetFailed || deps.groupsForceCalls != 1 {
		t.Fatalf("missing group should retry force=true once and fail: res=%+v forceCalls=%d", miss, deps.groupsForceCalls)
	}
}

func TestCredentialActionsAndBKN(t *testing.T) {
	// Verify ComputeBKN matches qzone.Credential.BKN().
	wantBKN := (qzone.Credential{UIN: "10001", SKey: "@skey1234", PSKey: "pskey_xyz"}).BKN()
	if got := ComputeBKN("pskey_xyz"); got != wantBKN {
		t.Fatalf("ComputeBKN mismatch: got %d want %d", got, wantBKN)
	}

	deps := &extDeps{
		fakeDeps: fakeDeps{online: true},
		credData: CookieData{
			UIN:   10001,
			SKey:  "@skey1234",
			PSKey: "pskey_xyz",
			Cookies: map[string]string{
				"pt4_token": "tok_abc",
			},
		},
	}
	r := Build(deps)

	cRes := call(t, r, "get_cookies", map[string]any{"domain": "qun.qq.com"})
	if cRes.Failed() || deps.lastCredDomain != "qun.qq.com" {
		t.Fatalf("get_cookies: res=%+v domain=%q", cRes, deps.lastCredDomain)
	}
	cookies := cRes.Data.(map[string]any)["cookies"].(string)
	wantCookies := "uin=o10001; p_uin=o10001; skey=@skey1234; p_skey=pskey_xyz; pt4_token=tok_abc"
	if cookies != wantCookies {
		t.Fatalf("cookies:\n got %q\nwant %q", cookies, wantCookies)
	}

	tRes := call(t, r, "get_csrf_token", nil)
	if tRes.Failed() || tRes.Data.(map[string]any)["token"].(int64) != ComputeBKN("@skey1234") {
		t.Fatalf("get_csrf_token without domain: %+v", tRes)
	}

	credRes := call(t, r, "get_credentials", map[string]any{"domain": "qzone.qq.com"})
	if credRes.Failed() {
		t.Fatalf("get_credentials: %+v", credRes)
	}
	cm := credRes.Data.(map[string]any)
	if cm["csrf_token"].(int64) != wantBKN || cm["cookies"].(string) != wantCookies {
		t.Fatalf("get_credentials payload: %+v", cm)
	}

	// Reject malformed domains (header/URL injection attempts).
	for _, badDomain := range []string{"evil.com/path", "bad;domain", "a..b", "a\r\nb"} {
		if res := call(t, r, "get_cookies", map[string]any{"domain": badDomain}); res.Retcode != model.RetBadRequest {
			t.Fatalf("bad domain %q must return 1400, got %+v", badDomain, res)
		}
	}

	deps.credErr = errors.New("boom")
	if res := call(t, r, "get_credentials", nil); res.Retcode != model.RetFailed {
		t.Fatalf("provider error must return 100, got %+v", res)
	}

	// Defense-in-depth: even if Cookies map still carries a stale p_skey when PSKey is empty,
	// formatCookies must never emit that stale p_skey.
	deps.credErr = nil
	deps.credData = CookieData{
		UIN:     10001,
		SKey:    "@skey1234",
		PSKey:   "",
		Cookies: map[string]string{"p_skey": "stale_qzone_pskey", "pt4_token": "tok"},
	}
	crossRes := call(t, r, "get_cookies", map[string]any{"domain": "qun.qq.com"})
	if crossRes.Failed() {
		t.Fatalf("cross-domain get_cookies failed: %+v", crossRes)
	}
	if got := crossRes.Data.(map[string]any)["cookies"].(string); got != "uin=o10001; p_uin=o10001; skey=@skey1234; pt4_token=tok" {
		t.Fatalf("stale p_skey leaked into cookies: %q", got)
	}
}

func TestMediaAndCleanCacheActions(t *testing.T) {
	deps := &extDeps{
		fakeDeps: fakeDeps{online: true},
		mediaMap: map[string]MediaInfo{
			"abc123": {
				File:     "/cache/abc123.png",
				URL:      "http://127.0.0.1:30013/media/abc123",
				FileName: "abc123.png",
				FileSize: 2048,
			},
		},
		cleanRes: CleanCacheResult{MediaRemoved: 2, TempRemoved: 3, BytesFreed: 4096},
	}
	r := Build(deps)

	img := call(t, r, "get_image", map[string]any{"file": "abc123"})
	if img.Failed() {
		t.Fatalf("get_image: %+v", img)
	}
	im := img.Data.(map[string]any)
	if im["file"] != "/cache/abc123.png" || im["file_size"].(int64) != 2048 {
		t.Fatalf("get_image data: %+v", im)
	}

	rec := call(t, r, "get_record", map[string]any{"file": "abc123", "out_format": "wav"})
	if rec.Failed() {
		t.Fatalf("get_record: %+v", rec)
	}
	if badFmt := call(t, r, "get_record", map[string]any{"file": "abc123", "out_format": "../exe"}); badFmt.Retcode != model.RetBadRequest {
		t.Fatalf("bad out_format must return 1400: %+v", badFmt)
	}

	gf := call(t, r, "get_file", map[string]any{"file_id": "abc123"})
	if gf.Failed() {
		t.Fatalf("get_file by file_id: %+v", gf)
	}
	if miss := call(t, r, "get_file", map[string]any{"file": "missing"}); miss.Retcode != model.RetFailed {
		t.Fatalf("missing file must return 100: %+v", miss)
	}
	if empty := call(t, r, "get_file", map[string]any{}); empty.Retcode != model.RetBadRequest {
		t.Fatalf("empty get_file must return 1400: %+v", empty)
	}

	cl := call(t, r, "clean_cache", nil)
	if cl.Failed() {
		t.Fatalf("clean_cache: %+v", cl)
	}
	cres := cl.Data.(CleanCacheResult)
	if cres.MediaRemoved != 2 || cres.TempRemoved != 3 || cres.BytesFreed != 4096 {
		t.Fatalf("clean_cache result: %+v", cres)
	}
}

func TestHandleQuickOperation(t *testing.T) {
	deps := &extDeps{
		fakeDeps: fakeDeps{
			online: true,
			records: map[int32]model.MessageRecord{
				88: {MessageID: 88, GroupID: 30001, Seq: 77},
			},
		},
	}
	r := Build(deps)

	// Group message quick operation: reply (default at_sender=true) + delete + kick + ban (clamped).
	res := call(t, r, ".handle_quick_operation", map[string]any{
		"context": map[string]any{
			"post_type":    "message",
			"message_type": "group",
			"group_id":     30001,
			"user_id":      10002,
			"message_id":   88,
		},
		"operation": map[string]any{
			"reply":        "warn!",
			"delete":       true,
			"kick":         true,
			"ban":          true,
			"ban_duration": 99999999,
		},
	})
	if res.Failed() {
		t.Fatalf("group quick op: %+v", res)
	}
	if len(deps.sent) != 1 || deps.sent[0].GroupID != 30001 {
		t.Fatalf("sent: %+v", deps.sent)
	}
	if len(deps.sent[0].Elements) != 3 || deps.sent[0].Elements[0].Type != model.ElemAt || deps.sent[0].Elements[0].UIN != 10002 {
		t.Fatalf("at_sender prefix missing: %+v", deps.sent[0].Elements)
	}
	if len(deps.deleted) != 1 || deps.deleted[0].Seq != 77 {
		t.Fatalf("delete not triggered: %+v", deps.deleted)
	}
	if len(deps.admin) != 2 || deps.admin[0].op != "kick" || deps.admin[1].op != "ban" || deps.admin[1].duration != quickOpMaxBanSeconds {
		t.Fatalf("admin calls: %+v", deps.admin)
	}

	// Group message reply with at_sender=false and auto_escape=true.
	res = call(t, r, ".handle_quick_operation", map[string]any{
		"context": map[string]any{
			"post_type":    "message",
			"message_type": "group",
			"group_id":     30001,
			"user_id":      10002,
		},
		"operation": map[string]any{
			"reply":       "[CQ:at,qq=1]",
			"at_sender":   false,
			"auto_escape": true,
		},
	})
	if res.Failed() || len(deps.sent) != 2 || len(deps.sent[1].Elements) != 1 || deps.sent[1].Elements[0].Text != "[CQ:at,qq=1]" {
		t.Fatalf("auto_escape quick reply: res=%+v sent=%+v", res, deps.sent)
	}

	// Group request approval.
	res = call(t, r, ".handle_quick_operation", map[string]any{
		"context": map[string]any{
			"post_type":    "request",
			"request_type": "group",
			"sub_type":     "add",
			"flag":         "flag-xyz",
		},
		"operation": map[string]any{
			"approve": false,
			"reason":  "full",
		},
	})
	if res.Failed() || len(deps.admin) != 3 || deps.admin[2].op != "request" || deps.admin[2].flag != "flag-xyz" || deps.admin[2].enable || deps.admin[2].reason != "full" {
		t.Fatalf("group request quick op: res=%+v admin=%+v", res, deps.admin)
	}

	// Empty operation object is a safe no-op.
	res = call(t, r, ".handle_quick_operation", map[string]any{
		"context":   map[string]any{"post_type": "request", "request_type": "group", "flag": "flag-noop"},
		"operation": map[string]any{},
	})
	if res.Failed() || len(deps.admin) != 3 {
		t.Fatalf("empty operation must be no-op: res=%+v admin=%+v", res, deps.admin)
	}

	// Missing params must return 1400.
	if bad := call(t, r, ".handle_quick_operation", map[string]any{}); bad.Retcode != model.RetBadRequest {
		t.Fatalf("missing context/operation: %+v", bad)
	}
}

func TestActionCatalogCachedAndIncludesStandardActions(t *testing.T) {
	deps := &fakeDeps{online: true}
	r := Build(deps)

	first := call(t, r, "bf_list_actions", nil)
	second := call(t, r, "bf_list_actions", nil)
	if first.Failed() || second.Failed() {
		t.Fatalf("bf_list_actions failed: %+v / %+v", first, second)
	}
	list1 := first.Data.(map[string]any)["actions"].([]map[string]any)
	list2 := second.Data.(map[string]any)["actions"].([]map[string]any)
	if len(list1) == 0 || len(list1) != len(list2) || &list1[0] != &list2[0] {
		t.Fatalf("catalog must be cached across calls (len1=%d len2=%d)", len(list1), len(list2))
	}

	found := make(map[string]string, len(list1))
	for _, row := range list1 {
		found[row["name"].(string)] = row["type"].(string)
	}
	for _, name := range []string{
		"get_group_info", "get_cookies", "get_csrf_token", "get_credentials",
		"get_image", "get_record", "get_file", "clean_cache", ".handle_quick_operation",
	} {
		if kind, ok := found[name]; !ok || kind != "onebot" {
			t.Fatalf("action %q missing or wrong kind in catalog: ok=%v kind=%q", name, ok, kind)
		}
	}
}
