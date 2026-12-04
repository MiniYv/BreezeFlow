package actions

import (
	"context"
	"encoding/json"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
)

type qqAvatarDeps interface {
	SetQQAvatar(context.Context, string) error
}

func profileActions(deps Deps) []def {
	return []def{{
		doc: Doc{Name: "set_qq_avatar", Category: "账号", Summary: "修改 QQ 账号头像", Params: []ParamDoc{{Name: "file", Type: "string", Required: true, Desc: "本地路径、HTTP(S) 地址、Base64 或 Data URI 图片"}}, Returns: "null"},
		run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
			b := actionkit.New(p)
			path, _ := b.Str("file")
			if !b.Has("file") {
				b.Required("file")
			}
			if b.Failed() {
				return model.Fail(model.RetBadRequest, "%s", b.Error())
			}
			avatar, ok := deps.(qqAvatarDeps)
			if !ok {
				return model.Fail(model.RetFailed, "当前消息源不支持修改 QQ 头像")
			}
			if err := avatar.SetQQAvatar(ctx, path); err != nil {
				return model.Fail(model.RetFailed, "修改 QQ 头像失败: %v", err)
			}
			return model.OK(nil)
		},
	}}
}
