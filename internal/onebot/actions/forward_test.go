package actions

import (
	"encoding/json"
	"testing"

	"obrt/internal/model"
)

func TestForwardActionsParseAndRoute(t *testing.T) {
	deps := &fakeDeps{online: true}
	r := newRegistry(deps)
	res := call(t, r, "send_group_forward_msg", map[string]any{
		"group_id": 30001,
		"messages": []any{
			map[string]any{"type": "node", "data": map[string]any{"user_id": 10001, "nickname": "bot", "content": []any{
				map[string]any{"type": "text", "data": map[string]any{"text": "alpha"}},
				map[string]any{"type": "face", "data": map[string]any{"id": 14}},
			}}},
			map[string]any{"type": "node", "data": map[string]any{"id": "7711222333444555666"}},
		},
	})
	if res.Retcode != 0 || res.Data.(map[string]any)["message_id"] != int32(991) {
		t.Fatalf("response: %+v", res)
	}
	if len(deps.forwarded) != 1 || deps.forwarded[0].GroupID != 30001 || len(deps.forwarded[0].Nodes) != 2 {
		t.Fatalf("request routing: %+v", deps.forwarded)
	}
	custom := deps.forwarded[0].Nodes[0].Custom
	if custom == nil || custom.UserID != 10001 || custom.Nickname != "bot" || len(custom.Content) != 2 || custom.Content[1].FaceID != 14 {
		t.Fatalf("custom node: %+v", deps.forwarded[0].Nodes[0])
	}
	if deps.forwarded[0].Nodes[1].ID != "7711222333444555666" {
		t.Fatalf("id node: %+v", deps.forwarded[0].Nodes[1])
	}
}

func TestForwardActionsParseMediaNodes(t *testing.T) {
	deps := &fakeDeps{online: true}
	r := newRegistry(deps)
	res := call(t, r, "send_group_forward_msg", map[string]any{
		"group_id": 30001,
		"messages": []any{map[string]any{"type": "node", "data": map[string]any{
			"user_id": 10001, "nickname": "bot", "content": []any{
				map[string]any{"type": "image", "data": map[string]any{"file": "image.png"}},
				map[string]any{"type": "file", "data": map[string]any{"file": "payload.bin", "name": "payload.bin"}},
				map[string]any{"type": "record", "data": map[string]any{"file": "voice.wav"}},
				map[string]any{"type": "video", "data": map[string]any{"file": "clip.mp4"}},
			},
		}}},
	})
	if res.Retcode != 0 {
		t.Fatalf("response: %+v", res)
	}
	if got := deps.forwarded[0].Nodes[0].Custom.Content; len(got) != 4 || got[0].Type != model.ElemImage || got[1].Type != model.ElemFile || got[2].Type != model.ElemRecord || got[3].Type != model.ElemVideo {
		t.Fatalf("media content: %+v", got)
	}
}

func TestForwardRejectsUnknownSegmentAlongsideValidText(t *testing.T) {
	r := newRegistry(&fakeDeps{online: true})
	res := call(t, r, "send_private_forward_msg", map[string]any{
		"user_id": 10002,
		"messages": []any{map[string]any{"type": "node", "data": map[string]any{
			"user_id": 10001, "nickname": "bot", "content": []any{
				map[string]any{"type": "text", "data": map[string]any{"text": "keep me"}},
				map[string]any{"type": "unsupported", "data": map[string]any{}},
			},
		}}},
	})
	if res.Retcode != model.RetBadRequest {
		t.Fatalf("unknown segment was silently dropped: %+v", res)
	}
}

func TestForwardActionsRejectInvalidNodes(t *testing.T) {
	r := newRegistry(&fakeDeps{online: true})
	cases := []any{
		[]any{},
		[]any{map[string]any{"type": "text", "data": map[string]any{"text": "bad"}}},
		[]any{map[string]any{"type": "node", "data": map[string]any{"id": "1", "content": []any{map[string]any{"type": "text", "data": map[string]any{"text": "x"}}}}}},
		[]any{map[string]any{"type": "node", "data": map[string]any{"user_id": 1, "nickname": "n", "content": []any{map[string]any{"type": "unsupported", "data": map[string]any{}}}}}},
	}
	for i, messages := range cases {
		res := call(t, r, "send_group_forward_msg", map[string]any{"group_id": 1, "messages": messages})
		if res.Retcode != model.RetBadRequest {
			t.Fatalf("case %d: want bad request, got %+v", i, res)
		}
	}
	res := call(t, r, "send_private_forward_msg", map[string]any{"user_id": 10002, "messages": []any{map[string]any{"type": "node", "data": map[string]any{"id": "42"}}}})
	if res.Retcode != 0 {
		t.Fatalf("fake source should accept the typed request: %+v", res)
	}
	if !json.Valid(json.RawMessage(`{"type":"node"}`)) {
		t.Fatal("test fixture invalid")
	}
}
