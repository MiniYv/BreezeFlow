package milky

import (
	"context"

	"obrt/internal/model"
)

const (
	// ProtocolVersion is the Milky specification version advertised by get_impl_info.
	ProtocolVersion = "1.0"
	// ImplName is the implementation identifier reported to Milky clients.
	ImplName = "BreezeFlow"
)

// Response is the standard Milky API JSON response envelope.
type Response struct {
	Status  string `json:"status"`
	Retcode int    `json:"retcode"`
	Data    any    `json:"data,omitempty"`
	Message string `json:"message,omitempty"`
}

// OK builds a successful Milky response.
func OK(data any) Response {
	if data == nil {
		data = struct{}{}
	}
	return Response{Status: "ok", Retcode: 0, Data: data}
}

// Fail builds an error Milky response.
func Fail(retcode int, msg string) Response {
	if retcode == 0 {
		retcode = -500
	}
	return Response{Status: "failed", Retcode: retcode, Message: msg}
}

// EventEnvelope is the standard Milky event JSON wrapper.
type EventEnvelope struct {
	Time      int64  `json:"time"`
	SelfID    int64  `json:"self_id"`
	EventType string `json:"event_type"`
	Data      any    `json:"data"`
}

// Segment represents one Milky message segment.
type Segment struct {
	Type string         `json:"type"`
	Data map[string]any `json:"data"`
}

// Backend is the minimal runtime surface consumed by the Milky adapter.
// *onebot.Engine satisfies this interface directly.
type Backend interface {
	SelfID() int64
	Identity() (uin int64, nickname string)
	StatusTuple() (online, good bool, uptimeSec int64)
	AppVersion() string
	SubscribeRaw(buf int) (<-chan model.Event, func())

	Send(ctx context.Context, req model.SendRequest) (model.SendResult, error)
	Delete(ctx context.Context, req model.DeleteRequest) error
	Poke(ctx context.Context, req model.PokeRequest) error
	Like(ctx context.Context, req model.LikeRequest) (model.LikeResult, error)
	UserNick(ctx context.Context, uin int64) (string, error)
	Friends(ctx context.Context) ([]model.Friend, error)
	Groups(ctx context.Context, force bool) ([]model.Group, error)
	GroupMembers(ctx context.Context, groupID int64, force bool) ([]model.GroupMember, error)
	GroupMember(ctx context.Context, groupID, userID int64, force bool) (model.GroupMember, error)
	KickMember(ctx context.Context, groupID, userID int64, rejectAdd bool) error
	BanMember(ctx context.Context, groupID, userID int64, durationSec int32) error
	WholeBan(ctx context.Context, groupID int64, enable bool) error
	RenameGroup(ctx context.Context, groupID int64, name string) error
	SetMemberCard(ctx context.Context, groupID, userID int64, card string) error
	SetGroupAdmin(ctx context.Context, groupID, userID int64, enable bool) error
	LeaveGroup(ctx context.Context, groupID int64, dismiss bool) error
	HandleGroupRequest(ctx context.Context, flag string, approve bool, reason string) error
	HistoryEvents(ctx context.Context, groupID int64, count int) ([]model.Event, error)
	PrivateHistoryEvents(ctx context.Context, userID int64, count int) ([]model.Event, error)
	Lookup(messageID int32) (model.MessageRecord, bool)
	MediaURL(path string) (string, bool)
	PSKey(ctx context.Context, domain string) (string, error)
}
