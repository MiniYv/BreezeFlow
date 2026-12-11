package convert

import (
	"obrt/internal/model"
)

func messageIDFor(seq, session int64, ns string) int32 {
	return model.MessageID(seq, session, ns)
}

func (p *Projector) notice(ev model.Event) (map[string]any, error) {
	switch ev.Kind {
	case model.KindMemberJoin:
		sub := ev.SubType
		if sub != "invite" {
			sub = "approve"
		}
		invitor := ev.InvitorID
		status := "unknown"
		if invitor > 0 {
			status = "known"
		}
		return fill(p.envelope(ev, "notice"), map[string]any{
			"notice_type":    "group_increase",
			"sub_type":       sub,
			"group_id":       ev.GroupID,
			"operator_id":    ev.OperatorID,
			"user_id":        ev.UserID,
			"invitor_id":     invitor,
			"invitor_status": status,
		}), nil

	case model.KindMemberLeave:
		sub := "leave"
		switch ev.SubType {
		case "disband":
			sub = "disband"
		case "kick":
			if ev.UserID == p.selfID {
				sub = "kick_me"
			} else {
				sub = "kick"
			}
		}
		return fill(p.envelope(ev, "notice"), map[string]any{
			"notice_type": "group_decrease",
			"sub_type":    sub,
			"group_id":    ev.GroupID,
			"operator_id": ev.OperatorID,
			"user_id":     ev.UserID,
		}), nil

	case model.KindGroupMute:
		sub := "lift_ban"
		// A positive duration is a per-member ban; a negative one marks the
		// whole-group ban (user 0). Either is still a ban, not an unban.
		if ev.Duration != 0 {
			sub = "ban"
		}
		return fill(p.envelope(ev, "notice"), map[string]any{
			"notice_type": "group_ban",
			"sub_type":    sub,
			"group_id":    ev.GroupID,
			"operator_id": ev.OperatorID,
			"user_id":     ev.UserID,
			"duration":    ev.Duration,
		}), nil

	case model.KindGroupAdmin:
		sub := "unset"
		if ev.Set {
			sub = "set"
		}
		return fill(p.envelope(ev, "notice"), map[string]any{
			"notice_type": "group_admin",
			"sub_type":    sub,
			"group_id":    ev.GroupID,
			"user_id":     ev.UserID,
		}), nil

	case model.KindFriendRecall:
		id := messageIDFor(ev.Seq, ev.UserID, model.PrivateNamespace(ev.BySelf, false))
		return fill(p.envelope(ev, "notice"), map[string]any{
			"notice_type": "friend_recall",
			"user_id":     ev.UserID,
			"message_id":  id,
		}), nil

	case model.KindGroupRecall:
		id := messageIDFor(ev.Seq, ev.GroupID, model.NSGroup)
		return fill(p.envelope(ev, "notice"), map[string]any{
			"notice_type": "group_recall",
			"group_id":    ev.GroupID,
			"operator_id": ev.OperatorID,
			"user_id":     ev.UserID,
			"message_id":  id,
		}), nil

	case model.KindPoke:
		fields := map[string]any{
			"notice_type":    "notify",
			"sub_type":       "poke",
			"user_id":        ev.UserID,
			"target_id":      ev.TargetID,
			"action":         ev.Action,
			"suffix":         ev.Suffix,
			"action_img_url": ev.ActionImg,
		}
		if ev.GroupID > 0 {
			fields["group_id"] = ev.GroupID
		} else {
			fields["sender_id"] = ev.OperatorID
		}
		return fill(p.envelope(ev, "notice"), fields), nil

	case model.KindEssence:
		sub := "delete"
		if ev.Set {
			sub = "add"
		}
		return fill(p.envelope(ev, "notice"), map[string]any{
			"notice_type": "essence",
			"sub_type":    sub,
			"group_id":    ev.GroupID,
			"user_id":     ev.UserID,
			"sender_id":   ev.UserID,
			"operator_id": ev.OperatorID,
			"message_id":  messageIDFor(ev.Seq, ev.GroupID, model.NSGroup),
			"message_seq": ev.Seq,
			"random":      ev.Random,
		}), nil

	case model.KindFileUpload:
		file := map[string]any{"id": "", "name": "", "size": int64(0), "busid": int64(0)}
		if ev.File != nil {
			file["id"] = ev.File.ID
			file["name"] = ev.File.Name
			file["size"] = ev.File.Size
			file["busid"] = ev.File.BusID
		}
		return fill(p.envelope(ev, "notice"), map[string]any{
			"notice_type": "group_upload",
			"group_id":    ev.GroupID,
			"user_id":     ev.UserID,
			"file":        file,
		}), nil

	case model.KindFriendAdd:
		return fill(p.envelope(ev, "notice"), map[string]any{
			"notice_type": "friend_add",
			"user_id":     ev.UserID,
		}), nil

	case model.KindReaction:
		sub := "remove"
		if ev.Add {
			sub = "add"
		}
		return fill(p.envelope(ev, "notice"), map[string]any{
			"notice_type": "group_msg_emoji_like",
			"sub_type":    sub,
			"group_id":    ev.GroupID,
			"user_id":     ev.OperatorID,
			"operator_id": ev.OperatorID,
			"message_id":  messageIDFor(ev.Seq, ev.GroupID, model.NSGroup),
			"message_seq": ev.Seq,
			"likes":       []map[string]any{{"emoji_id": ev.EmojiID, "count": ev.Count}},
		}), nil

	case model.KindCardChange:
		return fill(p.envelope(ev, "notice"), map[string]any{
			"notice_type": "group_card",
			"group_id":    ev.GroupID,
			"user_id":     ev.UserID,
			"card_new":    ev.CardNew,
			"card_old":    ev.CardOld,
		}), nil

	case model.KindTitleChange:
		return fill(p.envelope(ev, "notice"), map[string]any{
			"notice_type": "notify",
			"sub_type":    "title",
			"group_id":    ev.GroupID,
			"user_id":     ev.UserID,
			"title":       ev.Title,
		}), nil

	case model.KindGroupNameChange:
		return fill(p.envelope(ev, "notice"), map[string]any{
			"notice_type": "notify",
			"sub_type":    "group_name",
			"group_id":    ev.GroupID,
			"user_id":     ev.OperatorID,
			"name_new":    ev.NewName,
		}), nil

	case model.KindInputStatus:
		return fill(p.envelope(ev, "notice"), map[string]any{
			"notice_type": "notify",
			"sub_type":    "input_status",
			"user_id":     ev.UserID,
			"event_type":  ev.EventType,
			"status_text": ev.Text,
		}), nil

	case model.KindProfileLike:
		return fill(p.envelope(ev, "notice"), map[string]any{
			"notice_type":   "notify",
			"sub_type":      "profile_like",
			"operator_id":   ev.OperatorID,
			"operator_nick": ev.Nick,
			"times":         ev.Times,
		}), nil

	case model.KindBotOffline:
		return fill(p.envelope(ev, "notice"), map[string]any{
			"notice_type": "bot_offline",
			"user_id":     p.selfID,
			"tag":         ev.Tag,
			"message":     ev.Text,
		}), nil

	case model.KindFriendDelete:
		return fill(p.envelope(ev, "notice"), map[string]any{
			"notice_type": "friend_delete",
			"user_id":     ev.UserID,
		}), nil

	case model.KindDeviceOnline:
		return fill(p.envelope(ev, "notice"), map[string]any{
			"notice_type": "notify",
			"sub_type":    "device_online",
			"user_id":     ev.UserID,
			"device_name": ev.DeviceName,
			"device_type": ev.DeviceType,
		}), nil

	case model.KindDeviceOffline:
		return fill(p.envelope(ev, "notice"), map[string]any{
			"notice_type": "notify",
			"sub_type":    "device_offline",
			"user_id":     ev.UserID,
			"device_name": ev.DeviceName,
			"device_type": ev.DeviceType,
		}), nil

	case model.KindGroupAnnouncement:
		return fill(p.envelope(ev, "notice"), map[string]any{
			"notice_type": "notify",
			"sub_type":    "group_announcement",
			"group_id":    ev.GroupID,
			"user_id":     ev.OperatorID,
			"text":        ev.Text,
		}), nil
	}
	return nil, nil
}
