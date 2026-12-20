package actions

import (
	"context"
	"encoding/json"
	"fmt"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
)

func infoActions(deps Deps) []def {
	return []def{
		{
			doc: Doc{
				Name: "get_login_info", Category: "信息", Summary: "当前登录账号的 uin、昵称与头像",
				Returns: "{ user_id, nickname, avatar }",
			},
			run: func(_ context.Context, _ map[string]json.RawMessage) model.ActionResult {
				uin, nick := deps.Identity()
				return model.OK(map[string]any{
					"user_id":  uin,
					"nickname": nick,
					"avatar":   avatarURL(uin),
				})
			},
		},
		{
			doc: Doc{
				Name: "get_status", Category: "信息",
				Summary: "运行状态：online 是否在线，good 会话是否健康，time 实例运行秒数",
				Returns: "{ online, good, time }",
			},
			run: func(_ context.Context, _ map[string]json.RawMessage) model.ActionResult {
				online, good, up := deps.Runtime()
				return model.OK(statusPayload{Online: online, Good: good, Time: up})
			},
		},
		{
			doc: Doc{
				Name: "get_version_info", Category: "信息", Summary: "实现与协议版本",
				Returns: "{ app_name, app_version, protocol_version }",
			},
			run: func(_ context.Context, _ map[string]json.RawMessage) model.ActionResult {
				return model.OK(map[string]any{
					"app_name":         "BreezeFlow",
					"app_version":      deps.AppVersion(),
					"protocol_version": "v11",
				})
			},
		},
		{
			doc: Doc{
				Name: "bf_list_actions", Category: "调试",
				Summary: "列出全部动作及其参数定义，供外部适配层动态构建工具表",
				Returns: "{ actions: [{name, category, summary, type, params, returns}] }",
			},
			run: func(_ context.Context, _ map[string]json.RawMessage) model.ActionResult {
				return model.OK(map[string]any{"actions": annotateActionCatalog(actionCatalog(deps))})
			},
		},
		{
			doc: Doc{
				Name: "bf_api_type", Category: "调试",
				Summary: "查询一个动作是 OneBot v11 标准还是 BreezeFlow 扩展",
				Params:  []ParamDoc{{Name: "action", Type: "string", Required: true, Desc: "动作名"}},
				Returns: "{ action, type: onebot|bf, known }",
			},
			run: func(_ context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				name, _ := b.Str("action")
				if !b.Has("action") {
					b.Required("action")
				}
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				if name == "" {
					return model.Fail(model.RetBadRequest, "action: is required")
				}
				if !deps.HasAction(name) {
					return model.Fail(model.RetUnknownAction, "unknown action: %s", name)
				}
				return model.OK(map[string]any{
					"action": name,
					"type":   APIKind(name),
					"known":  true,
				})
			},
		},
		{
			doc: Doc{
				Name: "can_send_image", Category: "信息", Summary: "是否支持发送图片",
				Returns: "{ yes }",
			},
			run: func(_ context.Context, _ map[string]json.RawMessage) model.ActionResult {
				return model.OK(map[string]any{"yes": true})
			},
		},
		{
			doc: Doc{
				Name: "can_send_record", Category: "信息", Summary: "是否支持发送语音",
				Returns: "{ yes }",
			},
			run: func(_ context.Context, _ map[string]json.RawMessage) model.ActionResult {
				return model.OK(map[string]any{"yes": true})
			},
		},
	}
}

type statusPayload struct {
	Online bool  `json:"online"`
	Good   bool  `json:"good"`
	Time   int64 `json:"time"`
}

// avatarURL is QQ's public avatar CDN, the same endpoint the panel's avatar
// route uses. It is derivable from the uin alone, so get_login_info always has
// a valid picture URL without depending on any slow profile walk.
func avatarURL(uin int64) string {
	if uin <= 0 {
		return ""
	}
	return fmt.Sprintf("https://q1.qlogo.cn/g?b=qq&nk=%d&s=100", uin)
}
