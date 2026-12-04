//go:build media

package media

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"obrt/internal/model"
	"obrt/internal/onebot/actions"
)

// stubDeps implements actions.Deps without touching a live client. Only the
// surface the injected-event path needs carries real behaviour.
type stubDeps struct {
	injected []model.Event
	served   map[string]string
}

func (s *stubDeps) SelfID() int64                          { return 10001 }
func (s *stubDeps) Identity() (int64, string)              { return 10001, "tester" }
func (s *stubDeps) Runtime() (bool, bool, int64)           { return true, true, 1 }
func (s *stubDeps) ReplyTarget(int32) (int64, bool)        { return 0, false }
func (s *stubDeps) MessageFormat() string                  { return "array" }
func (s *stubDeps) AppVersion() string                     { return "test" }
func (s *stubDeps) HasAction(string) bool                  { return true }
func (s *stubDeps) InjectEvent(ev model.Event)             { s.injected = append(s.injected, ev) }
func (s *stubDeps) UserNick(context.Context, int64) (string, error) { return "", nil }

func (s *stubDeps) Send(context.Context, model.SendRequest) (model.SendResult, error) {
	return model.SendResult{}, nil
}
func (s *stubDeps) Delete(context.Context, model.DeleteRequest) error { return nil }
func (s *stubDeps) Poke(context.Context, model.PokeRequest) error     { return nil }
func (s *stubDeps) Like(context.Context, model.LikeRequest) (model.LikeResult, error) {
	return model.LikeResult{}, nil
}
func (s *stubDeps) Friends(context.Context) ([]model.Friend, error) { return nil, nil }
func (s *stubDeps) Groups(context.Context, bool) ([]model.Group, error) {
	return nil, nil
}
func (s *stubDeps) GroupMembers(context.Context, int64, bool) ([]model.GroupMember, error) {
	return nil, nil
}
func (s *stubDeps) GroupMember(context.Context, int64, int64, bool) (model.GroupMember, error) {
	return model.GroupMember{}, nil
}
func (s *stubDeps) KickMember(context.Context, int64, int64, bool) error { return nil }
func (s *stubDeps) BanMember(context.Context, int64, int64, int32) error { return nil }
func (s *stubDeps) WholeBan(context.Context, int64, bool) error          { return nil }
func (s *stubDeps) RenameGroup(context.Context, int64, string) error     { return nil }
func (s *stubDeps) SetMemberCard(context.Context, int64, int64, string) error { return nil }
func (s *stubDeps) SetGroupAdmin(context.Context, int64, int64, bool) error   { return nil }
func (s *stubDeps) LeaveGroup(context.Context, int64, bool) error             { return nil }
func (s *stubDeps) HandleGroupRequest(context.Context, string, bool, string) error {
	return nil
}
func (s *stubDeps) History(context.Context, int64, int) ([]map[string]any, error) {
	return nil, nil
}
func (s *stubDeps) PrivateHistory(context.Context, int64, int) ([]map[string]any, error) {
	return nil, nil
}
func (s *stubDeps) Lookup(int32) (model.MessageRecord, bool) { return model.MessageRecord{}, false }

func (s *stubDeps) MediaURL(ref string) (string, bool) {
	if s.served == nil {
		return "", false
	}
	u, ok := s.served[ref]
	return u, ok
}

// payloadOf returns the result body as an object.
func payloadOf(res model.ActionResult) (map[string]any, bool) {
	m, ok := res.Data.(map[string]any)
	return m, ok
}

func exec(t *testing.T, deps actions.Deps, action string, params map[string]any) model.ActionResult {
	t.Helper()
	raw := map[string]json.RawMessage{}
	for k, v := range params {
		b, err := json.Marshal(v)
		require.NoError(t, err)
		raw[k] = b
	}
	reg := actions.Build(deps)
	entry, ok := reg.Resolve(action)
	require.True(t, ok, "action %s must exist", action)
	return reg.Execute(context.Background(), entry, raw)
}

type mediaCase struct {
	name  string
	array []map[string]any
	cq    string
	want  model.ElementType
}

var mediaCases = []mediaCase{
	{
		name: "image",
		array: []map[string]any{{"type": "image", "data": map[string]any{"file": "pic.jpg"}}},
		cq:    "[CQ:image,file=pic.jpg]",
		want:  model.ElemImage,
	},
	{
		name: "record",
		array: []map[string]any{{"type": "record", "data": map[string]any{"file": "a.amr"}}},
		cq:    "[CQ:record,file=a.amr]",
		want:  model.ElemRecord,
	},
	{
		name: "video",
		array: []map[string]any{{"type": "video", "data": map[string]any{"file": "v.mp4"}}},
		cq:    "[CQ:video,file=v.mp4]",
		want:  model.ElemVideo,
	},
	{
		name: "file",
		array: []map[string]any{{"type": "file", "data": map[string]any{"file": "d.docx", "name": "d.docx"}}},
		cq:    "[CQ:file,file=d.docx]",
		want:  model.ElemFile,
	},
	{
		name: "face",
		array: []map[string]any{{"type": "face", "data": map[string]any{"id": 14}}},
		cq:    "[CQ:face,id=14]",
		want:  model.ElemFace,
	},
	{
		name: "at",
		array: []map[string]any{{"type": "at", "data": map[string]any{"qq": 10002}}},
		cq:    "[CQ:at,qq=10002]",
		want:  model.ElemAt,
	},
}

func TestInjectMediaArray(t *testing.T) {
	t.Parallel()
	for _, tc := range mediaCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			deps := &stubDeps{}
			res := exec(t, deps, "inject_message", map[string]any{
				"user_id": 10001, "nickname": "tester", "group_id": 10003, "message": tc.array,
			})
			require.Equal(t, "ok", res.Status, "wording=%s", res.Wording)
			require.Len(t, deps.injected, 1)
			ev := deps.injected[0]
			require.Len(t, ev.Elements, 1)
			assert.Equalf(t, tc.want, ev.Elements[0].Type, "array parse kind for %s", tc.name)
			assert.Equal(t, model.KindGroupMessage, ev.Kind)
			assert.Equal(t, int64(10003), ev.GroupID)
		})
	}
}

func TestInjectMediaCQ(t *testing.T) {
	t.Parallel()
	for _, tc := range mediaCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			deps := &stubDeps{}
			res := exec(t, deps, "inject_message", map[string]any{
				"user_id": 10001, "message": tc.cq,
			})
			require.Equal(t, "ok", res.Status, "wording=%s", res.Wording)
			require.Len(t, deps.injected, 1)
			ev := deps.injected[0]
			require.Len(t, ev.Elements, 1)
			assert.Equalf(t, tc.want, ev.Elements[0].Type, "CQ parse kind for %s", tc.name)
			assert.Equal(t, model.KindFriendMessage, ev.Kind)
		})
	}
}

func TestInjectMediaCachedGetsURL(t *testing.T) {
	t.Parallel()
	deps := &stubDeps{served: map[string]string{
		"pic.jpg": "http://127.0.0.1:30013/media/abc",
	}}
	res := exec(t, deps, "inject_message", map[string]any{
		"user_id": 10001,
		"message": []map[string]any{{"type": "image", "data": map[string]any{"file": "pic.jpg"}}},
	})
	require.Equal(t, "ok", res.Status)
	require.Len(t, deps.injected, 1)
	el := deps.injected[0].Elements[0]
	assert.Equal(t, "http://127.0.0.1:30013/media/abc", el.URL, "cached media must carry a fetchable URL")
}

func TestInjectMediaUnreachableKeepsKey(t *testing.T) {
	t.Parallel()
	deps := &stubDeps{}
	res := exec(t, deps, "inject_message", map[string]any{
		"user_id": 10001,
		"message": []map[string]any{{"type": "file", "data": map[string]any{"file": "gone.docx"}}},
	})
	require.Equal(t, "ok", res.Status)
	require.Len(t, deps.injected, 1)
	el := deps.injected[0].Elements[0]
	assert.Empty(t, el.URL, "unreachable media must not fabricate a URL")
	assert.Equal(t, "gone.docx", el.FileID, "the reference must survive for a later resolve")
}

func TestInjectMessageResponseShape(t *testing.T) {
	t.Parallel()
	deps := &stubDeps{}
	res := exec(t, deps, "inject_message", map[string]any{
		"user_id": 10001, "message": "hello",
	})
	require.Equal(t, "ok", res.Status)
	data, ok := res.Data.(map[string]any)
	require.True(t, ok, "response data must be an object")
	assert.Equal(t, true, data["injected"])
	assert.NotZero(t, data["message_id"])
}

func TestInjectMessageMissingUser(t *testing.T) {
	t.Parallel()
	deps := &stubDeps{}
	res := exec(t, deps, "inject_message", map[string]any{"message": "x"})
	assert.Equal(t, "failed", res.Status)
	assert.Equal(t, model.RetBadRequest, res.Retcode)
	assert.Empty(t, deps.injected)
}

func TestInjectMessageMissingMessage(t *testing.T) {
	t.Parallel()
	deps := &stubDeps{}
	res := exec(t, deps, "inject_message", map[string]any{"user_id": 10001})
	assert.Equal(t, "failed", res.Status)
	assert.Equal(t, model.RetBadRequest, res.Retcode)
	assert.Empty(t, deps.injected)
}
