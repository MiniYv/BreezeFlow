package api

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"obrt/internal/model"
	"obrt/internal/onebot/actions"
)

// cfHost embeds a nil Deps and overrides only the custom-face capability and
// the two calls send_custom_face uses.
type cfHost struct {
	actions.Deps
	faces       []model.CustomFace
	addID       string
	addSource   string
	addName     string
	deleted     []string
	modifyID    string
	modifyDesc  string
	moveID      string
	sent        []model.SendRequest
	lookupSeq   int64
	lookupFound bool
}

func (h *cfHost) FetchCustomFaces(context.Context, int) ([]model.CustomFace, error) {
	return h.faces, nil
}

func (h *cfHost) AddCustomFace(_ context.Context, source, name string) (string, error) {
	h.addSource, h.addName = source, name
	return h.addID, nil
}

func (h *cfHost) DeleteCustomFace(_ context.Context, faceID string) error {
	h.deleted = append(h.deleted, faceID)
	return nil
}

func (h *cfHost) ModifyCustomFace(_ context.Context, faceID, desc string) error {
	h.modifyID, h.modifyDesc = faceID, desc
	return nil
}

func (h *cfHost) MoveCustomFaceToFront(_ context.Context, faceID string) error {
	h.moveID = faceID
	return nil
}

func (h *cfHost) Send(_ context.Context, req model.SendRequest) (model.SendResult, error) {
	h.sent = append(h.sent, req)
	return model.SendResult{MessageID: 9001}, nil
}

func (h *cfHost) Lookup(id int32) (model.MessageRecord, bool) {
	if !h.lookupFound {
		return model.MessageRecord{}, false
	}
	return model.MessageRecord{MessageID: id, Seq: h.lookupSeq}, true
}

func cfExec(t *testing.T, h *cfHost, action string, params map[string]any) model.ActionResult {
	t.Helper()
	raw := map[string]json.RawMessage{}
	for k, v := range params {
		b, err := json.Marshal(v)
		require.NoError(t, err)
		raw[k] = b
	}
	reg := actions.Build(h)
	entry, ok := reg.Resolve(action)
	require.True(t, ok, "action %s must be registered", action)
	return reg.Execute(context.Background(), entry, raw)
}

func cfFixture() *cfHost {
	return &cfHost{
		faces: []model.CustomFace{
			{
				FaceID: "10001_0_0_0_AAAABBBBCCCCDDDDEEEEFFFF00001111_0_0",
				MD5:    "AAAABBBBCCCCDDDDEEEEFFFF00001111",
				URL:    "https://p.qpic.cn/qq_expression/10001/AAAABBBBCCCCDDDDEEEEFFFF00001111/0",
				Desc:   "first",
			},
			{
				FaceID: "10001_0_0_0_11112222333344445555666677778888_0_0",
				MD5:    "11112222333344445555666677778888",
				URL:    "https://p.qpic.cn/qq_expression/10001/11112222333344445555666677778888/0",
				Desc:   "",
			},
		},
	}
}

func TestCustomFaceAddReturnsEmojiID(t *testing.T) {
	t.Parallel()
	h := cfFixture()
	const id = "10001_0_0_0_AAAABBBBCCCCDDDDEEEEFFFF00001111_0_0"
	h.addID = id
	res := cfExec(t, h, "add_custom_face", map[string]any{"file": "http://x/i.png", "name": "hi"})
	require.Equal(t, "ok", res.Status, res.Wording)
	data, ok := res.Data.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, id, data["emoji_id"])
	assert.Equal(t, id, data["face_id"], "legacy face_id keeps the same value")
	assert.Equal(t, "http://x/i.png", h.addSource)
	assert.Equal(t, "hi", h.addName)
}

func TestCustomFaceDeleteParamAliases(t *testing.T) {
	t.Parallel()
	h := cfFixture()
	res := cfExec(t, h, "delete_custom_face", map[string]any{"emoji_id": "res-1"})
	require.Equal(t, "ok", res.Status, res.Wording)
	res = cfExec(t, h, "delete_custom_face", map[string]any{"face_id": "res-2"})
	require.Equal(t, "ok", res.Status, res.Wording)
	assert.Equal(t, []string{"res-1", "res-2"}, h.deleted)

	res = cfExec(t, h, "delete_custom_face", map[string]any{})
	assert.Equal(t, model.RetBadRequest, res.Retcode)
	res = cfExec(t, h, "delete_custom_face", map[string]any{"emoji_id": ""})
	assert.Equal(t, model.RetBadRequest, res.Retcode)
}

func TestCustomFaceFetchReturnType(t *testing.T) {
	t.Parallel()
	h := cfFixture()
	res := cfExec(t, h, "fetch_custom_face", map[string]any{"count": 10})
	require.Equal(t, "ok", res.Status, res.Wording)
	urls, ok := res.Data.([]string)
	require.True(t, ok)
	assert.Equal(t, []string{h.faces[0].URL, h.faces[1].URL}, urls)

	res = cfExec(t, h, "fetch_custom_face", map[string]any{"count": 10, "return_type": "url"})
	require.Equal(t, "ok", res.Status, res.Wording)
	assert.Equal(t, []string{h.faces[0].URL, h.faces[1].URL}, res.Data)

	res = cfExec(t, h, "fetch_custom_face", map[string]any{"count": 10, "return_type": "id"})
	require.Equal(t, "ok", res.Status, res.Wording)
	ids, ok := res.Data.([]string)
	require.True(t, ok)
	assert.Equal(t, []string{h.faces[0].FaceID, h.faces[1].FaceID}, ids)

	res = cfExec(t, h, "fetch_custom_face", map[string]any{"return_type": "bogus"})
	assert.Equal(t, model.RetBadRequest, res.Retcode)
}

func TestCustomFaceDetailFieldsAndAliases(t *testing.T) {
	t.Parallel()
	h := cfFixture()
	for _, params := range []map[string]any{
		{"emoji_id": h.faces[0].FaceID},
		{"face_id": h.faces[0].FaceID},
		{"emoji_id": "aaaabbbbccccddddeeeeffff00001111"},
	} {
		res := cfExec(t, h, "fetch_custom_face_detail", params)
		require.Equal(t, "ok", res.Status, "%v wording=%s", params, res.Wording)
		items, ok := res.Data.([]map[string]any)
		require.True(t, ok, "response must be an array of objects")
		require.Len(t, items, 1)
		item := items[0]
		assert.Equal(t, h.faces[0].FaceID, item["emoji_id"])
		assert.Equal(t, h.faces[0].FaceID, item["resId"])
		assert.Equal(t, h.faces[0].URL, item["url"])
		assert.Equal(t, h.faces[0].MD5, item["md5"])
		assert.Equal(t, "first", item["desc"])
		for _, k := range []string{"emoji_id", "resId", "url", "md5", "desc"} {
			_, present := item[k]
			assert.True(t, present, "detail element field %s must be present", k)
		}
	}

	res := cfExec(t, h, "fetch_custom_face_detail", map[string]any{})
	assert.Equal(t, model.RetBadRequest, res.Retcode)
	res = cfExec(t, h, "fetch_custom_face_detail", map[string]any{"emoji_id": "missing"})
	assert.Equal(t, model.RetFailed, res.Retcode)
}

func TestCustomFaceModifyParamAliases(t *testing.T) {
	t.Parallel()
	h := cfFixture()
	res := cfExec(t, h, "modify_custom_face", map[string]any{"emoji_id": "res-1", "desc": "new"})
	require.Equal(t, "ok", res.Status, res.Wording)
	assert.Equal(t, "res-1", h.modifyID)
	assert.Equal(t, "new", h.modifyDesc)

	res = cfExec(t, h, "modify_custom_face", map[string]any{"face_id": "res-2", "name": "legacy"})
	require.Equal(t, "ok", res.Status, res.Wording)
	assert.Equal(t, "res-2", h.modifyID)
	assert.Equal(t, "legacy", h.modifyDesc)

	// Canonical names win when both spellings are sent.
	res = cfExec(t, h, "modify_custom_face", map[string]any{
		"emoji_id": "res-3", "face_id": "res-4", "desc": "canonical", "name": "legacy",
	})
	require.Equal(t, "ok", res.Status, res.Wording)
	assert.Equal(t, "res-3", h.modifyID)
	assert.Equal(t, "canonical", h.modifyDesc)

	res = cfExec(t, h, "modify_custom_face", map[string]any{"desc": "no id"})
	assert.Equal(t, model.RetBadRequest, res.Retcode)
}

func TestCustomFaceMoveParamAliases(t *testing.T) {
	t.Parallel()
	h := cfFixture()
	res := cfExec(t, h, "move_custom_face_to_front", map[string]any{"emoji_id": "res-1"})
	require.Equal(t, "ok", res.Status, res.Wording)
	assert.Equal(t, "res-1", h.moveID)
	res = cfExec(t, h, "move_custom_face_to_front", map[string]any{"face_id": "res-2"})
	require.Equal(t, "ok", res.Status, res.Wording)
	assert.Equal(t, "res-2", h.moveID)
	res = cfExec(t, h, "move_custom_face_to_front", map[string]any{})
	assert.Equal(t, model.RetBadRequest, res.Retcode)
}

func TestCustomFaceSendEmojiIDAndReplyTo(t *testing.T) {
	t.Parallel()
	h := cfFixture()
	h.lookupFound = true
	h.lookupSeq = 777
	// Reply resolves the runtime message id to the server seq through Lookup.
	res := cfExec(t, h, "send_custom_face", map[string]any{
		"emoji_id": h.faces[0].FaceID, "group_id": 30001, "reply_to": 12345,
	})
	require.Equal(t, "ok", res.Status, res.Wording)
	require.Len(t, h.sent, 1)
	req := h.sent[0]
	assert.Equal(t, int64(30001), req.GroupID)
	require.Len(t, req.Elements, 2)
	assert.Equal(t, model.ElemReply, req.Elements[0].Type)
	assert.Equal(t, int32(12345), req.Elements[0].ReplyMsgID)
	assert.Equal(t, int64(777), req.Elements[0].ReplySeq, "reply seq must be resolved")
	assert.Equal(t, model.ElemMface, req.Elements[1].Type)
	assert.Equal(t, h.faces[0].MD5, req.Elements[1].EmojiID)

	// Legacy face_id still works, and reply_to accepts a numeric string.
	h.sent = nil
	res = cfExec(t, h, "send_custom_face", map[string]any{
		"face_id": h.faces[0].FaceID, "user_id": 10002, "reply_to": "12345",
	})
	require.Equal(t, "ok", res.Status, res.Wording)
	require.Len(t, h.sent, 1)
	assert.Equal(t, int64(10002), h.sent[0].PeerID)
	require.Len(t, h.sent[0].Elements, 2)
	assert.Equal(t, model.ElemReply, h.sent[0].Elements[0].Type)

	// Unknown reply target must be rejected before sending.
	h.sent = nil
	h.lookupFound = false
	res = cfExec(t, h, "send_custom_face", map[string]any{
		"emoji_id": h.faces[0].FaceID, "user_id": 10002, "reply_to": 555,
	})
	assert.Equal(t, model.RetBadRequest, res.Retcode)
	assert.Empty(t, h.sent)

	res = cfExec(t, h, "send_custom_face", map[string]any{"group_id": 30001})
	assert.Equal(t, model.RetBadRequest, res.Retcode)
}

func TestCustomFaceDocCanonicalParams(t *testing.T) {
	t.Parallel()
	reg := actions.Build(cfFixture())
	params := map[string][]string{}
	for _, d := range reg.Docs() {
		names := make([]string, 0, len(d.Params))
		for _, p := range d.Params {
			names = append(names, p.Name)
		}
		params[d.Name] = names
	}
	assert.ElementsMatch(t, []string{"emoji_id"}, params["delete_custom_face"])
	assert.ElementsMatch(t, []string{"emoji_id", "desc"}, params["modify_custom_face"])
	assert.ElementsMatch(t, []string{"emoji_id"}, params["move_custom_face_to_front"])
	assert.ElementsMatch(t, []string{"emoji_id", "group_id", "user_id", "reply_to"}, params["send_custom_face"])
	assert.ElementsMatch(t, []string{"count", "return_type"}, params["fetch_custom_face"])
	assert.ElementsMatch(t, []string{"emoji_id"}, params["fetch_custom_face_detail"])
	for name, names := range params {
		assert.NotContains(t, names, "face_id", "%s docs must hide legacy face_id", name)
		if name == "modify_custom_face" {
			assert.NotContains(t, names, "name", "modify_custom_face docs must hide legacy name")
		}
	}
}
