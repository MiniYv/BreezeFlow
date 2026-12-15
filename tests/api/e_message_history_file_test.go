package api

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"obrt/internal/model"
	"obrt/internal/onebot"
	"obrt/internal/onebot/actions"
)

// eMsgHost records the optional host capabilities agent E's actions use.
type eMsgHost struct {
	countingHost
	history       []model.Event
	historyCalls  []eHistoryCall
	groupBusCalls []eGroupBusCall
	privateCalls  []ePrivateFileCall
	busURL        string
	privateURL    string
	historyAt     []model.Event
	privateAt     []model.Event
	media         map[string]string
}

type eHistoryCall struct {
	groupID, userID int64
	count           int
	anchorSeq       int64
	reverse         bool
	private         bool
}

type eGroupBusCall struct {
	groupID int64
	fileID  string
	busID   int32
}

type ePrivateFileCall struct {
	userID           int64
	fileID, fileHash string
}

func (h *eMsgHost) MediaURL(ref string) (string, bool) {
	u, ok := h.media[ref]
	return u, ok
}

func (h *eMsgHost) GroupFileURL(_ context.Context, _ int64, fileID string) (string, error) {
	return "http://example.invalid/auto/" + fileID, nil
}

func (h *eMsgHost) GroupFileURLBus(_ context.Context, groupID int64, fileID string, busID int32) (string, error) {
	h.groupBusCalls = append(h.groupBusCalls, eGroupBusCall{groupID: groupID, fileID: fileID, busID: busID})
	return h.busURL, nil
}

func (h *eMsgHost) PrivateFileURL(_ context.Context, userID int64, fileID, fileHash string) (string, error) {
	h.privateCalls = append(h.privateCalls, ePrivateFileCall{userID: userID, fileID: fileID, fileHash: fileHash})
	return h.privateURL, nil
}

func (h *eMsgHost) History(_ context.Context, groupID int64, count int) ([]model.Event, error) {
	h.historyCalls = append(h.historyCalls, eHistoryCall{groupID: groupID, count: count})
	out := h.history
	if len(out) > count {
		out = out[:count]
	}
	return out, nil
}

func (h *eMsgHost) HistoryPrivate(_ context.Context, userID int64, count int) ([]model.Event, error) {
	h.historyCalls = append(h.historyCalls, eHistoryCall{userID: userID, count: count, private: true})
	out := h.history
	if len(out) > count {
		out = out[:count]
	}
	return out, nil
}

func (h *eMsgHost) HistoryAt(_ context.Context, groupID int64, count int, anchorSeq int64, reverse bool) ([]model.Event, error) {
	h.historyCalls = append(h.historyCalls, eHistoryCall{groupID: groupID, count: count, anchorSeq: anchorSeq, reverse: reverse})
	return h.historyAt, nil
}

func (h *eMsgHost) HistoryPrivateAt(_ context.Context, userID int64, count int, anchorSeq int64, reverse bool) ([]model.Event, error) {
	h.historyCalls = append(h.historyCalls, eHistoryCall{userID: userID, count: count, anchorSeq: anchorSeq, reverse: reverse, private: true})
	return h.privateAt, nil
}

// eNoPagerHost has only the plain History capability; the engine must filter.
type eNoPagerHost struct {
	countingHost
	events []model.Event
}

func (h *eNoPagerHost) History(_ context.Context, _ int64, count int) ([]model.Event, error) {
	out := h.events
	if len(out) > count {
		out = out[:count]
	}
	return out, nil
}

func (h *eNoPagerHost) HistoryPrivate(_ context.Context, _ int64, count int) ([]model.Event, error) {
	return h.History(context.Background(), 0, count)
}

func eExec(t *testing.T, e *onebot.Engine, action string, params map[string]any) model.ActionResult {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"action": action, "params": params})
	require.NoError(t, err)
	return e.ExecuteJSON(context.Background(), raw)
}

func eDocParamNames(t *testing.T, action string) []string {
	t.Helper()
	r := actions.Build(nil)
	entry, ok := r.Resolve(action)
	require.True(t, ok, "action %s must be registered", action)
	names := make([]string, 0, len(entry.Doc.Params))
	for _, p := range entry.Doc.Params {
		names = append(names, p.Name)
	}
	return names
}

func eGroupEvent(groupID int64, seq int64, text string) model.Event {
	return model.Event{
		Kind:    model.KindGroupMessage,
		Time:    time.Unix(1700000000+seq, 0),
		GroupID: groupID,
		PeerID:  groupID,
		UserID:  20002,
		Nick:    "sender",
		Seq:     seq,
		Text:    text,
	}
}

func ePrivateEvent(userID int64, seq int64, text string) model.Event {
	return model.Event{
		Kind:   model.KindFriendMessage,
		Time:   time.Unix(1700000000+seq, 0),
		PeerID: userID,
		UserID: userID,
		Nick:   "friend",
		Seq:    seq,
		Text:   text,
	}
}

func TestEParamCompleteness(t *testing.T) {
	t.Parallel()
	assert.ElementsMatch(t, []string{"group_id", "file_id", "busid"},
		eDocParamNames(t, "get_group_file_url"))
	assert.ElementsMatch(t, []string{"file_id", "user_id", "file_hash"},
		eDocParamNames(t, "get_private_file_url"))
	wantHistory := []string{"group_id", "count", "message_id", "message_seq", "reverse_order"}
	assert.ElementsMatch(t, wantHistory, eDocParamNames(t, "get_group_msg_history"))
	wantPrivate := []string{"user_id", "count", "message_id", "message_seq", "reverse_order"}
	assert.ElementsMatch(t, wantPrivate, eDocParamNames(t, "get_private_msg_history"))
	assert.ElementsMatch(t, wantPrivate, eDocParamNames(t, "get_friend_msg_history"))
}

func TestEGroupFileURLBusidForwarded(t *testing.T) {
	t.Parallel()
	host := &eMsgHost{busURL: "http://example.invalid/bus/104"}
	e := newEngine(t, host)
	res := eExec(t, e, "get_group_file_url", map[string]any{
		"group_id": 30001, "file_id": "f-1", "busid": 104,
	})
	require.Equal(t, "ok", res.Status, res.Wording)
	require.Len(t, host.groupBusCalls, 1)
	assert.Equal(t, int32(104), host.groupBusCalls[0].busID)
	assert.Equal(t, "f-1", host.groupBusCalls[0].fileID)
	data := res.Data.(map[string]any)
	assert.Equal(t, "http://example.invalid/bus/104", data["url"])
}

func TestEGroupFileURLWithoutBusidKeepsAuto(t *testing.T) {
	t.Parallel()
	host := &eMsgHost{busURL: "http://example.invalid/unused"}
	e := newEngine(t, host)
	res := eExec(t, e, "get_group_file_url", map[string]any{"group_id": 30001, "file_id": "f-2"})
	require.Equal(t, "ok", res.Status, res.Wording)
	assert.Empty(t, host.groupBusCalls, "no busid must use the automatic lookup")
	data := res.Data.(map[string]any)
	assert.Equal(t, "http://example.invalid/auto/f-2", data["url"])
}

func TestEGroupFileURLInvalidBusidRejected(t *testing.T) {
	t.Parallel()
	host := &eMsgHost{}
	e := newEngine(t, host)
	res := eExec(t, e, "get_group_file_url", map[string]any{"group_id": 30001, "file_id": "f-3", "busid": -1})
	assert.Equal(t, int(model.RetBadRequest), res.Retcode)
}

func TestEPrivateFileURLNativeParams(t *testing.T) {
	t.Parallel()
	host := &eMsgHost{privateURL: "http://example.invalid/private/f-1"}
	e := newEngine(t, host)
	res := eExec(t, e, "get_private_file_url", map[string]any{
		"file_id": "f-1", "user_id": 20002, "file_hash": "abc123",
	})
	require.Equal(t, "ok", res.Status, res.Wording)
	require.Len(t, host.privateCalls, 1)
	assert.Equal(t, int64(20002), host.privateCalls[0].userID)
	assert.Equal(t, "f-1", host.privateCalls[0].fileID)
	assert.Equal(t, "abc123", host.privateCalls[0].fileHash)
	data := res.Data.(map[string]any)
	assert.Equal(t, "http://example.invalid/private/f-1", data["url"])
}

func TestEPrivateFileURLHashCacheHitSkipsNative(t *testing.T) {
	t.Parallel()
	host := &eMsgHost{
		privateURL: "http://example.invalid/native",
		media:      map[string]string{"abc123": "http://example.invalid/cached"},
	}
	e := newEngine(t, host)
	res := eExec(t, e, "get_private_file_url", map[string]any{
		"file_id": "f-9", "user_id": 20002, "file_hash": "abc123",
	})
	require.Equal(t, "ok", res.Status, res.Wording)
	assert.Empty(t, host.privateCalls, "a cached hash must answer without a native call")
	data := res.Data.(map[string]any)
	assert.Equal(t, "http://example.invalid/cached", data["url"])
}

func TestEGroupHistoryUnanchoredPreservesCount(t *testing.T) {
	t.Parallel()
	host := &eMsgHost{history: []model.Event{
		eGroupEvent(30001, 10, "newest"), eGroupEvent(30001, 9, "older"),
	}}
	e := newEngine(t, host)
	res := eExec(t, e, "get_group_msg_history", map[string]any{"group_id": 30001, "count": 2})
	require.Equal(t, "ok", res.Status, res.Wording)
	require.Len(t, host.historyCalls, 1)
	assert.Equal(t, 2, host.historyCalls[0].count)
	assert.Zero(t, host.historyCalls[0].anchorSeq)
	data := res.Data.(map[string]any)
	msgs := data["messages"].([]map[string]any)
	require.Len(t, msgs, 2)
	assert.EqualValues(t, 10, msgs[0]["message_seq"], "existing newest-first order is preserved")
	assert.EqualValues(t, 9, msgs[1]["message_seq"])
}

func TestEGroupHistoryMessageIDAnchorPaging(t *testing.T) {
	t.Parallel()
	host := &eMsgHost{history: []model.Event{
		eGroupEvent(30001, 10, "anchor-msg"), eGroupEvent(30001, 9, "older"),
	}}
	e := newEngine(t, host)
	first := eExec(t, e, "get_group_msg_history", map[string]any{"group_id": 30001, "count": 2})
	require.Equal(t, "ok", first.Status, first.Wording)
	firstMsgs := first.Data.(map[string]any)["messages"].([]map[string]any)
	require.NotEmpty(t, firstMsgs)
	anchorID := firstMsgs[0]["message_id"]

	host.historyCalls = nil
	host.historyAt = []model.Event{eGroupEvent(30001, 9, "older"), eGroupEvent(30001, 10, "anchor-msg")}
	res := eExec(t, e, "get_group_msg_history", map[string]any{
		"group_id": 30001, "count": 2, "message_id": anchorID, "reverse_order": true,
	})
	require.Equal(t, "ok", res.Status, res.Wording)
	require.Len(t, host.historyCalls, 1)
	call := host.historyCalls[0]
	assert.Equal(t, int64(10), call.anchorSeq)
	assert.True(t, call.reverse)
	msgs := res.Data.(map[string]any)["messages"].([]map[string]any)
	require.Len(t, msgs, 2)
	assert.EqualValues(t, 9, msgs[0]["message_seq"])
	assert.EqualValues(t, 10, msgs[1]["message_seq"])
}

func TestEGroupHistoryReverseFalseUsesNewer(t *testing.T) {
	t.Parallel()
	host := &eMsgHost{historyAt: []model.Event{
		eGroupEvent(30001, 10, "anchor"), eGroupEvent(30001, 11, "newer"),
	}}
	e := newEngine(t, host)
	res := eExec(t, e, "get_group_msg_history", map[string]any{
		"group_id": 30001, "count": 2, "message_seq": 10, "reverse_order": false,
	})
	require.Equal(t, "ok", res.Status, res.Wording)
	require.Len(t, host.historyCalls, 1)
	assert.Equal(t, int64(10), host.historyCalls[0].anchorSeq)
	assert.False(t, host.historyCalls[0].reverse)
	msgs := res.Data.(map[string]any)["messages"].([]map[string]any)
	require.Len(t, msgs, 2)
	assert.EqualValues(t, 10, msgs[0]["message_seq"])
	assert.EqualValues(t, 11, msgs[1]["message_seq"])
}

func TestEPrivateHistoryAnchorAndAlias(t *testing.T) {
	t.Parallel()
	host := &eMsgHost{privateAt: []model.Event{
		ePrivateEvent(20002, 20, "older"), ePrivateEvent(20002, 21, "anchor"),
	}}
	e := newEngine(t, host)
	res := eExec(t, e, "get_friend_msg_history", map[string]any{
		"user_id": 20002, "count": 2, "message_seq": 21, "reverse_order": true,
	})
	require.Equal(t, "ok", res.Status, res.Wording)
	require.Len(t, host.historyCalls, 1)
	call := host.historyCalls[0]
	assert.True(t, call.private)
	assert.Equal(t, int64(20002), call.userID)
	assert.Equal(t, int64(21), call.anchorSeq)
	assert.True(t, call.reverse)
	msgs := res.Data.(map[string]any)["messages"].([]map[string]any)
	require.Len(t, msgs, 2)
	assert.EqualValues(t, 20, msgs[0]["message_seq"])
	assert.EqualValues(t, 21, msgs[1]["message_seq"])
}

func TestEPrivateHistoryMessageIDAnchorPaging(t *testing.T) {
	t.Parallel()
	host := &eMsgHost{history: []model.Event{
		ePrivateEvent(20002, 30, "anchor"), ePrivateEvent(20002, 29, "older"),
	}}
	e := newEngine(t, host)
	first := eExec(t, e, "get_private_msg_history", map[string]any{"user_id": 20002, "count": 2})
	require.Equal(t, "ok", first.Status, first.Wording)
	firstMsgs := first.Data.(map[string]any)["messages"].([]map[string]any)
	require.NotEmpty(t, firstMsgs)
	anchorID := firstMsgs[0]["message_id"]

	host.historyCalls = nil
	host.privateAt = []model.Event{ePrivateEvent(20002, 29, "older"), ePrivateEvent(20002, 30, "anchor")}
	res := eExec(t, e, "get_private_msg_history", map[string]any{
		"user_id": 20002, "count": 2, "message_id": anchorID,
	})
	require.Equal(t, "ok", res.Status, res.Wording)
	require.Len(t, host.historyCalls, 1)
	assert.True(t, host.historyCalls[0].private)
	assert.Equal(t, int64(30), host.historyCalls[0].anchorSeq)
	assert.True(t, host.historyCalls[0].reverse)
}

func TestEGroupHistoryAnchorFallsBackToLocalFilter(t *testing.T) {
	t.Parallel()
	host := &eNoPagerHost{events: []model.Event{
		eGroupEvent(30001, 12, "newest"),
		eGroupEvent(30001, 11, "keep"),
		eGroupEvent(30001, 10, "anchor"),
		eGroupEvent(30001, 9, "old"),
	}}
	e := newEngine(t, host)
	res := eExec(t, e, "get_group_msg_history", map[string]any{
		"group_id": 30001, "count": 2, "message_seq": 10, "reverse_order": true,
	})
	require.Equal(t, "ok", res.Status, res.Wording)
	msgs := res.Data.(map[string]any)["messages"].([]map[string]any)
	require.Len(t, msgs, 2)
	assert.EqualValues(t, 9, msgs[0]["message_seq"])
	assert.EqualValues(t, 10, msgs[1]["message_seq"], "anchor and older, ascending")
}

func TestEHistoryBadMessageIDRejected(t *testing.T) {
	t.Parallel()
	host := &eMsgHost{}
	e := newEngine(t, host)
	res := eExec(t, e, "get_group_msg_history", map[string]any{
		"group_id": 30001, "message_id": int64(1) << 40,
	})
	assert.Equal(t, int(model.RetBadRequest), res.Retcode)
}

func TestEHistoryUnknownAnchorReturnsEmpty(t *testing.T) {
	t.Parallel()
	host := &eMsgHost{}
	e := newEngine(t, host)
	res := eExec(t, e, "get_group_msg_history", map[string]any{
		"group_id": 30001, "message_id": -12345,
	})
	require.Equal(t, "ok", res.Status, res.Wording)
	msgs := res.Data.(map[string]any)["messages"].([]map[string]any)
	assert.Empty(t, msgs)
	assert.Empty(t, host.historyCalls)
}
