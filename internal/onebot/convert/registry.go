package convert

import (
	"fmt"

	"obrt/internal/model"
)

type Projector struct {
	selfID      int64
	format      string // "array" | "string"
	reportSelf  bool
	replyLookup replyLookupFunc
}

func New(selfID int64, format string, reportSelf bool) *Projector {
	if format != "string" {
		format = "array"
	}
	return &Projector{selfID: selfID, format: format, reportSelf: reportSelf}
}

func (p *Projector) Event(ev model.Event) (map[string]any, error) {
	switch ev.Kind {
	case model.KindFriendMessage, model.KindGroupMessage, model.KindTempMessage:
		return p.message(ev)
	case model.KindMemberJoin, model.KindMemberLeave, model.KindGroupMute, model.KindGroupAdmin,
		model.KindFriendRecall, model.KindGroupRecall, model.KindPoke, model.KindEssence,
		model.KindFileUpload, model.KindFriendAdd, model.KindReaction, model.KindCardChange,
		model.KindTitleChange, model.KindGroupNameChange, model.KindInputStatus,
		model.KindProfileLike, model.KindBotOffline, model.KindFriendDelete,
		model.KindDeviceOnline, model.KindDeviceOffline, model.KindGroupAnnouncement:
		return p.notice(ev)
	case model.KindFriendRequest, model.KindGroupInvite, model.KindGroupAddRequest:
		return p.request(ev)
	case model.KindMeta:
		return p.meta(ev)
	case model.KindBFCallState:
		return p.callState(ev)
	case model.KindUnknown:
		return nil, nil
	default:
		return nil, fmt.Errorf("convert: unsupported kind %q", ev.Kind)
	}
}

func (p *Projector) envelope(ev model.Event, postType string) map[string]any {
	return map[string]any{
		"time":      ev.Time.Unix(),
		"self_id":   p.selfID,
		"post_type": postType,
	}
}

func fill(dst map[string]any, kv map[string]any) map[string]any {
	for k, v := range kv {
		dst[k] = v
	}
	return dst
}
