package milky

import (
	"time"

	"obrt/internal/model"
)

// ProjectEvent converts a BreezeFlow domain event into a Milky 1.0 EventEnvelope.
func ProjectEvent(ev model.Event, selfID int64) (EventEnvelope, bool) {
	ts := ev.Time.Unix()
	if ts <= 0 {
		ts = time.Now().Unix()
	}
	if selfID <= 0 {
		selfID = ev.SelfUIN
	}

	env := EventEnvelope{
		Time:   ts,
		SelfID: selfID,
	}

	switch ev.Kind {
	case model.KindFriendMessage, model.KindGroupMessage, model.KindTempMessage:
		env.EventType = "message_receive"
		env.Data = projectIncomingMessage(ev, ts)
		return env, true

	case model.KindGroupRecall:
		env.EventType = "message_recall"
		env.Data = map[string]any{
			"message_scene": "group",
			"peer_id":       ev.GroupID,
			"group_id":      ev.GroupID,
			"message_seq":   ev.Seq,
			"sender_id":     ev.UserID,
			"author_id":     ev.UserID,
			"operator_id":   ev.OperatorID,
		}
		return env, true

	case model.KindFriendRecall:
		peer := ev.PeerID
		if peer == 0 {
			peer = ev.UserID
		}
		env.EventType = "message_recall"
		env.Data = map[string]any{
			"message_scene": "friend",
			"peer_id":       peer,
			"user_id":       peer,
			"message_seq":   ev.Seq,
			"sender_id":     ev.UserID,
			"operator_id":   ev.UserID,
		}
		return env, true

	case model.KindPoke:
		if ev.GroupID > 0 {
			env.EventType = "group_nudge"
			env.Data = map[string]any{
				"group_id":           ev.GroupID,
				"sender_id":          ev.UserID,
				"receiver_id":        ev.TargetID,
				"target_id":          ev.TargetID,
				"display_action":     ev.Action,
				"display_suffix":     ev.Suffix,
				"display_action_img": ev.ActionImg,
			}
		} else {
			env.EventType = "friend_nudge"
			env.Data = map[string]any{
				"user_id":            ev.UserID,
				"sender_id":          ev.UserID,
				"receiver_id":        ev.TargetID,
				"target_id":          ev.TargetID,
				"is_self_send":       ev.UserID == selfID,
				"is_self_receive":    ev.TargetID == selfID,
				"display_action":     ev.Action,
				"display_suffix":     ev.Suffix,
				"display_action_img": ev.ActionImg,
			}
		}
		return env, true

	case model.KindMemberJoin:
		env.EventType = "group_member_increase"
		env.Data = map[string]any{
			"group_id":    ev.GroupID,
			"user_id":     ev.UserID,
			"operator_id": ev.OperatorID,
			"invitor_id":  ev.InvitorID,
		}
		return env, true

	case model.KindMemberLeave:
		env.EventType = "group_member_decrease"
		env.Data = map[string]any{
			"group_id":    ev.GroupID,
			"user_id":     ev.UserID,
			"operator_id": ev.OperatorID,
		}
		return env, true

	case model.KindGroupMute:
		if ev.UserID == 0 {
			env.EventType = "group_whole_mute"
			env.Data = map[string]any{
				"group_id":    ev.GroupID,
				"operator_id": ev.OperatorID,
				"is_mute":     ev.Duration > 0,
			}
		} else {
			env.EventType = "group_mute"
			env.Data = map[string]any{
				"group_id":    ev.GroupID,
				"user_id":     ev.UserID,
				"operator_id": ev.OperatorID,
				"duration":    ev.Duration,
			}
		}
		return env, true

	case model.KindGroupAdmin:
		env.EventType = "group_admin_change"
		env.Data = map[string]any{
			"group_id": ev.GroupID,
			"user_id":  ev.UserID,
			"is_set":   ev.Set,
		}
		return env, true

	case model.KindGroupNameChange:
		env.EventType = "group_name_change"
		env.Data = map[string]any{
			"group_id":    ev.GroupID,
			"name":        ev.NewName,
			"operator_id": ev.OperatorID,
		}
		return env, true

	case model.KindEssence:
		env.EventType = "group_essence_message_change"
		env.Data = map[string]any{
			"group_id":    ev.GroupID,
			"message_seq": ev.Seq,
			"is_set":      ev.Set,
		}
		return env, true

	case model.KindReaction:
		env.EventType = "group_message_reaction"
		env.Data = map[string]any{
			"group_id":    ev.GroupID,
			"user_id":     ev.UserID,
			"message_seq": ev.Seq,
			"face_id":     ev.EmojiID,
			"is_add":      ev.Add,
		}
		return env, true

	case model.KindFriendRequest:
		env.EventType = "friend_request"
		env.Data = map[string]any{
			"initiator_id":  ev.UserID,
			"initiator_uid": ev.Flag,
			"comment":       ev.Text,
			"via":           ev.SubType,
		}
		return env, true

	case model.KindGroupAddRequest:
		env.EventType = "group_join_request"
		env.Data = map[string]any{
			"group_id":         ev.GroupID,
			"notification_seq": ev.Seq,
			"is_filtered":      false,
			"initiator_id":     ev.UserID,
			"comment":          ev.Text,
		}
		return env, true

	case model.KindGroupInvite:
		env.EventType = "group_invitation"
		env.Data = map[string]any{
			"group_id":        ev.GroupID,
			"invitation_seq":  ev.Seq,
			"initiator_id":    ev.UserID,
			"source_group_id": ev.GroupID,
		}
		return env, true

	case model.KindBotOffline:
		env.EventType = "bot_offline"
		env.Data = map[string]any{
			"reason": ev.Text,
		}
		return env, true
	}

	return EventEnvelope{}, false
}

func projectIncomingMessage(ev model.Event, ts int64) map[string]any {
	scene := "friend"
	peerID := ev.PeerID
	if peerID == 0 {
		peerID = ev.UserID
	}
	if ev.Kind == model.KindGroupMessage {
		scene = "group"
		peerID = ev.GroupID
	} else if ev.Kind == model.KindTempMessage {
		scene = "temp"
	}

	role := ev.Role
	if role == "" {
		role = "member"
	}

	data := map[string]any{
		"message_scene": scene,
		"peer_id":       peerID,
		"message_seq":   ev.Seq,
		"sender_id":     ev.UserID,
		"time":          ts,
		"segments":      FromModelElements(ev.Elements),
		"sender": map[string]any{
			"user_id":  ev.UserID,
			"nickname": ev.Nick,
			"card":     ev.Card,
			"role":     role,
			"title":    ev.Title,
		},
	}

	if scene == "group" {
		data["group_id"] = ev.GroupID
		data["group"] = map[string]any{
			"group_id":   ev.GroupID,
			"group_name": ev.GroupName,
		}
		data["group_member"] = map[string]any{
			"user_id":  ev.UserID,
			"group_id": ev.GroupID,
			"nickname": ev.Nick,
			"card":     ev.Card,
			"role":     role,
			"title":    ev.Title,
		}
	} else {
		data["friend"] = map[string]any{
			"user_id":  peerID,
			"nickname": ev.Nick,
		}
	}
	return data
}
