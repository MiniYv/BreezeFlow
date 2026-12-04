package sdk

import "encoding/json"

type Event map[string]any

func (e Event) Raw() map[string]any { return map[string]any(e) }

func (e Event) PostType() string { return stringField(e, "post_type") }

func (e Event) MessageType() string { return stringField(e, "message_type") }

func (e Event) NoticeType() string { return stringField(e, "notice_type") }

func (e Event) MetaEventType() string { return stringField(e, "meta_event_type") }

func (e Event) SelfID() int64 {
	v, ok := e["self_id"]
	if !ok {
		return 0
	}
	switch n := v.(type) {
	case float64:
		return int64(n)
	case json.Number:
		i, _ := n.Int64()
		return i
	case int64:
		return n
	}
	return 0
}

func (e Event) GroupID() int64 { return int64Field(e, "group_id") }

func (e Event) UserID() int64 { return int64Field(e, "user_id") }

func stringField(e Event, key string) string {
	if v, ok := e[key].(string); ok {
		return v
	}
	return ""
}

func int64Field(e Event, key string) int64 {
	v, ok := e[key]
	if !ok {
		return 0
	}
	switch n := v.(type) {
	case float64:
		return int64(n)
	case json.Number:
		i, _ := n.Int64()
		return i
	case int64:
		return n
	}
	return 0
}
