package onebot

// v12_actions.go -- the OneBot 12 action surface.
//
// V12 renames the envelope (message instead of wording, retcodes in the
// 10001-10102 / 20001 / 3xxxx ranges) and keeps a much smaller standard action
// set. The translation lives here rather than in the transport because several
// standard actions (status, version, latest events) are answered from runtime
// state, and the rest need the V11 registry plus QQ-specific extensions.

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"obrt/internal/model"
	"obrt/internal/onebot/convert"
	"obrt/internal/onebot/msgparse"
)

// OneBot 12 return codes. The standard reserves the ranges; an implementation
// picks the value inside them.
const (
	v12OK                 = 0
	v12BadRequest         = 10001
	v12UnsupportedAction  = 10002
	v12BadParam           = 10003
	v12UnsupportedParam   = 10004
	v12UnsupportedSegment = 10005
	v12BadSegmentData     = 10006
	v12InternalError      = 20002
	v12PlatformError      = 34000
	v12LogicError         = 35000
)

// v12ExtensionActions maps the qq.* extension names onto the V11 registry. The
// standard defines no group moderation actions, and the extension rules expect a
// prefix, so these stay explicitly namespaced.
var v12ExtensionActions = map[string]string{
	"qq.set_group_ban":           "set_group_ban",
	"qq.set_group_kick":          "set_group_kick",
	"qq.set_group_admin":         "set_group_admin",
	"qq.set_group_card":          "set_group_card",
	"qq.set_group_whole_ban":     "set_group_whole_ban",
	"qq.set_group_add_request":   "set_group_add_request",
	"qq.send_poke":               "send_poke",
	"qq.send_like":               "send_like",
	"qq.get_msg":                 "get_msg",
	"qq.get_group_msg_history":   "get_group_msg_history",
	"qq.get_private_msg_history": "get_private_msg_history",
	"qq.get_group_file_url":      "get_group_file_url",
	"qq.get_private_file_url":    "get_private_file_url",
	"qq.can_send_image":          "can_send_image",
	"qq.can_send_record":         "can_send_record",
	"qq.inject_message":          "inject_message",
	"qq.set_qq_avatar":           "set_qq_avatar",
}

// v12IDParams lists the params that are numeric in the V11 registry but arrive
// as strings in V12, so a generic extension call can convert them.
var v12IDParams = map[string]bool{
	"user_id": true, "group_id": true, "message_id": true, "target_id": true,
	"uin": true, "target_uin": true,
}

type v12Request struct {
	Action string                     `json:"action"`
	Params map[string]json.RawMessage `json:"params"`
	Echo   json.RawMessage            `json:"echo"`
}

type v12Response struct {
	Status  string          `json:"status"`
	Retcode int             `json:"retcode"`
	Data    any             `json:"data"`
	Message string          `json:"message"`
	Echo    json.RawMessage `json:"echo,omitempty"`
}

// ExecuteV12JSON handles one OneBot 12 action request and returns the response
// bytes, ready to be written to an HTTP body or a websocket frame.
func (e *Engine) ExecuteV12JSON(ctx context.Context, raw []byte) []byte {
	var req v12Request
	if err := json.Unmarshal(raw, &req); err != nil {
		return v12Encode(nil, v12BadRequest, "invalid json: "+err.Error(), nil)
	}
	if req.Action == "" {
		return v12Encode(nil, v12BadRequest, "action is required", req.Echo)
	}
	data, code, msg := e.runV12(ctx, req.Action, req.Params)
	if code != v12OK {
		return v12Encode(nil, code, msg, req.Echo)
	}
	return v12Encode(data, 0, "", req.Echo)
}

func v12Encode(data any, code int, msg string, echo json.RawMessage) []byte {
	resp := v12Response{Status: "ok", Retcode: code, Data: data, Message: msg}
	if code != 0 {
		resp.Status = "failed"
	}
	if len(echo) > 0 {
		resp.Echo = echo
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		return []byte(`{"status":"failed","retcode":20002,"data":null,"message":"encode failed"}`)
	}
	return raw
}

func (e *Engine) runV12(ctx context.Context, action string, p map[string]json.RawMessage) (any, int, string) {
	switch action {
	case "get_supported_actions":
		return v12SupportedActions(), v12OK, ""
	case "get_version":
		return map[string]any{
			"impl": "BreezeFlow", "version": e.cfg.AppVersion, "onebot_version": ProtocolV12,
		}, v12OK, ""
	case "get_status":
		online, good, up := e.StatusTuple()
		return map[string]any{
			"good": good,
			"bots": []any{map[string]any{
				"self":   map[string]any{"platform": "qq", "user_id": v12ID(e.SelfID())},
				"online": online,
			}},
			"qq.uptime_sec": up,
		}, v12OK, ""
	case "get_self_info":
		login := e.Login()
		return map[string]any{
			"user_id": v12ID(login.UIN), "user_name": login.Nickname, "user_displayname": "",
		}, v12OK, ""
	case "get_latest_events":
		limit, err := v12OptInt(p, "limit", 0)
		if err != nil {
			return nil, v12BadParam, err.Error()
		}
		wait, err := v12OptInt(p, "timeout", 0)
		if err != nil {
			return nil, v12BadParam, err.Error()
		}
		if wait < 0 {
			wait = 0
		}
		return e.RecentV12Events(int(limit), time.Duration(wait)*time.Second), v12OK, ""
	case "send_message":
		return e.v12SendMessage(ctx, p)
	case "delete_message":
		id, err := v12ReqInt(p, "message_id")
		if err != nil {
			return nil, v12BadParam, err.Error()
		}
		return e.v12Call(ctx, "delete_msg", map[string]json.RawMessage{"message_id": v12RawInt(id)})
	case "get_user_info":
		return e.v12UserInfo(ctx, p)
	case "get_friend_list":
		return e.v12FriendList(ctx)
	case "get_group_info":
		return e.v12GroupInfo(ctx, p)
	case "get_group_list":
		return e.v12GroupList(ctx)
	case "get_group_member_info":
		return e.v12GroupMemberInfo(ctx, p)
	case "get_group_member_list":
		return e.v12GroupMemberList(ctx, p)
	case "set_group_name":
		return e.v12SetGroupName(ctx, p)
	case "leave_group":
		return e.v12LeaveGroup(ctx, p)
	}
	if internal, ok := v12ExtensionActions[action]; ok {
		return e.v12Call(ctx, internal, p)
	}
	return nil, v12UnsupportedAction, "unsupported action: " + action
}

func v12SupportedActions() []string {
	out := []string{
		"delete_message", "get_friend_list", "get_group_info", "get_group_list",
		"get_group_member_info", "get_group_member_list", "get_latest_events",
		"get_self_info", "get_status", "get_supported_actions", "get_user_info",
		"get_version", "leave_group", "send_message", "set_group_name",
	}
	for name := range v12ExtensionActions {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func (e *Engine) v12SendMessage(ctx context.Context, p map[string]json.RawMessage) (any, int, string) {
	detail := v12StrDefault(p, "detail_type", "private")
	rawMsg, ok := p["message"]
	if !ok {
		return nil, v12BadParam, "message is required"
	}
	els, err := convert.ParseV12Message(rawMsg)
	if err != nil {
		if strings.HasPrefix(err.Error(), "unsupported segment") {
			return nil, v12UnsupportedSegment, err.Error()
		}
		return nil, v12BadSegmentData, err.Error()
	}

	params := map[string]json.RawMessage{}
	switch detail {
	case "private":
		uid, err := v12ReqInt(p, "user_id")
		if err != nil {
			return nil, v12BadParam, err.Error()
		}
		params["message_type"] = v12RawStr("private")
		params["user_id"] = v12RawInt(uid)
		// A temp message names its origin group; V11 expresses that as
		// message_type private plus group_id.
		groupRaw, ok := p["group_id"]
		if !ok {
			groupRaw = p["qq.group_id"]
		}
		if len(groupRaw) > 0 {
			if gid, err := v12RawToInt(groupRaw, "group_id"); err == nil && gid > 0 {
				params["group_id"] = v12RawInt(gid)
			}
		}
	case "group":
		gid, err := v12ReqInt(p, "group_id")
		if err != nil {
			return nil, v12BadParam, err.Error()
		}
		params["message_type"] = v12RawStr("group")
		params["group_id"] = v12RawInt(gid)
	default:
		return nil, v12UnsupportedParam, "detail_type " + detail + " is not supported"
	}
	// The V11 registry parses segments, so hand it the V11 projection of the same
	// elements; reply ids are resolved there against the message store.
	params["message"] = v12Raw(msgparse.Segments(els))

	res := e.Execute(ctx, model.ActionRequest{Action: "send_msg", Params: params})
	if res.Status != "ok" || res.Retcode != 0 {
		return nil, v12CodeFor(res.Retcode), res.Wording
	}
	id, _ := v12MessageID(res.Data)
	return map[string]any{
		"message_id": v12ID(id),
		"time":       float64(time.Now().UnixMilli()) / 1000,
	}, v12OK, ""
}

// v12Call runs a V11 action on behalf of a qq.* extension, converting the id
// params that V12 sends as strings.
func (e *Engine) v12Call(ctx context.Context, name string, p map[string]json.RawMessage) (any, int, string) {
	params := make(map[string]json.RawMessage, len(p))
	for k, v := range p {
		if v12IDParams[k] {
			if n, err := v12RawToInt(v, k); err == nil {
				params[k] = v12RawInt(n)
				continue
			}
		}
		params[k] = v
	}
	res := e.Execute(ctx, model.ActionRequest{Action: name, Params: params})
	if res.Status == "ok" && res.Retcode == 0 {
		return res.Data, v12OK, ""
	}
	return nil, v12CodeFor(res.Retcode), res.Wording
}

func (e *Engine) v12UserInfo(ctx context.Context, p map[string]json.RawMessage) (any, int, string) {
	uid, err := v12ReqInt(p, "user_id")
	if err != nil {
		return nil, v12BadParam, err.Error()
	}
	res := e.Execute(ctx, model.ActionRequest{Action: "get_stranger_info",
		Params: map[string]json.RawMessage{"user_id": v12RawInt(uid)}})
	if res.Status != "ok" || res.Retcode != 0 {
		return nil, v12CodeFor(res.Retcode), res.Wording
	}
	m, _ := v12MapOf(res.Data)
	return map[string]any{
		"user_id": v12ID(uid), "user_name": v12StrOf(m["nickname"]),
		"user_displayname": "", "user_remark": "",
	}, v12OK, ""
}

func (e *Engine) v12FriendList(ctx context.Context) (any, int, string) {
	res := e.Execute(ctx, model.ActionRequest{Action: "get_friend_list"})
	if res.Status != "ok" || res.Retcode != 0 {
		return nil, v12CodeFor(res.Retcode), res.Wording
	}
	out := make([]any, 0)
	for _, item := range v12SliceOf(res.Data) {
		m, ok := v12MapOf(item)
		if !ok {
			continue
		}
		id, _ := v12IntOf(m["user_id"])
		out = append(out, map[string]any{
			"user_id": v12ID(id), "user_name": v12StrOf(m["nickname"]),
			"user_displayname": "", "user_remark": v12StrOf(m["remark"]),
		})
	}
	return out, v12OK, ""
}

// v12GroupInfo reads one group from the host cache: the V11 registry only
// exposes the list, and V12 asks for a single entry.
func (e *Engine) v12GroupInfo(ctx context.Context, p map[string]json.RawMessage) (any, int, string) {
	gid, err := v12ReqInt(p, "group_id")
	if err != nil {
		return nil, v12BadParam, err.Error()
	}
	if e.host == nil {
		return nil, v12PlatformError, "no host attached"
	}
	groups, err := e.host.Groups(ctx, false)
	if err != nil {
		return nil, v12PlatformError, err.Error()
	}
	for _, g := range groups {
		if g.Code == gid {
			return map[string]any{"group_id": v12ID(g.Code), "group_name": g.Name}, v12OK, ""
		}
	}
	return nil, v12LogicError, fmt.Sprintf("group %d not found", gid)
}

func (e *Engine) v12GroupList(ctx context.Context) (any, int, string) {
	res := e.Execute(ctx, model.ActionRequest{Action: "get_group_list"})
	if res.Status != "ok" || res.Retcode != 0 {
		return nil, v12CodeFor(res.Retcode), res.Wording
	}
	out := make([]any, 0)
	for _, item := range v12SliceOf(res.Data) {
		m, ok := v12MapOf(item)
		if !ok {
			continue
		}
		id, _ := v12IntOf(m["group_id"])
		out = append(out, map[string]any{
			"group_id": v12ID(id), "group_name": v12StrOf(m["group_name"]),
		})
	}
	return out, v12OK, ""
}

func (e *Engine) v12GroupMemberInfo(ctx context.Context, p map[string]json.RawMessage) (any, int, string) {
	gid, err := v12ReqInt(p, "group_id")
	if err != nil {
		return nil, v12BadParam, err.Error()
	}
	uid, err := v12ReqInt(p, "user_id")
	if err != nil {
		return nil, v12BadParam, err.Error()
	}
	res := e.Execute(ctx, model.ActionRequest{Action: "get_group_member_info", Params: map[string]json.RawMessage{
		"group_id": v12RawInt(gid), "user_id": v12RawInt(uid),
	}})
	if res.Status != "ok" || res.Retcode != 0 {
		return nil, v12CodeFor(res.Retcode), res.Wording
	}
	return v12MemberPayload(res.Data), v12OK, ""
}

func (e *Engine) v12GroupMemberList(ctx context.Context, p map[string]json.RawMessage) (any, int, string) {
	gid, err := v12ReqInt(p, "group_id")
	if err != nil {
		return nil, v12BadParam, err.Error()
	}
	res := e.Execute(ctx, model.ActionRequest{Action: "get_group_member_list",
		Params: map[string]json.RawMessage{"group_id": v12RawInt(gid)}})
	if res.Status != "ok" || res.Retcode != 0 {
		return nil, v12CodeFor(res.Retcode), res.Wording
	}
	out := make([]any, 0)
	for _, item := range v12SliceOf(res.Data) {
		out = append(out, v12MemberPayload(item))
	}
	return out, v12OK, ""
}

func v12MemberPayload(v any) map[string]any {
	m, _ := v12MapOf(v)
	id, _ := v12IntOf(m["user_id"])
	return map[string]any{
		"user_id":          v12ID(id),
		"user_name":        v12StrOf(m["nickname"]),
		"user_displayname": v12StrOf(m["card"]),
	}
}

func (e *Engine) v12SetGroupName(ctx context.Context, p map[string]json.RawMessage) (any, int, string) {
	gid, err := v12ReqInt(p, "group_id")
	if err != nil {
		return nil, v12BadParam, err.Error()
	}
	name, err := v12ReqStr(p, "group_name")
	if err != nil {
		return nil, v12BadParam, err.Error()
	}
	res := e.Execute(ctx, model.ActionRequest{Action: "set_group_name", Params: map[string]json.RawMessage{
		"group_id": v12RawInt(gid), "group_name": v12RawStr(name),
	}})
	if res.Status != "ok" || res.Retcode != 0 {
		return nil, v12CodeFor(res.Retcode), res.Wording
	}
	return nil, v12OK, ""
}

func (e *Engine) v12LeaveGroup(ctx context.Context, p map[string]json.RawMessage) (any, int, string) {
	gid, err := v12ReqInt(p, "group_id")
	if err != nil {
		return nil, v12BadParam, err.Error()
	}
	res := e.Execute(ctx, model.ActionRequest{Action: "set_group_leave", Params: map[string]json.RawMessage{
		"group_id": v12RawInt(gid), "is_dismiss": json.RawMessage("false"),
	}})
	if res.Status != "ok" || res.Retcode != 0 {
		return nil, v12CodeFor(res.Retcode), res.Wording
	}
	return nil, v12OK, ""
}

// v12CodeFor maps a V11 retcode onto the V12 range. The V11 numbers describe
// which stage failed, and V12 keeps that split as request / handler / execution.
func v12CodeFor(ret int) int {
	switch ret {
	case model.RetOK:
		return v12OK
	case model.RetUnknownAction:
		return v12UnsupportedAction
	case model.RetBadRequest:
		return v12BadParam
	case model.RetInternal:
		return v12InternalError
	case model.RetFailed:
		return v12LogicError
	}
	return v12LogicError
}

func v12ID(v int64) string { return strconv.FormatInt(v, 10) }

func v12Raw(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

func v12RawInt(v int64) json.RawMessage { return json.RawMessage(strconv.FormatInt(v, 10)) }

func v12RawStr(v string) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

func v12StrDefault(p map[string]json.RawMessage, key, def string) string {
	raw, ok := p[key]
	if !ok {
		return def
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return def
}

func v12ReqStr(p map[string]json.RawMessage, key string) (string, error) {
	raw, ok := p[key]
	if !ok {
		return "", fmt.Errorf("%s is required", key)
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", fmt.Errorf("%s must be a string", key)
	}
	return s, nil
}

func v12ReqInt(p map[string]json.RawMessage, key string) (int64, error) {
	raw, ok := p[key]
	if !ok {
		return 0, fmt.Errorf("%s is required", key)
	}
	return v12RawToInt(raw, key)
}

func v12OptInt(p map[string]json.RawMessage, key string, def int64) (int64, error) {
	raw, ok := p[key]
	if !ok {
		return def, nil
	}
	return v12RawToInt(raw, key)
}

// v12RawToInt accepts both shapes the standard allows: a JSON string (V12 uses
// strings for every id) and a bare number.
func v12RawToInt(raw json.RawMessage, key string) (int64, error) {
	var n json.Number
	if err := json.Unmarshal(raw, &n); err == nil {
		if v, err := n.Int64(); err == nil {
			return v, nil
		}
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%s must be an integer", key)
		}
		return v, nil
	}
	return 0, fmt.Errorf("%s must be an integer", key)
}

func v12IntOf(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, true
	case float64:
		return int64(n), true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	case string:
		i, err := strconv.ParseInt(n, 10, 64)
		return i, err == nil
	}
	return 0, false
}

func v12StrOf(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func v12MapOf(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok
}

// v12SliceOf normalises the two list shapes the registry produces.
func v12SliceOf(v any) []any {
	switch list := v.(type) {
	case []any:
		return list
	case []map[string]any:
		out := make([]any, 0, len(list))
		for _, m := range list {
			out = append(out, m)
		}
		return out
	}
	return nil
}

func v12MessageID(data any) (int64, bool) {
	m, ok := v12MapOf(data)
	if !ok {
		return 0, false
	}
	return v12IntOf(m["message_id"])
}
