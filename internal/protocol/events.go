package protocol

import (
	"encoding/json"
	"fmt"
	"time"

	"obrt/internal/model"
	"obrt/internal/protocol/wire"
)

func EventFromFrame(boundSelf int64, f wire.Frame) (ev model.Event, known bool, err error) {
	var b eventBody
	if len(f.Body) > 0 {
		if e := json.Unmarshal(f.Body, &b); e != nil {
			return model.Event{}, false, fmt.Errorf("event body: %w", e)
		}
	}
	if b.Kind == "" {
		return model.Event{}, false, fmt.Errorf("event body: missing kind")
	}

	tsMS := b.Time.Int64()
	if tsMS <= 0 {
		tsMS = f.TS
	}
	if tsMS <= 0 {
		tsMS = time.Now().UnixMilli()
	}

	self := boundSelf
	if b.Self != nil && b.Self.UIN.Int64() > 0 {
		self = b.Self.UIN.Int64()
	}

	ev = model.Event{
		Kind:   model.Kind(b.Kind),
		Time:   time.UnixMilli(tsMS),
		SelfUIN: self,
	}
	if b.Group != nil {
		ev.GroupID = b.Group.ID.Int64()
		ev.GroupName = b.Group.Name
	}
	if b.Seq != nil {
		ev.Seq = b.Seq.Int64()
	}
	if b.NTSeq != nil {
		ev.NTSeq = b.NTSeq.Int64()
	}
	if b.ClientSeq != nil {
		ev.ClientSeq = b.ClientSeq.Int64()
	}
	ev.SeqAuthoritative = b.Authoritative == nil || b.Authoritative.Bool()
	ev.Text = firstNonEmpty(b.Text, b.Message)
	ev.Tag = b.Tag
	ev.Flag = b.Flag
	ev.SubType = b.SubType
	ev.Duration = b.Duration.Int64()
	ev.Count = b.Count.Int64()
	ev.Random = b.Random.Int64()
	ev.EmojiID = b.EmojiID
	ev.Action = b.Action
	ev.Suffix = b.Suffix
	ev.ActionImg = b.ActionImg
	ev.CardNew = b.CardNew
	ev.CardOld = b.CardOld
	ev.Title = b.Title
	ev.EventType = b.EventType.Int64()
	ev.Times = b.Times.Int64()
	ev.Phase = b.Phase
	ev.Interval = time.Duration(b.IntervalMs.Int64()) * time.Millisecond
	if b.Set != nil {
		ev.Set = b.Set.Bool()
	}
	if b.Add != nil {
		ev.Add = b.Add.Bool()
	}
	if b.BySelf != nil {
		ev.BySelf = b.BySelf.Bool()
	}

	if len(b.Elements) > 0 {
		elems, skipped := ElementsFromRaw(b.Elements)
		ev.Elements = elems
		_ = skipped // 跳过计数由解码器通过返回值暴露给统计
	}

	sender := b.Sender
	user := b.User
	switch model.Kind(b.Kind) {
	case model.KindFriendMessage:
		if sender == nil {
			return model.Event{}, false, fmt.Errorf("friend_message: missing sender")
		}
		ev.UserID = sender.UIN.Int64()
		ev.PeerID = ev.UserID
		if b.Peer != nil && b.Peer.UIN.Int64() > 0 {
			ev.PeerID = b.Peer.UIN.Int64()
		}
		ev.Nick = sender.Nick
		ev.Card = sender.Card
		ev.Role = sender.Role
	case model.KindGroupMessage:
		if sender == nil {
			return model.Event{}, false, fmt.Errorf("group_message: missing sender")
		}
		if ev.GroupID <= 0 {
			return model.Event{}, false, fmt.Errorf("group_message: missing group id")
		}
		ev.UserID = sender.UIN.Int64()
		ev.Nick = sender.Nick
		ev.Card = sender.Card
		ev.Role = sender.Role
	case model.KindTempMessage:
		if sender == nil {
			return model.Event{}, false, fmt.Errorf("temp_message: missing sender")
		}
		ev.UserID = sender.UIN.Int64()
		ev.PeerID = ev.UserID
		ev.Nick = sender.Nick
	case model.KindMemberJoin, model.KindMemberLeave, model.KindGroupMute,
		model.KindGroupAdmin, model.KindFileUpload:
		if user == nil {
			return model.Event{}, false, fmt.Errorf("%s: missing user", b.Kind)
		}
		ev.UserID = user.UIN.Int64()
		if b.Operator != nil {
			ev.OperatorID = b.Operator.UIN.Int64()
		}
		if b.Invitor != nil {
			ev.InvitorID = b.Invitor.UIN.Int64()
		}
		if ev.SubType == "" {
			ev.SubType = firstNonEmpty(b.JoinType, b.LeaveType)
		}
		if b.File != nil {
			ev.File = &model.FileInfo{ID: b.File.ID, Name: b.File.Name,
				Size: b.File.Size.Int64(), BusID: b.File.BusID.Int64()}
		}
	case model.KindFriendRecall:
		if user == nil {
			if sender == nil {
				return model.Event{}, false, fmt.Errorf("friend_recall: missing user")
			}
			user = sender
		}
		ev.UserID = user.UIN.Int64()
		ev.PeerID = ev.UserID
	case model.KindGroupRecall:
		if b.Operator != nil {
			ev.OperatorID = b.Operator.UIN.Int64()
		}
		if user != nil {
			ev.UserID = user.UIN.Int64()
		}
		if ev.UserID == 0 && ev.OperatorID > 0 {
			ev.UserID = ev.OperatorID
		}
	case model.KindFriendRequest:
		if b.From == nil {
			return model.Event{}, false, fmt.Errorf("friend_request: missing from")
		}
		ev.UserID = b.From.UIN.Int64()
		ev.Nick = b.From.Nick
	case model.KindGroupInvite:
		if b.From == nil {
			return model.Event{}, false, fmt.Errorf("group_invite: missing from")
		}
		ev.UserID = b.From.UIN.Int64()
		if b.Invited != nil {
			ev.InvitedID = b.Invited.UIN.Int64()
		}
	case model.KindPoke:
		if user != nil {
			ev.UserID = user.UIN.Int64()
		}
		if b.Sender != nil {
			ev.OperatorID = b.Sender.UIN.Int64()
		}
		if b.Target != nil {
			ev.TargetID = b.Target.UIN.Int64()
		}
		if ev.OperatorID == 0 {
			ev.OperatorID = ev.UserID
		}
	case model.KindEssence:
		if sender != nil {
			ev.UserID = sender.UIN.Int64()
		}
		if b.Operator != nil {
			ev.OperatorID = b.Operator.UIN.Int64()
		}
	case model.KindFriendAdd:
		if user == nil {
			return model.Event{}, false, fmt.Errorf("friend_add: missing user")
		}
		ev.UserID = user.UIN.Int64()
	case model.KindReaction:
		if b.Operator != nil {
			ev.OperatorID = b.Operator.UIN.Int64()
		}
	case model.KindCardChange, model.KindTitleChange:
		if user == nil {
			return model.Event{}, false, fmt.Errorf("%s: missing user", b.Kind)
		}
		ev.UserID = user.UIN.Int64()
	case model.KindGroupNameChange:
		if b.Operator != nil {
			ev.OperatorID = b.Operator.UIN.Int64()
		}
		ev.NewName = b.Name
	case model.KindInputStatus:
		if user == nil {
			return model.Event{}, false, fmt.Errorf("input_status: missing user")
		}
		ev.UserID = user.UIN.Int64()
	case model.KindProfileLike:
		if b.Operator != nil {
			ev.OperatorID = b.Operator.UIN.Int64()
			ev.Nick = b.Operator.Nick
		}
	case model.KindBotOffline:
	case model.KindMeta:
	default:
		ev.Kind = model.KindUnknown
		ev.Raw = append(json.RawMessage(nil), f.Body...)
		return ev, false, nil
	}

	if ev.UserID < 0 || ev.OperatorID < 0 || ev.GroupID < 0 || ev.PeerID < 0 {
		return model.Event{}, false, fmt.Errorf("negative identifier")
	}
	return ev, true, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
