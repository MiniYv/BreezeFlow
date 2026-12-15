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
	GroupNotice(ctx context.Context, groupID int64, count int32) ([]map[string]any, error)
	SendGroupNotice(ctx context.Context, groupID int64, opt model.GroupNoticeOptions) (string, error)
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
		count := b.IntDefault("count", 20, actionkit.Positive(), actionkit.Max(100))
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
		list, err := gn.GroupNotice(ctx, groupID, int32(count))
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
		var opt model.GroupNoticeOptions
		opt.Content = content
		opt.Image = strings.TrimSpace(image)
		if v, ok := b.Int("pinned", actionkit.Min(0), actionkit.Max(1)); ok {
			n := int(v)
			opt.Pinned = &n
		}
		typeV, typeSet := b.Int("type")
		if typeSet {
			n := int(typeV)
			opt.Type = &n
		}
		if b.Has("send_to_new_members") {
			v := b.BoolDefault("send_to_new_members", false)
			opt.SendToNewMembers = &v
		}
		if v, ok := b.Int("is_show_edit_card", actionkit.Min(0), actionkit.Max(1)); ok {
			n := int(v)
			opt.IsShowEditCard = &n
		}
		if v, ok := b.Int("tip_window_type", actionkit.Min(0), actionkit.Max(1)); ok {
			n := int(v)
			opt.TipWindowType = &n
		}
		if v, ok := b.Int("confirm_required", actionkit.Min(0), actionkit.Max(1)); ok {
			n := int(v)
			opt.ConfirmRequired = &n
		}
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		if strings.TrimSpace(content) == "" {
			return model.Fail(model.RetBadRequest, "content is required")
		}
		if typeSet && typeV != 1 && typeV != 20 {
			return model.Fail(model.RetBadRequest, "type must be 1 or 20")
		}
		if opt.SendToNewMembers != nil && typeSet {
			want := int64(1)
			if *opt.SendToNewMembers {
				want = 20
			}
			if typeV != want {
				return model.Fail(model.RetBadRequest, "send_to_new_members conflicts with type")
			}
		}
		gn, ok := deps.(groupNoticeDeps)
		if !ok {
			return model.Fail(model.RetFailed, "当前消息源不支持发送群公告")
		}
		noticeID, err := gn.SendGroupNotice(ctx, groupID, opt)
		if err != nil {
			return hostFailure(err)
		}
		return model.OK(map[string]any{"notice_id": noticeID})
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
					{Name: "count", Type: "integer", Desc: "条数，默认 20，上限 100"},
				},
				Returns: "array of { notice_id, sender_id, publish_time, message{text,image,images[{id,url,width,height}]}, settings, read_num, type, pinned, send_to_new_members }",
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
					{Name: "pinned", Type: "integer", Desc: "是否置顶：1=置顶，0=不置顶"},
					{Name: "type", Type: "integer", Desc: "发布类型：1=普通公告，20=新成员公告"},
					{Name: "send_to_new_members", Type: "boolean", Desc: "是否发送给新成员（等价 type=20）"},
					{Name: "is_show_edit_card", Type: "integer", Desc: "是否引导修改群名片：1=是，0=否"},
					{Name: "tip_window_type", Type: "integer", Desc: "弹窗展示：0=开启弹窗，1=关闭弹窗"},
					{Name: "confirm_required", Type: "integer", Desc: "是否需要成员确认：1=是，0=否"},
				},
				Returns: "{ notice_id }",
			},
			run: sendNotice,
		},
	}
}
