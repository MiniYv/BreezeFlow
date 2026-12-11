package actions

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
)

// CallControl is the optional host capability behind the call actions below.
// Hosts that cannot place calls simply do not implement it and the actions stay
// unregistered, so action discovery never advertises something that cannot work.
type CallControl interface {
	CallStart(ctx context.Context, userID int64, opts model.CallOptions) (model.CallState, error)
	CallHangup(ctx context.Context, callID string) (model.CallState, error)
	CallState(ctx context.Context, callID string) (model.CallState, error)
}

// callView is the stable JSON contract shared by all three actions, so a client
// can store a start response and treat later ones identically.
func callView(s model.CallState) map[string]any {
	return map[string]any{
		"call_id":   s.CallID,
		"user_id":   s.UserID,
		"direction": s.Direction,
		"state":     s.State,
		"verified":  s.Verified,
		"raw_code":  s.RawCode,
		"message":   s.Message,
	}
}

// callActionResult keeps the JSON contract even on failure, but never claims
// success without native evidence: callers (and the AI operator) can tell from
// retcode alone whether the call actually reached a native call session.
func callActionResult(s model.CallState) model.ActionResult {
	if s.Verified {
		return model.OK(callView(s))
	}
	return model.ActionResult{
		Status:  "failed",
		Retcode: model.RetCallUnverified,
		Data:    callView(s),
		Wording: "call not sent/confirmed: " + s.Message,
	}
}

// callActions registers only what this build actually implements: a private
// voice call, its hangup and a state query. Video calls, group calls and
// accept/reject are deliberately absent, not stubbed.
func callActions(deps Deps) []def {
	cc, ok := deps.(CallControl)
	if !ok {
		return nil
	}

	start := func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
		b := actionkit.New(p)
		userID, present := b.Int("user_id", actionkit.Positive())
		if !present {
			b.Required("user_id")
		}
		uid, _ := b.Str("uid")
		timeoutMS := b.IntDefault("timeout_ms", 0)
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		state, err := cc.CallStart(ctx, userID, model.CallOptions{
			UID:     strings.TrimSpace(uid),
			Media:   "audio",
			Timeout: time.Duration(timeoutMS) * time.Millisecond,
		})
		if err != nil {
			return hostFailure(err)
		}
		return callActionResult(state)
	}

	hangup := func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
		b := actionkit.New(p)
		callID, _ := b.Str("call_id")
		if strings.TrimSpace(callID) == "" {
			b.Required("call_id")
		}
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		state, err := cc.CallHangup(ctx, strings.TrimSpace(callID))
		if err != nil {
			return hostFailure(err)
		}
		return callActionResult(state)
	}

	getState := func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
		b := actionkit.New(p)
		callID, _ := b.Str("call_id")
		if strings.TrimSpace(callID) == "" {
			b.Required("call_id")
		}
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		state, err := cc.CallState(ctx, strings.TrimSpace(callID))
		if err != nil {
			return hostFailure(err)
		}
		return model.OK(callView(state))
	}

	return []def{
		{
			doc: Doc{
				Name:     "send_private_audio_call",
				Category: "call",
				Summary:  "发起私聊语音通话（阶段 1 仅控制面：真实拉起来电，不上媒体）",
				Params: []ParamDoc{
					{Name: "user_id", Type: "int64", Required: true, Desc: "对方 QQ 号"},
					{Name: "uid", Type: "string", Desc: "对方 uid（u_...），可选；留空由 QQ 侧按 QQ 号解析"},
					{Name: "timeout_ms", Type: "int", Desc: "等待原生状态的超时（毫秒），默认 30000"},
				},
				Returns: "call_id, user_id, direction, state, verified, raw_code, message",
			},
			run: start,
		},
		{
			doc: Doc{
				Name:     "hangup_call",
				Category: "call",
				Summary:  "挂断当前通话（按 call_id，幂等）",
				Params:   []ParamDoc{{Name: "call_id", Type: "string", Required: true, Desc: "send_private_audio_call 返回的 call_id"}},
				Returns:  "call_id, user_id, direction, state, verified, raw_code, message",
			},
			run: hangup,
		},
		{
			doc: Doc{
				Name:     "get_call_state",
				Category: "call",
				Summary:  "查询当前通话状态",
				Params: []ParamDoc{
					{Name: "call_id", Type: "string", Required: true, Desc: "send_private_audio_call 返回的 call_id"},
				},
				Returns: "call_id, user_id, direction, state, verified, raw_code, message",
			},
			run: getState,
		},
	}
}
