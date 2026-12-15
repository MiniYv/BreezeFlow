package actions

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
	"obrt/internal/onebot/msgparse"
)

func forwardActions(deps Deps) []def {
	return []def{
		forwardAction("send_group_forward_msg", true, deps),
		forwardAction("send_private_forward_msg", false, deps),
		getForwardAction(deps),
	}
}

func getForwardAction(deps Deps) def {
	params := []ParamDoc{
		{Name: "message_id", Type: "integer", Desc: "OneBot runtime message id"},
		{Name: "id", Type: "string", Desc: "forward segment id or resid"},
		{Name: "resid", Type: "string", Desc: "alias for id"},
	}
	return def{doc: Doc{Name: "get_forward_msg", Category: "消息", Summary: "读取合并转发节点", Params: params, Returns: "{ messages }"}, run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
		reference, err := forwardReference(p)
		if err != nil {
			return model.Fail(model.RetBadRequest, "%v", err)
		}
		var rec model.MessageRecord
		var ok bool
		if lookup, supported := deps.(interface {
			LookupForward(string) (model.MessageRecord, bool)
		}); supported {
			rec, ok = lookup.LookupForward(reference)
		}
		if !ok {
			if id, err := strconv.ParseInt(reference, 10, 32); err == nil {
				rec, ok = deps.Lookup(int32(id))
			}
		}
		if !ok {
			return model.Fail(model.RetFailed, "forward message not found: %s", reference)
		}
		var payload map[string]json.RawMessage
		if err := json.Unmarshal(rec.Payload, &payload); err != nil {
			return model.Fail(model.RetInternal, "stored forward payload is corrupt")
		}
		elements, err := msgparse.ParseMessage(payload["message"], false)
		isForward := false
		for _, el := range elements {
			if el.Type == model.ElemForward && el.FileID != "" {
				isForward = true
				break
			}
		}
		if err != nil || !isForward {
			return model.Fail(model.RetBadRequest, "message is not a merged forward")
		}
		payload["message"], _ = json.Marshal(msgparse.Segments(elements))
		rec.Payload, _ = json.Marshal(payload)
		messages, err := deps.FetchForward(ctx, rec)
		if err != nil {
			return model.Fail(model.RetFailed, "forward fetch: %v", err)
		}
		if !forwardNodesHaveContent(messages) {
			return model.Fail(model.RetFailed, "forward fetch returned empty nodes")
		}
		fillForwardMediaURLs(messages, deps, 0)
		return model.OK(map[string]any{"messages": messages})
	}}
}

func forwardReference(p map[string]json.RawMessage) (string, error) {
	provided := 0
	for _, key := range []string{"message_id", "id", "resid"} {
		if _, ok := p[key]; ok {
			provided++
		}
	}
	if provided != 1 {
		return "", fmt.Errorf("provide exactly one of message_id, id or resid")
	}
	if _, ok := p["message_id"]; ok {
		b := actionkit.New(p)
		id, _ := b.Int("message_id", actionkit.AllowNegative())
		if b.Failed() {
			return "", fmt.Errorf("%s", b.Error())
		}
		if id == 0 || id != int64(int32(id)) {
			return "", fmt.Errorf("message_id must be a nonzero signed 32-bit runtime message ID")
		}
		return strconv.FormatInt(id, 10), nil
	}
	key := "id"
	if _, ok := p["resid"]; ok {
		key = "resid"
	}
	var reference string
	if json.Unmarshal(p[key], &reference) != nil || strings.TrimSpace(reference) == "" {
		return "", fmt.Errorf("%s must be a nonempty string", key)
	}
	return strings.TrimSpace(reference), nil
}

func forwardNodesHaveContent(nodes []map[string]any) bool {
	if len(nodes) == 0 {
		return false
	}
	for _, node := range nodes {
		content := node["message"]
		if value, ok := node["content"]; ok {
			content = value
		}
		if data, ok := node["data"].(map[string]any); ok {
			content = data["content"]
		}
		raw, err := json.Marshal(content)
		if err != nil {
			return false
		}
		elements, err := msgparse.ParseMessage(raw, false)
		if err != nil || len(elements) == 0 {
			return false
		}
		meaningful := false
		for _, el := range elements {
			if el.Type != model.ElemText || el.Text != "" {
				meaningful = true
			}
		}
		if !meaningful {
			return false
		}
	}
	return true
}

const maxForwardMediaDepth = 16

func fillForwardMediaURLs(value any, deps Deps, depth int) {
	if depth > maxForwardMediaDepth {
		return
	}
	switch v := value.(type) {
	case []map[string]any:
		for _, node := range v {
			fillForwardMediaURLs(node, deps, depth+1)
		}
	case []any:
		for _, item := range v {
			fillForwardMediaURLs(item, deps, depth+1)
		}
	case map[string]any:
		switch v["type"] {
		case "image", "record", "video", "file":
			if data, ok := v["data"].(map[string]any); ok {
				file, _ := data["file"].(string)
				url, _ := data["url"].(string)
				if file != "" && url == "" {
					if served, ok := deps.MediaURL(file); ok && served != "" {
						data["url"] = served
					}
				}
			}
		}
		for _, child := range v {
			fillForwardMediaURLs(child, deps, depth+1)
		}
	}
}

func forwardAction(name string, group bool, deps Deps) def {
	params := []ParamDoc{
		{Name: "messages", Type: "array", Required: true, Desc: "OneBot forward node array"},
		{Name: "message_type", Type: "string", Desc: "target type; must match this action"},
		{Name: "source", Type: "string", Desc: "forward card source label"},
		{Name: "summary", Type: "string", Desc: "forward card summary line"},
		{Name: "prompt", Type: "string", Desc: "forward card prompt text"},
		{Name: "news", Type: "array", Desc: "forward card news lines (string or {text})"},
	}
	if group {
		params = append([]ParamDoc{{Name: "group_id", Type: "integer", Required: true, Desc: "群号"}}, params...)
	} else {
		params = append([]ParamDoc{{Name: "user_id", Type: "integer", Required: true, Desc: "目标 QQ 号"}}, params...)
	}
	return def{doc: Doc{Name: name, Category: "消息", Summary: "发送合并转发消息", Params: params, Returns: "{ message_id, res_id, forward_id }"}, run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
		b := actionkit.New(p)
		var req model.ForwardRequest
		if group {
			req.GroupID, _ = b.Int("group_id", actionkit.Positive())
		} else {
			req.PeerID, _ = b.Int("user_id", actionkit.Positive())
		}
		messageType, _ := b.Str("message_type")
		req.Preview.Source, _ = b.Str("source")
		req.Preview.Summary, _ = b.Str("summary")
		req.Preview.Prompt, _ = b.Str("prompt")
		if b.Failed() {
			return model.Fail(model.RetBadRequest, "%s", b.Error())
		}
		if messageType != "" {
			want := "private"
			if group {
				want = "group"
			}
			if strings.TrimSpace(messageType) != want {
				return model.Fail(model.RetBadRequest, "message_type: must be %q for %s", want, name)
			}
		}
		news, err := forwardNews(p["news"])
		if err != nil {
			return model.Fail(model.RetBadRequest, "news: %v", err)
		}
		req.Preview.News = news
		rawMessages, ok := p["messages"]
		if !ok || len(rawMessages) == 0 || strings.TrimSpace(string(rawMessages)) == "null" {
			if alias, ok := p["message"]; ok {
				rawMessages = alias
			}
		}
		nodes, err := parseForwardNodes(rawMessages)
		if err != nil {
			return model.Fail(model.RetBadRequest, "messages: %v", err)
		}
		req.Nodes = nodes
		res, err := deps.SendForward(ctx, req)
		if err != nil {
			return hostFailure(err)
		}
		return model.OK(map[string]any{
			"message_id": res.MessageID,
			"res_id":     res.ForwardResid,
			"forward_id": res.ForwardResid,
		})
	}}
}

// forwardNews accepts plain strings or {text} objects, keeping only the text.
func forwardNews(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return nil, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("must be an array")
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		var text string
		if err := json.Unmarshal(item, &text); err == nil {
			out = append(out, text)
			continue
		}
		var obj struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(item, &obj); err != nil {
			return nil, fmt.Errorf("entries must be strings or {text}")
		}
		out = append(out, obj.Text)
	}
	return out, nil
}

type forwardNodeRaw struct {
	Type string                     `json:"type"`
	Data map[string]json.RawMessage `json:"data"`
}

func parseForwardNodes(raw json.RawMessage) ([]model.ForwardNode, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, fmt.Errorf("is required")
	}
	var rows []forwardNodeRaw
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("must be an array: %w", err)
	}
	if len(rows) == 0 || len(rows) > 100 {
		return nil, fmt.Errorf("must contain 1 to 100 nodes")
	}
	out := make([]model.ForwardNode, 0, len(rows))
	for i, row := range rows {
		if strings.ToLower(strings.TrimSpace(row.Type)) != "node" {
			return nil, fmt.Errorf("node %d: type must be node", i)
		}
		id := stringField(row.Data, "id")
		content, hasContent := row.Data["content"]
		if id != "" && hasContent {
			return nil, fmt.Errorf("node %d: id and custom content are mutually exclusive", i)
		}
		if id != "" {
			out = append(out, model.ForwardNode{ID: id})
			continue
		}
		if !hasContent {
			return nil, fmt.Errorf("node %d: id or content is required", i)
		}
		var rawContent []json.RawMessage
		if err := json.Unmarshal(content, &rawContent); err != nil {
			return nil, fmt.Errorf("node %d content: must be an array: %w", i, err)
		}
		elems := make([]model.Element, 0, len(rawContent))
		for j, item := range rawContent {
			parsed, err := msgparse.ParseMessage(item, false)
			if err != nil {
				return nil, fmt.Errorf("node %d content %d: %w", i, j, err)
			}
			if len(parsed) == 0 {
				return nil, fmt.Errorf("node %d content %d: unsupported or empty message segment", i, j)
			}
			elems = append(elems, parsed...)
		}
		uid, err := numericField(row.Data, "user_id")
		if err != nil {
			return nil, fmt.Errorf("node %d user_id: %w", i, err)
		}
		nick := stringField(row.Data, "nickname")
		if uid <= 0 || nick == "" || len(elems) == 0 {
			return nil, fmt.Errorf("node %d: custom node needs user_id, nickname and content", i)
		}
		out = append(out, model.ForwardNode{Custom: &model.ForwardCustomNode{UserID: uid, Nickname: nick, Content: elems}})
	}
	return out, nil
}

func stringField(m map[string]json.RawMessage, key string) string {
	var s string
	if raw, ok := m[key]; ok && json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	return ""
}

func numericField(m map[string]json.RawMessage, key string) (int64, error) {
	if raw, ok := m[key]; ok {
		if s := stringField(m, key); s != "" {
			return strconv.ParseInt(s, 10, 64)
		}
		var n int64
		if json.Unmarshal(raw, &n) == nil {
			return n, nil
		}
	}
	return 0, fmt.Errorf("must be a number")
}
