package actions

// contact.go — OneBot v11 contact queries: friends, groups, group members.

import (
	"context"
	"encoding/json"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
)

// friendListOptionsDeps passes the friend-list flags to the host.
type friendListOptionsDeps interface {
	FriendsWithOptions(ctx context.Context, withProfile, noCache bool) ([]model.Friend, error)
}

func contactActions(deps Deps) []def {
	return []def{
		{
			doc: Doc{
				Name: "get_friend_list", Category: "账号",
				Summary: "好友列表",
				Params: []ParamDoc{
					{Name: "with_profile", Type: "boolean", Desc: "补查好友资料，默认 false"},
					{Name: "no_cache", Type: "boolean", Desc: "忽略缓存强制向 QQ 重新拉取，默认 false"},
				},
				Returns: "[{ user_id, nickname, remark, category_id, long_nick, sex, age, level, birthday_year, birthday_month, birthday_day, country, province, city, is_qq_vip, is_vip, is_years_vip, vip_level, privilege_icons, qid, login_days, categoryId, categroyName }]",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				withProfile := b.BoolDefault("with_profile", false)
				noCache := b.BoolDefault("no_cache", false)
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				var list []model.Friend
				var err error
				if opt, ok := deps.(friendListOptionsDeps); ok {
					list, err = opt.FriendsWithOptions(ctx, withProfile, noCache)
				} else {
					list, err = deps.Friends(ctx)
				}
				if err != nil {
					return hostFailure(err)
				}
				out := make([]map[string]any, 0, len(list))
				for _, f := range list {
					out = append(out, friendPayload(f))
				}
				return model.OK(out)
			},
		},
		{
			doc: Doc{
				Name: "get_group_list", Category: "账号",
				Summary: "群列表",
				Params: []ParamDoc{
					{Name: "no_cache", Type: "boolean", Desc: "忽略缓存强制向 QQ 重新拉取，默认 false"},
				},
				Returns: "[{ group_id, group_name, member_count, max_member_count, group_remark, group_create_time, group_level, group_memo, group_description, group_all_shut }]",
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
					out = append(out, map[string]any{
						"group_id":          g.Code,
						"group_name":        g.Name,
						"member_count":      g.MemberCount,
						"max_member_count":  g.MaxMemberCount,
						"group_remark":      g.Remark,
						"group_create_time": g.CreateTime,
						"group_level":       g.GroupLevel,
						"group_memo":        g.GroupMemo,
						"group_description": g.GroupDescription,
						"group_all_shut":    g.GroupAllShut,
					})
				}
				return model.OK(out)
			},
		},
		{
			doc: Doc{
				Name: "get_group_member_list", Category: "账号",
				Summary: "群成员列表",
				Params: []ParamDoc{
					{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
					{Name: "no_cache", Type: "boolean", Desc: "忽略缓存强制向 QQ 重新拉取，默认 false"},
				},
				Returns: "[{ group_id, user_id, nickname, card, sex, age, area, join_time, last_sent_time, level, role, unfriendly, title, title_expire_time, card_changeable, is_robot, shut_up_timestamp, qq_level, qage }]",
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
				Returns: "{ group_id, user_id, nickname, card, sex, age, area, join_time, last_sent_time, level, role, unfriendly, title, title_expire_time, card_changeable, is_robot, shut_up_timestamp, qq_level, qage }",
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
						"is_robot": false, "shut_up_timestamp": int64(0),
						"qq_level": int32(0), "qage": int32(0),
					})
				}
				return model.OK(memberPayload(groupID, m))
			},
		},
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
		"is_robot":          m.IsRobot,
		"shut_up_timestamp": m.ShutUpTimestamp,
		"qq_level":          m.QQLevel,
		"qage":              m.Qage,
	}
}

// friendPayload projects one friend with the public profile fields.
func friendPayload(f model.Friend) map[string]any {
	icons := f.PrivilegeIcons
	if icons == nil {
		icons = map[string]any{"jump_url": "", "open": []map[string]any{}, "closed": []map[string]any{}}
	}
	categoryID := f.CategoryID
	return map[string]any{
		"user_id":         f.UIN,
		"nickname":        f.Nickname,
		"remark":          f.Remark,
		"category_id":     categoryID,
		"categoryId":      categoryID,
		"categroyName":    f.CategoryName,
		"long_nick":       f.LongNick,
		"sex":             f.Sex,
		"age":             f.Age,
		"level":           f.Level,
		"birthday_year":   f.BirthdayYear,
		"birthday_month":  f.BirthdayMonth,
		"birthday_day":    f.BirthdayDay,
		"country":         f.Country,
		"province":        f.Province,
		"city":            f.City,
		"is_qq_vip":       f.IsQQVip,
		"is_vip":          f.IsVip,
		"is_years_vip":    f.IsYearsVip,
		"vip_level":       f.VipLevel,
		"privilege_icons": icons,
		"qid":             f.Qid,
		"login_days":      f.LoginDays,
	}
}
