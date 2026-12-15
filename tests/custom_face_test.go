package tests

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"obrt/internal/model"
	"obrt/internal/onebot/actions"
)

// customFaceFake satisfies Deps via an embedded nil Deps and overrides only the
// custom-face capability plus Send; other methods panic, so use it only for the
// custom-face actions.
type customFaceFake struct {
	actions.Deps
	faces      []model.CustomFace
	fetchErr   error
	addSource  string
	addName    string
	addID      string
	addErr     error
	deleted    []string
	deleteErr  error
	modifyID   string
	modifyName string
	modifyErr  error
	moveID     string
	moveErr    error
	sent       []model.SendRequest
	sendErr    error
}

func (f *customFaceFake) FetchCustomFaces(_ context.Context, _ int) ([]model.CustomFace, error) {
	return f.faces, f.fetchErr
}

func (f *customFaceFake) AddCustomFace(_ context.Context, source, name string) (string, error) {
	f.addSource, f.addName = source, name
	return f.addID, f.addErr
}

func (f *customFaceFake) DeleteCustomFace(_ context.Context, faceID string) error {
	f.deleted = append(f.deleted, faceID)
	return f.deleteErr
}

func (f *customFaceFake) ModifyCustomFace(_ context.Context, faceID, name string) error {
	f.modifyID, f.modifyName = faceID, name
	return f.modifyErr
}

func (f *customFaceFake) MoveCustomFaceToFront(_ context.Context, faceID string) error {
	f.moveID = faceID
	return f.moveErr
}

func (f *customFaceFake) Send(_ context.Context, req model.SendRequest) (model.SendResult, error) {
	if f.sendErr != nil {
		return model.SendResult{}, f.sendErr
	}
	f.sent = append(f.sent, req)
	return model.SendResult{MessageID: 700, Seq: 1}, nil
}

func execFace(t *testing.T, r *actions.Registry, name string, params map[string]any) model.ActionResult {
	t.Helper()
	raw := map[string]json.RawMessage{}
	for k, v := range params {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal %s: %v", k, err)
		}
		raw[k] = b
	}
	entry, ok := r.Resolve(name)
	if !ok {
		t.Fatalf("action %s not registered", name)
	}
	return r.Execute(context.Background(), entry, raw)
}

func TestCustomFaceActionsRegistered(t *testing.T) {
	r := actions.Build(&customFaceFake{})
	for _, name := range []string{
		"send_custom_face", "add_custom_face", "delete_custom_face",
		"modify_custom_face", "move_custom_face_to_front",
		"fetch_custom_face", "fetch_custom_face_detail",
	} {
		if _, ok := r.Resolve(name); !ok {
			t.Fatalf("action %s not registered", name)
		}
	}
}

func TestCustomFaceActionsWithoutCapability(t *testing.T) {
	r := actions.Build(nil)
	for _, name := range []string{
		"send_custom_face", "fetch_custom_face", "fetch_custom_face_detail",
	} {
		if _, ok := r.Resolve(name); ok {
			t.Fatalf("action %s should be unregistered without the capability", name)
		}
	}
}

func TestCustomFaceActionsBadParams(t *testing.T) {
	r := actions.Build(&customFaceFake{})
	cases := []struct {
		action string
		params map[string]any
	}{
		{"send_custom_face", map[string]any{}},
		{"send_custom_face", map[string]any{"face_id": "x"}},
		{"send_custom_face", map[string]any{"face_id": "x", "group_id": 1, "user_id": 2}},
		{"add_custom_face", map[string]any{}},
		{"add_custom_face", map[string]any{"file": ""}},
		{"delete_custom_face", map[string]any{}},
		{"delete_custom_face", map[string]any{"face_id": ""}},
		{"modify_custom_face", map[string]any{}},
		{"move_custom_face_to_front", map[string]any{}},
		{"fetch_custom_face_detail", map[string]any{}},
		{"fetch_custom_face", map[string]any{"count": 0}},
		{"fetch_custom_face", map[string]any{"count": -1}},
	}
	for _, c := range cases {
		if res := execFace(t, r, c.action, c.params); res.Retcode != model.RetBadRequest {
			t.Fatalf("%s %v: want 1400, got %+v", c.action, c.params, res)
		}
	}
}

func TestCustomFaceFetchAndDetail(t *testing.T) {
	f := &customFaceFake{faces: []model.CustomFace{
		{FaceID: "10001_0_0_0_AAAABBBBCCCCDDDDEEEEFFFF00001111_0_0", MD5: "AAAABBBBCCCCDDDDEEEEFFFF00001111", URL: "http://x/a.png", Desc: "a"},
		{FaceID: "10001_0_0_0_11112222333344445555666677778888_0_0", MD5: "11112222333344445555666677778888", URL: "http://x/b.png", Desc: ""},
	}}
	r := actions.Build(f)

	res := execFace(t, r, "fetch_custom_face", map[string]any{"count": 10})
	if res.Retcode != model.RetOK {
		t.Fatalf("fetch: %+v", res)
	}
	list, ok := res.Data.([]string)
	if !ok || len(list) != 2 {
		t.Fatalf("fetch payload shape: %+v", res.Data)
	}
	if list[0] != "http://x/a.png" || list[1] != "http://x/b.png" {
		t.Fatalf("fetch urls: %+v", list)
	}

	res = execFace(t, r, "fetch_custom_face", map[string]any{"count": 10, "return_type": "id"})
	if res.Retcode != model.RetOK {
		t.Fatalf("fetch ids: %+v", res)
	}
	ids, ok := res.Data.([]string)
	if !ok || len(ids) != 2 || ids[0] != "10001_0_0_0_AAAABBBBCCCCDDDDEEEEFFFF00001111_0_0" {
		t.Fatalf("fetch ids payload: %+v", res.Data)
	}

	res = execFace(t, r, "fetch_custom_face_detail", map[string]any{"face_id": "10001_0_0_0_AAAABBBBCCCCDDDDEEEEFFFF00001111_0_0"})
	if res.Retcode != model.RetOK {
		t.Fatalf("detail by resId: %+v", res)
	}
	details, ok := res.Data.([]map[string]any)
	if !ok || len(details) != 1 {
		t.Fatalf("detail payload shape: %+v", res.Data)
	}
	if got := details[0]["desc"]; got != "a" {
		t.Fatalf("detail desc: %+v", details[0])
	}
	if got := details[0]["resId"]; got != "10001_0_0_0_AAAABBBBCCCCDDDDEEEEFFFF00001111_0_0" {
		t.Fatalf("detail resId: %+v", details[0])
	}

	// md5 lookup is case-insensitive.
	res = execFace(t, r, "fetch_custom_face_detail", map[string]any{"face_id": "aaaabbbbccccddddeeeeffff00001111"})
	if res.Retcode != model.RetOK {
		t.Fatalf("detail by md5: %+v", res)
	}

	res = execFace(t, r, "fetch_custom_face_detail", map[string]any{"face_id": "does_not_exist"})
	if res.Retcode != model.RetFailed {
		t.Fatalf("detail unknown: want RetFailed, got %+v", res)
	}
}

func TestCustomFaceSend(t *testing.T) {
	f := &customFaceFake{faces: []model.CustomFace{
		{FaceID: "r1", MD5: "AAAABBBBCCCCDDDDEEEEFFFF00001111", URL: "http://x/a.png"},
	}}
	r := actions.Build(f)

	res := execFace(t, r, "send_custom_face", map[string]any{"group_id": 123, "face_id": "r1"})
	if res.Retcode != model.RetOK {
		t.Fatalf("send group: %+v", res)
	}
	if len(f.sent) != 1 {
		t.Fatalf("send calls: %+v", f.sent)
	}
	req := f.sent[0]
	if req.GroupID != 123 || req.PeerID != 0 {
		t.Fatalf("send target: %+v", req)
	}
	if len(req.Elements) != 1 || req.Elements[0].Type != model.ElemMface || req.Elements[0].EmojiID != "AAAABBBBCCCCDDDDEEEEFFFF00001111" {
		t.Fatalf("send elements: %+v", req.Elements)
	}

	f.sent = nil
	res = execFace(t, r, "send_custom_face", map[string]any{"user_id": 456, "face_id": "AAAABBBBCCCCDDDDEEEEFFFF00001111"})
	if res.Retcode != model.RetOK {
		t.Fatalf("send private: %+v", res)
	}
	if len(f.sent) != 1 || f.sent[0].PeerID != 456 || f.sent[0].GroupID != 0 {
		t.Fatalf("send private target: %+v", f.sent)
	}
}

func TestCustomFaceMutators(t *testing.T) {
	f := &customFaceFake{faces: []model.CustomFace{
		{FaceID: "r1", MD5: "AAAABBBBCCCCDDDDEEEEFFFF00001111", URL: "http://x/a.png"},
	}, addID: "10001_0_0_0_AAAABBBBCCCCDDDDEEEEFFFF00001111_0_0"}
	r := actions.Build(f)

	res := execFace(t, r, "add_custom_face", map[string]any{"file": "http://x/i.png", "name": "hi"})
	if res.Retcode != model.RetOK {
		t.Fatalf("add: %+v", res)
	}
	if f.addSource != "http://x/i.png" || f.addName != "hi" {
		t.Fatalf("add args: %q %q", f.addSource, f.addName)
	}
	data, ok := res.Data.(map[string]any)
	if !ok {
		t.Fatalf("add payload shape: %+v", res.Data)
	}
	if data["emoji_id"] != f.addID || data["face_id"] != f.addID {
		t.Fatalf("add response ids: %+v", data)
	}

	if res := execFace(t, r, "delete_custom_face", map[string]any{"face_id": "r1"}); res.Retcode != model.RetOK {
		t.Fatalf("delete: %+v", res)
	}
	if len(f.deleted) != 1 || f.deleted[0] != "r1" {
		t.Fatalf("delete args: %+v", f.deleted)
	}

	if res := execFace(t, r, "modify_custom_face", map[string]any{"face_id": "r1", "name": "new"}); res.Retcode != model.RetOK {
		t.Fatalf("modify: %+v", res)
	}
	if f.modifyID != "r1" || f.modifyName != "new" {
		t.Fatalf("modify args: %q %q", f.modifyID, f.modifyName)
	}

	if res := execFace(t, r, "move_custom_face_to_front", map[string]any{"face_id": "r1"}); res.Retcode != model.RetOK {
		t.Fatalf("move: %+v", res)
	}
	if f.moveID != "r1" {
		t.Fatalf("move args: %q", f.moveID)
	}
}

func TestCustomFaceHostError(t *testing.T) {
	f := &customFaceFake{faces: []model.CustomFace{
		{FaceID: "r1", MD5: "AAAABBBBCCCCDDDDEEEEFFFF00001111", URL: "http://x/a.png"},
	}, fetchErr: errors.New("boom")}
	r := actions.Build(f)
	if res := execFace(t, r, "fetch_custom_face", nil); res.Retcode != model.RetFailed {
		t.Fatalf("host error must map to RetFailed: %+v", res)
	}
}
