//go:build media

package media

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"obrt/internal/model"
)

// historyDeps serves canned history rows so the query actions run without a
// live client. Rows use the projected message-object shape.
type historyDeps struct {
	stubDeps
	rows map[int32]model.MessageRecord
	list []map[string]any
}

func (h *historyDeps) History(context.Context, int64, int) ([]map[string]any, error) {
	return h.list, nil
}

func (h *historyDeps) PrivateHistory(context.Context, int64, int) ([]map[string]any, error) {
	return h.list, nil
}

func (h *historyDeps) Lookup(id int32) (model.MessageRecord, bool) {
	rec, ok := h.rows[id]
	return rec, ok
}

func row(id int, text string) map[string]any {
	return map[string]any{
		"message_id": id,
		"message": []any{
			map[string]any{"type": "text", "data": map[string]any{"text": text}},
		},
	}
}

func TestGroupHistoryArrayFormat(t *testing.T) {
	t.Parallel()
	deps := &historyDeps{list: []map[string]any{row(7001, "hello")}}
	res := exec(t, deps, "get_group_msg_history", map[string]any{"group_id": 10003, "count": 5})
	require.Equal(t, "ok", res.Status, "wording=%s", res.Wording)
	data, ok := res.Data.(map[string]any)
	require.True(t, ok)
	msgs, ok := data["messages"].([]map[string]any)
	require.True(t, ok, "messages must be an array: %T", data["messages"])
	require.Len(t, msgs, 1)
	assert.Equal(t, float64(7001), msgs[0]["message_id"])
}

func TestGroupHistoryCQFormat(t *testing.T) {
	t.Parallel()
	deps := &historyDeps{list: []map[string]any{row(7002, "cq")}}
	res := exec(t, deps, "get_group_msg_history", map[string]any{"group_id": 10003})
	require.Equal(t, "ok", res.Status)
	data, ok := payloadOf(res)
	require.True(t, ok)
	msgArr, ok := data["messages"].([]map[string]any)
	require.True(t, ok)
	require.Len(t, msgArr, 1)
	assert.NotNil(t, msgArr[0]["message"], "each row must carry a message field in both formats")
}

func TestPrivateHistoryArrayFormat(t *testing.T) {
	t.Parallel()
	deps := &historyDeps{list: []map[string]any{row(7003, "pm")}}
	res := exec(t, deps, "get_private_msg_history", map[string]any{"user_id": 10002, "count": 3})
	require.Equal(t, "ok", res.Status, "wording=%s", res.Wording)
	data, ok := payloadOf(res)
	require.True(t, ok)
	msgs, ok := data["messages"].([]map[string]any)
	require.True(t, ok)
	require.Len(t, msgs, 1)
	assert.Equal(t, float64(7003), msgs[0]["message_id"])
}

func TestPrivateHistoryAlias(t *testing.T) {
	t.Parallel()
	deps := &historyDeps{list: []map[string]any{row(7004, "alias")}}
	res := exec(t, deps, "get_friend_msg_history", map[string]any{"user_id": 10002})
	assert.Equal(t, "ok", res.Status, "alias must resolve")
}

func TestGroupHistoryMissingGroupID(t *testing.T) {
	t.Parallel()
	deps := &historyDeps{}
	res := exec(t, deps, "get_group_msg_history", map[string]any{})
	assert.Equal(t, "failed", res.Status)
	assert.Equal(t, model.RetBadRequest, res.Retcode)
}

func TestPrivateHistoryMissingUserID(t *testing.T) {
	t.Parallel()
	deps := &historyDeps{}
	res := exec(t, deps, "get_private_msg_history", map[string]any{})
	assert.Equal(t, "failed", res.Status)
	assert.Equal(t, model.RetBadRequest, res.Retcode)
}

func TestGetMsgFromStoredRecord(t *testing.T) {
	t.Parallel()
	payload, err := json.Marshal(row(7005, "stored"))
	require.NoError(t, err)
	deps := &historyDeps{rows: map[int32]model.MessageRecord{
		7005: {MessageID: 7005, Payload: payload},
	}}
	res := exec(t, deps, "get_msg", map[string]any{"message_id": 7005})
	require.Equal(t, "ok", res.Status, "wording=%s", res.Wording)
	data, ok := payloadOf(res)
	require.True(t, ok)
	assert.EqualValues(t, 7005, data["message_id"])
}

func TestGetMsgUnknownIDIsSoft(t *testing.T) {
	t.Parallel()
	deps := &historyDeps{}
	res := exec(t, deps, "get_msg", map[string]any{"message_id": 999999})
	assert.Equal(t, "ok", res.Status, "an unseen id must not fail the consumer")
	data, ok := payloadOf(res)
	require.True(t, ok)
	assert.EqualValues(t, 999999, data["message_id"])
}

func TestGetMsgMissingID(t *testing.T) {
	t.Parallel()
	deps := &historyDeps{}
	res := exec(t, deps, "get_msg", map[string]any{})
	assert.Equal(t, "failed", res.Status)
	assert.Equal(t, model.RetBadRequest, res.Retcode)
}