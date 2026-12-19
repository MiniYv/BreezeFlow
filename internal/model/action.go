package model

import (
	"encoding/json"
	"errors"
	"fmt"
)

var (
	ErrOffline = errors.New("session offline")
	ErrHostTimeout = errors.New("host command timeout")
)

const (
	RetOK            = 0
	RetAsync         = 1
	RetFailed        = 100
	RetInternal      = 1200
	RetBadRequest    = 1400
	RetUnauthorized  = 1401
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

func Async() ActionResult {
	return ActionResult{Status: "async", Retcode: RetAsync, Data: nil}
}

func Fail(code int, format string, args ...any) ActionResult {
	wording := format
	if len(args) > 0 {
		wording = fmt.Sprintf(format, args...)
	}
	return ActionResult{Status: "failed", Retcode: code, Data: nil, Wording: wording}
}

func (r ActionResult) Failed() bool {
	if r.Status == "async" && r.Retcode == RetAsync {
		return false
	}
	return r.Status != "ok" || r.Retcode != 0
}

func (r ActionResult) WithEcho(echo json.RawMessage) ActionResult {
	if len(echo) > 0 {
		r.Echo = echo
	}
	return r
}

type SendRequest struct {
	GroupID int64
	PeerID  int64
	TempGroupID int64
	Elements    []Element
	AutoEscape  bool
}

func (s SendRequest) IsGroup() bool { return s.GroupID > 0 }

type SendResult struct {
	MessageID int32
	Seq       int64
}

type DeleteRequest struct {
	GroupID int64
	PeerID  int64
	Seq     int64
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
	UIN            int64
	Nickname       string
	Card           string
	Sex            string
	Age            int32
	Area           string
	JoinTime       int64
	LastSentTime   int64
	Level          string
	Role           string
	Unfriendly     bool
	Title          string
	TitleExpire    int64
	CardChangeable bool
}

// Friend is one entry of the friend list.
type Friend struct {
	UIN      int64
	Nickname string
	Remark   string
}

// Group is one entry of the group list.
type Group struct {
	Code        int64
	Name        string
	MemberCount int32
	MaxMember   int32
}

type MessageRecord struct {
	MessageID int32  `json:"message_id"`
	Namespace string `json:"namespace"`
	GroupID   int64  `json:"group_id"`
	PeerID    int64  `json:"peer_id"`
	UserID    int64  `json:"user_id"`
	Seq       int64  `json:"seq"`
	Time      int64  `json:"time"`
	Payload json.RawMessage `json:"payload"`
}
