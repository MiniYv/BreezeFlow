package api

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"obrt/internal/model"
	"obrt/internal/onebot/actions"
	"obrt/internal/qzone"
)

type dQCommentCall struct {
	host, tid, content, richval string
}

type dQReplyCall struct {
	host, tid, content, commentID, commentUin, replyUin, replyName string
}

type dQRightsCall struct {
	tid     string
	right   int
	targets []string
}

type dQzoneProvider struct {
	mu sync.Mutex

	listRes   qzone.Response
	listUin   string
	listPos   int
	listNum   int
	listCalls int

	detailRes   qzone.Response
	detailUin   string
	detailTid   string
	detailPos   int
	detailNum   int
	detailCalls int

	profileRes qzone.Response
	profileUin string

	publishTextRes   qzone.Response
	publishTextCalls int
	publishTextUin   []string
	publishTextRight int
	publishTextBody  string

	scheduledRes  qzone.Response
	scheduledAt   int64
	scheduledUin  []string
	scheduledBody string
	scheduledCall int

	commentRes   qzone.Response
	commentCalls []dQCommentCall
	replyRes     qzone.Response
	replyCalls   []dQReplyCall
	uploadURLs   map[string]string

	rightsRes   qzone.Response
	rightsCalls []dQRightsCall

	likeRes   qzone.Response
	likeCalls []dQLikeCall

	friendFeedsRes    qzone.Response
	friendFeedsPage   int
	friendFeedsCount  int
	friendFeedsCursor string
	friendFeedsCalls  int

	homeFeedsRes    qzone.Response
	homeFeedsTarget string
	homeFeedsCursor string
	homeFeedsCalls  int

	publicFeedsRes    qzone.Response
	publicFeedsCursor string
	publicFeedsCalls  int

	visitorsRes     qzone.Response
	visitorsBlocked bool
	visitorsCalls   int
}

type dQLikeCall struct {
	uin, tid string
	unlike   bool
	abstime  int64
}

func (p *dQzoneProvider) List(_ context.Context, uin string, pos, num int) (qzone.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.listCalls++
	p.listUin, p.listPos, p.listNum = uin, pos, num
	return p.listRes, nil
}

func (p *dQzoneProvider) Detail(_ context.Context, uin, tid string, pos, num int) (qzone.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.detailCalls++
	p.detailUin, p.detailTid, p.detailPos, p.detailNum = uin, tid, pos, num
	return p.detailRes, nil
}

func (p *dQzoneProvider) Profile(_ context.Context, uin string) (qzone.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.profileUin = uin
	return p.profileRes, nil
}

func (p *dQzoneProvider) PublishText(_ context.Context, content string, right int, targets []string) (qzone.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.publishTextCalls++
	p.publishTextBody, p.publishTextRight, p.publishTextUin = content, right, targets
	return p.publishTextRes, nil
}

func (p *dQzoneProvider) PublishFull(_ context.Context, content string, right int, targets, richvals []string) (qzone.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return qzone.Response{Raw: map[string]any{"code": float64(0)}}, nil
}

func (p *dQzoneProvider) PublishScheduled(_ context.Context, content string, right int, targets, richvals []string, publishAt int64) (qzone.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.scheduledCall++
	p.scheduledAt, p.scheduledBody, p.scheduledUin = publishAt, content, targets
	return p.scheduledRes, nil
}

func (p *dQzoneProvider) UploadImage(_ context.Context, source string) (qzone.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	u := p.uploadURLs[source]
	return qzone.Response{Raw: map[string]any{"data": map[string]any{"url": u}}}, nil
}

func (p *dQzoneProvider) Delete(context.Context, string) (qzone.Response, error) {
	return qzone.Response{}, nil
}

func (p *dQzoneProvider) Like(_ context.Context, uin, tid string, abstime int64, unlike bool) (qzone.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.likeCalls = append(p.likeCalls, dQLikeCall{uin, tid, unlike, abstime})
	return p.likeRes, nil
}

func (p *dQzoneProvider) Comment(_ context.Context, host, tid, content, richval string) (qzone.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.commentCalls = append(p.commentCalls, dQCommentCall{host, tid, content, richval})
	return p.commentRes, nil
}

func (p *dQzoneProvider) Reply(_ context.Context, host, tid, content, commentID, commentUin, replyUin, replyName string) (qzone.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.replyCalls = append(p.replyCalls, dQReplyCall{host, tid, content, commentID, commentUin, replyUin, replyName})
	return p.replyRes, nil
}

func (p *dQzoneProvider) Rights(_ context.Context, tid string, right int, targets []string) (qzone.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rightsCalls = append(p.rightsCalls, dQRightsCall{tid, right, append([]string(nil), targets...)})
	return p.rightsRes, nil
}

func (p *dQzoneProvider) CookieString(context.Context) (string, string, error) {
	return "cookie", "1", nil
}

func (p *dQzoneProvider) FriendFeeds(_ context.Context, pageNum, count int, cursor string) (qzone.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.friendFeedsCalls++
	p.friendFeedsPage, p.friendFeedsCount, p.friendFeedsCursor = pageNum, count, cursor
	return p.friendFeedsRes, nil
}

func (p *dQzoneProvider) HomeFeeds(_ context.Context, targetUin, cursor string) (qzone.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.homeFeedsCalls++
	p.homeFeedsTarget, p.homeFeedsCursor = targetUin, cursor
	return p.homeFeedsRes, nil
}

func (p *dQzoneProvider) PublicFeeds(_ context.Context, cursor string) (qzone.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.publicFeedsCalls++
	p.publicFeedsCursor = cursor
	return p.publicFeedsRes, nil
}

func (p *dQzoneProvider) Visitors(_ context.Context, blocked bool, _, _, _, _, _, _ int, _ string) (qzone.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.visitorsCalls++
	p.visitorsBlocked = blocked
	return p.visitorsRes, nil
}

func dQzoneExec(t *testing.T, p *dQzoneProvider, action string, params map[string]any) model.ActionResult {
	t.Helper()
	e := newEngine(t, countingHost{})
	e.SetQzoneProvider(p)
	raw, err := json.Marshal(map[string]any{"action": action, "params": params})
	require.NoError(t, err)
	return e.ExecuteJSON(context.Background(), raw)
}

func dQzoneOK(t *testing.T, res model.ActionResult) map[string]any {
	t.Helper()
	require.Equal(t, "ok", res.Status, res.Wording)
	data, ok := res.Data.(map[string]any)
	require.True(t, ok, "result body must be an object, got %T", res.Data)
	return data
}

func TestDQzoneDocCanonicalParams(t *testing.T) {
	t.Parallel()
	type expectation struct {
		action string
		has    []string
		absent []string
	}
	cases := []expectation{
		{"get_qzone_msg_list", []string{"target_uin", "pos", "num"}, []string{"uin"}},
		{"get_qzone_msg_detail", []string{"target_uin", "tid", "pos", "num"}, []string{"uin"}},
		{"get_qzone_profile", []string{"target_uin"}, []string{"uin"}},
		{"comment_qzone", []string{"target_uin", "tid", "content", "comment_id", "comment_uin", "reply_uin", "reply_name", "images"}, []string{"host_uin"}},
		{"send_qzone_msg", []string{"content", "ugc_right", "target_uins", "publish_time", "delay"}, nil},
		{"set_qzone_msg_right", []string{"tid", "ugc_right", "target_uins"}, nil},
	}
	reg := actions.Build(nil)
	for _, tc := range cases {
		entry, ok := reg.Resolve(tc.action)
		require.True(t, ok, tc.action)
		names := map[string]bool{}
		for _, p := range entry.Doc.Params {
			require.False(t, names[p.Name], "duplicate param %s in %s", p.Name, tc.action)
			names[p.Name] = true
		}
		for _, name := range tc.has {
			assert.True(t, names[name], "%s missing doc param %s", tc.action, name)
		}
		for _, name := range tc.absent {
			assert.False(t, names[name], "%s should hide alias %s", tc.action, name)
		}
	}
}

func TestDQzoneProfileFieldsAndAliases(t *testing.T) {
	t.Parallel()
	raw := map[string]any{
		"code": float64(0),
		"data": map[string]any{
			"spacename": "My Space",
			"desc":      "About me",
			"uin":       float64(20001),
		},
		"avatar":    "https://q.qlogo.cn/avatar",
		"signature": "hello",
	}
	for _, tc := range []struct {
		name   string
		params map[string]any
	}{
		{"target_uin_numeric", map[string]any{"target_uin": 20001}},
		{"target_uin_string", map[string]any{"target_uin": "20001"}},
		{"legacy_uin", map[string]any{"uin": "20001"}},
	} {
		p := &dQzoneProvider{profileRes: qzone.Response{Raw: raw}}
		data := dQzoneOK(t, dQzoneExec(t, p, "get_qzone_profile", tc.params))
		assert.Equal(t, "20001", p.profileUin, tc.name)
		assert.Equal(t, "My Space", data["name"], tc.name)
		assert.Equal(t, "About me", data["description"], tc.name)
		assert.Equal(t, "https://q.qlogo.cn/avatar", data["avatar"], tc.name)
		assert.Equal(t, "hello", data["signature"], tc.name)
		assert.EqualValues(t, 20001, data["uin"], tc.name)
	}
}

func TestDQzoneMsgListFieldsAndAliases(t *testing.T) {
	t.Parallel()
	raw := map[string]any{
		"total": float64(7),
		"msglist": []any{
			map[string]any{
				"tid":          "t1",
				"content":      "first",
				"created_time": float64(1700000000),
				"cmtnum":       float64(3),
				"secret":       float64(1),
				"pic": []any{
					map[string]any{"url1": "u1", "url3": "u3"},
				},
			},
		},
	}
	for _, tc := range []struct {
		name   string
		params map[string]any
	}{
		{"target_uin", map[string]any{"target_uin": "20001", "pos": 1, "num": 2}},
		{"legacy_uin", map[string]any{"uin": "20001", "pos": 1, "num": 2}},
	} {
		p := &dQzoneProvider{listRes: qzone.Response{Raw: raw}}
		data := dQzoneOK(t, dQzoneExec(t, p, "get_qzone_msg_list", tc.params))
		assert.Equal(t, "20001", p.listUin, tc.name)
		assert.Equal(t, 1, p.listPos, tc.name)
		assert.Equal(t, 2, p.listNum, tc.name)
		assert.EqualValues(t, 7, data["total"], tc.name)
		assert.EqualValues(t, 1, data["pos"], tc.name)
		assert.EqualValues(t, 2, data["num"], tc.name)
		list, ok := data["msglist"].([]map[string]any)
		require.True(t, ok && len(list) == 1, tc.name)
		item := list[0]
		assert.Equal(t, "t1", item["tid"], tc.name)
		assert.Equal(t, "first", item["content"], tc.name)
		assert.EqualValues(t, 1700000000, item["time"], tc.name)
		assert.EqualValues(t, 3, item["comment_num"], tc.name)
		assert.Equal(t, true, item["is_private"], tc.name)
		assert.Equal(t, []string{"u3"}, item["images"], tc.name)
	}
}

func TestDQzoneMsgDetailFields(t *testing.T) {
	t.Parallel()
	raw := map[string]any{
		"tid":          "t1",
		"uin":          float64(20001),
		"content":      "post body",
		"created_time": float64(1700000000),
		"cmtnum":       float64(5),
		"pic": []any{
			map[string]any{"url2": "u2", "url3": "u3"},
		},
		"commentlist": []any{
			map[string]any{
				"tid":         float64(1),
				"uin":         float64(10002),
				"name":        "alice",
				"create_time": float64(1700000100),
				"content":     "nice",
				"list_3": []any{
					map[string]any{
						"tid":         float64(2),
						"uin":         float64(10003),
						"name":        "bob",
						"create_time": float64(1700000200),
						"content":     "thanks",
					},
				},
			},
		},
	}
	for _, tc := range []struct {
		name     string
		uinParam map[string]any
		uin      string
	}{
		{"target_uin", map[string]any{"target_uin": "20001"}, "20001"},
		{"legacy_uin", map[string]any{"uin": "20001"}, "20001"},
	} {
		p := &dQzoneProvider{detailRes: qzone.Response{Raw: raw}}
		params := map[string]any{"tid": "t1", "pos": 5, "num": 10}
		for k, v := range tc.uinParam {
			params[k] = v
		}
		data := dQzoneOK(t, dQzoneExec(t, p, "get_qzone_msg_detail", params))
		assert.Equal(t, tc.uin, p.detailUin, tc.name)
		assert.Equal(t, "t1", p.detailTid, tc.name)
		assert.Equal(t, 5, p.detailPos, tc.name)
		assert.Equal(t, 10, p.detailNum, tc.name)
		assert.Equal(t, "t1", data["tid"], tc.name)
		assert.EqualValues(t, 20001, data["uin"], tc.name)
		assert.Equal(t, "post body", data["content"], tc.name)
		assert.EqualValues(t, 1700000000, data["time"], tc.name)
		assert.Equal(t, []string{"u3"}, data["images"], tc.name)
		assert.EqualValues(t, 5, data["comment_num"], tc.name)
		comments, ok := data["comments"].([]map[string]any)
		require.True(t, ok && len(comments) == 1, tc.name)
		comment := comments[0]
		assert.EqualValues(t, 10002, comment["uin"], tc.name)
		assert.Equal(t, "alice", comment["name"], tc.name)
		assert.Equal(t, "1", comment["comment_id"], tc.name)
		assert.EqualValues(t, 1700000100, comment["time"], tc.name)
		assert.Equal(t, "nice", comment["content"], tc.name)
		replies, ok := comment["replies"].([]map[string]any)
		require.True(t, ok && len(replies) == 1, tc.name)
		reply := replies[0]
		assert.Equal(t, "2", reply["comment_id"], tc.name)
		assert.Equal(t, "1", reply["parent_comment_id"], tc.name)
		assert.EqualValues(t, 10002, reply["parent_comment_uin"], tc.name)
	}
}

func TestDQzoneCommentFieldsAndCompat(t *testing.T) {
	t.Parallel()
	// Direct comment id from CGI.
	p := &dQzoneProvider{commentRes: qzone.Response{Raw: map[string]any{"code": float64(0), "commentid": "42"}}}
	data := dQzoneOK(t, dQzoneExec(t, p, "comment_qzone", map[string]any{
		"target_uin": "20001", "tid": "t1", "content": "hello",
	}))
	require.Len(t, p.commentCalls, 1)
	assert.Equal(t, "20001", p.commentCalls[0].host)
	assert.Equal(t, "hello", p.commentCalls[0].content)
	assert.Equal(t, "42", data["comment_id"])
	assert.Equal(t, "", data["parent_comment_id"])
	assert.EqualValues(t, 0, data["parent_comment_uin"])

	// Legacy host_uin alias, with comment id recovered from a detail read-back.
	p = &dQzoneProvider{
		commentRes: qzone.Response{Raw: map[string]any{"code": float64(0), "data": map[string]any{"feeds": "<li/>"}}},
		detailRes: qzone.Response{Raw: map[string]any{
			"commentlist": []any{
				map[string]any{
					"tid": float64(9), "uin": float64(10001), "content": "lookup",
					"create_time": float64(time.Now().Unix()),
				},
			},
		}},
	}
	data = dQzoneOK(t, dQzoneExec(t, p, "comment_qzone", map[string]any{
		"host_uin": "20001", "tid": "t1", "content": "lookup",
	}))
	require.Len(t, p.commentCalls, 1)
	assert.Equal(t, "20001", p.commentCalls[0].host)
	assert.Equal(t, "9", data["comment_id"])
	require.GreaterOrEqual(t, p.detailCalls, 1)

	// Image comment uploads each source and passes tab-joined URLs.
	p = &dQzoneProvider{
		commentRes: qzone.Response{Raw: map[string]any{"code": float64(0), "commentid": "77"}},
		uploadURLs: map[string]string{"src1": "https://img/1", "src2": "https://img/2"},
	}
	data = dQzoneOK(t, dQzoneExec(t, p, "comment_qzone", map[string]any{
		"target_uin": "20001", "tid": "t1", "content": "pics", "images": []string{"src1", "src2"},
	}))
	require.Len(t, p.commentCalls, 1)
	assert.Equal(t, "https://img/1\thttps://img/2", p.commentCalls[0].richval)
	assert.Equal(t, "77", data["comment_id"])

	// Reply path carries parent + addressed author and reports both ids.
	p = &dQzoneProvider{replyRes: qzone.Response{Raw: map[string]any{"code": float64(0), "data": map[string]any{"id": float64(5)}}}}
	data = dQzoneOK(t, dQzoneExec(t, p, "comment_qzone", map[string]any{
		"target_uin": "20001", "tid": "t1", "content": "reply body",
		"comment_id": "0", "comment_uin": "20002", "reply_uin": "123456", "reply_name": "Someone",
	}))
	require.Len(t, p.replyCalls, 1)
	call := p.replyCalls[0]
	assert.Equal(t, "20001", call.host)
	assert.Equal(t, "0", call.commentID)
	assert.Equal(t, "20002", call.commentUin)
	assert.Equal(t, "123456", call.replyUin)
	assert.Equal(t, "Someone", call.replyName)
	assert.Equal(t, "5", data["comment_id"])
	assert.Equal(t, "0", data["parent_comment_id"])
	assert.EqualValues(t, 20002, data["parent_comment_uin"])

	// Reply with images must be rejected before touching QQ.
	p = &dQzoneProvider{}
	res := dQzoneExec(t, p, "comment_qzone", map[string]any{
		"target_uin": "20001", "tid": "t1", "content": "reply body",
		"comment_id": "0", "comment_uin": "20002", "images": []string{"src1"},
	})
	assert.Equal(t, int(model.RetBadRequest), res.Retcode)
	assert.Empty(t, p.replyCalls)
	assert.Empty(t, p.commentCalls)
}

func TestDQzoneSendMsgFieldsAndScheduledPublish(t *testing.T) {
	t.Parallel()
	// Immediate publish normalizes tid/time from the CGI body.
	p := &dQzoneProvider{publishTextRes: qzone.Response{Raw: map[string]any{
		"code": float64(0), "tid": "tid-now", "now": float64(1700000000),
	}}}
	data := dQzoneOK(t, dQzoneExec(t, p, "send_qzone_msg", map[string]any{"content": "hello"}))
	assert.Equal(t, 1, p.publishTextCalls)
	assert.Equal(t, "tid-now", data["tid"])
	assert.EqualValues(t, 1700000000, data["time"])

	// publish_time goes through the timed CGI path with the exact timestamp.
	p = &dQzoneProvider{scheduledRes: qzone.Response{Raw: map[string]any{"code": float64(0), "tid": "tid-timed"}}}
	data = dQzoneOK(t, dQzoneExec(t, p, "send_qzone_msg", map[string]any{
		"content": "timed", "publish_time": 1800000000,
	}))
	assert.Equal(t, 1, p.scheduledCall)
	assert.EqualValues(t, 1800000000, p.scheduledAt)
	assert.Equal(t, 0, p.publishTextCalls)
	assert.Equal(t, "tid-timed", data["tid"])
	assert.EqualValues(t, 1800000000, data["time"])

	// delay converts to an absolute unix time relative to the request.
	p = &dQzoneProvider{scheduledRes: qzone.Response{Raw: map[string]any{"code": float64(0), "tid": "tid-delay"}}}
	before := time.Now().Unix()
	data = dQzoneOK(t, dQzoneExec(t, p, "send_qzone_msg", map[string]any{"content": "later", "delay": 120}))
	after := time.Now().Unix()
	assert.Equal(t, 1, p.scheduledCall)
	assert.GreaterOrEqual(t, p.scheduledAt, before+120)
	assert.LessOrEqual(t, p.scheduledAt, after+120)
	assert.EqualValues(t, p.scheduledAt, data["time"])
	assert.Equal(t, "tid-delay", data["tid"])

	// Both scheduling parameters are mutually exclusive.
	p = &dQzoneProvider{}
	res := dQzoneExec(t, p, "send_qzone_msg", map[string]any{
		"content": "bad", "publish_time": 1800000000, "delay": 60,
	})
	assert.Equal(t, int(model.RetBadRequest), res.Retcode)
	assert.Equal(t, 0, p.scheduledCall)
	assert.Equal(t, 0, p.publishTextCalls)
}

func TestDQzoneRightsFields(t *testing.T) {
	t.Parallel()
	p := &dQzoneProvider{rightsRes: qzone.Response{Raw: map[string]any{"code": float64(0), "ugc_right": float64(16)}}}
	data := dQzoneOK(t, dQzoneExec(t, p, "set_qzone_msg_right", map[string]any{
		"tid": "t1", "ugc_right": 16, "target_uins": []string{"111", "222"},
	}))
	require.Len(t, p.rightsCalls, 1)
	assert.Equal(t, "t1", p.rightsCalls[0].tid)
	assert.Equal(t, 16, p.rightsCalls[0].right)
	assert.Equal(t, "t1", data["tid"])
	assert.EqualValues(t, 16, data["ugc_right"])
	assert.Equal(t, []string{"111", "222"}, data["target_uins"])
	assert.Equal(t, true, data["confirmed"])

	// A mismatch between requested and reported right is not confirmed.
	p = &dQzoneProvider{rightsRes: qzone.Response{Raw: map[string]any{"code": float64(0), "ugc_right": float64(64)}}}
	data = dQzoneOK(t, dQzoneExec(t, p, "set_qzone_msg_right", map[string]any{
		"tid": "t1", "ugc_right": 4,
	}))
	assert.EqualValues(t, 64, data["ugc_right"])
	assert.Equal(t, false, data["confirmed"])
	assert.Equal(t, []string{}, data["target_uins"])
}

func TestDQzoneLikeAliases(t *testing.T) {
	t.Parallel()

	// like_qzone defaults target_uin to self and passes unlike=false.
	p := &dQzoneProvider{likeRes: qzone.Response{Raw: map[string]any{"code": float64(0)}}}
	dQzoneOK(t, dQzoneExec(t, p, "like_qzone", map[string]any{"tid": "t1"}))
	require.Len(t, p.likeCalls, 1)
	assert.Equal(t, "10001", p.likeCalls[0].uin)
	assert.Equal(t, "t1", p.likeCalls[0].tid)
	assert.Equal(t, false, p.likeCalls[0].unlike)
	assert.EqualValues(t, 0, p.likeCalls[0].abstime)

	// unlike_qzone passes unlike=true with an explicit target and abstime.
	p = &dQzoneProvider{likeRes: qzone.Response{Raw: map[string]any{"code": float64(0)}}}
	dQzoneOK(t, dQzoneExec(t, p, "unlike_qzone", map[string]any{
		"tid": "t2", "target_uin": "20001", "abstime": 1700000000,
	}))
	require.Len(t, p.likeCalls, 1)
	assert.Equal(t, "20001", p.likeCalls[0].uin)
	assert.Equal(t, true, p.likeCalls[0].unlike)
	assert.EqualValues(t, 1700000000, p.likeCalls[0].abstime)

	// set_qzone_like keeps its own like bool contract (backward compatible).
	p = &dQzoneProvider{likeRes: qzone.Response{Raw: map[string]any{"code": float64(0)}}}
	dQzoneOK(t, dQzoneExec(t, p, "set_qzone_like", map[string]any{
		"target_uin": "20001", "tid": "t3", "like": false,
	}))
	require.Len(t, p.likeCalls, 1)
	assert.Equal(t, true, p.likeCalls[0].unlike) // like=false means unlike
}

func TestDQzoneFeedsFields(t *testing.T) {
	t.Parallel()
	// Friend feeds (feeds3_html_more): flat fields per the SnowLuma contract.
	friendRaw := map[string]any{
		"code": float64(0),
		"data": map[string]any{
			"main": map[string]any{"hasMoreFeeds": true, "externparam": "c1"},
			"data": []any{
				map[string]any{
					"uin": float64(10001), "nickname": "bob", "abstime": float64(1700000000),
					"appid": float64(311), "key": "k1",
					"html": `<div class="f-info">hi</div><i name="feed_data" data-tid="f1"></i>`,
				},
			},
		},
	}
	p := &dQzoneProvider{friendFeedsRes: qzone.Response{Raw: friendRaw}}
	data := dQzoneOK(t, dQzoneExec(t, p, "get_qzone_feeds", map[string]any{"page_num": 1, "count": 10}))
	assert.Equal(t, 1, p.friendFeedsPage)
	assert.Equal(t, 10, p.friendFeedsCount)
	feeds, ok := data["feeds"].([]map[string]any)
	require.True(t, ok && len(feeds) == 1)
	f := feeds[0]
	assert.EqualValues(t, 10001, f["uin"])
	assert.Equal(t, "bob", f["nickname"])
	assert.EqualValues(t, 1700000000, f["time"])
	assert.EqualValues(t, 311, f["appid"])
	assert.Equal(t, "k1", f["key"])
	assert.Equal(t, "f1", f["tid"])
	assert.Equal(t, "hi", f["content"])
	assert.Equal(t, true, data["has_more"])
	assert.Equal(t, "c1", data["next_cursor"])
}

func TestDQzoneHomeAndPublicFeedsKeepCells(t *testing.T) {
	t.Parallel()
	// Home/public feeds (gotrpc): each feed keeps the full cell object verbatim.
	cellRaw := map[string]any{
		"retcode": float64(0),
		"data": map[string]any{
			"feeds": []any{
				map[string]any{"feed": map[string]any{
					"cell_common":    map[string]any{"union_id": map[string]any{"feed_id": "abc"}},
					"cell_user_info": map[string]any{"user": map[string]any{"nick": "alice"}},
				}},
			},
			"has_more":    true,
			"attach_info": "next",
		},
	}
	p := &dQzoneProvider{homeFeedsRes: qzone.Response{Raw: cellRaw}}
	data := dQzoneOK(t, dQzoneExec(t, p, "get_qzone_home_feeds", map[string]any{"target_uin": "20001"}))
	assert.Equal(t, "20001", p.homeFeedsTarget)
	feeds, ok := data["feeds"].([]any)
	require.True(t, ok && len(feeds) == 1)
	cell := feeds[0].(map[string]any)
	assert.NotNil(t, cell["cell_common"])
	assert.NotNil(t, cell["cell_user_info"])
	assert.Equal(t, true, data["has_more"])
	assert.Equal(t, "next", data["next_cursor"])

	p2 := &dQzoneProvider{publicFeedsRes: qzone.Response{Raw: cellRaw}}
	data2 := dQzoneOK(t, dQzoneExec(t, p2, "get_qzone_public_feeds", map[string]any{}))
	assert.Equal(t, 1, p2.publicFeedsCalls)
	feeds2, ok := data2["feeds"].([]any)
	require.True(t, ok && len(feeds2) == 1)
}

func TestDQzoneVisitorsFields(t *testing.T) {
	t.Parallel()
	raw := map[string]any{
		"code": float64(0),
		"data": map[string]any{
			"items": []any{
				map[string]any{"uin": float64(10002), "name": "alice", "time": float64(1700000000)},
			},
			"modvisitcount": []any{map[string]any{"mod": float64(0), "todaycount": float64(1), "totalcount": float64(58)}},
			"calvisitcount": []any{float64(1), float64(2)},
		},
	}
	p := &dQzoneProvider{visitorsRes: qzone.Response{Raw: raw}}
	data := dQzoneOK(t, dQzoneExec(t, p, "get_qzone_visitors", map[string]any{"type": "normal", "pos": 0, "num": 20}))
	assert.Equal(t, false, p.visitorsBlocked)
	assert.EqualValues(t, 58, data["total"])
	assert.EqualValues(t, 1, data["today_count"])
	visitors, ok := data["visitors"].([]map[string]any)
	require.True(t, ok && len(visitors) == 1)
	assert.Equal(t, "10002", visitors[0]["uin"])
	assert.Equal(t, "alice", visitors[0]["nickname"])
}

func TestDQzoneBlockedVisitorsNoYellow(t *testing.T) {
	t.Parallel()

	// Non-vip (qzone_vip=0) must fail, not return an empty success.
	p := &dQzoneProvider{visitorsRes: qzone.Response{Raw: map[string]any{"code": float64(0), "data": map[string]any{"qzone_vip": float64(0), "items": []any{}}}}}
	res := dQzoneExec(t, p, "get_qzone_blocked_visitors", map[string]any{})
	assert.Equal(t, int(model.RetFailed), res.Retcode)
	assert.Empty(t, res.Data)

	// Same guard through the type=blocked path.
	res = dQzoneExec(t, p, "get_qzone_visitors", map[string]any{"type": "blocked"})
	assert.Equal(t, int(model.RetFailed), res.Retcode)
	assert.Empty(t, res.Data)

	// A vip account (qzone_vip>0) sees the blocked list.
	p = &dQzoneProvider{visitorsRes: qzone.Response{Raw: map[string]any{
		"code": float64(0),
		"data": map[string]any{"qzone_vip": float64(1), "items": []any{map[string]any{"uin": float64(10002)}}},
	}}}
	data := dQzoneOK(t, dQzoneExec(t, p, "get_qzone_blocked_visitors", map[string]any{}))
	assert.Equal(t, true, p.visitorsBlocked)
	visitors, ok := data["visitors"].([]map[string]any)
	require.True(t, ok && len(visitors) == 1)
}

func TestDQzoneReplyCommentCompat(t *testing.T) {
	t.Parallel()
	p := &dQzoneProvider{replyRes: qzone.Response{Raw: map[string]any{"code": float64(0), "data": map[string]any{"id": float64(5)}}}}
	// SnowLuma-style flat params: target_uin + reply_uin/reply_name.
	data := dQzoneOK(t, dQzoneExec(t, p, "reply_qzone_comment", map[string]any{
		"target_uin": "20001", "tid": "t1", "content": "reply",
		"comment_id": "0", "comment_uin": "20002", "reply_uin": "123", "reply_name": "Someone",
	}))
	require.Len(t, p.replyCalls, 1)
	call := p.replyCalls[0]
	assert.Equal(t, "20001", call.host)
	assert.Equal(t, "0", call.commentID)
	assert.Equal(t, "20002", call.commentUin)
	assert.Equal(t, "123", call.replyUin)
	assert.Equal(t, "Someone", call.replyName)
	assert.Equal(t, "5", data["comment_id"])
	assert.Equal(t, "0", data["parent_comment_id"])
	assert.EqualValues(t, 20002, data["parent_comment_uin"])

	// Legacy reply_to object still resolves into reply_uin/reply_name.
	p = &dQzoneProvider{replyRes: qzone.Response{Raw: map[string]any{"code": float64(0), "data": map[string]any{"id": float64(6)}}}}
	data = dQzoneOK(t, dQzoneExec(t, p, "reply_qzone_comment", map[string]any{
		"host_uin": "20001", "tid": "t1", "content": "r2",
		"comment_id": "1", "comment_uin": "20002",
		"reply_to": map[string]any{"uin": "9", "name": "Legacy"},
	}))
	require.Len(t, p.replyCalls, 1)
	assert.Equal(t, "9", p.replyCalls[0].replyUin)
	assert.Equal(t, "Legacy", p.replyCalls[0].replyName)
	assert.Equal(t, "6", data["comment_id"])
}
