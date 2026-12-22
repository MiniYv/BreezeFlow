package convert

// v12.go -- OneBot 12 projection and the reverse parse used by send_message.
//
// V12 keeps the segment object shape but changes the envelope: type and
// detail_type replace post_type/message_type, every id is a string, time is a
// float in seconds, and message events carry alt_message instead of
// raw_message. The standard only defines a handful of detail types, so anything
// QQ-specific is emitted under a qq. prefix, which the extension rules allow.

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"obrt/internal/model"
)

type V12 struct {
	selfID     int64
	reportSelf bool
}

func NewV12(selfID int64, reportSelf bool) *V12 {
	return &V12{selfID: selfID, reportSelf: reportSelf}
}

func v12id(v int64) string { return strconv.FormatInt(v, 10) }

func (p *V12) selfRef() map[string]any {
	return map[string]any{"platform": "qq", "user_id": v12id(p.selfID)}
}

func (p *V12) base(ev model.Event, id, typ, detail, sub string) map[string]any {
	m := map[string]any{
		"id":          id,
		"time":        float64(ev.Time.UnixMilli()) / 1000,
		"type":        typ,
		"detail_type": detail,
		"sub_type":    sub,
	}
	// Meta events describe the implementation, not an account: the spec only
	// requires self on the other three types, and the examples omit it here.
	if typ != "meta" {
		m["self"] = p.selfRef()
	}
	return m
}

func (p *V12) Event(ev model.Event, id string) (map[string]any, error) {
	switch ev.Kind {
	case model.KindFriendMessage, model.KindGroupMessage, model.KindTempMessage:
		return p.message(ev, id)
	case model.KindMemberJoin, model.KindMemberLeave, model.KindGroupMute, model.KindGroupAdmin,
		model.KindFriendRecall, model.KindGroupRecall, model.KindPoke, model.KindEssence,
		model.KindFileUpload, model.KindFriendAdd, model.KindReaction, model.KindCardChange,
		model.KindTitleChange, model.KindGroupNameChange, model.KindInputStatus,
		model.KindProfileLike, model.KindBotOffline:
		return p.notice(ev, id)
	case model.KindFriendRequest, model.KindGroupInvite, model.KindGroupAddRequest:
		return p.request(ev, id)
	case model.KindMeta:
		// Lifecycle and heartbeat frames are built by the engine, which knows the
		// interval and version; a stored meta event has no V12 form of its own.
		return nil, nil
	case model.KindUnknown:
		return nil, nil
	}
	return nil, fmt.Errorf("convert: unsupported kind %q", ev.Kind)
}

func (p *V12) message(ev model.Event, id string) (map[string]any, error) {
	if ev.IsSelfSent() && !p.reportSelf {
		return nil, nil
	}
	detail, sub := "private", ""
	m := p.base(ev, id, "message", detail, sub)
	switch ev.Kind {
	case model.KindGroupMessage:
		m["detail_type"] = "group"
		m["group_id"] = v12id(ev.GroupID)
	case model.KindTempMessage:
		// V12 has no temp detail type; a temp message is a private message whose
		// origin group travels as an extension field.
		m["sub_type"] = "qq.temp"
		if ev.GroupID > 0 {
			m["qq.group_id"] = v12id(ev.GroupID)
		}
	}
	m["message_id"] = v12id(int64(ev.MessageID()))
	m["message"] = v12Segments(ev.Elements)
	m["alt_message"] = v12Alt(ev.Elements)
	m["user_id"] = v12id(ev.UserID)
	if ev.Nick != "" {
		m["qq.nickname"] = ev.Nick
	}
	if ev.Card != "" {
		m["qq.card"] = ev.Card
	}
	if ev.IsSelfSent() {
		m["qq.from_self"] = true
	}
	return m, nil
}

func (p *V12) notice(ev model.Event, id string) (map[string]any, error) {
	switch ev.Kind {
	case model.KindMemberJoin:
		sub := "join"
		operator := ev.OperatorID
		if ev.InvitorID > 0 {
			sub = "invite"
			operator = ev.InvitorID
		}
		m := p.base(ev, id, "notice", "group_member_increase", sub)
		m["group_id"] = v12id(ev.GroupID)
		m["user_id"] = v12id(ev.UserID)
		m["operator_id"] = v12id(operator)
		return m, nil

	case model.KindMemberLeave:
		sub := "leave"
		switch ev.SubType {
		case "disband":
			sub = "qq.disband"
		case "kick":
			sub = "kick"
			if ev.UserID == p.selfID {
				sub = "qq.kick_me"
			}
		}
		m := p.base(ev, id, "notice", "group_member_decrease", sub)
		m["group_id"] = v12id(ev.GroupID)
		m["user_id"] = v12id(ev.UserID)
		m["operator_id"] = v12id(ev.OperatorID)
		return m, nil

	case model.KindGroupMute:
		sub := "lift_ban"
		if ev.Duration > 0 {
			sub = "ban"
		}
		m := p.base(ev, id, "notice", "qq.group_ban", sub)
		m["group_id"] = v12id(ev.GroupID)
		m["user_id"] = v12id(ev.UserID)
		m["operator_id"] = v12id(ev.OperatorID)
		m["duration"] = ev.Duration
		return m, nil

	case model.KindGroupAdmin:
		sub := "unset"
		if ev.Set {
			sub = "set"
		}
		m := p.base(ev, id, "notice", "qq.group_admin", sub)
		m["group_id"] = v12id(ev.GroupID)
		m["user_id"] = v12id(ev.UserID)
		return m, nil

	case model.KindFriendRecall:
		msgID := model.MessageID(ev.Seq, ev.UserID, model.PrivateNamespace(ev.BySelf, false))
		m := p.base(ev, id, "notice", "private_message_delete", "")
		m["user_id"] = v12id(ev.UserID)
		m["message_id"] = v12id(int64(msgID))
		return m, nil

	case model.KindGroupRecall:
		sub := "recall"
		if ev.OperatorID > 0 && ev.OperatorID != ev.UserID {
			sub = "delete"
		}
		msgID := model.MessageID(ev.Seq, ev.GroupID, model.NSGroup)
		m := p.base(ev, id, "notice", "group_message_delete", sub)
		m["group_id"] = v12id(ev.GroupID)
		m["message_id"] = v12id(int64(msgID))
		m["user_id"] = v12id(ev.UserID)
		m["operator_id"] = v12id(ev.OperatorID)
		return m, nil

	case model.KindPoke:
		m := p.base(ev, id, "notice", "qq.poke", "")
		m["user_id"] = v12id(ev.UserID)
		m["target_id"] = v12id(ev.TargetID)
		if ev.GroupID > 0 {
			m["group_id"] = v12id(ev.GroupID)
		}
		if ev.Action != "" {
			m["qq.action"] = ev.Action
		}
		return m, nil

	case model.KindEssence:
		sub := "delete"
		if ev.Set {
			sub = "add"
		}
		m := p.base(ev, id, "notice", "qq.group_essence", sub)
		m["group_id"] = v12id(ev.GroupID)
		m["user_id"] = v12id(ev.UserID)
		m["operator_id"] = v12id(ev.OperatorID)
		m["message_id"] = v12id(int64(model.MessageID(ev.Seq, ev.GroupID, model.NSGroup)))
		return m, nil

	case model.KindFileUpload:
		m := p.base(ev, id, "notice", "qq.group_file_upload", "")
		m["group_id"] = v12id(ev.GroupID)
		m["user_id"] = v12id(ev.UserID)
		if ev.File != nil {
			m["file"] = map[string]any{
				"file_id": ev.File.ID, "name": ev.File.Name, "size": ev.File.Size,
			}
		}
		return m, nil

	case model.KindFriendAdd:
		m := p.base(ev, id, "notice", "friend_increase", "")
		m["user_id"] = v12id(ev.UserID)
		return m, nil

	case model.KindReaction:
		m := p.base(ev, id, "notice", "qq.group_reaction", "")
		m["group_id"] = v12id(ev.GroupID)
		m["user_id"] = v12id(ev.UserID)
		m["operator_id"] = v12id(ev.OperatorID)
		if ev.EmojiID != "" {
			m["qq.emoji_id"] = ev.EmojiID
		}
		if ev.Count > 0 {
			m["qq.count"] = ev.Count
		}
		return m, nil

	case model.KindCardChange:
		m := p.base(ev, id, "notice", "qq.group_card_change", "")
		m["group_id"] = v12id(ev.GroupID)
		m["user_id"] = v12id(ev.UserID)
		m["operator_id"] = v12id(ev.OperatorID)
		m["qq.card_new"] = ev.CardNew
		m["qq.card_old"] = ev.CardOld
		return m, nil

	case model.KindTitleChange:
		m := p.base(ev, id, "notice", "qq.group_title_change", "")
		m["group_id"] = v12id(ev.GroupID)
		m["user_id"] = v12id(ev.UserID)
		m["operator_id"] = v12id(ev.OperatorID)
		m["qq.title"] = ev.Title
		return m, nil

	case model.KindGroupNameChange:
		m := p.base(ev, id, "notice", "qq.group_name_change", "")
		m["group_id"] = v12id(ev.GroupID)
		m["operator_id"] = v12id(ev.OperatorID)
		m["qq.new_name"] = ev.NewName
		return m, nil

	case model.KindInputStatus:
		m := p.base(ev, id, "notice", "qq.input_status", "")
		m["user_id"] = v12id(ev.UserID)
		m["qq.status"] = ev.Phase
		return m, nil

	case model.KindProfileLike:
		m := p.base(ev, id, "notice", "qq.profile_like", "")
		m["user_id"] = v12id(ev.UserID)
		m["operator_id"] = v12id(ev.OperatorID)
		m["qq.times"] = ev.Times
		return m, nil

	case model.KindBotOffline:
		m := p.base(ev, id, "notice", "qq.bot_offline", "")
		m["qq.reason"] = ev.Text
		return m, nil
	}
	return nil, nil
}

func (p *V12) request(ev model.Event, id string) (map[string]any, error) {
	// The standard defines no request detail types, so these are extensions; a
	// consumer that waits for the V11 "request" event needs to know the prefix.
	switch ev.Kind {
	case model.KindFriendRequest:
		m := p.base(ev, id, "request", "qq.friend_request", "")
		m["user_id"] = v12id(ev.UserID)
		m["comment"] = ev.Text
		m["flag"] = ev.Flag
		return m, nil
	case model.KindGroupInvite:
		sub := ev.SubType
		if sub != "add" && sub != "invite" {
			sub = "invite"
		}
		m := p.base(ev, id, "request", "qq.group_invite", sub)
		m["group_id"] = v12id(ev.GroupID)
		m["user_id"] = v12id(ev.UserID)
		m["comment"] = ev.Text
		m["flag"] = ev.Flag
		if ev.InvitedID > 0 {
			m["qq.invited_id"] = v12id(ev.InvitedID)
		}
		return m, nil
	case model.KindGroupAddRequest:
		m := p.base(ev, id, "request", "qq.group_add_request", "add")
		m["group_id"] = v12id(ev.GroupID)
		m["user_id"] = v12id(ev.UserID)
		m["comment"] = ev.Text
		m["flag"] = ev.Flag
		return m, nil
	}
	return nil, nil
}

// v12Segments maps neutral elements onto the standard segment set. Segments the
// standard does not define keep the qq. prefix instead of being dropped, so a
// consumer can still see a face or a card.
func v12Segments(els []model.Element) []map[string]any {
	out := make([]map[string]any, 0, len(els))
	for _, el := range els {
		var typ string
		data := map[string]any{}
		switch el.Type {
		case model.ElemText:
			typ, data = "text", map[string]any{"text": el.Text}
		case model.ElemAt:
			if el.UIN == 0 {
				typ, data = "mention_all", map[string]any{}
			} else {
				typ, data = "mention", map[string]any{"user_id": v12id(el.UIN)}
			}
		case model.ElemReply:
			typ = "reply"
			data["message_id"] = v12id(int64(el.ReplyMsgID))
			if el.ReplySender > 0 {
				data["user_id"] = v12id(el.ReplySender)
			}
		case model.ElemImage:
			typ, data = "image", v12FileData(el)
		case model.ElemRecord:
			typ, data = "voice", v12FileData(el)
		case model.ElemVideo:
			typ, data = "video", v12FileData(el)
		case model.ElemFile:
			typ, data = "file", v12FileData(el)
		case model.ElemFace:
			typ, data = "qq.face", map[string]any{"id": v12id(el.FaceID)}
		case model.ElemForward:
			typ, data = "qq.forward", map[string]any{"id": el.FileID}
		case model.ElemJSON:
			typ, data = "qq.json", map[string]any{"data": el.Text}
		case model.ElemXML:
			typ, data = "qq.xml", map[string]any{"data": el.Text}
		case model.ElemMarkdown:
			typ, data = "qq.markdown", map[string]any{"data": el.Text}
		case model.ElemMface:
			typ, data = "qq.mface", map[string]any{"emoji_id": el.EmojiID, "summary": el.Summary}
		case model.ElemPoke:
			typ, data = "qq.poke", map[string]any{"user_id": v12id(el.UIN)}
		default:
			continue
		}
		out = append(out, map[string]any{"type": typ, "data": data})
	}
	return out
}

func v12FileData(el model.Element) map[string]any {
	id := el.FileID
	if id == "" {
		id = el.URL
	}
	data := map[string]any{"file_id": id}
	// The standard only defines file_id; the address is an extension because a
	// QQ file id means nothing to a consumer that cannot resolve it.
	if el.URL != "" && el.URL != id {
		data["qq.url"] = el.URL
	}
	if el.Name != "" {
		data["qq.name"] = el.Name
	}
	return data
}

// v12Alt renders the plain-text stand-in V12 requires alongside the segments.
func v12Alt(els []model.Element) string {
	var b strings.Builder
	for _, el := range els {
		switch el.Type {
		case model.ElemText:
			b.WriteString(el.Text)
		case model.ElemAt:
			if el.UIN == 0 {
				b.WriteString("[@全体成员]")
			} else {
				b.WriteString("[@" + v12id(el.UIN) + "]")
			}
		case model.ElemImage:
			b.WriteString("[图片]")
		case model.ElemRecord:
			b.WriteString("[语音]")
		case model.ElemVideo:
			b.WriteString("[视频]")
		case model.ElemFile:
			b.WriteString("[文件]")
		case model.ElemFace, model.ElemMface:
			b.WriteString("[表情]")
		case model.ElemReply:
			b.WriteString("[回复]")
		case model.ElemForward:
			b.WriteString("[合并转发]")
		case model.ElemJSON, model.ElemXML, model.ElemMarkdown:
			b.WriteString("[卡片]")
		case model.ElemPoke:
			b.WriteString("[戳一戳]")
		}
	}
	return b.String()
}

// ParseV12Message accepts the three request-side shapes the standard allows: a
// segment array, a single segment object, or a plain string meaning one text
// segment.
func ParseV12Message(raw json.RawMessage) ([]model.Element, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("message is required")
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return []model.Element{{Type: model.ElemText, Text: s}}, nil
	}
	var one struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &one); err == nil && one.Type != "" {
		el, err := v12Element(one.Type, one.Data)
		if err != nil {
			return nil, err
		}
		return []model.Element{el}, nil
	}
	var many []struct {
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &many); err != nil {
		return nil, fmt.Errorf("message must be a segment array, a segment or a string")
	}
	out := make([]model.Element, 0, len(many))
	for _, seg := range many {
		el, err := v12Element(seg.Type, seg.Data)
		if err != nil {
			return nil, err
		}
		out = append(out, el)
	}
	return out, nil
}

func v12Element(typ string, data json.RawMessage) (model.Element, error) {
	var d map[string]json.RawMessage
	if len(data) > 0 {
		if err := json.Unmarshal(data, &d); err != nil {
			return model.Element{}, fmt.Errorf("segment %q: data must be an object", typ)
		}
	}
	switch typ {
	case "text":
		text, err := v12String(d, "text")
		if err != nil {
			return model.Element{}, err
		}
		return model.Element{Type: model.ElemText, Text: text}, nil
	case "mention":
		uin, err := v12Int(d, "user_id")
		if err != nil {
			return model.Element{}, err
		}
		return model.Element{Type: model.ElemAt, UIN: uin}, nil
	case "mention_all":
		return model.Element{Type: model.ElemAt, UIN: 0}, nil
	case "image", "voice", "audio", "video", "file":
		id, err := v12String(d, "file_id")
		if err != nil {
			return model.Element{}, err
		}
		el := model.Element{Type: model.ElemImage, FileID: id}
		switch typ {
		case "voice", "audio":
			el.Type = model.ElemRecord
		case "video":
			el.Type = model.ElemVideo
		case "file":
			el.Type = model.ElemFile
		}
		if url, err := v12String(d, "qq.url"); err == nil {
			el.URL = url
		}
		if name, err := v12String(d, "qq.name"); err == nil {
			el.Name = name
		}
		return el, nil
	case "reply":
		id, err := v12Int(d, "message_id")
		if err != nil {
			return model.Element{}, err
		}
		el := model.Element{Type: model.ElemReply, ReplyMsgID: int32(id)}
		if sender, err := v12Int(d, "user_id"); err == nil {
			el.ReplySender = sender
		}
		return el, nil
	case "qq.face":
		id, err := v12Int(d, "id")
		if err != nil {
			return model.Element{}, err
		}
		return model.Element{Type: model.ElemFace, FaceID: id}, nil
	case "qq.json":
		text, _ := v12String(d, "data")
		return model.Element{Type: model.ElemJSON, Text: text}, nil
	case "qq.xml":
		text, _ := v12String(d, "data")
		return model.Element{Type: model.ElemXML, Text: text}, nil
	case "qq.markdown":
		text, _ := v12String(d, "data")
		return model.Element{Type: model.ElemMarkdown, Text: text}, nil
	case "qq.forward":
		id, _ := v12String(d, "id")
		return model.Element{Type: model.ElemForward, FileID: id}, nil
	}
	return model.Element{}, fmt.Errorf("unsupported segment %q", typ)
}

func v12String(d map[string]json.RawMessage, key string) (string, error) {
	raw, ok := d[key]
	if !ok {
		return "", fmt.Errorf("segment field %q is required", key)
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s, nil
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err == nil {
		return n.String(), nil
	}
	return "", fmt.Errorf("segment field %q must be a string", key)
}

func v12Int(d map[string]json.RawMessage, key string) (int64, error) {
	raw, ok := d[key]
	if !ok {
		return 0, fmt.Errorf("segment field %q is required", key)
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err == nil {
		if v, err := n.Int64(); err == nil {
			return v, nil
		}
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
		if err == nil {
			return v, nil
		}
	}
	return 0, fmt.Errorf("segment field %q must be an integer", key)
}
