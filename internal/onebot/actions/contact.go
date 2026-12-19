package actions

// contact.go — OneBot v11 contact queries: friends, groups, group members.

import (
	"context"
	"encoding/json"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
)

func contactActions(deps Deps) []def {
	return []def{
		{
			doc: Doc{
				Name: "get_friend_list", Category: "账号",
				Summary: "好友列表",
				Returns: "[{ user_id, nickname, remark }]",
			},
			run: func(ctx context.Context, _ map[string]json.RawMessage) model.ActionResult {
				list, err := deps.Friends(ctx)
				if err != nil {
					return hostFailure(err)
				}
				out := make([]map[string]any, 0, len(list))
				for _, f := range list {
					out = append(out, map[string]any{
						"user_id": f.UIN, "nickname": f.Nickname, "remark": f.Remark,
					})
				}
				return model.OK(out)
			},
		},
		{
			doc: Doc{
				Name: "get_group_list", Category: "账号",
				Summary: "群列表",
				Params:  []ParamDoc{{Name: "no_cache", Type: "boolean", Desc: "不使用缓存"}},
				Returns: "[{ group_id, group_name, member_count, max_member_count }]",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				force := b.BoolDefault("no_cache", false)
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				list, err := deps.Groups(ctx, force)
				if err != nil {
					return hostFailure(err)
				}
				out := make([]map[string]any, 0, len(list))
				for _, g := range list {
					out = append(out, groupPayload(g))
				}
				return model.OK(out)
			},
		},
		{
			doc: Doc{
				Name: "get_group_info", Category: "账号",
				Summary: "群信息",
				Params: []ParamDoc{
					{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
					{Name: "no_cache", Type: "boolean", Desc: "不使用缓存"},
				},
				Returns: "{ group_id, group_name, member_count, max_member_count }",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				groupID, _ := b.Int("group_id", actionkit.Positive())
				if !b.Has("group_id") {
					b.Required("group_id")
				}
				force := b.BoolDefault("no_cache", false)
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				list, err := deps.Groups(ctx, force)
				if err != nil {
					return hostFailure(err)
				}
				for _, g := range list {
					if g.Code == groupID {
						return model.OK(groupPayload(g))
					}
				}
				if !force {
					if refreshed, rerr := deps.Groups(ctx, true); rerr == nil {
						for _, g := range refreshed {
							if g.Code == groupID {
								return model.OK(groupPayload(g))
							}
						}
					}
				}
				return model.Fail(model.RetFailed, "group not found: %d", groupID)
			},
		},
		{
			doc: Doc{
				Name: "get_group_member_list", Category: "账号",
				Summary: "群成员列表",
				Params:  []ParamDoc{{Name: "group_id", Type: "integer", Required: true, Desc: "群号"}},
				Returns: "[{ group_id, user_id, nickname, card, sex, age, join_time, last_sent_time, level, role }]",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				groupID, _ := b.Int("group_id", actionkit.Positive())
				if !b.Has("group_id") {
					b.Required("group_id")
				}
				force := b.BoolDefault("no_cache", false)
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				list, err := deps.GroupMembers(ctx, groupID, force)
				if err != nil {
					return hostFailure(err)
				}
				out := make([]map[string]any, 0, len(list))
				for _, m := range list {
					out = append(out, memberPayload(groupID, m))
				}
				return model.OK(out)
			},
		},
		{
			doc: Doc{
				Name: "get_group_member_info", Category: "账号",
				Summary: "群成员信息",
				Params: []ParamDoc{
					{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
					{Name: "user_id", Type: "integer", Required: true, Desc: "QQ 号"},
					{Name: "no_cache", Type: "boolean", Desc: "不使用缓存"},
				},
				Returns: "{ group_id, user_id, nickname, card, sex, age, area, join_time, last_sent_time, level, role, unfriendly, title, title_expire_time, card_changeable }",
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
				force := b.BoolDefault("no_cache", false)
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				m, err := deps.GroupMember(ctx, groupID, userID, force)
				if err != nil {
					// A caller may ask for someone who is not in the group (an at
					// target from another chat). Answer minimally instead of failing,
					// or the consumer drops the whole segment.
					nick, _ := deps.UserNick(ctx, userID)
					return model.OK(map[string]any{
						"group_id": groupID, "user_id": userID, "nickname": nick,
						"card": "", "sex": "unknown", "age": 0, "area": "",
						"join_time": 0, "last_sent_time": 0, "level": 0,
						"role": "member", "unfriendly": false, "title": "",
						"title_expire_time": 0, "card_changeable": false,
					})
				}
				return model.OK(memberPayload(groupID, m))
			},
		},
	}
}

// groupPayload projects one group into the OneBot v11 shape.
func groupPayload(g model.Group) map[string]any {
	return map[string]any{
		"group_id":         g.Code,
		"group_name":       g.Name,
		"member_count":     g.MemberCount,
		"max_member_count": g.MaxMember,
	}
}

// memberPayload projects one member into the OneBot shape.
func memberPayload(groupID int64, m model.GroupMember) map[string]any {
	return map[string]any{
		"group_id":          groupID,
		"user_id":           m.UIN,
		"nickname":          m.Nickname,
		"card":              m.Card,
		"sex":               m.Sex,
		"age":               m.Age,
		"area":              m.Area,
		"join_time":         m.JoinTime,
		"last_sent_time":    m.LastSentTime,
		"level":             m.Level,
		"role":              m.Role,
		"unfriendly":        m.Unfriendly,
		"title":             m.Title,
		"title_expire_time": m.TitleExpire,
		"card_changeable":   m.CardChangeable,
	}
}
