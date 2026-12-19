package actions

// user.go — actions that touch a person rather than a conversation: a nudge and
// a profile like. Both address a QQ number; the host converts it to the uid the
// protocol wants, because a caller should not have to know about uids.

import (
	"context"
	"encoding/json"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
)

// strangerInfoDeps is the optional capability that fills a stranger's real sex
// and age. A source without it still answers nick plus an unknown sex.
type strangerInfoDeps interface {
	StrangerInfo(ctx context.Context, uin int64) (model.StrangerInfo, error)
}

// likeMaxTimes bounds one like request. Measured on this build: 20 is accepted,
// 21 answers result=1001 "点赞数无效", so the per-request cap is QQ's, not ours.
// The daily total is separate and larger; it surfaces as a smaller succ_count.
const likeMaxTimes = 20

func userActions(deps Deps) []def {
	return []def{
		{
			doc: Doc{
				Name: "get_stranger_info", Category: "用户", Summary: "获取陌生人信息",
				Params: []ParamDoc{
					{Name: "user_id", Type: "integer", Required: true, Desc: "QQ 号"},
					{Name: "no_cache", Type: "boolean", Desc: "忽略缓存（当前总是实时查询）"},
				},
				Returns: "{ user_id, nickname, sex, age, uid, qid, remark, long_nick, level, qq_level, qqLevel, reg_time, birthday_year, birthday_month, birthday_day, country, province, city, is_vip, is_years_vip, vip_level, is_qq_vip }",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				uin, _ := b.Int("user_id", actionkit.Positive())
				if !b.Has("user_id") {
					b.Required("user_id")
				}
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				nick, _ := deps.UserNick(ctx, uin)
				sex, age := "unknown", 0
				info := model.StrangerInfo{}
				if s, ok := deps.(strangerInfoDeps); ok {
					if got, err := s.StrangerInfo(ctx, uin); err == nil {
						if got.Nickname != "" {
							nick = got.Nickname
						}
						sex, age = got.Sex, int(got.Age)
						info = got
					}
				}
				qqLevel := info.QQLevel
				if qqLevel == 0 {
					qqLevel = info.Level
				}
				return model.OK(map[string]any{
					"user_id": uin, "nickname": nick, "sex": sex, "age": age,
					"uid": info.UID, "qid": info.Qid, "remark": info.Remark,
					"long_nick": info.LongNick, "level": qqLevel,
					"qq_level": qqLevel, "qqLevel": qqLevel,
					"reg_time":      info.RegTime,
					"birthday_year": info.BirthdayYear, "birthday_month": info.BirthdayMonth,
					"birthday_day": info.BirthdayDay,
					"country": info.Country, "province": info.Province, "city": info.City,
					"is_vip":       info.IsVip, "is_years_vip": info.IsYearsVip,
					"vip_level": info.VipLevel, "is_qq_vip": info.IsQQVip,
				})
			},
		},
		{
			doc: Doc{
				Name: "send_poke", Category: "用户",
				Summary: "戳一戳：群里戳某个成员，或私聊戳对方",
				Params: []ParamDoc{
					{Name: "user_id", Type: "integer", Desc: "被戳的 QQ 号；群聊时必填"},
					{Name: "group_id", Type: "integer", Desc: "群号，填了就是群聊戳一戳"},
					{Name: "target_id", Type: "integer", Desc: "被戳的人，默认同 user_id"},
				},
				Returns: "null",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				return runSendPoke(ctx, deps, p)
			},
		},
		{
			doc: Doc{
				Name: "send_like", Category: "用户",
				Summary: "给某人的资料页点赞",
				Params: []ParamDoc{
					{Name: "user_id", Type: "integer", Required: true, Desc: "被点赞的 QQ 号"},
					{Name: "times", Type: "integer", Desc: "点赞数，默认 1，上限 10"},
				},
				Returns: "{ succ_count }",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				return runSendLike(ctx, deps, p)
			},
		},
	}
}

func runSendPoke(ctx context.Context, deps Deps, p map[string]json.RawMessage) model.ActionResult {
	b := actionkit.New(p)
	groupID := b.IntDefault("group_id", 0, actionkit.NonNegative())
	userID := b.IntDefault("user_id", 0, actionkit.NonNegative())
	targetID := b.IntDefault("target_id", 0, actionkit.NonNegative())
	if b.Failed() {
		return model.Fail(model.RetBadRequest, "%s", b.Error())
	}

	req := model.PokeRequest{TargetID: targetID}
	if groupID > 0 {
		// A group nudge goes to the group and names one member of it.
		if userID <= 0 && targetID <= 0 {
			return model.Fail(model.RetBadRequest, "user_id is required in a group poke")
		}
		req.GroupID = groupID
		if req.TargetID == 0 {
			req.TargetID = userID
		}
		return poke(ctx, deps, req)
	}
	if userID <= 0 {
		return model.Fail(model.RetBadRequest, "user_id is required")
	}
	req.PeerID = userID
	if req.TargetID == 0 {
		req.TargetID = userID
	}
	return poke(ctx, deps, req)
}

func poke(ctx context.Context, deps Deps, req model.PokeRequest) model.ActionResult {
	if err := deps.Poke(ctx, req); err != nil {
		return hostFailure(err)
	}
	return model.OK(nil)
}

func runSendLike(ctx context.Context, deps Deps, p map[string]json.RawMessage) model.ActionResult {
	b := actionkit.New(p)
	userID, _ := b.Int("user_id", actionkit.Positive())
	if !b.Has("user_id") {
		b.Required("user_id")
	}
	times := b.IntDefault("times", 1, actionkit.Positive(), actionkit.Max(likeMaxTimes))
	if b.Failed() {
		return model.Fail(model.RetBadRequest, "%s", b.Error())
	}
	res, err := deps.Like(ctx, model.LikeRequest{PeerID: userID, Times: int(times)})
	if err != nil {
		return hostFailure(err)
	}
	return model.OK(map[string]any{"succ_count": res.Succ})
}
