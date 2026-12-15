package actions

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"regexp"
	"strings"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
)

// CustomFaceControl is the optional host capability behind the custom-face
// actions. A host without saved-sticker access simply does not implement it, so
// the actions stay unregistered. AddCustomFace returns the new emoji_id.
type CustomFaceControl interface {
	FetchCustomFaces(ctx context.Context, count int) ([]model.CustomFace, error)
	AddCustomFace(ctx context.Context, source, name string) (string, error)
	DeleteCustomFace(ctx context.Context, faceID string) error
	ModifyCustomFace(ctx context.Context, faceID, name string) error
	MoveCustomFaceToFront(ctx context.Context, faceID string) error
}

// faceIDParam reads canonical emoji_id, falling back to the legacy face_id alias.
func faceIDParam(b *actionkit.Builder) string {
	if id, ok := b.Str("emoji_id"); ok && strings.TrimSpace(id) != "" {
		return strings.TrimSpace(id)
	}
	if id, ok := b.Str("face_id"); ok && strings.TrimSpace(id) != "" {
		return strings.TrimSpace(id)
	}
	return ""
}

var md5HexRE = regexp.MustCompile(`^[0-9a-fA-F]{32}$`)

func customFaceActions(deps Deps) []def {
	cc, ok := deps.(CustomFaceControl)
	if !ok {
		return nil
	}

	sendFace := func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
		b := actionkit.New(p)
		groupID := b.IntDefault("group_id", 0, actionkit.NonNegative())
		userID := b.IntDefault("user_id", 0, actionkit.NonNegative())
		faceID := faceIDParam(b)
		var replyID int32
		replyVal, replySet := b.Int("reply_to", actionkit.AllowNegative())
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		if replySet {
			if replyVal == 0 || replyVal < math.MinInt32 || replyVal > math.MaxInt32 {
				return model.Fail(model.RetBadRequest, "reply_to is out of range")
			}
			replyID = int32(replyVal)
		}
		if (groupID > 0) == (userID > 0) {
			return model.Fail(model.RetBadRequest, "exactly one of group_id and user_id is required")
		}
		if faceID == "" {
			return model.Fail(model.RetBadRequest, "emoji_id is required")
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
		elems := make([]model.Element, 0, 2)
		if replyID != 0 {
			elems = append(elems, model.Element{Type: model.ElemReply, ReplyMsgID: replyID})
		}
		elems = append(elems, model.Element{
			Type: model.ElemMface, EmojiID: face.MD5, Summary: "[动画表情]", FileID: source,
		})
		req := model.SendRequest{Elements: elems}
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
		emojiID, err := cc.AddCustomFace(ctx, file, strings.TrimSpace(name))
		if err != nil {
			return hostFailure(err)
		}
		emojiID = strings.TrimSpace(emojiID)
		return model.OK(map[string]any{"emoji_id": emojiID, "face_id": emojiID})
	}

	del := func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
		b := actionkit.New(p)
		faceID := faceIDParam(b)
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		if faceID == "" {
			return model.Fail(model.RetBadRequest, "emoji_id is required")
		}
		if err := cc.DeleteCustomFace(ctx, faceID); err != nil {
			return hostFailure(err)
		}
		return model.OK(nil)
	}

	modify := func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
		b := actionkit.New(p)
		faceID := faceIDParam(b)
		desc, ok := b.Str("desc")
		if !ok {
			// Legacy callers still send name; read it without advertising it.
			desc, _ = b.Str("name")
		}
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		if faceID == "" {
			return model.Fail(model.RetBadRequest, "emoji_id is required")
		}
		if err := cc.ModifyCustomFace(ctx, faceID, strings.TrimSpace(desc)); err != nil {
			return hostFailure(err)
		}
		return model.OK(nil)
	}

	move := func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
		b := actionkit.New(p)
		faceID := faceIDParam(b)
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		if faceID == "" {
			return model.Fail(model.RetBadRequest, "emoji_id is required")
		}
		if err := cc.MoveCustomFaceToFront(ctx, faceID); err != nil {
			return hostFailure(err)
		}
		return model.OK(nil)
	}

	fetch := func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
		b := actionkit.New(p)
		count := b.IntDefault("count", 50, actionkit.Positive(), actionkit.Max(1000))
		returnType, _ := b.Str("return_type")
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		returnType = strings.ToLower(strings.TrimSpace(returnType))
		if returnType == "" {
			returnType = "url"
		}
		if returnType != "url" && returnType != "id" {
			return model.Fail(model.RetBadRequest, "return_type must be url or id")
		}
		faces, err := cc.FetchCustomFaces(ctx, int(count))
		if err != nil {
			return hostFailure(err)
		}
		out := make([]string, 0, len(faces))
		for _, f := range faces {
			if returnType == "id" {
				out = append(out, f.FaceID)
			} else {
				out = append(out, f.URL)
			}
		}
		return model.OK(out)
	}

	detail := func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
		b := actionkit.New(p)
		faceID := faceIDParam(b)
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		if faceID == "" {
			return model.Fail(model.RetBadRequest, "emoji_id is required")
		}
		face, found, err := findFace(ctx, cc, faceID)
		if err != nil {
			return hostFailure(err)
		}
		if !found {
			return model.Fail(model.RetFailed, "custom face not found: %s", faceID)
		}
		return model.OK([]map[string]any{faceDetail(face)})
	}

	return []def{
		{
			doc: Doc{
				Name: "send_custom_face", Category: "表情",
				Summary: "发送收藏表情（emoji 图片），保留动图显示",
				Params: []ParamDoc{
					{Name: "emoji_id", Type: "string", Required: true, Desc: "收藏表情的 emoji_id（resId）或 32 位 MD5"},
					{Name: "group_id", Type: "integer", Desc: "目标群号；与 user_id 二选一"},
					{Name: "user_id", Type: "integer", Desc: "目标 QQ 号；与 group_id 二选一"},
					{Name: "reply_to", Type: "integer", Desc: "可选回复消息 ID"},
				},
				Returns: "{ message_id }",
			},
			run: sendFace,
		},
		{
			doc: Doc{
				Name: "add_custom_face", Category: "表情",
				Summary: "收藏一个表情（图片）",
				Params: []ParamDoc{
					{Name: "file", Type: "string", Required: true, Desc: "本地路径、HTTP(S) 地址、Base64 或 Data URI 图片"},
					{Name: "name", Type: "string", Desc: "文件名，缺省从路径推断"},
				},
				Returns: "{ emoji_id, face_id }",
			},
			run: add,
		},
		{
			doc: Doc{
				Name: "delete_custom_face", Category: "表情",
				Summary: "删除收藏表情",
				Params:  []ParamDoc{{Name: "emoji_id", Type: "string", Required: true, Desc: "收藏表情的 emoji_id（resId）或 32 位 MD5"}},
				Returns: "null",
			},
			run: del,
		},
		{
			doc: Doc{
				Name: "modify_custom_face", Category: "表情",
				Summary: "修改收藏表情备注",
				Params: []ParamDoc{
					{Name: "emoji_id", Type: "string", Required: true, Desc: "收藏表情的 emoji_id（resId）或 32 位 MD5"},
					{Name: "desc", Type: "string", Desc: "新备注，空串清除备注"},
				},
				Returns: "null",
			},
			run: modify,
		},
		{
			doc: Doc{
				Name: "move_custom_face_to_front", Category: "表情",
				Summary: "把收藏表情移到最前",
				Params:  []ParamDoc{{Name: "emoji_id", Type: "string", Required: true, Desc: "收藏表情的 emoji_id（resId）或 32 位 MD5"}},
				Returns: "null",
			},
			run: move,
		},
		{
			doc: Doc{
				Name: "fetch_custom_face", Category: "表情",
				Summary: "获取收藏表情列表",
				Params: []ParamDoc{
					{Name: "count", Type: "integer", Desc: "数量，默认 50，上限 1000"},
					{Name: "return_type", Type: "string", Desc: "返回类型：url（默认，图片地址）或 id（emoji_id）"},
				},
				Returns: "string[]",
			},
			run: fetch,
		},
		{
			doc: Doc{
				Name: "fetch_custom_face_detail", Category: "表情",
				Summary: "获取收藏表情详情",
				Params:  []ParamDoc{{Name: "emoji_id", Type: "string", Required: true, Desc: "收藏表情的 emoji_id（resId）或 32 位 MD5"}},
				Returns: "[{ emoji_id, resId, url, md5, desc }]",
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

// faceDetail projects one native sticker entry into the detail array element.
func faceDetail(f model.CustomFace) map[string]any {
	// Native resId is the emoji_id callers pass back; keep both spellings.
	return map[string]any{
		"emoji_id": f.FaceID,
		"resId":    f.FaceID,
		"url":      f.URL,
		"md5":      f.MD5,
		"desc":     f.Desc,
	}
}
