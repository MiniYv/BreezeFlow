package model

import (
	"encoding/json"
	"time"
)

type Kind string

const (
	KindFriendMessage   Kind = "friend_message"
	KindGroupMessage    Kind = "group_message"
	KindTempMessage     Kind = "temp_message"
	KindMemberJoin      Kind = "group_member_join"
	KindMemberLeave     Kind = "group_member_leave"
	KindGroupMute       Kind = "group_mute"
	KindGroupAdmin      Kind = "group_admin"
	KindFriendRecall    Kind = "friend_recall"
	KindGroupRecall     Kind = "group_recall"
	KindFriendRequest   Kind = "friend_request"
	KindGroupInvite     Kind = "group_invite"
	KindGroupAddRequest Kind = "group_add_request"
	KindPoke            Kind = "poke"
	KindEssence         Kind = "group_essence"
	KindFileUpload      Kind = "group_file_upload"
	KindFriendAdd       Kind = "friend_add"
	KindReaction        Kind = "group_reaction"
	KindCardChange      Kind = "group_card_change"
	KindTitleChange     Kind = "group_title_change"
	KindGroupNameChange Kind = "group_name_change"
	KindInputStatus     Kind = "input_status"
	KindProfileLike     Kind = "profile_like"
	KindBotOffline      Kind = "bot_offline"
	KindMeta            Kind = "meta"
	// KindBFCallState carries one BreezeFlow call-control transition. It is an
	// extension event (notice_type=bf_call_state) rather than OneBot v11 core.
	KindBFCallState Kind = "bf_call_state"
	// KindFriendDelete reports a friend removal (not a request).
	KindFriendDelete Kind = "friend_delete"
	// KindDeviceOnline/KindDeviceOffline report a device of this account or a
	// watched peer going online/offline. They are extension notices
	// (notice_type=notify) rather than OneBot v11 core types.
	KindDeviceOnline  Kind = "device_online"
	KindDeviceOffline Kind = "device_offline"
	// KindGroupAnnouncement reports a group bulletin (announcement) change.
	KindGroupAnnouncement Kind = "group_announcement"
	KindUnknown           Kind = "unknown"
)

func (k Kind) IsMessage() bool {
	switch k {
	case KindFriendMessage, KindGroupMessage, KindTempMessage:
		return true
	}
	return false
}

type FileInfo struct {
	ID    string
	Name  string
	Size  int64
	BusID int64
}

type Event struct {
	Kind Kind
	Time time.Time

	SelfUIN int64

	GroupID   int64
	GroupName string

	PeerID     int64
	UserID     int64
	OperatorID int64
	InvitedID  int64
	InvitorID  int64

	Nick string
	Card string
	Role string

	Seq              int64
	ServerMsgID      string
	NTSeq            int64
	ClientSeq        int64
	SeqAuthoritative bool

	Elements []Element

	Text string
	Tag  string
	Flag string

	SubType string

	Set      bool
	Add      bool
	BySelf   bool
	Duration int64
	Count    int64
	Random   int64
	EmojiID  string

	TargetID   int64
	TargetNick string

	Action    string
	Suffix    string
	ActionImg string

	CardNew string
	CardOld string
	Title   string
	NewName string

	EventType int64
	Times     int64

	File *FileInfo

	Phase    string
	Interval time.Duration

	// Call-control facts for KindBFCallState. They ride the event so the
	// projection needs no second lookup, and they carry no native pointers.
	CallID    string
	Direction string
	State     string
	RawCode   int
	Message   string

	// DeviceName/DeviceType describe one device for the online/offline notices.
	DeviceName string
	DeviceType string

	Raw json.RawMessage
}

func (e Event) Clone() Event {
	out := e
	if e.Elements != nil {
		out.Elements = append([]Element(nil), e.Elements...)
	}
	if e.Raw != nil {
		out.Raw = append(json.RawMessage(nil), e.Raw...)
	}
	if e.File != nil {
		f := *e.File
		out.File = &f
	}
	return out
}

func (e Event) HasGroup() bool { return e.GroupID > 0 }

func (e Event) IsSelfSent() bool {
	return e.SelfUIN > 0 && e.UserID == e.SelfUIN
}
