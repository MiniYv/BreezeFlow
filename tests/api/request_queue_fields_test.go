package api

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"obrt/internal/model"
)

// requestQueueTestHost is a Host stub with the request-queue capability.
type requestQueueTestHost struct {
	countingHost
	system     map[string]any
	doubts     []map[string]any
	gotStatus  string
	gotCount   int32
	gotGroupID int64
	gotPending bool
}

func (h *requestQueueTestHost) GroupSystemMsg(_ context.Context, status string, count int32, groupID int64, onlyPending bool) (map[string]any, error) {
	h.gotStatus = status
	h.gotCount = count
	h.gotGroupID = groupID
	h.gotPending = onlyPending
	return h.system, nil
}

func (h *requestQueueTestHost) DoubtFriendsAddRequest(_ context.Context, count int32) ([]map[string]any, error) {
	h.gotCount = count
	return h.doubts, nil
}

func (h *requestQueueTestHost) SetDoubtFriendsAddRequest(_ context.Context, _ string, _ bool, _ string) error {
	return nil
}

func TestGroupSystemMsgParamsAndShape(t *testing.T) {
	t.Parallel()
	host := &requestQueueTestHost{system: map[string]any{
		"invited_requests": []map[string]any{{
			"request_id": 1, "invitor_uin": int64(10001), "invitor_nick": "inv",
			"group_id": int64(30001), "group_name": "g", "checked": false, "actor": int64(0),
		}},
		"join_requests": []map[string]any{{
			"request_id": 2, "requester_uin": int64(10002), "requester_nick": "req",
			"message": "hi", "group_id": int64(30001), "group_name": "g",
			"checked": true, "actor": int64(10001),
		}},
	}}
	e := newEngine(t, host)
	res := execTestAction(t, e, "get_group_system_msg", map[string]any{
		"group_id": 30001, "only_pending": true, "count": 30,
	})
	require.Equal(t, model.RetOK, res.Retcode, "wording=%s", res.Wording)
	assert.Equal(t, int64(30001), host.gotGroupID)
	assert.True(t, host.gotPending)
	assert.Equal(t, "pending", host.gotStatus, "only_pending must force the pending filter")
	assert.Equal(t, int32(30), host.gotCount)

	data, ok := res.Data.(map[string]any)
	require.True(t, ok, "data must be an object, got %T", res.Data)
	invited, ok := data["invited_requests"].([]map[string]any)
	require.True(t, ok)
	joins, ok := data["join_requests"].([]map[string]any)
	require.True(t, ok)
	require.Len(t, invited, 1)
	require.Len(t, joins, 1)
	for _, key := range []string{"request_id", "invitor_uin", "invitor_nick", "group_id", "group_name", "checked", "actor"} {
		_, exists := invited[0][key]
		assert.True(t, exists, "invited entry must contain %s", key)
	}
	for _, key := range []string{"request_id", "requester_uin", "requester_nick", "message", "group_id", "group_name", "checked", "actor"} {
		_, exists := joins[0][key]
		assert.True(t, exists, "join entry must contain %s", key)
	}
}

func TestGroupSystemMsgCompatParams(t *testing.T) {
	t.Parallel()
	host := &requestQueueTestHost{system: map[string]any{
		"invited_requests": []map[string]any{},
		"join_requests":    []map[string]any{},
	}}
	e := newEngine(t, host)
	res := execTestAction(t, e, "get_group_system_msg", map[string]any{"status": "handled", "count": 15})
	require.Equal(t, model.RetOK, res.Retcode, "wording=%s", res.Wording)
	assert.Equal(t, "handled", host.gotStatus)
	assert.Equal(t, int32(15), host.gotCount)
	assert.Equal(t, int64(0), host.gotGroupID)
	assert.False(t, host.gotPending)
}

func TestDoubtFriendsAddRequestFields(t *testing.T) {
	t.Parallel()
	host := &requestQueueTestHost{doubts: []map[string]any{{
		"flag": "u_a", "uid": "u_a", "user_id": int64(10001), "nick": "bob",
		"age": 20, "sex": 1, "msg": "hi", "source": "g", "reason": "r",
		"group_code": "123", "time": "1700000000", "reqTime": int64(1700000000), "type": "doubt",
	}}}
	e := newEngine(t, host)
	res := execTestAction(t, e, "get_doubt_friends_add_request", map[string]any{"count": 10})
	require.Equal(t, model.RetOK, res.Retcode, "wording=%s", res.Wording)
	assert.Equal(t, int32(10), host.gotCount)
	list, ok := res.Data.([]map[string]any)
	require.True(t, ok, "data must be an array of objects, got %T", res.Data)
	require.Len(t, list, 1)
	for _, key := range []string{"uid", "user_id", "reqTime"} {
		_, exists := list[0][key]
		assert.True(t, exists, "request entry must contain %s", key)
	}
}
