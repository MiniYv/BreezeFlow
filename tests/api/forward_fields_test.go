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

// forwardFieldDeps captures SendForward requests and returns a fixed result.
type forwardFieldDeps struct {
	calls  []model.ForwardRequest
	result model.SendResult
}

func (d *forwardFieldDeps) SelfID() int64                { return 10001 }
func (d *forwardFieldDeps) Identity() (int64, string)    { return 10001, "tester" }
func (d *forwardFieldDeps) Runtime() (bool, bool, int64) { return true, true, 1 }
func (d *forwardFieldDeps) Delete(context.Context, model.DeleteRequest) error {
	return nil
}
func (d *forwardFieldDeps) Poke(context.Context, model.PokeRequest) error { return nil }
func (d *forwardFieldDeps) Like(context.Context, model.LikeRequest) (model.LikeResult, error) {
	return model.LikeResult{}, nil
}
func (d *forwardFieldDeps) ReplyTarget(int32) (int64, bool)                 { return 0, false }
func (d *forwardFieldDeps) UserNick(context.Context, int64) (string, error) { return "", nil }
func (d *forwardFieldDeps) Friends(context.Context) ([]model.Friend, error) { return nil, nil }
func (d *forwardFieldDeps) Groups(context.Context, bool) ([]model.Group, error) {
	return nil, nil
}
func (d *forwardFieldDeps) GroupMembers(context.Context, int64, bool) ([]model.GroupMember, error) {
	return nil, nil
}
func (d *forwardFieldDeps) GroupMember(context.Context, int64, int64, bool) (model.GroupMember, error) {
	return model.GroupMember{}, nil
}
func (d *forwardFieldDeps) KickMember(context.Context, int64, int64, bool) error { return nil }
func (d *forwardFieldDeps) BanMember(context.Context, int64, int64, int32) error {
	return nil
}
func (d *forwardFieldDeps) WholeBan(context.Context, int64, bool) error      { return nil }
func (d *forwardFieldDeps) RenameGroup(context.Context, int64, string) error { return nil }
func (d *forwardFieldDeps) SetMemberCard(context.Context, int64, int64, string) error {
	return nil
}
func (d *forwardFieldDeps) SetGroupAdmin(context.Context, int64, int64, bool) error { return nil }
func (d *forwardFieldDeps) LeaveGroup(context.Context, int64, bool) error           { return nil }
func (d *forwardFieldDeps) HandleGroupRequest(context.Context, string, bool, string) error {
	return nil
}
func (d *forwardFieldDeps) History(context.Context, int64, int) ([]map[string]any, error) {
	return nil, nil
}
func (d *forwardFieldDeps) PrivateHistory(context.Context, int64, int) ([]map[string]any, error) {
	return nil, nil
}
func (d *forwardFieldDeps) Lookup(int32) (model.MessageRecord, bool) {
	return model.MessageRecord{}, false
}
func (d *forwardFieldDeps) FetchForward(context.Context, model.MessageRecord) ([]map[string]any, error) {
	return nil, nil
}
func (d *forwardFieldDeps) MediaURL(string) (string, bool) { return "", false }
func (d *forwardFieldDeps) MessageFormat() string          { return "array" }
func (d *forwardFieldDeps) AppVersion() string             { return "test" }
func (d *forwardFieldDeps) InjectEvent(model.Event)        {}
func (d *forwardFieldDeps) HasAction(string) bool          { return true }
func (d *forwardFieldDeps) Send(context.Context, model.SendRequest) (model.SendResult, error) {
	return model.SendResult{}, nil
}
func (d *forwardFieldDeps) SendForward(_ context.Context, req model.ForwardRequest) (model.SendResult, error) {
	d.calls = append(d.calls, req)
	return d.result, nil
}

func forwardFieldExec(t *testing.T, deps *forwardFieldDeps, action string, params map[string]any) model.ActionResult {
	t.Helper()
	raw := map[string]json.RawMessage{}
	for k, v := range params {
		b, err := json.Marshal(v)
		require.NoError(t, err)
		raw[k] = b
	}
	reg := actions.Build(deps)
	entry, ok := reg.Resolve(action)
	require.True(t, ok, "action %s must be registered", action)
	return reg.Execute(context.Background(), entry, raw)
}

func forwardFieldNode(text string) map[string]any {
	return map[string]any{
		"type": "node",
		"data": map[string]any{
			"user_id": 10001, "nickname": "tester", "content": []any{
				map[string]any{"type": "text", "data": map[string]any{"text": text}},
			},
		},
	}
}

func TestForwardActionResponseFields(t *testing.T) {
	t.Parallel()
	cases := []struct {
		action     string
		target     map[string]any
		wantGroup  int64
		wantPeer   int64
		messageTyp string
	}{
		{"send_group_forward_msg", map[string]any{"group_id": 30001}, 30001, 0, "group"},
		{"send_private_forward_msg", map[string]any{"user_id": 10002}, 0, 10002, "private"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.action, func(t *testing.T) {
			t.Parallel()
			deps := &forwardFieldDeps{result: model.SendResult{MessageID: 991, ForwardResid: "resid-real"}}
			params := map[string]any{"messages": []any{forwardFieldNode("alpha")}}
			for k, v := range tc.target {
				params[k] = v
			}
			params["message_type"] = tc.messageTyp
			res := forwardFieldExec(t, deps, tc.action, params)
			require.Equal(t, "ok", res.Status, "wording=%s", res.Wording)
			require.Len(t, deps.calls, 1)
			assert.Equal(t, tc.wantGroup, deps.calls[0].GroupID)
			assert.Equal(t, tc.wantPeer, deps.calls[0].PeerID)
			assert.Len(t, deps.calls[0].Nodes, 1)

			data, ok := res.Data.(map[string]any)
			require.True(t, ok)
			assert.Equal(t, int32(991), data["message_id"])
			assert.Equal(t, "resid-real", data["res_id"])
			assert.Equal(t, "resid-real", data["forward_id"])
		})
	}
}

func TestForwardActionMessageAlias(t *testing.T) {
	t.Parallel()
	deps := &forwardFieldDeps{result: model.SendResult{MessageID: 1, ForwardResid: "r1"}}

	res := forwardFieldExec(t, deps, "send_group_forward_msg", map[string]any{
		"group_id": 30001,
		"message":  []any{forwardFieldNode("from-alias")},
	})
	require.Equal(t, "ok", res.Status, "wording=%s", res.Wording)
	require.Len(t, deps.calls, 1)
	require.Len(t, deps.calls[0].Nodes, 1)
	require.NotNil(t, deps.calls[0].Nodes[0].Custom)
	assert.Equal(t, "from-alias", deps.calls[0].Nodes[0].Custom.Content[0].Text)

	// messages wins when both names are present.
	deps.calls = nil
	res = forwardFieldExec(t, deps, "send_private_forward_msg", map[string]any{
		"user_id":  10002,
		"messages": []any{forwardFieldNode("primary"), forwardFieldNode("second")},
		"message":  []any{forwardFieldNode("ignored")},
	})
	require.Equal(t, "ok", res.Status, "wording=%s", res.Wording)
	require.Len(t, deps.calls, 1)
	require.Len(t, deps.calls[0].Nodes, 2)
	assert.Equal(t, "primary", deps.calls[0].Nodes[0].Custom.Content[0].Text)
}

func TestForwardActionMessageTypeMismatch(t *testing.T) {
	t.Parallel()
	deps := &forwardFieldDeps{}
	res := forwardFieldExec(t, deps, "send_group_forward_msg", map[string]any{
		"group_id": 30001, "message_type": "private",
		"messages": []any{forwardFieldNode("x")},
	})
	assert.Equal(t, model.RetBadRequest, res.Retcode)
	assert.Empty(t, deps.calls)

	res = forwardFieldExec(t, deps, "send_private_forward_msg", map[string]any{
		"user_id": 10002, "message_type": "group",
		"messages": []any{forwardFieldNode("x")},
	})
	assert.Equal(t, model.RetBadRequest, res.Retcode)
	assert.Empty(t, deps.calls)
}

func TestForwardActionPreviewParams(t *testing.T) {
	t.Parallel()
	deps := &forwardFieldDeps{result: model.SendResult{MessageID: 2, ForwardResid: "r2"}}
	res := forwardFieldExec(t, deps, "send_group_forward_msg", map[string]any{
		"group_id":     30001,
		"messages":     []any{forwardFieldNode("body")},
		"message_type": "group",
		"source":       "source label",
		"summary":      "summary line",
		"prompt":       "[prompt]",
		"news":         []any{"headline", map[string]any{"text": "second"}},
	})
	require.Equal(t, "ok", res.Status, "wording=%s", res.Wording)
	require.Len(t, deps.calls, 1)
	preview := deps.calls[0].Preview
	assert.Equal(t, "source label", preview.Source)
	assert.Equal(t, "summary line", preview.Summary)
	assert.Equal(t, "[prompt]", preview.Prompt)
	assert.Equal(t, []string{"headline", "second"}, preview.News)
}

func TestForwardActionNewsRejectsNonArray(t *testing.T) {
	t.Parallel()
	deps := &forwardFieldDeps{}
	res := forwardFieldExec(t, deps, "send_group_forward_msg", map[string]any{
		"group_id": 30001,
		"messages": []any{forwardFieldNode("x")},
		"news":     "not-an-array",
	})
	assert.Equal(t, model.RetBadRequest, res.Retcode)
	assert.Empty(t, deps.calls)
}

func TestForwardActionDocParamsComplete(t *testing.T) {
	t.Parallel()
	reg := actions.Build(nil)
	docs := map[string]actions.Doc{}
	for _, d := range reg.Docs() {
		docs[d.Name] = d
	}
	for _, name := range []string{"send_group_forward_msg", "send_private_forward_msg"} {
		doc, ok := docs[name]
		require.True(t, ok, "%s must be documented", name)
		names := map[string]bool{}
		for _, p := range doc.Params {
			names[p.Name] = true
		}
		for _, key := range []string{"messages", "message_type", "source", "summary", "prompt", "news"} {
			assert.True(t, names[key], "%s must document param %s", name, key)
		}
		assert.False(t, names["message"], "%s must not document the message alias", name)
		assert.Contains(t, doc.Returns, "res_id")
		assert.Contains(t, doc.Returns, "forward_id")
	}
}
