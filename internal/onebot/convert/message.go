package convert

import (
	"obrt/internal/model"
	"obrt/internal/onebot/msgparse"
)

// replyLookup lets the caller verify a candidate runtime id against the
// message store; nil keeps the namespace-only computation.
type replyLookupFunc func(id int32) bool

func (p *Projector) SetReplyLookup(fn func(id int32) bool) {
	p.replyLookup = replyLookupFunc(fn)
}

// replyNamespaces lists the namespaces a quoted message may have been stored
// under, current event's namespace first.
func replyNamespaces(ev model.Event) []string {
	if ev.GroupID > 0 {
		return []string{model.NSGroup}
	}
	return []string{ev.MessageNamespace(), model.NSPrivateNT, model.NSPrivateSent,
		model.NSPrivate, model.NSGroupTemp}
}

func (p *Projector) message(ev model.Event) (map[string]any, error) {
	isSelf := ev.IsSelfSent()
	postType := "message"
	if isSelf {
		if !p.reportSelf {
			return nil, nil
		}
		// A group self message asks for a wake word before a consumer answers, so
		// it stays post_type "message" and remains visible. A private one does
		// not: the consumer treats every private message as input and would talk
		// to itself in a loop. The standard "message_sent" form keeps it out of
		// that path.
		if ev.Kind != model.KindGroupMessage {
			postType = "message_sent"
		}
	}
	// A reply segment is stored with the target's seq; OneBot's id is the runtime
	// message id of the quoted message. The quoted record may live under a
	// different namespace than this event (private sent vs received), so each
	// candidate is verified against the store when a lookup is wired.
	elems := ev.Elements
	for i, el := range elems {
		if el.Type != model.ElemReply || el.ReplyMsgID != 0 || el.ReplySeq <= 0 {
			continue
		}
		session := model.SessionKey(ev.GroupID, ev.PeerID)
		for _, ns := range replyNamespaces(ev) {
			id := model.MessageID(el.ReplySeq, session, ns)
			if p.replyLookup != nil && !p.replyLookup(id) {
				continue
			}
			elems[i].ReplyMsgID = id
			break
		}
	}
	segs := msgparse.ToSegments(elems)
	raw := msgparse.RenderCQ(elems)
	for i, el := range elems {
		if el.Type != model.ElemAt || el.AtName == "" || i >= len(segs) {
			continue
		}
		if data, ok := segs[i]["data"].(map[string]any); ok {
			data["name"] = el.AtName
		}
	}

	var messageField any = segs
	if p.format == "string" {
		messageField = raw
	}

	fields := map[string]any{
		"message_id":  ev.MessageID(),
		"message_seq": ev.Seq,
		"message":     messageField,
		"raw_message": raw,
		"font":        0,
		"user_id":     ev.UserID,
	}

	if ev.Kind == model.KindGroupMessage {
		fields["message_type"] = "group"
		fields["sub_type"] = "normal"
		fields["group_id"] = ev.GroupID
		fields["group_name"] = ev.GroupName
		role := ev.Role
		if role == "" {
			role = "member"
		}
		fields["sender"] = map[string]any{
			"user_id":  ev.UserID,
			"nickname": ev.Nick,
			"card":     ev.Card,
			"role":     role,
			"sex":      "unknown",
			"age":      0,
		}
		fields["anonymous"] = nil
	} else {
		subType := "friend"
		if ev.Kind == model.KindTempMessage {
			subType = "group"
		}
		fields["message_type"] = "private"
		fields["sub_type"] = subType
		sender := map[string]any{
			"user_id":  ev.UserID,
			"nickname": ev.Nick,
			"sex":      "unknown",
			"age":      0,
		}
		if subType == "group" && ev.GroupID > 0 {
			sender["group_id"] = ev.GroupID
		}
		fields["sender"] = sender
		if isSelf && ev.PeerID > 0 && ev.PeerID != p.selfID {
			fields["target_id"] = ev.PeerID
		}
	}
	return fill(p.envelope(ev, postType), fields), nil
}
