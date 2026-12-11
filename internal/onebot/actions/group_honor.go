package actions

// group_honor.go — OneBot v11 get_group_honor_info against an optional host
// capability, so a source without honor leaderboards answers "unsupported".

import (
	"context"
	"encoding/json"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
)

// groupHonorDeps is the optional host capability that reads group honor
// leaderboards. Without it the action reports the source as unsupported.
type groupHonorDeps interface {
	GroupHonor(ctx context.Context, groupID int64, honorType string) (model.GroupHonorInfo, error)
}

// honorTypes is the OneBot v11 honor category vocabulary.
var honorTypes = map[string]bool{
	"talkative":     true,
	"performer":     true,
	"legend":        true,
	"strong_newbie": true,
	"emotion":       true,
	"all":           true,
}

func groupHonorActions(deps Deps) []def {
	return []def{{
		doc: Doc{
			Name:     "get_group_honor_info",
			Category: "群管理",
			Summary:  "获取群荣誉信息：龙王、群聊之火、群聊炽焰、快乐源泉等",
			Params: []ParamDoc{
				{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
				{Name: "type", Type: "string", Desc: "荣誉类型，默认 all"},
			},
			Returns: "{ group_id, current_talkative, talkative_list, performer_list, legend_list, strong_newbie_list, emotion_list }",
		},
		run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
			b := actionkit.New(p)
			groupID, _ := b.Int("group_id", actionkit.Positive())
			if !b.Has("group_id") {
				b.Required("group_id")
			}
			honorType := "all"
			if t, ok := b.Str("type"); ok && t != "" {
				honorType = t
			}
			if b.Failed() {
				return model.Fail(model.RetBadRequest, "%s", b.Error())
			}
			if !honorTypes[honorType] {
				return model.Fail(model.RetBadRequest,
					"type must be one of talkative, performer, legend, strong_newbie, emotion, all")
			}
			hd, ok := deps.(groupHonorDeps)
			if !ok {
				return model.Fail(model.RetFailed, "当前消息源不支持获取群荣誉信息")
			}
			info, err := hd.GroupHonor(ctx, groupID, honorType)
			if err != nil {
				return hostFailure(err)
			}
			return model.OK(info)
		},
	}}
}
