package actions

// profile_status.go — presence and profile mutations backed by the host.
//
// Each action type-asserts deps to a narrow capability interface so a host can
// support a subset without claiming the rest. A host that lacks one reports
// "unsupported", the same contract set_qq_avatar already uses.

import (
	"context"
	"encoding/json"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
)

// onlineClientsDeps reads the logged-in account's online device snapshot.
type onlineClientsDeps interface {
	OnlineClients(context.Context) ([]map[string]any, error)
}

// onlineClientsNoCacheDeps forces a fresh device snapshot when the source caches it.
type onlineClientsNoCacheDeps interface {
	OnlineClientsNoCache(context.Context, bool) ([]map[string]any, error)
}

// onlineStatusDeps sets the presence status (10 online, 40 invisible, ...).
type onlineStatusDeps interface {
	SetOnlineStatus(context.Context, int, int, int) error
}

// inputStatusDeps shows or clears a "typing" hint in one conversation. chatType
// is 1 for a private chat and 2 for a group; peer is the target account or group
// number.
type inputStatusDeps interface {
	SetInputStatus(context.Context, int, int64, int) error
}

// longNickDeps updates the personal signature (long nickname).
type longNickDeps interface {
	SetSelfLongNick(context.Context, string) error
}

// qqProfileDeps updates profile fields. Empty strings and sex -1 mean "leave
// unchanged"; sex 0/1/2 are unknown/male/female.
type qqProfileDeps interface {
	SetQQProfile(context.Context, string, string, int, string) error
}

// sexMax is the highest value set_qq_profile accepts for sex (0 unknown, 1 male,
// 2 female). -1 is the internal "unchanged" sentinel, never accepted from a caller.
const sexMax = 2

func profileStatusActions(deps Deps) []def {
	return []def{
		{
			doc: Doc{
				Name: "get_online_clients", Category: "账号", Summary: "获取当前账号的在线客户端列表",
				Params: []ParamDoc{
					{Name: "no_cache", Type: "boolean", Desc: "忽略缓存强制向 QQ 重新查询，默认 false"},
				},
				Returns: `{"clients": [{"app_id": int, "device_name": string, "device_kind": string}]}`,
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				noCache := b.BoolDefault("no_cache", false)
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				h, ok := deps.(onlineClientsDeps)
				if !ok {
					return model.Fail(model.RetFailed, "当前消息源不支持查询在线客户端")
				}
				var (
					clients []map[string]any
					err     error
				)
				if noCache {
					if nc, ok := deps.(onlineClientsNoCacheDeps); ok {
						clients, err = nc.OnlineClientsNoCache(ctx, true)
					} else {
						// Sources without a device cache always answer live queries.
						clients, err = h.OnlineClients(ctx)
					}
				} else {
					clients, err = h.OnlineClients(ctx)
				}
				if err != nil {
					return hostFailure(err)
				}
				if clients == nil {
					clients = []map[string]any{}
				}
				return model.OK(map[string]any{"clients": clients})
			},
		},
		{
			doc: Doc{
				Name: "set_online_status", Category: "账号", Summary: "设置在线状态",
				Params: []ParamDoc{
					{Name: "status", Type: "integer", Required: true, Desc: "状态码：10 在线、30 离开、40 隐身、50 忙碌、60 Q我吧、70 勿扰"},
					{Name: "ext_status", Type: "integer", Desc: "扩展状态码（听歌中/学习中等），默认 0"},
					{Name: "battery_status", Type: "integer", Desc: "电量状态 0-100，默认 100"},
				},
				Returns: "null",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				status, _ := b.Int("status", actionkit.Positive())
				if !b.Has("status") {
					b.Required("status")
				}
				ext := b.IntDefault("ext_status", 0, actionkit.NonNegative())
				battery := b.IntDefault("battery_status", 100, actionkit.NonNegative(), actionkit.Max(100))
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				h, ok := deps.(onlineStatusDeps)
				if !ok {
					return model.Fail(model.RetFailed, "当前消息源不支持设置在线状态")
				}
				if err := h.SetOnlineStatus(ctx, int(status), int(ext), int(battery)); err != nil {
					return hostFailure(err)
				}
				return model.OK(nil)
			},
		},
		{
			doc: Doc{
				Name: "set_input_status", Category: "账号", Summary: "设置输入状态（正在输入）",
				Params: []ParamDoc{
					{Name: "user_id", Type: "integer", Desc: "私聊对象的 QQ 号（与 group_id 二选一）"},
					{Name: "group_id", Type: "integer", Desc: "群号（与 user_id 二选一）"},
					{Name: "event_type", Type: "integer", Desc: "事件类型，1 正在输入，默认 1"},
				},
				Returns: "null",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				userID, _ := b.Int("user_id", actionkit.Positive())
				groupID, _ := b.Int("group_id", actionkit.Positive())
				eventType := b.IntDefault("event_type", 1, actionkit.Positive())
				b.ExactlyOne("user_id", "group_id")
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				chatType, peer := 1, userID
				if b.Has("group_id") {
					chatType, peer = 2, groupID
				}
				h, ok := deps.(inputStatusDeps)
				if !ok {
					return model.Fail(model.RetFailed, "当前消息源不支持设置输入状态")
				}
				if err := h.SetInputStatus(ctx, chatType, peer, int(eventType)); err != nil {
					return hostFailure(err)
				}
				return model.OK(nil)
			},
		},
		{
			doc: Doc{
				Name: "set_self_longnick", Category: "账号", Summary: "设置个性签名（长昵称）",
				Params:  []ParamDoc{{Name: "longNick", Type: "string", Required: true, Desc: "新的个性签名内容，空串表示清除"}},
				Returns: "null",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				longnick, ok := b.Str("longNick")
				if !ok {
					// Legacy callers still send longnick; read it without advertising it.
					longnick, ok = b.Str("longnick")
				}
				if !ok {
					b.Required("longNick")
				}
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				h, ok := deps.(longNickDeps)
				if !ok {
					return model.Fail(model.RetFailed, "当前消息源不支持设置个性签名")
				}
				if err := h.SetSelfLongNick(ctx, longnick); err != nil {
					return hostFailure(err)
				}
				return model.OK(nil)
			},
		},
		{
			doc: Doc{
				Name: "set_qq_profile", Category: "账号", Summary: "设置 QQ 资料（昵称、性别、签名、生日）",
				Params: []ParamDoc{
					{Name: "nickname", Type: "string", Desc: "新昵称"},
					{Name: "personal_note", Type: "string", Desc: "个性签名"},
					{Name: "sex", Type: "integer", Desc: "性别：0 未知、1 男、2 女"},
					{Name: "birthday", Type: "string", Desc: "生日 YYYY-MM-DD"},
				},
				Returns: "null",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				nickname, _ := b.Str("nickname")
				note, _ := b.Str("personal_note")
				birthday, _ := b.Str("birthday")
				sex := -1
				if v, ok := b.Int("sex", actionkit.NonNegative(), actionkit.Max(sexMax)); ok {
					sex = int(v)
				}
				if !b.Has("nickname") && !b.Has("personal_note") && !b.Has("sex") && !b.Has("birthday") {
					b.Required("nickname")
				}
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				h, ok := deps.(qqProfileDeps)
				if !ok {
					return model.Fail(model.RetFailed, "当前消息源不支持修改 QQ 资料")
				}
				if err := h.SetQQProfile(ctx, nickname, note, sex, birthday); err != nil {
					return hostFailure(err)
				}
				return model.OK(nil)
			},
		},
	}
}
