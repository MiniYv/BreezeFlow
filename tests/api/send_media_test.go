package api

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"obrt/internal/model"
	"obrt/internal/onebot"
	"obrt/internal/store"
)

// botDeps is a Host that accepts every send, so the send direction can be
// exercised without a QQ client. MediaURL answers for one known local path.
type botDeps struct {
	countingHost
	sent []model.SendRequest
}

func (b *botDeps) Send(_ context.Context, req model.SendRequest) (model.SendResult, error) {
	b.sent = append(b.sent, req)
	return model.SendResult{MessageID: 90001, Seq: 90002}, nil
}

func (b *botDeps) MediaURL(ref string) (string, bool) {
	switch ref {
	case "/tmp/bf_selftest.png":
		return "http://127.0.0.1:30013/media/selfkey", true
	case "/tmp/bf_selftest.amr":
		return "http://127.0.0.1:30013/media/selfvoice", true
	case "/tmp/bf_selftest.mp4":
		return "http://127.0.0.1:30013/media/selfvideo", true
	case "/tmp/bf_selftest.docx":
		return "http://127.0.0.1:30013/media/selffile", true
	}
	return "", false
}

func newEngine(t *testing.T, host onebot.Host) *onebot.Engine {
	t.Helper()
	mem, err := store.Open(filepath.Join(t.TempDir(), "msg.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = mem.Close() })
	e := onebot.New(onebot.Config{MessageFormat: "array"}, host, mem, nil)
	// The engine resolves media through the same hook the manager installs.
	e.SetMediaURL(func(ref string) (string, bool) {
		if m, ok := host.(interface{ MediaURL(string) (string, bool) }); ok {
			return m.MediaURL(ref)
		}
		return "", false
	})
	e.SetOnline(true)
	e.SetLogin(10001, "tester")
	return e
}

func call(t *testing.T, e *onebot.Engine, body map[string]any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	res := e.ExecuteJSON(context.Background(), raw)
	out, ok := res.Data.(map[string]any)
	require.True(t, ok, "result body must be an object, got %T", res.Data)
	return out
}

// The bot sends a picture itself, then reads it back: this is the send
// direction, exercised end to end without touching QQ.
func TestBotSentImageCarriesURL(t *testing.T) {
	t.Parallel()
	deps := &botDeps{}
	e := newEngine(t, deps)

	sent := call(t, e, map[string]any{
		"action": "send_group_msg",
		"params": map[string]any{
			"group_id": 10003,
			"message": []map[string]any{
				{"type": "image", "data": map[string]any{"file": "/tmp/bf_selftest.png"}},
			},
		},
	})
	require.EqualValues(t, 90001, sent["message_id"])

	got := call(t, e, map[string]any{
		"action": "get_msg",
		"params": map[string]any{"message_id": 90001},
	})
	msg, ok := got["message"].([]any)
	require.True(t, ok, "get_msg must return the sent message: %v", got)

	seg, ok := msg[0].(map[string]any)
	require.True(t, ok)
	data, ok := seg["data"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "image", seg["type"])
	assert.Equal(t, "http://127.0.0.1:30013/media/selfkey", data["url"],
		"a sent picture must carry a fetchable url, not only a local path")
}

func TestBotSentImageWithoutCacheKeepsPath(t *testing.T) {
	t.Parallel()
	deps := &botDeps{}
	e := newEngine(t, deps)

	call(t, e, map[string]any{
		"action": "send_private_msg",
		"params": map[string]any{
			"user_id": 10002,
			"message": []map[string]any{
				{"type": "image", "data": map[string]any{"file": "/tmp/unknown.png"}},
			},
		},
	})
	got := call(t, e, map[string]any{
		"action": "get_msg",
		"params": map[string]any{"message_id": 90001},
	})
	msg := got["message"].([]any)
	data := msg[0].(map[string]any)["data"].(map[string]any)
	assert.Equal(t, "/tmp/unknown.png", data["file"], "the path must survive")
	assert.Equal(t, "", data["url"], "an unresolvable reference must not invent a url")
}

// mediaKinds drives the send direction across every media segment type, so the
// url backfill is proven for all of them and not just pictures.
var mediaKinds = []struct {
	seg  map[string]any
	want string
}{
	{map[string]any{"type": "image", "data": map[string]any{"file": "/tmp/bf_selftest.png"}},
		"http://127.0.0.1:30013/media/selfkey"},
	{map[string]any{"type": "record", "data": map[string]any{"file": "/tmp/bf_selftest.amr"}},
		"http://127.0.0.1:30013/media/selfvoice"},
	{map[string]any{"type": "video", "data": map[string]any{"file": "/tmp/bf_selftest.mp4"}},
		"http://127.0.0.1:30013/media/selfvideo"},
	{map[string]any{"type": "file", "data": map[string]any{"file": "/tmp/bf_selftest.docx", "name": "a.docx"}},
		"http://127.0.0.1:30013/media/selffile"},
}

func TestBotSentEveryMediaKindCarriesURL(t *testing.T) {
	t.Parallel()
	for _, tc := range mediaKinds {
		tc := tc
		t.Run(tc.seg["type"].(string), func(t *testing.T) {
			t.Parallel()
			deps := &botDeps{}
			e := newEngine(t, deps)
			call(t, e, map[string]any{
				"action": "send_group_msg",
				"params": map[string]any{"group_id": 10003, "message": []map[string]any{tc.seg}},
			})
			got := call(t, e, map[string]any{
				"action": "get_msg",
				"params": map[string]any{"message_id": 90001},
			})
			msg, ok := got["message"].([]any)
			require.True(t, ok)
			data, ok := msg[0].(map[string]any)["data"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, tc.want, data["url"], "sent media must carry a fetchable url")
		})
	}
}

func TestBotSentTextAndFaceNeedNoURL(t *testing.T) {
	t.Parallel()
	deps := &botDeps{}
	e := newEngine(t, deps)
	res := call(t, e, map[string]any{
		"action": "send_private_msg",
		"params": map[string]any{
			"user_id": 10002,
			"message": []map[string]any{
				{"type": "text", "data": map[string]any{"text": "hi"}},
				{"type": "face", "data": map[string]any{"id": 14}},
				{"type": "at", "data": map[string]any{"qq": 10003}},
			},
		},
	})
	require.EqualValues(t, 90001, res["message_id"])
	got := call(t, e, map[string]any{
		"action": "get_msg",
		"params": map[string]any{"message_id": 90001},
	})
	msg := got["message"].([]any)
	require.Len(t, msg, 3, "text, face and at must all survive projection")
	for _, raw := range msg {
		seg := raw.(map[string]any)
		data := seg["data"].(map[string]any)
		u, _ := data["url"].(string)
		assert.Empty(t, u, "%v carries no url", seg["type"])
	}
}
