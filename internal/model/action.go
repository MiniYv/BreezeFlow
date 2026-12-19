package model

import (
	"encoding/json"
	"errors"
	"fmt"
)

var (
	ErrOffline     = errors.New("session offline")
	ErrHostTimeout = errors.New("host command timeout")
)

const (
	RetOK           = 0
	RetFailed       = 100
	RetInternal     = 1200
	RetBadRequest   = 1400
	RetUnauthorized = 1401
	// RetCallUnverified means the native hand-off happened but no call session
	// was observed, so the call was not really placed.
	RetCallUnverified = 1402
	// RetCallRefused means the native layer threw or refused the request.
	RetCallRefused   = 1403
	RetUnknownAction = 1404
)

type ActionRequest struct {
	Action string
	Params map[string]json.RawMessage
	Echo   json.RawMessage
}

type ActionResult struct {
	Status  string          `json:"status"`
	Retcode int             `json:"retcode"`
	Data    any             `json:"data"`
	Wording string          `json:"wording,omitempty"`
	Echo    json.RawMessage `json:"echo,omitempty"`
}

func OK(data any) ActionResult {
	if data == nil {
		data = struct{}{}
	}
	return ActionResult{Status: "ok", Retcode: RetOK, Data: data}
}

func Fail(code int, format string, args ...any) ActionResult {
	wording := format
	if len(args) > 0 {
		wording = fmt.Sprintf(format, args...)
	}
	return ActionResult{Status: "failed", Retcode: code, Data: nil, Wording: wording}
}

func (r ActionResult) Failed() bool { return r.Status != "ok" || r.Retcode != 0 }

func (r ActionResult) WithEcho(echo json.RawMessage) ActionResult {
	if len(echo) > 0 {
		r.Echo = echo
	}
	return r
}

type SendRequest struct {
	GroupID     int64
	PeerID      int64
	TempGroupID int64
	Elements    []Element
	AutoEscape  bool
}

func (s SendRequest) IsGroup() bool { return s.GroupID > 0 }

type SendResult struct {
	MessageID    int32
	Seq          int64
	ServerMsgID  string
	ForwardResid string
}

type DeleteRequest struct {
	GroupID   int64
	PeerID    int64
	Seq       int64
	MessageID int32
}

// PokeRequest asks QQ to nudge somebody. A group nudge names the group as peer
// and the member as target; a private nudge uses the person for both.
type PokeRequest struct {
	GroupID  int64
	PeerID   int64
	TargetID int64
}

// LikeRequest thumbs up a profile. Times is the count QQ should add; it is not a
// loop here, because the service applies the count in one request.
type LikeRequest struct {
	PeerID int64
	Times  int
}

// LikeResult reports what QQ claimed to apply.
type LikeResult struct {
	Succ int `json:"succCounts"`
}

// GroupMember is one group member as the host reports it.
type GroupMember struct {
	UIN             int64
	Nickname        string
	Card            string
	Sex             string
	Age             int32
	Area            string
	JoinTime        int64
	LastSentTime    int64
	Level           string
	Role            string
	Unfriendly      bool
	Title           string
	TitleExpire     int64
	CardChangeable  bool
	IsRobot         bool
	ShutUpTimestamp int64
	QQLevel         int32
	Qage            int32
}

// Friend is one entry of the friend list.
type Friend struct {
	UIN            int64
	Nickname       string
	Remark         string
	CategoryID     int64
	CategoryName   string
	LongNick       string
	Sex            string
	Age            int32
	Level          int32
	BirthdayYear   int32
	BirthdayMonth  int32
	BirthdayDay    int32
	Country        string
	Province       string
	City           string
	IsQQVip        bool
	IsVip          bool
	IsYearsVip     bool
	VipLevel       int32
	PrivilegeIcons map[string]any
	Qid            string
	LoginDays      int32
}

// StrangerInfo is one stranger's profile as the host reports it. Sex is already
// normalised to OneBot's words: "male", "female", or "unknown".
type StrangerInfo struct {
	Nickname      string
	Sex           string
	Age           int32
	UID           string
	Qid           string
	Remark        string
	LongNick      string
	Level         int32
	QQLevel       int32
	RegTime       int64
	BirthdayYear  int32
	BirthdayMonth int32
	BirthdayDay   int32
	Country       string
	Province      string
	City          string
	IsQQVip       bool
	IsVip         bool
	IsYearsVip    bool
	VipLevel      int32
}

// Group is one entry of the group list.
type Group struct {
	Code             int64
	Name             string
	MemberCount      int64
	MaxMemberCount   int64
	Remark           string
	CreateTime       int64
	GroupLevel       int64
	GroupMemo        string
	GroupDescription string
	GroupAllShut     int64
}

// GroupInfo is one group's profile as the host reports it. The curated fields
// are what get_group_info surfaces; Detail carries the full native record for
// get_group_detail_info.
type GroupInfo struct {
	GroupID            int64
	GroupName          string
	GroupRemark        string
	MemberCount        int64
	MaxMemberCount     int64
	OwnerID            int64
	CreateTime         int64
	GroupLevel         int64
	GroupMemo          string
	GroupDescription   string
	ShutUpAllTimestamp int64
	ActiveMemberCount  int64
	IsFreeze           bool
	IsTop              bool
	Detail             map[string]any
}

// GroupAtAllRemain is one group's @all budget for this account.
type GroupAtAllRemain struct {
	CanAtAll    bool
	RemainGroup int64
	RemainUin   int64
}

// HonorItem is one entry in a group honor leaderboard.
type HonorItem struct {
	UserID      int64  `json:"user_id"`
	Nickname    string `json:"nickname"`
	Avatar      string `json:"avatar"`
	Description string `json:"description"`
	DayCount    int32  `json:"day_count"`
}

// GroupHonorInfo is the get_group_honor_info payload. Categories the source
// cannot answer stay empty; CurrentTalkative is nil when there is no holder.
type GroupHonorInfo struct {
	GroupID          int64       `json:"group_id"`
	CurrentTalkative *HonorItem  `json:"current_talkative"`
	TalkativeList    []HonorItem `json:"talkative_list"`
	PerformerList    []HonorItem `json:"performer_list"`
	LegendList       []HonorItem `json:"legend_list"`
	StrongNewbieList []HonorItem `json:"strong_newbie_list"`
	EmotionList      []HonorItem `json:"emotion_list"`
}

type MessageRecord struct {
	MessageID   int32           `json:"message_id"`
	Namespace   string          `json:"namespace"`
	GroupID     int64           `json:"group_id"`
	PeerID      int64           `json:"peer_id"`
	UserID      int64           `json:"user_id"`
	Seq         int64           `json:"seq"`
	ServerMsgID string          `json:"server_msg_id,omitempty"`
	Time        int64           `json:"time"`
	Payload     json.RawMessage `json:"payload"`
}
