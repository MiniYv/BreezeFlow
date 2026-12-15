package actions

// group_admin.go — OneBot v11 group management actions backed by the host.

import (
	"context"
	"encoding/json"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
)

// maxBanSeconds caps a ban duration so it fits the int32 the host wants.
const maxBanSeconds = 1<<31 - 1

// typedGroupRequestDeps knows the OneBot request type/sub_type a flag came from.
type typedGroupRequestDeps interface {
	HandleGroupRequestTyped(context.Context, string, string, string, bool, string) error
}

func groupActions(deps Deps) []def {
	return []def{
		{
			doc: Doc{
				Name: "set_group_kick", Category: "群管理", Summary: "踢出群成员",
				Params: []ParamDoc{
					{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
					{Name: "user_id", Type: "integer", Required: true, Desc: "被踢的 QQ 号"},
					{Name: "reject_add_request", Type: "boolean", Desc: "是否拒绝此人再次加群，默认 false"},
				},
				Returns: "null",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				groupID, _ := b.Int("group_id", actionkit.Positive())
				userID, _ := b.Int("user_id", actionkit.Positive())
				if !b.Has("group_id") {
					b.Required("group_id")
				}
				if !b.Has("user_id") {
					b.Required("user_id")
				}
				reject := b.BoolDefault("reject_add_request", false)
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				if err := deps.KickMember(ctx, groupID, userID, reject); err != nil {
					return hostFailure(err)
				}
				return model.OK(nil)
			},
		},
		{
			doc: Doc{
				Name: "set_group_ban", Category: "群管理", Summary: "禁言群成员，duration 为 0 表示解禁",
				Params: []ParamDoc{
					{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
					{Name: "user_id", Type: "integer", Required: true, Desc: "被禁言的 QQ 号"},
					{Name: "duration", Type: "integer", Desc: "禁言时长（秒），0 表示解除禁言"},
				},
				Returns: "null",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				groupID, _ := b.Int("group_id", actionkit.Positive())
				userID, _ := b.Int("user_id", actionkit.Positive())
				if !b.Has("group_id") {
					b.Required("group_id")
				}
				if !b.Has("user_id") {
					b.Required("user_id")
				}
				duration := b.IntDefault("duration", 0, actionkit.NonNegative(), actionkit.Max(maxBanSeconds))
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				if err := deps.BanMember(ctx, groupID, userID, int32(duration)); err != nil {
					return hostFailure(err)
				}
				return model.OK(nil)
			},
		},
		{
			doc: Doc{
				Name: "set_group_whole_ban", Category: "群管理", Summary: "开启或关闭全员禁言",
				Params: []ParamDoc{
					{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
					{Name: "enable", Type: "boolean", Required: true, Desc: "true 开启，false 关闭"},
				},
				Returns: "null",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				groupID, _ := b.Int("group_id", actionkit.Positive())
				if !b.Has("group_id") {
					b.Required("group_id")
				}
				enable := b.BoolDefault("enable", false)
				if !b.Has("enable") {
					b.Required("enable")
				}
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				if err := deps.WholeBan(ctx, groupID, enable); err != nil {
					return hostFailure(err)
				}
				return model.OK(nil)
			},
		},
		{
			doc: Doc{
				Name: "set_group_name", Category: "群管理", Summary: "修改群名称",
				Params: []ParamDoc{
					{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
					{Name: "group_name", Type: "string", Required: true, Desc: "新群名"},
				},
				Returns: "null",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				groupID, _ := b.Int("group_id", actionkit.Positive())
				name, _ := b.Str("group_name")
				if !b.Has("group_id") {
					b.Required("group_id")
				}
				if !b.Has("group_name") {
					b.Required("group_name")
				}
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				if name == "" {
					return model.Fail(model.RetBadRequest, "group_name is required")
				}
				if err := deps.RenameGroup(ctx, groupID, name); err != nil {
					return hostFailure(err)
				}
				return model.OK(nil)
			},
		},
		{
			doc: Doc{
				Name: "set_group_admin", Category: "群管理", Summary: "设置或取消群管理员",
				Params: []ParamDoc{
					{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
					{Name: "user_id", Type: "integer", Required: true, Desc: "目标 QQ 号"},
					{Name: "enable", Type: "boolean", Required: true, Desc: "true 设为管理，false 取消"},
				},
				Returns: "null",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				groupID, _ := b.Int("group_id", actionkit.Positive())
				userID, _ := b.Int("user_id", actionkit.Positive())
				if !b.Has("group_id") {
					b.Required("group_id")
				}
				if !b.Has("user_id") {
					b.Required("user_id")
				}
				enable := b.BoolDefault("enable", false)
				if !b.Has("enable") {
					b.Required("enable")
				}
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				if err := deps.SetGroupAdmin(ctx, groupID, userID, enable); err != nil {
					return hostFailure(err)
				}
				return model.OK(nil)
			},
		},
		{
			doc: Doc{
				Name: "set_group_leave", Category: "群管理", Summary: "退出群聊，群主可解散",
				Params: []ParamDoc{
					{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
					{Name: "is_dismiss", Type: "boolean", Desc: "是否解散群，默认 false"},
				},
				Returns: "null",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				groupID, _ := b.Int("group_id", actionkit.Positive())
				if !b.Has("group_id") {
					b.Required("group_id")
				}
				dismiss := b.BoolDefault("is_dismiss", false)
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				if err := deps.LeaveGroup(ctx, groupID, dismiss); err != nil {
					return hostFailure(err)
				}
				return model.OK(nil)
			},
		},
		{
			doc: Doc{
				Name: "set_group_add_request", Category: "群管理", Summary: "处理加群请求，flag 来自事件",
				Params: []ParamDoc{
					{Name: "flag", Type: "string", Required: true, Desc: "加群请求的 flag"},
					{Name: "approve", Type: "boolean", Required: true, Desc: "true 同意，false 拒绝"},
					{Name: "reason", Type: "string", Desc: "拒绝理由，可选"},
					{Name: "type", Type: "string", Desc: "请求类型：add 加群请求，invite 邀请"},
					{Name: "sub_type", Type: "string", Desc: "请求子类型：add、approve、invite"},
				},
				Returns: "null",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				flag, _ := b.Str("flag")
				approve := b.BoolDefault("approve", false)
				reason, _ := b.Str("reason")
				reqType, _ := b.Str("type")
				subType, _ := b.Str("sub_type")
				if !b.Has("flag") {
					b.Required("flag")
				}
				if !b.Has("approve") {
					b.Required("approve")
				}
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				if flag == "" {
					return model.Fail(model.RetBadRequest, "flag is required")
				}
				var err error
				if typed, ok := deps.(typedGroupRequestDeps); ok {
					err = typed.HandleGroupRequestTyped(ctx, flag, reqType, subType, approve, reason)
				} else {
					// The flag already encodes the native notice type, so flag-only hosts stay valid.
					err = deps.HandleGroupRequest(ctx, flag, approve, reason)
				}
				if err != nil {
					return hostFailure(err)
				}
				return model.OK(nil)
			},
		},
		{
			doc: Doc{
				Name: "set_group_card", Category: "群管理", Summary: "设置群成员名片",
				Params: []ParamDoc{
					{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
					{Name: "user_id", Type: "integer", Required: true, Desc: "目标 QQ 号"},
					{Name: "card", Type: "string", Required: true, Desc: "新名片，空串表示清除"},
				},
				Returns: "null",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				groupID, _ := b.Int("group_id", actionkit.Positive())
				userID, _ := b.Int("user_id", actionkit.Positive())
				if !b.Has("group_id") {
					b.Required("group_id")
				}
				if !b.Has("user_id") {
					b.Required("user_id")
				}
				card, _ := b.Str("card")
				if !b.Has("card") {
					b.Required("card")
				}
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				if err := deps.SetMemberCard(ctx, groupID, userID, card); err != nil {
					return hostFailure(err)
				}
				return model.OK(nil)
			},
		},
	}
}
