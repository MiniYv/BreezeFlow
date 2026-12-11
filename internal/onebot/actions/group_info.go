package actions

// group_info.go — group profile and @all budget queries.

import (
	"context"
	"encoding/json"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
)

// groupInfoDeps is the optional capability that answers group-profile queries.
// A source without it reports unsupported instead of a blank record.
type groupInfoDeps interface {
	GroupInfo(ctx context.Context, groupID int64, force bool) (model.GroupInfo, error)
}

// groupAtAllDeps is the optional capability that answers the @all budget.
type groupAtAllDeps interface {
	GroupAtAllRemain(ctx context.Context, groupID int64) (model.GroupAtAllRemain, error)
}

func groupInfoActions(deps Deps) []def {
	return []def{
		{
			doc: Doc{
				Name: "get_group_info", Category: "群信息", Summary: "获取群信息：群名、群主、成员数、简介等",
				Params: []ParamDoc{
					{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
					{Name: "no_cache", Type: "boolean", Desc: "不使用缓存，默认 false"},
				},
				Returns: "{ group_id, group_name, group_remark, member_count, max_member_count, owner_id, group_create_time, group_level, group_memo, group_description, shut_up_all_timestamp, active_member_count, is_freeze, is_top }",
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
				gd, ok := deps.(groupInfoDeps)
				if !ok {
					return model.Fail(model.RetFailed, "当前消息源不支持获取群信息")
				}
				info, err := gd.GroupInfo(ctx, groupID, force)
				if err != nil {
					return hostFailure(err)
				}
				return model.OK(groupInfoPayload(info, false))
			},
		},
		{
			doc: Doc{
				Name: "get_group_detail_info", Category: "群信息", Summary: "获取群详细信息（字段比 get_group_info 更全）",
				Params: []ParamDoc{
					{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
					{Name: "no_cache", Type: "boolean", Desc: "不使用缓存，默认 false"},
				},
				Returns: "{ ...get_group_info 字段, detail: 完整原生群资料 }",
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
				gd, ok := deps.(groupInfoDeps)
				if !ok {
					return model.Fail(model.RetFailed, "当前消息源不支持获取群信息")
				}
				info, err := gd.GroupInfo(ctx, groupID, force)
				if err != nil {
					return hostFailure(err)
				}
				return model.OK(groupInfoPayload(info, true))
			},
		},
		{
			doc: Doc{
				Name: "get_group_at_all_remain", Category: "群信息", Summary: "获取群里 @全体成员 剩余次数",
				Params: []ParamDoc{
					{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
				},
				Returns: "{ can_at_all, remain_at_all_count_for_group, remain_at_all_count_for_uin }",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				groupID, _ := b.Int("group_id", actionkit.Positive())
				if !b.Has("group_id") {
					b.Required("group_id")
				}
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				ga, ok := deps.(groupAtAllDeps)
				if !ok {
					return model.Fail(model.RetFailed, "当前消息源不支持查询 @全体成员 剩余次数")
				}
				remain, err := ga.GroupAtAllRemain(ctx, groupID)
				if err != nil {
					return hostFailure(err)
				}
				return model.OK(map[string]any{
					"can_at_all":                    remain.CanAtAll,
					"remain_at_all_count_for_group": remain.RemainGroup,
					"remain_at_all_count_for_uin":   remain.RemainUin,
				})
			},
		},
	}
}

// groupInfoPayload projects one group profile into the OneBot shape. detail
// toggles whether the full native record is attached for the detail action.
func groupInfoPayload(info model.GroupInfo, detail bool) map[string]any {
	out := map[string]any{
		"group_id":              info.GroupID,
		"group_name":            info.GroupName,
		"group_remark":          info.GroupRemark,
		"member_count":          info.MemberCount,
		"max_member_count":      info.MaxMemberCount,
		"owner_id":              info.OwnerID,
		"group_create_time":     info.CreateTime,
		"group_level":           info.GroupLevel,
		"group_memo":            info.GroupMemo,
		"group_description":     info.GroupDescription,
		"shut_up_all_timestamp": info.ShutUpAllTimestamp,
		"active_member_count":   info.ActiveMemberCount,
		"is_freeze":             info.IsFreeze,
		"is_top":                info.IsTop,
	}
	if detail {
		if info.Detail == nil {
			info.Detail = map[string]any{}
		}
		out["detail"] = info.Detail
	}
	return out
}
