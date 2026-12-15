package api

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"obrt/internal/model"
	"obrt/internal/onebot"
)

// groupNoticeHost is a Host stub with the group-notice capability.
type groupNoticeHost struct {
	countingHost
	notices    []map[string]any
	noticeID   string
	gotGroupID int64
	gotCount   int32
	gotSend    *model.GroupNoticeOptions
}

func (h *groupNoticeHost) GroupNotice(_ context.Context, groupID int64, count int32) ([]map[string]any, error) {
	h.gotGroupID = groupID
	h.gotCount = count
	return h.notices, nil
}

func (h *groupNoticeHost) SendGroupNotice(_ context.Context, groupID int64, opt model.GroupNoticeOptions) (string, error) {
	h.gotGroupID = groupID
	cp := opt
	h.gotSend = &cp
	return h.noticeID, nil
}

func execTestAction(t *testing.T, e *onebot.Engine, action string, params map[string]any) model.ActionResult {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"action": action, "params": params})
	require.NoError(t, err)
	return e.ExecuteJSON(context.Background(), raw)
}

func TestGetGroupNoticeFieldsAndCount(t *testing.T) {
	t.Parallel()
	host := &groupNoticeHost{notices: []map[string]any{{
		"notice_id":    "fid-1",
		"sender_id":    int64(10001),
		"publish_time": int64(1700000000),
		"message": map[string]any{
			"text": "hello",
			"image": []map[string]any{{
				"id": "pic-1", "url": "https://gdynamic.qpic.cn/gdynamic/pic-1/0",
				"width": "640", "height": "480",
			}},
			"images": []map[string]any{{
				"id": "pic-1", "url": "https://gdynamic.qpic.cn/gdynamic/pic-1/0",
				"width": "640", "height": "480",
			}},
		},
		"settings":            map[string]any{"isShowEditCard": float64(1)},
		"read_num":            12,
		"type":                7,
		"pinned":              1,
		"send_to_new_members": false,
	}}}
	e := newEngine(t, host)
	res := execTestAction(t, e, "_get_group_notice", map[string]any{"group_id": 30001, "count": 50})
	require.Equal(t, model.RetOK, res.Retcode, "wording=%s", res.Wording)
	assert.Equal(t, int64(30001), host.gotGroupID)
	assert.Equal(t, int32(50), host.gotCount)

	list, ok := res.Data.([]map[string]any)
	require.True(t, ok, "data must be an array of objects, got %T", res.Data)
	require.Len(t, list, 1)
	row := list[0]
	for _, key := range []string{
		"notice_id", "sender_id", "publish_time", "message", "settings",
		"read_num", "type", "pinned", "send_to_new_members",
	} {
		_, exists := row[key]
		assert.True(t, exists, "notice row must contain %s", key)
	}
	msg, ok := row["message"].(map[string]any)
	require.True(t, ok)
	for _, key := range []string{"text", "image", "images"} {
		_, exists := msg[key]
		assert.True(t, exists, "message must contain %s", key)
	}
	images, ok := msg["images"].([]map[string]any)
	require.True(t, ok)
	require.NotEmpty(t, images)
	_, hasURL := images[0]["url"]
	assert.True(t, hasURL, "images[].url must be present")
}

func TestGetGroupNoticeDefaultCount(t *testing.T) {
	t.Parallel()
	host := &groupNoticeHost{}
	e := newEngine(t, host)
	res := execTestAction(t, e, "_get_group_notice", map[string]any{"group_id": 30001})
	require.Equal(t, model.RetOK, res.Retcode, "wording=%s", res.Wording)
	assert.Equal(t, int32(20), host.gotCount)
}

func TestSendGroupNoticeAllParamsAndNoticeID(t *testing.T) {
	t.Parallel()
	host := &groupNoticeHost{noticeID: "fid-new"}
	e := newEngine(t, host)
	res := execTestAction(t, e, "_send_group_notice", map[string]any{
		"group_id":            30001,
		"content":             "hello",
		"image":               "/tmp/p.png",
		"pinned":              1,
		"type":                20,
		"send_to_new_members": true,
		"is_show_edit_card":   0,
		"tip_window_type":     0,
		"confirm_required":    1,
	})
	require.Equal(t, model.RetOK, res.Retcode, "wording=%s", res.Wording)
	data, ok := res.Data.(map[string]any)
	require.True(t, ok, "data must be an object, got %T", res.Data)
	_, hasNoticeID := data["notice_id"]
	assert.True(t, hasNoticeID, "response must contain notice_id")
	assert.Equal(t, "fid-new", data["notice_id"])

	require.NotNil(t, host.gotSend)
	assert.Equal(t, "hello", host.gotSend.Content)
	assert.Equal(t, "/tmp/p.png", host.gotSend.Image)
	require.NotNil(t, host.gotSend.Pinned)
	assert.Equal(t, 1, *host.gotSend.Pinned)
	require.NotNil(t, host.gotSend.Type)
	assert.Equal(t, 20, *host.gotSend.Type)
	require.NotNil(t, host.gotSend.SendToNewMembers)
	assert.True(t, *host.gotSend.SendToNewMembers)
	require.NotNil(t, host.gotSend.IsShowEditCard)
	assert.Equal(t, 0, *host.gotSend.IsShowEditCard)
	require.NotNil(t, host.gotSend.TipWindowType)
	assert.Equal(t, 0, *host.gotSend.TipWindowType)
	require.NotNil(t, host.gotSend.ConfirmRequired)
	assert.Equal(t, 1, *host.gotSend.ConfirmRequired)
}

func TestSendGroupNoticeOptionalParamsOmitted(t *testing.T) {
	t.Parallel()
	host := &groupNoticeHost{}
	e := newEngine(t, host)
	res := execTestAction(t, e, "_send_group_notice", map[string]any{"group_id": 30001, "content": "hi"})
	require.Equal(t, model.RetOK, res.Retcode, "wording=%s", res.Wording)
	require.NotNil(t, host.gotSend)
	assert.Nil(t, host.gotSend.Pinned)
	assert.Nil(t, host.gotSend.Type)
	assert.Nil(t, host.gotSend.SendToNewMembers)
	assert.Nil(t, host.gotSend.IsShowEditCard)
	assert.Nil(t, host.gotSend.TipWindowType)
	assert.Nil(t, host.gotSend.ConfirmRequired)
}

func TestSendGroupNoticeParamValidation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		params map[string]any
	}{
		{"bad-type", map[string]any{"group_id": 30001, "content": "hi", "type": 2}},
		{"type-conflict", map[string]any{"group_id": 30001, "content": "hi", "type": 1, "send_to_new_members": true}},
		{"bad-pinned", map[string]any{"group_id": 30001, "content": "hi", "pinned": 2}},
		{"bad-confirm", map[string]any{"group_id": 30001, "content": "hi", "confirm_required": "x"}},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			host := &groupNoticeHost{}
			e := newEngine(t, host)
			res := execTestAction(t, e, "_send_group_notice", tc.params)
			assert.Equal(t, model.RetBadRequest, res.Retcode)
			assert.Nil(t, host.gotSend, "invalid params must not reach the host")
		})
	}
}
