package actions

import (
	"context"
	"encoding/json"
	"strings"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
	"obrt/internal/onebot/msgparse"
)

const (
	quickOpDefaultBanSeconds = 1800
	quickOpMaxBanSeconds     = 30 * 24 * 3600
)

type friendRequestDeps interface {
	HandleFriendRequest(ctx context.Context, flag string, approve bool, remark string) error
}

func quickOperationActions(deps Deps) []def {
	return []def{
		{
			doc: Doc{
				Name: ".handle_quick_operation", Category: "消息",
				Summary: "对事件执行快速操作（配合 HTTP POST Webhook 响应或直接调用）",
				Params: []ParamDoc{
					{Name: "context", Type: "object", Required: true, Desc: "事件数据对象"},
					{Name: "operation", Type: "object", Required: true, Desc: "快速操作对象"},
				},
				Returns: "null",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				return runHandleQuickOperation(ctx, deps, p)
			},
		},
	}
}

func runHandleQuickOperation(ctx context.Context, deps Deps, p map[string]json.RawMessage) model.ActionResult {
	b := actionkit.New(p)
	if !b.Has("context") {
		b.Required("context")
	}
	if !b.Has("operation") {
		b.Required("operation")
	}
	if b.Failed() {
		return model.Fail(model.RetBadRequest, "%s", b.Error())
	}

	var eventCtx map[string]json.RawMessage
	if err := json.Unmarshal(p["context"], &eventCtx); err != nil || eventCtx == nil {
		return model.Fail(model.RetBadRequest, "context: must be a JSON object")
	}
	var op map[string]json.RawMessage
	if err := json.Unmarshal(p["operation"], &op); err != nil || op == nil {
		return model.Fail(model.RetBadRequest, "operation: must be a JSON object")
	}
	if len(op) == 0 {
		return model.OK(nil)
	}

	ctxB := actionkit.New(eventCtx)
	postType, _ := ctxB.Str("post_type")
	if ctxB.Failed() {
		return model.Fail(model.RetBadRequest, "context.%s", ctxB.Error())
	}

	switch strings.ToLower(strings.TrimSpace(postType)) {
	case "message":
		return handleQuickMessageOp(ctx, deps, eventCtx, op)
	case "request":
		return handleQuickRequestOp(ctx, deps, eventCtx, op)
	default:
		return model.OK(nil)
	}
}

func handleQuickMessageOp(ctx context.Context, deps Deps, eventCtx, op map[string]json.RawMessage) model.ActionResult {
	ctxB := actionkit.New(eventCtx)
	msgType, _ := ctxB.Str("message_type")
	groupID := ctxB.IntDefault("group_id", 0, actionkit.NonNegative())
	userID := ctxB.IntDefault("user_id", 0, actionkit.NonNegative())
	msgID, hasMsgID := ctxB.Int("message_id", actionkit.AllowNegative())
	if ctxB.Failed() {
		return model.Fail(model.RetBadRequest, "context.%s", ctxB.Error())
	}

	msgType = strings.ToLower(strings.TrimSpace(msgType))
	if msgType == "" {
		if groupID > 0 {
			msgType = "group"
		} else if userID > 0 {
			msgType = "private"
		}
	}

	opB := actionkit.New(op)
	atSender := opB.BoolDefault("at_sender", true)
	autoEscape := opB.BoolDefault("auto_escape", false)
	doDelete := opB.BoolDefault("delete", false)
	doKick := opB.BoolDefault("kick", false)
	doBan := opB.BoolDefault("ban", false)
	banDuration := opB.IntDefault("ban_duration", quickOpDefaultBanSeconds, actionkit.NonNegative())
	if banDuration > quickOpMaxBanSeconds {
		banDuration = quickOpMaxBanSeconds
	}
	if opB.Failed() {
		return model.Fail(model.RetBadRequest, "operation.%s", opB.Error())
	}

	var replyElems []model.Element
	if opB.Has("reply") {
		rawReply := op["reply"]
		trimmed := strings.TrimSpace(string(rawReply))
		if trimmed != `""` && trimmed != "[]" {
			parsed, err := msgparse.ParseMessage(rawReply, autoEscape)
			if err != nil {
				return model.Fail(model.RetBadRequest, "operation.reply: %v", err)
			}
			replyElems = parsed
		}
	}

	var firstFail *model.ActionResult
	recordFail := func(res model.ActionResult) {
		if firstFail == nil && res.Failed() {
			r := res
			firstFail = &r
		}
	}

	if len(replyElems) > 0 {
		switch msgType {
		case "group":
			if groupID > 0 {
				elems := replyElems
				if atSender && userID > 0 {
					prefix := []model.Element{
						{Type: model.ElemAt, UIN: userID},
						{Type: model.ElemText, Text: " "},
					}
					elems = append(prefix, elems...)
				}
				recordFail(send(ctx, deps, model.SendRequest{
					GroupID:    groupID,
					Elements:   elems,
					AutoEscape: autoEscape,
				}))
			}
		case "private":
			if userID > 0 {
				recordFail(send(ctx, deps, model.SendRequest{
					PeerID:     userID,
					Elements:   replyElems,
					AutoEscape: autoEscape,
				}))
			}
		}
	}

	if doDelete && hasMsgID {
		rec, ok := deps.Lookup(int32(msgID))
		if !ok {
			recordFail(model.Fail(model.RetFailed, "message not found or not retractable"))
		} else if err := deps.Delete(ctx, model.DeleteRequest{
			GroupID: rec.GroupID,
			PeerID:  rec.PeerID,
			Seq:     rec.Seq,
		}); err != nil {
			recordFail(hostFailure(err))
		}
	}

	if msgType == "group" && groupID > 0 && userID > 0 {
		if doKick {
			if err := deps.KickMember(ctx, groupID, userID, false); err != nil {
				recordFail(hostFailure(err))
			}
		}
		if doBan {
			if err := deps.BanMember(ctx, groupID, userID, int32(banDuration)); err != nil {
				recordFail(hostFailure(err))
			}
		}
	}

	if firstFail != nil {
		return *firstFail
	}
	return model.OK(nil)
}

func handleQuickRequestOp(ctx context.Context, deps Deps, eventCtx, op map[string]json.RawMessage) model.ActionResult {
	ctxB := actionkit.New(eventCtx)
	reqType, _ := ctxB.Str("request_type")
	flag, _ := ctxB.Str("flag")
	if ctxB.Failed() {
		return model.Fail(model.RetBadRequest, "context.%s", ctxB.Error())
	}

	opB := actionkit.New(op)
	hasApprove := opB.Has("approve")
	approve := opB.BoolDefault("approve", true)
	reason, _ := opB.Str("reason")
	remark, _ := opB.Str("remark")
	if opB.Failed() {
		return model.Fail(model.RetBadRequest, "operation.%s", opB.Error())
	}

	switch strings.ToLower(strings.TrimSpace(reqType)) {
	case "group":
		if !hasApprove && !opB.Has("reason") {
			return model.OK(nil)
		}
		flag = strings.TrimSpace(flag)
		if flag == "" {
			return model.Fail(model.RetBadRequest, "context.flag: is required")
		}
		if err := deps.HandleGroupRequest(ctx, flag, approve, reason); err != nil {
			return hostFailure(err)
		}
		return model.OK(nil)
	case "friend":
		if !hasApprove && !opB.Has("remark") {
			return model.OK(nil)
		}
		flag = strings.TrimSpace(flag)
		if flag == "" {
			return model.Fail(model.RetBadRequest, "context.flag: is required")
		}
		fh, ok := deps.(friendRequestDeps)
		if !ok {
			return model.Fail(model.RetFailed, "friend request quick operation is not supported")
		}
		if err := fh.HandleFriendRequest(ctx, flag, approve, remark); err != nil {
			return hostFailure(err)
		}
		return model.OK(nil)
	default:
		return model.OK(nil)
	}
}
