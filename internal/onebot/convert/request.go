package convert

import "obrt/internal/model"

func (p *Projector) request(ev model.Event) (map[string]any, error) {
	switch ev.Kind {
	case model.KindFriendRequest:
		return fill(p.envelope(ev, "request"), map[string]any{
			"request_type": "friend",
			"user_id":      ev.UserID,
			"comment":      ev.Text,
			"flag":         ev.Flag,
		}), nil
	case model.KindGroupInvite:
		sub := ev.SubType
		if sub != "add" && sub != "invite" {
			sub = "invite"
		}
		fields := map[string]any{
			"request_type": "group",
			"sub_type":     sub,
			"group_id":     ev.GroupID,
			"user_id":      ev.UserID,
			"comment":      ev.Text,
			"flag":         ev.Flag,
		}
		if ev.InvitedID > 0 {
			fields["invited_id"] = ev.InvitedID
		}
		return fill(p.envelope(ev, "request"), fields), nil
	case model.KindGroupAddRequest:
		return fill(p.envelope(ev, "request"), map[string]any{
			"request_type": "group",
			"sub_type":     "add",
			"group_id":     ev.GroupID,
			"user_id":      ev.UserID,
			"comment":      ev.Text,
			"flag":         ev.Flag,
		}), nil
	}
	return nil, nil
}

func (p *Projector) meta(ev model.Event) (map[string]any, error) {
	phase := ev.Phase
	switch phase {
	case "connect", "enable", "disable":
	default:
		return nil, nil
	}
	return fill(p.envelope(ev, "meta_event"), map[string]any{
		"meta_event_type": "lifecycle",
		"sub_type":        phase,
	}), nil
}
