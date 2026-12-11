package actions

// group_notice.go — group notice and mute-list actions. The underlying QQ
// calls live on NodeIKernelGroupService (bulletin and shut-up), so they ride a
// narrow optional capability the host implements; a source without it still
// registers the actions but reports them unsupported at call time.

import (
	"context"
	"encoding/json"
	"strings"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
)

// groupNoticeDeps is the optional host capability behind these actions. Each
// result is already shaped to the OneBot field names so the action only wraps
// it, mirroring how History returns projected objects.
type groupNoticeDeps interface {
	GroupShutList(ctx context.Context, groupID int64) ([]map[string]any, error)
	GroupNotice(ctx context.Context, groupID int64) ([]map[string]any, error)
	SendGroupNotice(ctx context.Context, groupID int64, content, image string) error
}

func groupNoticeActions(deps Deps) []def {
	// nonNil keeps an empty list answering [] instead of {}.
	nonNil := func(list []map[string]any) []map[string]any {
		if list == nil {
			return []map[string]any{}
		}
		return list
	}

	getShutList := func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
		b := actionkit.New(p)
		groupID, _ := b.Int("group_id", actionkit.Positive())
		if !b.Has("group_id") {
			b.Required("group_id")
		}
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		gn, ok := deps.(groupNoticeDeps)
		if !ok {
			return model.Fail(model.RetFailed, "当前消息源不支持获取群禁言列表")
		}
		list, err := gn.GroupShutList(ctx, groupID)
		if err != nil {
			return hostFailure(err)
		}
		return model.OK(nonNil(list))
	}

	getNotice := func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
		b := actionkit.New(p)
		groupID, _ := b.Int("group_id", actionkit.Positive())
		if !b.Has("group_id") {
			b.Required("group_id")
		}
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		gn, ok := deps.(groupNoticeDeps)
		if !ok {
			return model.Fail(model.RetFailed, "当前消息源不支持获取群公告")
		}
		list, err := gn.GroupNotice(ctx, groupID)
		if err != nil {
			return hostFailure(err)
		}
		return model.OK(nonNil(list))
	}

	sendNotice := func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
		b := actionkit.New(p)
		groupID, _ := b.Int("group_id", actionkit.Positive())
		content, _ := b.Str("content")
		image, _ := b.Str("image")
		if !b.Has("group_id") {
			b.Required("group_id")
		}
		if !b.Has("content") {
			b.Required("content")
		}
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		if strings.TrimSpace(content) == "" {
			return model.Fail(model.RetBadRequest, "content is required")
		}
		gn, ok := deps.(groupNoticeDeps)
		if !ok {
			return model.Fail(model.RetFailed, "当前消息源不支持发送群公告")
		}
		if err := gn.SendGroupNotice(ctx, groupID, content, strings.TrimSpace(image)); err != nil {
			return hostFailure(err)
		}
		return model.OK(nil)
	}

	return []def{
		{
			doc: Doc{
				Name: "get_group_shut_list", Category: "群管理", Summary: "获取群内被禁言成员列表",
				Params: []ParamDoc{
					{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
				},
				Returns: "array of { user_id, nickname, shut_up_time }",
			},
			run: getShutList,
		},
		{
			doc: Doc{
				Name: "_get_group_notice", Category: "群公告", Summary: "获取群公告",
				Params: []ParamDoc{
					{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
				},
				Returns: "array of { sender_id, publish_time, message }",
			},
			run: getNotice,
		},
		{
			doc: Doc{
				Name: "_send_group_notice", Category: "群公告", Summary: "发送群公告",
				Params: []ParamDoc{
					{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
					{Name: "content", Type: "string", Required: true, Desc: "公告内容"},
					{Name: "image", Type: "string", Desc: "公告图片（本地路径或 URL），可选"},
				},
				Returns: "null",
			},
			run: sendNotice,
		},
	}
}
