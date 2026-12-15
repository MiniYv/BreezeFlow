package actions

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"strings"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
)

// CustomFaceControl is the optional host capability behind the custom-face
// actions. A host without saved-sticker access simply does not implement it, so
// the actions stay unregistered.
type CustomFaceControl interface {
	FetchCustomFaces(ctx context.Context, count int) ([]model.CustomFace, error)
	AddCustomFace(ctx context.Context, source, name string) (string, error)
	DeleteCustomFace(ctx context.Context, faceID string) error
	ModifyCustomFace(ctx context.Context, faceID, name string) error
	MoveCustomFaceToFront(ctx context.Context, faceID string) error
}

var md5HexRE = regexp.MustCompile(`^[0-9a-fA-F]{32}$`)

func customFaceActions(deps Deps) []def {
	cc, ok := deps.(CustomFaceControl)
	if !ok {
		return nil
	}

	send := func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
		b := actionkit.New(p)
		groupID := b.IntDefault("group_id", 0, actionkit.NonNegative())
		userID := b.IntDefault("user_id", 0, actionkit.NonNegative())
		faceID, _ := b.Str("face_id")
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		if (groupID > 0) == (userID > 0) {
			return model.Fail(model.RetBadRequest, "exactly one of group_id and user_id is required")
		}
		faceID = strings.TrimSpace(faceID)
		if faceID == "" {
			return model.Fail(model.RetBadRequest, "face_id is required")
		}
		face, found, err := findFace(ctx, cc, faceID)
		if err != nil {
			return hostFailure(err)
		}
		if !found {
			return model.Fail(model.RetFailed, "custom face not found: %s", faceID)
		}
		source := strings.TrimSpace(face.EmoPath)
		if source != "" {
			if st, err := os.Stat(source); err != nil || st.IsDir() {
				source = ""
			}
		}
		if source == "" {
			source = strings.TrimSpace(face.URL)
		}
		if source == "" {
			return model.Fail(model.RetFailed, "custom face has no local path or url")
		}
		req := model.SendRequest{Elements: []model.Element{{
			Type: model.ElemMface, EmojiID: face.MD5, Summary: "[动画表情]", FileID: source,
		}}}
		if groupID > 0 {
			req.GroupID = groupID
		} else {
			req.PeerID = userID
		}
		return send(ctx, deps, req)
	}

	add := func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
		b := actionkit.New(p)
		file, _ := b.Str("file")
		name, _ := b.Str("name")
		if !b.Has("file") {
			b.Required("file")
		}
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		file = strings.TrimSpace(file)
		if file == "" {
			return model.Fail(model.RetBadRequest, "file is required")
		}
		if _, err := cc.AddCustomFace(ctx, file, strings.TrimSpace(name)); err != nil {
			return hostFailure(err)
		}
		return model.OK(nil)
	}

	del := func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
		b := actionkit.New(p)
		faceID, _ := b.Str("face_id")
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		faceID = strings.TrimSpace(faceID)
		if faceID == "" {
			return model.Fail(model.RetBadRequest, "face_id is required")
		}
		if err := cc.DeleteCustomFace(ctx, faceID); err != nil {
			return hostFailure(err)
		}
		return model.OK(nil)
	}

	modify := func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
		b := actionkit.New(p)
		faceID, _ := b.Str("face_id")
		name, _ := b.Str("name")
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		faceID = strings.TrimSpace(faceID)
		if faceID == "" {
			return model.Fail(model.RetBadRequest, "face_id is required")
		}
		if err := cc.ModifyCustomFace(ctx, faceID, strings.TrimSpace(name)); err != nil {
			return hostFailure(err)
		}
		return model.OK(nil)
	}

	move := func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
		b := actionkit.New(p)
		faceID, _ := b.Str("face_id")
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		faceID = strings.TrimSpace(faceID)
		if faceID == "" {
			return model.Fail(model.RetBadRequest, "face_id is required")
		}
		if err := cc.MoveCustomFaceToFront(ctx, faceID); err != nil {
			return hostFailure(err)
		}
		return model.OK(nil)
	}

	fetch := func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
		b := actionkit.New(p)
		count := b.IntDefault("count", 50, actionkit.Positive(), actionkit.Max(1000))
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		faces, err := cc.FetchCustomFaces(ctx, int(count))
		if err != nil {
			return hostFailure(err)
		}
		return model.OK(faceList(faces))
	}

	detail := func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
		b := actionkit.New(p)
		faceID, _ := b.Str("face_id")
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		faceID = strings.TrimSpace(faceID)
		if faceID == "" {
			return model.Fail(model.RetBadRequest, "face_id is required")
		}
		face, found, err := findFace(ctx, cc, faceID)
		if err != nil {
			return hostFailure(err)
		}
		if !found {
			return model.Fail(model.RetFailed, "custom face not found: %s", faceID)
		}
		return model.OK(facePayload(face))
	}

	return []def{
		{
			doc: Doc{
				Name: "send_custom_face", Category: "表情",
				Summary: "发送收藏表情（emoji 图片），保留动图显示",
				Params: []ParamDoc{
					{Name: "face_id", Type: "string", Required: true, Desc: "收藏表情的 resId 或 32 位 MD5"},
					{Name: "group_id", Type: "integer", Desc: "目标群号；与 user_id 二选一"},
					{Name: "user_id", Type: "integer", Desc: "目标 QQ 号；与 group_id 二选一"},
				},
				Returns: "{ message_id }",
			},
			run: send,
		},
		{
			doc: Doc{
				Name: "add_custom_face", Category: "表情",
				Summary: "收藏一个表情（图片）",
				Params: []ParamDoc{
					{Name: "file", Type: "string", Required: true, Desc: "本地路径、HTTP(S) 地址、Base64 或 Data URI 图片"},
					{Name: "name", Type: "string", Desc: "文件名，缺省从路径推断"},
				},
				Returns: "null",
			},
			run: add,
		},
		{
			doc: Doc{
				Name: "delete_custom_face", Category: "表情",
				Summary: "删除收藏表情",
				Params:  []ParamDoc{{Name: "face_id", Type: "string", Required: true, Desc: "收藏表情的 resId 或 32 位 MD5"}},
				Returns: "null",
			},
			run: del,
		},
		{
			doc: Doc{
				Name: "modify_custom_face", Category: "表情",
				Summary: "修改收藏表情备注",
				Params: []ParamDoc{
					{Name: "face_id", Type: "string", Required: true, Desc: "收藏表情的 resId 或 32 位 MD5"},
					{Name: "name", Type: "string", Desc: "新备注，空串清除备注"},
				},
				Returns: "null",
			},
			run: modify,
		},
		{
			doc: Doc{
				Name: "move_custom_face_to_front", Category: "表情",
				Summary: "把收藏表情移到最前",
				Params:  []ParamDoc{{Name: "face_id", Type: "string", Required: true, Desc: "收藏表情的 resId 或 32 位 MD5"}},
				Returns: "null",
			},
			run: move,
		},
		{
			doc: Doc{
				Name: "fetch_custom_face", Category: "表情",
				Summary: "获取收藏表情列表",
				Params:  []ParamDoc{{Name: "count", Type: "integer", Desc: "数量，默认 50，上限 1000"}},
				Returns: "[{ face_id, md5, url, desc }]",
			},
			run: fetch,
		},
		{
			doc: Doc{
				Name: "fetch_custom_face_detail", Category: "表情",
				Summary: "获取单个收藏表情详情",
				Params:  []ParamDoc{{Name: "face_id", Type: "string", Required: true, Desc: "收藏表情的 resId 或 32 位 MD5"}},
				Returns: "{ face_id, md5, url, desc }",
			},
			run: detail,
		},
	}
}

// findFace resolves a resId or 32-hex md5 against the saved-sticker list.
func findFace(ctx context.Context, cc CustomFaceControl, faceID string) (model.CustomFace, bool, error) {
	faces, err := cc.FetchCustomFaces(ctx, 1000)
	if err != nil {
		return model.CustomFace{}, false, err
	}
	byMD5 := md5HexRE.MatchString(faceID)
	for _, f := range faces {
		if byMD5 {
			if strings.EqualFold(f.MD5, faceID) {
				return f, true, nil
			}
		} else if f.FaceID == faceID {
			return f, true, nil
		}
	}
	return model.CustomFace{}, false, nil
}

func facePayload(f model.CustomFace) map[string]any {
	return map[string]any{"face_id": f.FaceID, "md5": f.MD5, "url": f.URL, "desc": f.Desc}
}

func faceList(faces []model.CustomFace) []map[string]any {
	out := make([]map[string]any, 0, len(faces))
	for _, f := range faces {
		out = append(out, facePayload(f))
	}
	return out
}
