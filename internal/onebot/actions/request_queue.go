package actions

// request_queue.go — OneBot v11 request-queue actions backed by the host.

import (
	"context"
	"encoding/json"
	"strings"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
)

// requestQueueHost is the host capability behind the request-queue actions. A
// source that does not implement it keeps the actions registered but answers
// "not supported", so discovery never advertises something that cannot run.
type requestQueueHost interface {
	// GroupSystemMsg returns group system notices (join requests, invites)
	// already split into the LLOneBot invited_requests/join_requests shape.
	GroupSystemMsg(ctx context.Context, status string, count int32, groupID int64, onlyPending bool) (map[string]any, error)
	// DoubtFriendsAddRequest returns the pending suspicious-friend requests.
	DoubtFriendsAddRequest(ctx context.Context, count int32) ([]map[string]any, error)
	// SetDoubtFriendsAddRequest approves or dismisses one such request; the
	// flag is the friend uid returned by DoubtFriendsAddRequest.
	SetDoubtFriendsAddRequest(ctx context.Context, flag string, approve bool, remark string) error
}

// requestQueueUnsupported is the wording used when the host lacks the capability.
const requestQueueUnsupported = "当前消息源不支持该申请队列操作"

func requestQueueActions(deps Deps) []def {
	return []def{
		{
			doc: Doc{
				Name:     "get_group_system_msg",
				Category: "申请队列",
				Summary:  "获取群系统消息（加群申请、邀请等）",
				Params: []ParamDoc{
					{Name: "status", Type: "string", Desc: "过滤：pending 未处理，handled 已处理，all 全部，默认 all"},
					{Name: "count", Type: "integer", Desc: "条数，默认 20，上限 100"},
					{Name: "group_id", Type: "integer", Desc: "限定群号，可选"},
					{Name: "only_pending", Type: "boolean", Desc: "只返回待处理的申请"},
				},
				Returns: "{ invited_requests: [{ request_id, invitor_uin, invitor_nick, group_id, group_name, checked, actor }], join_requests: [{ request_id, requester_uin, requester_nick, message, group_id, group_name, checked, actor }] }",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				status, _ := b.Str("status")
				count := b.IntDefault("count", 20, actionkit.Positive(), actionkit.Max(100))
				groupID, _ := b.Int("group_id", actionkit.Positive())
				onlyPending := b.BoolDefault("only_pending", false)
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				status = strings.ToLower(strings.TrimSpace(status))
				if status == "" {
					status = "all"
				}
				if status != "pending" && status != "handled" && status != "all" {
					return model.Fail(model.RetBadRequest, "status must be pending, handled or all")
				}
				if onlyPending {
					status = "pending"
				}
				rq, ok := deps.(requestQueueHost)
				if !ok {
					return model.Fail(model.RetFailed, requestQueueUnsupported)
				}
				list, err := rq.GroupSystemMsg(ctx, status, int32(count), groupID, onlyPending)
				if err != nil {
					return hostFailure(err)
				}
				return model.OK(list)
			},
		},
		{
			doc: Doc{
				Name:     "get_doubt_friends_add_request",
				Category: "申请队列",
				Summary:  "获取可疑好友申请列表",
				Params: []ParamDoc{
					{Name: "count", Type: "integer", Desc: "条数，默认 20，上限 100"},
				},
				Returns: "[{ flag, uid, user_id, nick, age, sex, msg, source, reason, group_code, time, reqTime, type }]",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				count := b.IntDefault("count", 20, actionkit.Positive(), actionkit.Max(100))
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				rq, ok := deps.(requestQueueHost)
				if !ok {
					return model.Fail(model.RetFailed, requestQueueUnsupported)
				}
				list, err := rq.DoubtFriendsAddRequest(ctx, int32(count))
				if err != nil {
					return hostFailure(err)
				}
				return model.OK(list)
			},
		},
		{
			doc: Doc{
				Name:     "set_doubt_friends_add_request",
				Category: "申请队列",
				Summary:  "处理可疑好友申请",
				Params: []ParamDoc{
					{Name: "flag", Type: "string", Required: true, Desc: "申请 flag，来自 get_doubt_friends_add_request"},
					{Name: "approve", Type: "boolean", Required: true, Desc: "true 同意，false 忽略"},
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
				rq, ok := deps.(requestQueueHost)
				if !ok {
					return model.Fail(model.RetFailed, requestQueueUnsupported)
				}
				if err := rq.SetDoubtFriendsAddRequest(ctx, flag, approve, remark); err != nil {
					return hostFailure(err)
				}
				return model.OK(nil)
			},
		},
	}
}
