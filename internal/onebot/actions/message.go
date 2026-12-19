package actions

import (
	"context"
	"fmt"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
	"obrt/internal/onebot/msgparse"
)

func messageActions(deps Deps) []def {
	return []def{
		{
			doc: Doc{
				Name: "send_msg", Category: "消息",
				Summary: "发送消息，按 message_type/group_id 自动路由群聊或私聊",
				Params: []ParamDoc{
					{Name: "message", Type: "string|array", Required: true, Desc: "消息内容"},
					{Name: "message_type", Type: "string", Desc: "group/private，可选"},
					{Name: "group_id", Type: "integer", Desc: "群号，与 user_id 二选一"},
					{Name: "user_id", Type: "integer", Desc: "目标 QQ 号"},
					{Name: "auto_escape", Type: "boolean", Desc: "字符串消息是否按纯文本处理"},
				},
				Returns: "{ message_id }",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				return runSendMsg(ctx, deps, p)
			},
		},
		{
			doc: Doc{
				Name: "send_private_msg", Category: "消息", Summary: "发送私聊消息",
				Params: []ParamDoc{
					{Name: "user_id", Type: "integer", Required: true, Desc: "目标 QQ 号"},
					{Name: "message", Type: "string|array", Required: true, Desc: "消息内容"},
					{Name: "group_id", Type: "integer", Desc: "临时会话来源群，0 表示无"},
					{Name: "auto_escape", Type: "boolean", Desc: "字符串消息是否按纯文本处理"},
				},
				Returns: "{ message_id }",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				userID, _ := b.Int("user_id", actionkit.Positive())
				if !b.Has("user_id") {
					b.Required("user_id")
				}
				groupID := b.IntDefault("group_id", 0, actionkit.NonNegative())
				elements, ok := parseMessageField(b, p)
				autoEscape := b.BoolDefault("auto_escape", false)
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				if !ok {
					return model.Fail(model.RetBadRequest, "message is required")
				}
				req := model.SendRequest{PeerID: userID, Elements: elements, AutoEscape: autoEscape}
				if groupID > 0 {
					req.TempGroupID = groupID
				}
				return send(ctx, deps, req)
			},
		},
		{
			doc: Doc{
				Name: "send_group_msg", Category: "消息", Summary: "发送群消息",
				Params: []ParamDoc{
					{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
					{Name: "message", Type: "string|array", Required: true, Desc: "消息内容"},
					{Name: "auto_escape", Type: "boolean", Desc: "字符串消息是否按纯文本处理"},
				},
				Returns: "{ message_id }",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				groupID, _ := b.Int("group_id", actionkit.Positive())
				if !b.Has("group_id") {
					b.Required("group_id")
				}
				elements, ok := parseMessageField(b, p)
				autoEscape := b.BoolDefault("auto_escape", false)
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				if !ok {
					return model.Fail(model.RetBadRequest, "message is required")
				}
				return send(ctx, deps, model.SendRequest{GroupID: groupID, Elements: elements,
					AutoEscape: autoEscape})
			},
		},
		{
			doc: Doc{
				Name: "get_group_file_url", Category: "消息", Summary: "获取群文件下载地址",
				Params: []ParamDoc{
					{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
					{Name: "file_id", Type: "string", Required: true, Desc: "文件 ID"},
				},
				Returns: "{\"url\": http 地址}",
			},
			run: func(_ context.Context, p map[string]json.RawMessage) model.ActionResult {
				return runFileURL(deps, p)
			},
		},
		{
			doc: Doc{
				Name: "get_private_file_url", Category: "消息", Summary: "获取私聊文件下载地址",
				Params: []ParamDoc{
					{Name: "file_id", Type: "string", Required: true, Desc: "文件 ID"},
				},
				Returns: "{\"url\": http 地址}",
			},
			run: func(_ context.Context, p map[string]json.RawMessage) model.ActionResult {
				return runFileURL(deps, p)
			},
		},
		{
			doc: Doc{
				Name: "get_msg", Category: "消息", Summary: "获取消息",
				Params: []ParamDoc{{Name: "message_id", Type: "integer", Required: true, Desc: "消息 ID"}},
				Returns: "消息事件（去 post_type/self_id，附 real_id）",
			},
			run: func(_ context.Context, p map[string]json.RawMessage) model.ActionResult {
				return runGetMsg(deps, p)
			},
		},
		{
			doc: Doc{
				Name: "get_group_msg_history", Aliases: []string{"get_group_history"}, Category: "消息",
				Summary: "获取群历史消息",
				Params: []ParamDoc{
					{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
					{Name: "count", Type: "integer", Required: false, Desc: "条数，默认 20，范围 1..200"},
					{Name: "message_seq", Type: "integer", Required: false, Desc: "起始消息序号（可选）"},
					{Name: "message_id", Type: "integer", Required: false, Desc: "起始消息 ID（可选）"},
					{Name: "reverse_order", Type: "boolean", Required: false, Desc: "是否倒序返回（兼容 reverseOrder）"},
				},
				Returns: "{\"messages\": [消息对象...]}（默认最新在前，与实时事件同格式）",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				return runGroupHistory(ctx, deps, p)
			},
		},
		{
			doc: Doc{
				Name: "get_private_msg_history", Aliases: []string{"get_friend_msg_history"}, Category: "消息",
				Summary: "获取私聊历史消息",
				Params: []ParamDoc{
					{Name: "user_id", Type: "integer", Required: true, Desc: "QQ 号"},
					{Name: "count", Type: "integer", Required: false, Desc: "条数，默认 20，范围 1..200"},
					{Name: "message_seq", Type: "integer", Required: false, Desc: "起始消息序号（可选）"},
					{Name: "message_id", Type: "integer", Required: false, Desc: "起始消息 ID（可选）"},
					{Name: "reverse_order", Type: "boolean", Required: false, Desc: "是否倒序返回（兼容 reverseOrder）"},
				},
				Returns: "{\"messages\": [消息对象...]}（默认最新在前，与实时事件同格式）",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				return runPrivateHistory(ctx, deps, p)
			},
		},
		{
			doc: Doc{
				Name: "inject_message", Category: "调试",
				Summary: "构造一条消息事件注入真实事件流（不占消息管道，不经过QQ服务器）",
				Params: []ParamDoc{
					{Name: "user_id", Type: "integer", Required: true, Desc: "模拟发送者QQ号"},
					{Name: "message", Type: "array|string", Required: true, Desc: "OneBot消息段数组或CQ字符串"},
					{Name: "group_id", Type: "integer", Desc: "群号；不填为私聊事件"},
					{Name: "nickname", Type: "string", Desc: "发送者昵称"},
					{Name: "message_id", Type: "integer", Desc: "自定义消息ID（可选）"},
				},
				Returns: "{injected: true, message_id: N}",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				return runInjectMessage(ctx, deps, p)
			},
		},
		{
			doc: Doc{
				Name: "delete_msg", Category: "消息", Summary: "撤回消息",
				Params: []ParamDoc{{Name: "message_id", Type: "integer", Required: true, Desc: "消息 ID"}},
				Returns: "null",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				return runDeleteMsg(ctx, deps, p)
			},
		},
	}
}

func runSendMsg(ctx context.Context, deps Deps, p map[string]json.RawMessage) model.ActionResult {
	params := normaliseSendMsgParams(p)
	b := actionkit.New(params)
	msgType, _ := b.Str("message_type")
	groupID := b.IntDefault("group_id", 0, actionkit.NonNegative())
	userID := b.IntDefault("user_id", 0, actionkit.NonNegative())
	elements, ok := parseMessageField(b, params)
	autoEscape := b.BoolDefault("auto_escape", false)
	if b.Failed() {
		return model.Fail(model.RetBadRequest, "%s", b.Error())
	}
	if !ok {
		return model.Fail(model.RetBadRequest, "message is required")
	}

	isTemp := msgType == "private" && userID > 0 && groupID > 0
	if !isTemp && (msgType == "group" || groupID > 0) {
		if groupID <= 0 {
			return model.Fail(model.RetBadRequest, "group_id is required")
		}
		return send(ctx, deps, model.SendRequest{GroupID: groupID, Elements: elements, AutoEscape: autoEscape})
	}
	if userID <= 0 {
		return model.Fail(model.RetBadRequest, "user_id is required")
	}
	req := model.SendRequest{PeerID: userID, Elements: elements, AutoEscape: autoEscape}
	if isTemp {
		req.TempGroupID = groupID
	}
	return send(ctx, deps, req)
}

func normaliseSendMsgParams(p map[string]json.RawMessage) map[string]json.RawMessage {
	raw, ok := p["group_id"]
	if !ok {
		return p
	}
	if strings.TrimSpace(string(raw)) == `""` {
		out := make(map[string]json.RawMessage, len(p))
		for k, v := range p {
			if k == "group_id" {
				continue
			}
			out[k] = v
		}
		return out
	}
	return p
}

func parseMessageField(b *actionkit.Builder, p map[string]json.RawMessage) ([]model.Element, bool) {
	raw, present := b.Message("message")
	if !present {
		return nil, false
	}
	elems, err := msgparse.ParseMessage(raw, b.BoolDefault("auto_escape", false))
	if err != nil {
		b.Required("message")
		return nil, false
	}
	return elems, true
}

func send(ctx context.Context, deps Deps, req model.SendRequest) model.ActionResult {
	// A reply segment carries the runtime message id; the host needs the server
	// seq. The echo record (same conversation) holds it; a fresh send that has
	// not been echoed yet is rejected with a clear error rather than guessed.
	for i, el := range req.Elements {
		if el.Type != model.ElemReply || el.ReplyMsgID == 0 {
			continue
		}
		rec, ok := deps.Lookup(el.ReplyMsgID)
		if !ok || rec.Seq <= 0 {
			return model.Fail(model.RetBadRequest, "reply id %d: message not found", el.ReplyMsgID)
		}
		req.Elements[i].ReplySeq = rec.Seq
	}
	res, err := deps.Send(ctx, req)
	if err != nil {
		return hostFailure(err)
	}
	return model.OK(map[string]any{"message_id": res.MessageID})
}

func hostFailure(err error) model.ActionResult {
	switch {
	case errors.Is(err, model.ErrOffline):
		return model.Fail(model.RetFailed, "session offline")
	case errors.Is(err, model.ErrHostTimeout):
		return model.Fail(model.RetInternal, "host command timeout")
	default:
		return model.Fail(model.RetFailed, "%v", err)
	}
}

const (
	historyDefaultCount = 20
	historyMinCount     = 1
	historyMaxCount     = 200
)

type historyQuery struct {
	count        int
	anchorSeq    int64
	anchorMsgID  int32
	hasAnchorID  bool
	reverseOrder bool
}

func parseHistoryQuery(b *actionkit.Builder, deps Deps) historyQuery {
	n := historyDefaultCount
	if b.Has("count") {
		c, _ := b.Int("count", actionkit.AllowNegative())
		if c < historyMinCount {
			n = historyMinCount
		} else if c > historyMaxCount {
			n = historyMaxCount
		} else {
			n = int(c)
		}
	}
	seq := b.IntDefault("message_seq", 0, actionkit.NonNegative())
	msgID, hasMsgID := b.Int("message_id", actionkit.AllowNegative())
	reverseOrder := false
	if b.Has("reverse_order") {
		reverseOrder = b.BoolDefault("reverse_order", false)
	} else if b.Has("reverseOrder") {
		reverseOrder = b.BoolDefault("reverseOrder", false)
	}
	if seq == 0 && hasMsgID && msgID != 0 {
		if rec, ok := deps.Lookup(int32(msgID)); ok && rec.Seq > 0 {
			seq = rec.Seq
		}
	}
	return historyQuery{
		count:        n,
		anchorSeq:    seq,
		anchorMsgID:  int32(msgID),
		hasAnchorID:  hasMsgID && msgID != 0,
		reverseOrder: reverseOrder,
	}
}

func (q historyQuery) fetchCount() int {
	if q.anchorSeq > 0 || q.hasAnchorID {
		return historyMaxCount
	}
	return q.count
}

func applyHistoryQuery(list []map[string]any, q historyQuery) []map[string]any {
	if q.anchorSeq > 0 {
		filtered := make([]map[string]any, 0, min(len(list), q.count))
		for _, m := range list {
			if seq, ok := jsonInt64(m["message_seq"]); ok && seq > 0 && seq > q.anchorSeq {
				continue
			}
			filtered = append(filtered, m)
			if len(filtered) >= q.count {
				break
			}
		}
		list = filtered
	} else if q.hasAnchorID {
		for idx, m := range list {
			if id, ok := jsonInt64(m["message_id"]); ok && int32(id) == q.anchorMsgID {
				list = list[idx:]
				break
			}
		}
		if len(list) > q.count {
			list = list[:q.count]
		}
	}
	if q.reverseOrder && len(list) > 1 {
		for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 {
			list[i], list[j] = list[j], list[i]
		}
	}
	return list
}

func jsonInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int64:
		return n, true
	case int32:
		return int64(n), true
	case int:
		return int64(n), true
	default:
		return 0, false
	}
}

// runGroupHistory answers a history request with the newest messages of a group.
//
// History is addressed by group plus a bounded count (1..200), with optional
// message_seq/message_id anchor and reverse_order/reverseOrder sorting.
func runGroupHistory(ctx context.Context, deps Deps, p map[string]json.RawMessage) model.ActionResult {
	b := actionkit.New(p)
	groupID, _ := b.Int("group_id", actionkit.Positive())
	if !b.Has("group_id") {
		b.Required("group_id")
	}
	q := parseHistoryQuery(b, deps)
	if b.Failed() {
		return model.Fail(model.RetBadRequest, "%s", b.Error())
	}
	msgs, err := deps.History(ctx, groupID, q.fetchCount())
	if err != nil {
		return model.Fail(model.RetFailed, "history: %v", err)
	}
	list, err := historyList(msgs)
	if err != nil {
		return model.Fail(model.RetInternal, "history: %v", err)
	}
	list = applyHistoryQuery(list, q)
	return model.OK(map[string]any{"messages": list})
}

func runGetMsg(deps Deps, p map[string]json.RawMessage) model.ActionResult {
	b := actionkit.New(p)
	id, _ := b.Int("message_id", actionkit.AllowNegative())
	if !b.Has("message_id") {
		b.Required("message_id")
	}
	if b.Failed() {
		return model.Fail(model.RetBadRequest, "%s", b.Error())
	}
	rec, ok := deps.Lookup(int32(id))
	if !ok {
		// A quote can point at a message this runtime never saw (it started
		// later, or the target sits in another conversation). Failing makes
		// every consumer log an error it cannot fix, so answer with a minimal
		// record: the quote segment stays usable and the log stays clean.
		return model.OK(minimalMsgPayload(model.MessageRecord{MessageID: int32(id)}))
	}
	var payload map[string]any
	if len(rec.Payload) > 0 {
		if err := json.Unmarshal(rec.Payload, &payload); err != nil {
			return model.Fail(model.RetInternal, "stored message is corrupt")
		}
	}
	// A null or empty stored body leaves the map nil; fall back instead of
	// panicking on the writes below (a quote lookup must never take the
	// dispatcher down).
	if payload == nil {
		payload = minimalMsgPayload(rec)
	}
	delete(payload, "post_type")
	delete(payload, "self_id")
	// Older records hold the CQ string form; the consumer needs the array form to
	// parse a quote target, so normalise on read.
	if m, ok := payload["message"]; ok {
		if s, isStr := m.(string); isStr {
			payload["message"] = msgparse.CQToSegments(s)
			if _, has := payload["raw_message"]; !has {
				payload["raw_message"] = s
			}
		}
	}
	payload["real_id"] = rec.MessageID
	return model.OK(payload)
}

// runFileURL answers the two file-url actions from the media cache. A consumer
// calls them when a file segment carried no http address of its own.
func runFileURL(deps Deps, p map[string]json.RawMessage) model.ActionResult {
	b := actionkit.New(p)
	fileID, _ := b.Str("file_id")
	if b.Failed() || fileID == "" {
		return model.Fail(model.RetBadRequest, "file_id is required")
	}
	url, ok := deps.MediaURL(fileID)
	if !ok {
		return model.Fail(model.RetFailed, "file not available: id=%s", fileID)
	}
	return model.OK(map[string]any{"url": url, "file_id": fileID})
}

// minimalMsgPayload builds a get_msg answer for a record without stored body.
func minimalMsgPayload(rec model.MessageRecord) map[string]any {
	segments := []map[string]any{{"type": "text", "data": map[string]any{"text": ""}}}
	out := map[string]any{
		"message_id": rec.MessageID,
		"message":    segments,
		"raw_message": "",
		"font":       0,
		"user_id":    rec.UserID,
		"time":       rec.Time,
	}
	if rec.GroupID > 0 {
		out["message_type"] = "group"
		out["group_id"] = rec.GroupID
		out["sender"] = map[string]any{"user_id": rec.UserID, "nickname": "", "card": "", "role": "member"}
	} else {
		out["message_type"] = "private"
		out["sub_type"] = "friend"
		out["sender"] = map[string]any{"user_id": rec.UserID, "nickname": "", "sex": "unknown", "age": 0}
	}
	return out
}

func runDeleteMsg(ctx context.Context, deps Deps, p map[string]json.RawMessage) model.ActionResult {
	b := actionkit.New(p)
	id, _ := b.Int("message_id", actionkit.AllowNegative())
	if !b.Has("message_id") {
		b.Required("message_id")
	}
	if b.Failed() {
		return model.Fail(model.RetBadRequest, "%s", b.Error())
	}
	rec, ok := deps.Lookup(int32(id))
	if !ok {
		return model.Fail(model.RetFailed, "message not found or not retractable")
	}
	if err := deps.Delete(ctx, model.DeleteRequest{GroupID: rec.GroupID, PeerID: rec.PeerID, Seq: rec.Seq}); err != nil {
		if errors.Is(err, model.ErrOffline) {
			return model.Fail(model.RetFailed, "session offline")
		}
		if errors.Is(err, model.ErrHostTimeout) {
			return model.Fail(model.RetInternal, "host command timeout")
		}
		return model.Fail(model.RetFailed, "%v", err)
	}
	return model.OK(nil)
}

// historyList turns stored history into consumer-shaped objects, converting the
// CQ text form into the array form every reader expects.
func historyList(msgs any) ([]map[string]any, error) {
	raw, err := json.Marshal(msgs)
	if err != nil {
		return nil, fmt.Errorf("encode: %w", err)
	}
	var list []map[string]any
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	for _, m := range list {
		if v, ok := m["message"].(string); ok {
			m["message"] = msgparse.CQToSegments(v)
			if _, has := m["raw_message"]; !has {
				m["raw_message"] = v
			}
		}
	}
	return list, nil
}

func runPrivateHistory(ctx context.Context, deps Deps, p map[string]json.RawMessage) model.ActionResult {
	b := actionkit.New(p)
	userID, _ := b.Int("user_id", actionkit.Positive())
	if !b.Has("user_id") {
		b.Required("user_id")
	}
	q := parseHistoryQuery(b, deps)
	if b.Failed() {
		return model.Fail(model.RetBadRequest, "%s", b.Error())
	}
	msgs, err := deps.PrivateHistory(ctx, userID, q.fetchCount())
	if err != nil {
		return model.Fail(model.RetFailed, "history: %v", err)
	}
	list, err := historyList(msgs)
	if err != nil {
		return model.Fail(model.RetInternal, "history: %v", err)
	}
	list = applyHistoryQuery(list, q)
	return model.OK(map[string]any{"messages": list})
}

// runInjectMessage builds a synthetic message event and publishes it through the
// real feed. The consumer treats it like a live QQ message and answers through
// the normal action path, which leaves over the real pipe. No second client is
// attached, so nothing competes for the message pipe.
func runInjectMessage(ctx context.Context, deps Deps, p map[string]json.RawMessage) model.ActionResult {
	b := actionkit.New(p)
	userID, _ := b.Int("user_id")
	groupID := b.IntDefault("group_id", 0, actionkit.NonNegative())
	nick, _ := b.Str("nickname")
	msgID := b.IntDefault("message_id", 0)
	if !b.Has("message") {
		b.Required("message")
	}
	if b.Failed() {
		return model.Fail(model.RetBadRequest, "%s", b.Error())
	}
	if userID <= 0 {
		return model.Fail(model.RetBadRequest, "user_id is required")
	}
	elements, ok := parseMessageField(b, p)
	if !ok {
		return model.Fail(model.RetBadRequest, "message is required")
	}
	// Materialise inline media into the cache so the event carries a URL the
	// consumer can fetch at once. Inject messages are a debug tool: they must
	// not depend on QQ's asynchronous download path.
	for i := range elements {
		e := &elements[i]
		if e.FileID == "" || e.URL != "" {
			continue
		}
		if url, served := deps.MediaURL(e.FileID); served {
			e.URL = url
		}
	}
	if msgID == 0 {
		msgID = int64(time.Now().UnixNano() / 1000)
	}
	kind := model.KindFriendMessage
	if groupID > 0 {
		kind = model.KindGroupMessage
	}
	ev := model.Event{
		Kind:     kind,
		Time:     time.Now(),
		GroupID:  groupID,
		PeerID:   userID,
		UserID:   userID,
		Nick:     nick,
		Seq:      msgID,
		NTSeq:    msgID,
		Elements: elements,
		Text:     jinText(elements),
	}
	if groupID > 0 {
		ev.PeerID = groupID
		ev.UserID = userID
	}
	deps.InjectEvent(ev)
	return model.OK(map[string]any{"injected": true, "message_id": msgID})
}

// jinText flattens text elements for the event's plain-text field.
func jinText(els []model.Element) string {
	var b strings.Builder
	for _, e := range els {
		if e.Type == model.ElemText {
			b.WriteString(e.Text)
		} else if e.Summary != "" {
			b.WriteString(e.Summary)
		}
	}
	return b.String()
}
