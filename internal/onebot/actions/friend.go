package actions

// friend.go — OneBot v11 friend management actions backed by the host.

import (
	"context"
	"encoding/json"
	"strings"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
)

// friendDeps is the host capability behind the friend actions; a source
// without it keeps them registered but answers "not supported".
type friendDeps interface {
	HandleFriendRequest(ctx context.Context, flag string, approve bool, remark string) error
	DeleteFriend(ctx context.Context, userID int64, uid string) error
	SetFriendRemark(ctx context.Context, userID int64, remark string) error
	// FriendsWithCategory returns the OneBot-shaped grouping: each element is
	// {category_id, category_name, friends: [{user_id, nickname, remark}]}.
	FriendsWithCategory(ctx context.Context) ([]map[string]any, error)
}

// friendBlockDeleteDeps removes a friend with the optional block flag.
type friendBlockDeleteDeps interface {
	DeleteFriendBlock(ctx context.Context, userID int64, uid string, block bool) error
}

// friendCategoryProfileDeps passes the with_profile flag to the host.
type friendCategoryProfileDeps interface {
	FriendsWithCategoryProfile(ctx context.Context, withProfile bool) ([]map[string]any, error)
}

// friendUnsupported is the wording used when the host lacks the capability.
const friendUnsupported = "当前消息源不支持该好友操作"

func friendActions(deps Deps) []def {
	return []def{
		{
			doc: Doc{
				Name: "set_friend_add_request", Category: "好友",
				Summary: "处理好友申请，flag 来自好友请求事件",
				Params: []ParamDoc{
					{Name: "flag", Type: "string", Required: true, Desc: "好友请求的 flag"},
					{Name: "approve", Type: "boolean", Required: true, Desc: "true 同意，false 拒绝"},
					{Name: "remark", Type: "string", Desc: "同意时的备注，可选"},
				},
				Returns: "null",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				flag, _ := b.Str("flag")
				approve := b.BoolDefault("approve", false)
				remark, _ := b.Str("remark")
				if !b.Has("flag") {
					b.Required("flag")
				}
				if !b.Has("approve") {
					b.Required("approve")
				}
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				if strings.TrimSpace(flag) == "" {
					return model.Fail(model.RetBadRequest, "flag is required")
				}
				fd, ok := deps.(friendDeps)
				if !ok {
					return model.Fail(model.RetFailed, friendUnsupported)
				}
				if err := fd.HandleFriendRequest(ctx, flag, approve, remark); err != nil {
					return hostFailure(err)
				}
				return model.OK(nil)
			},
		},
		{
			doc: Doc{
				Name: "delete_friend", Category: "好友",
				Summary: "删除好友",
				Params: []ParamDoc{
					{Name: "user_id", Type: "integer", Desc: "好友 QQ 号，与 uid 二选一"},
					{Name: "uid", Type: "string", Desc: "好友 uid（u_...），与 user_id 二选一"},
					{Name: "block", Type: "boolean", Desc: "删除时是否加入黑名单，默认 false"},
				},
				Returns: "null",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				userID := b.IntDefault("user_id", 0, actionkit.Positive())
				uid, _ := b.Str("uid")
				block := b.BoolDefault("block", false)
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				uid = strings.TrimSpace(uid)
				if userID <= 0 && uid == "" {
					return model.Fail(model.RetBadRequest, "user_id or uid is required")
				}
				fd, ok := deps.(friendDeps)
				if !ok {
					return model.Fail(model.RetFailed, friendUnsupported)
				}
				if bd, ok := deps.(friendBlockDeleteDeps); ok {
					if err := bd.DeleteFriendBlock(ctx, userID, uid, block); err != nil {
						return hostFailure(err)
					}
					return model.OK(nil)
				}
				if err := fd.DeleteFriend(ctx, userID, uid); err != nil {
					return hostFailure(err)
				}
				return model.OK(nil)
			},
		},
		{
			doc: Doc{
				Name: "get_friends_with_category", Category: "好友",
				Summary: "按分组获取好友列表",
				Params: []ParamDoc{
					{Name: "with_profile", Type: "boolean", Desc: "补查好友资料，默认 false"},
				},
				Returns: "[{ category_id, category_name, friends: [{ user_id, nickname, remark }], categoryId, categoryName, categoryMbCount, buddyList }]",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				withProfile := b.BoolDefault("with_profile", false)
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				fd, ok := deps.(friendDeps)
				if !ok {
					return model.Fail(model.RetFailed, friendUnsupported)
				}
				var cats []map[string]any
				var err error
				if cd, ok := deps.(friendCategoryProfileDeps); ok {
					cats, err = cd.FriendsWithCategoryProfile(ctx, withProfile)
				} else {
					cats, err = fd.FriendsWithCategory(ctx)
				}
				if err != nil {
					return hostFailure(err)
				}
				return model.OK(cats)
			},
		},
		{
			doc: Doc{
				Name: "set_friend_remark", Category: "好友",
				Summary: "设置好友备注",
				Params: []ParamDoc{
					{Name: "user_id", Type: "integer", Required: true, Desc: "好友 QQ 号"},
					{Name: "remark", Type: "string", Required: true, Desc: "新备注"},
				},
				Returns: "null",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				userID, _ := b.Int("user_id", actionkit.Positive())
				remark, _ := b.Str("remark")
				if !b.Has("user_id") {
					b.Required("user_id")
				}
				if !b.Has("remark") {
					b.Required("remark")
				}
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				if strings.TrimSpace(remark) == "" {
					return model.Fail(model.RetBadRequest, "remark is required")
				}
				fd, ok := deps.(friendDeps)
				if !ok {
					return model.Fail(model.RetFailed, friendUnsupported)
				}
				if err := fd.SetFriendRemark(ctx, userID, remark); err != nil {
					return hostFailure(err)
				}
				return model.OK(nil)
			},
		},
	}
}
