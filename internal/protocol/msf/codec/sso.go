package codec

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"obrt/internal/model"
	"obrt/internal/protocol/msf/pb"
)

const (
	defaultGroupInfoAppID uint32 = 537099973
	maxUint32Int64        int64  = 0xffffffff
)

var defaultProfileKeys = []uint32{102, 103, 105, 20002, 20003, 20009, 20011, 20014, 20020, 20031, 20037}

// ============================================================================
// Request flag codecs (stateless fallback compatible with RequestStore)
// ============================================================================

// ParsedFriendRequestFlag holds the fields decoded from a friend request flag.
type ParsedFriendRequestFlag struct {
	UserID  int64
	Seq     uint64
	UserUID string
}

func encodeURIComponent(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

// EncodeFriendRequestFlag builds a stateless friend request flag.
func EncodeFriendRequestFlag(userID int64, userUID string, seqOrTime uint64) string {
	return fmt.Sprintf("msf:friend:%d:%d:%s", userID, seqOrTime, encodeURIComponent(userUID))
}

// ParseFriendRequestFlag parses "msf:friend:<uin>:<seq>:<uid>" or "friend:<uin>:<uid>".
func ParseFriendRequestFlag(flag string) (*ParsedFriendRequestFlag, bool) {
	trimmed := strings.TrimSpace(flag)
	if trimmed == "" {
		return nil, false
	}
	if strings.HasPrefix(trimmed, "msf:friend:") {
		parts := strings.Split(trimmed, ":")
		if len(parts) != 5 {
			return nil, false
		}
		uin, ok := parsePositiveInt64(parts[2])
		if !ok && parts[2] != "0" {
			return nil, false
		}
		seq, err := strconv.ParseUint(parts[3], 10, 64)
		if err != nil {
			return nil, false
		}
		uid, err := url.PathUnescape(parts[4])
		if err != nil || (uin <= 0 && uid == "") {
			return nil, false
		}
		return &ParsedFriendRequestFlag{UserID: uin, Seq: seq, UserUID: uid}, true
	}
	if strings.HasPrefix(trimmed, "friend:") {
		parts := strings.Split(trimmed, ":")
		if len(parts) != 3 {
			return nil, false
		}
		uin, ok := parsePositiveInt64(parts[1])
		if !ok && parts[1] != "0" {
			return nil, false
		}
		uid, err := url.PathUnescape(parts[2])
		if err != nil || (uin <= 0 && uid == "") {
			return nil, false
		}
		return &ParsedFriendRequestFlag{UserID: uin, Seq: 0, UserUID: uid}, true
	}
	return nil, false
}

// ParsedGroupRequestFlag holds the fields decoded from a group request flag.
type ParsedGroupRequestFlag struct {
	SubType      string // "add", "invite", or "" if omitted
	GroupID      int64
	Seq          uint64
	EventType    uint32
	HasEventType bool
	UserID       int64
}

// EncodeGroupRequestFlag builds a stateless group add/invite request flag.
func EncodeGroupRequestFlag(subType string, groupID int64, seq uint64, eventType uint32, userID int64) string {
	return fmt.Sprintf("msf:group:%s:%d:%d:%d:%d", subType, groupID, seq, eventType, userID)
}

// ParseGroupRequestFlag parses "msf:group:<add|invite>:<gid>:<seq>:<eventType>[:<uid>]",
// "<gid>:<seq>[:<eventType>]", or BreezeFlow's "<gid>|<seq>|<notifyType>" form.
func ParseGroupRequestFlag(flag string) (*ParsedGroupRequestFlag, bool) {
	trimmed := strings.TrimSpace(flag)
	if trimmed == "" {
		return nil, false
	}
	if strings.HasPrefix(trimmed, "msf:group:") {
		parts := strings.Split(trimmed, ":")
		if len(parts) < 6 || len(parts) > 7 {
			return nil, false
		}
		subType := parts[2]
		if subType != "add" && subType != "invite" {
			return nil, false
		}
		gid, ok := parsePositiveInt64(parts[3])
		if !ok {
			return nil, false
		}
		seq, err := strconv.ParseUint(parts[4], 10, 64)
		if err != nil || seq == 0 {
			return nil, false
		}
		evType, err := strconv.ParseUint(parts[5], 10, 32)
		if err != nil {
			return nil, false
		}
		var uid int64
		if len(parts) == 7 {
			uid, _ = parsePositiveInt64(parts[6])
		}
		return &ParsedGroupRequestFlag{
			SubType:      subType,
			GroupID:      gid,
			Seq:          seq,
			EventType:    uint32(evType),
			HasEventType: true,
			UserID:       uid,
		}, true
	}

	if gid, seqStr, notifyType, ok := model.DecodeGroupFlag(trimmed); ok && gid > 0 {
		seq, err := strconv.ParseUint(seqStr, 10, 64)
		if err != nil || seq == 0 {
			return nil, false
		}
		out := &ParsedGroupRequestFlag{GroupID: gid, Seq: seq}
		if evType, err := strconv.ParseUint(notifyType, 10, 32); err == nil {
			out.EventType = uint32(evType)
			out.HasEventType = true
			if evType == 22 || evType == 2 {
				out.SubType = "invite"
			} else {
				out.SubType = "add"
			}
		}
		return out, true
	}

	parts := strings.Split(trimmed, ":")
	if len(parts) == 2 || len(parts) == 3 {
		gid, ok := parsePositiveInt64(parts[0])
		if !ok {
			return nil, false
		}
		seq, err := strconv.ParseUint(parts[1], 10, 64)
		if err != nil || seq == 0 {
			return nil, false
		}
		out := &ParsedGroupRequestFlag{GroupID: gid, Seq: seq}
		if len(parts) == 3 {
			evType, err := strconv.ParseUint(parts[2], 10, 32)
			if err != nil {
				return nil, false
			}
			out.EventType = uint32(evType)
			out.HasEventType = true
		}
		return out, true
	}
	return nil, false
}

// ============================================================================
// Send / Recall / History / ReadedReport
// ============================================================================

type PbSendMsgRequest struct {
	ChatType  int // 1 = private, 2 = group
	UserID    int64
	UserUID   string
	GroupID   int64
	Elems     [][]byte
	MsgSeq    uint32
	MsgRandom uint32
}

type PbSendMsgResponse struct {
	Result    int32
	ErrMsg    string
	SendTime  int64
	MsgSeq    int64
	ClientSeq int64
}

func EncodePbSendMsgRequest(req PbSendMsgRequest) []byte {
	return pb.NewWriter().
		Message(1, func(rh *pb.Writer) {
			if req.ChatType == 2 {
				rh.Message(2, func(grp *pb.Writer) {
					grp.Varint(1, uint64(req.GroupID))
				})
			} else {
				rh.Message(1, func(c2c *pb.Writer) {
					if req.UserID > 0 {
						c2c.Varint(1, uint64(req.UserID))
					}
					if req.UserUID != "" {
						c2c.String(2, req.UserUID)
					}
				})
			}
		}).
		Message(2, func(ch *pb.Writer) {
			ch.Varint(1, 1).Varint(2, 0).Varint(3, 0)
		}).
		Message(3, func(mb *pb.Writer) {
			mb.Message(1, func(rt *pb.Writer) {
				for _, el := range req.Elems {
					rt.BytesField(2, el)
				}
			})
		}).
		Varint(4, uint64(req.MsgSeq)).
		Varint(5, uint64(req.MsgRandom)).
		Varint(8, 1).
		Bytes()
}

func DecodePbSendMsgResponse(data []byte) (*PbSendMsgResponse, error) {
	m, err := pb.Decode(data)
	if err != nil {
		return nil, err
	}
	res, _ := m.Int32(1)
	errMsg, _ := m.String(2)
	if res != 0 {
		return nil, &SSOBusinessError{Cmd: CmdPbSendMsg, Result: res, ErrMsg: errMsg}
	}
	sendTime, _ := m.Uint32(3)
	seq11, _ := m.Uint64(11)
	clientSeq64, _ := m.Uint64(14)
	msgSeq := safeUINFromUint64(seq11)
	clientSeq := safeUINFromUint64(clientSeq64)
	if msgSeq == 0 {
		msgSeq = clientSeq
	}
	return &PbSendMsgResponse{
		Result:    res,
		ErrMsg:    errMsg,
		SendTime:  int64(sendTime),
		MsgSeq:    msgSeq,
		ClientSeq: clientSeq,
	}, nil
}

type GroupRecallRequest struct {
	GroupID   int64
	MsgSeq    uint32
	MsgRandom uint32
}

func EncodeGroupRecallRequest(req GroupRecallRequest) []byte {
	return pb.NewWriter().
		Varint(1, 1).
		Varint(2, uint64(req.GroupID)).
		Message(3, func(info *pb.Writer) {
			info.Varint(1, uint64(req.MsgSeq))
			if req.MsgRandom > 0 {
				info.Varint(2, uint64(req.MsgRandom))
			}
		}).
		Message(4, func(ext *pb.Writer) {
			ext.Varint(1, 0)
		}).
		Bytes()
}

type C2CRecallRequest struct {
	TargetUID string
	ClientSeq uint32
	MsgSeq    uint32
	MsgUID    uint64
	MsgTime   uint32
	MsgRandom uint32
}

func EncodeC2CRecallRequest(req C2CRecallRequest) []byte {
	return pb.NewWriter().
		Varint(1, 1).
		String(2, req.TargetUID).
		Message(3, func(info *pb.Writer) {
			info.Varint(1, uint64(req.ClientSeq)).Varint(2, uint64(req.MsgSeq))
			if req.MsgUID > 0 {
				info.Varint(3, req.MsgUID)
			}
			info.Varint(4, uint64(req.MsgTime))
			if req.MsgRandom > 0 {
				info.Varint(5, uint64(req.MsgRandom))
			}
		}).
		Message(4, func(settings *pb.Writer) {
			settings.Bool(1, false).Bool(2, false)
		}).
		Bool(5, false).
		Bytes()
}

func DecodeSSORecallResponse(cmd string, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	m, err := pb.Decode(data)
	if err != nil {
		return err
	}
	res, _ := m.Int32(1)
	errMsg, _ := m.String(2)
	if res != 0 {
		return &SSOBusinessError{Cmd: cmd, Result: res, ErrMsg: errMsg}
	}
	return nil
}

type GetGroupMsgRequest struct {
	GroupID  int64
	StartSeq uint32
	EndSeq   uint32
	Filter   uint32
}

func EncodeGetGroupMsgRequest(req GetGroupMsgRequest) []byte {
	filter := req.Filter
	if filter == 0 {
		filter = 1
	}
	return pb.NewWriter().
		Message(1, func(info *pb.Writer) {
			info.Varint(1, uint64(req.GroupID)).
				Varint(2, uint64(req.StartSeq)).
				Varint(3, uint64(req.EndSeq))
		}).
		Varint(2, uint64(filter)).
		Bytes()
}

func DecodeGetGroupMsgResponse(data []byte, opts InboundElemOptions) ([]*ParsedCommonMessage, error) {
	m, err := pb.Decode(data)
	if err != nil {
		return nil, err
	}
	retcode, _ := m.Int32(1)
	errMsg, _ := m.String(2)
	if retcode != 0 {
		return nil, &SSOBusinessError{Cmd: CmdGetGroupMsg, Result: retcode, ErrMsg: errMsg}
	}
	body, err := m.Message(3)
	if err != nil || body == nil {
		return nil, err
	}
	rawMsgs, err := body.Messages(6)
	if err != nil {
		return nil, err
	}
	out := make([]*ParsedCommonMessage, 0, len(rawMsgs))
	for _, item := range rawMsgs {
		parsed, perr := ParseCommonMessage(item, opts)
		if perr != nil {
			return nil, perr
		}
		out = append(out, parsed)
	}
	return out, nil
}

type GetC2CMsgRequest struct {
	PeerUID  string
	StartSeq uint32
	EndSeq   uint32
}

func EncodeGetC2CMsgRequest(req GetC2CMsgRequest) []byte {
	startSeq := req.StartSeq
	if startSeq == 0 {
		startSeq = 1
	}
	endSeq := req.EndSeq
	if endSeq == 0 {
		endSeq = startSeq
	}
	return pb.NewWriter().
		String(2, req.PeerUID).
		Varint(3, uint64(startSeq)).
		Varint(4, uint64(endSeq)).
		Bytes()
}

func DecodeGetC2CMsgResponse(data []byte, opts InboundElemOptions) ([]*ParsedCommonMessage, error) {
	m, err := pb.Decode(data)
	if err != nil {
		return nil, err
	}
	retcode, _ := m.Int32(1)
	errMsg, _ := m.String(2)
	// 实机验证：100000301 表示该 seq 区间无历史消息
	if retcode == 100000301 {
		return nil, nil
	}
	if retcode != 0 {
		return nil, &SSOBusinessError{Cmd: CmdGetC2CMsg, Result: retcode, ErrMsg: errMsg}
	}
	rawMsgs, err := m.Messages(7)
	if err != nil {
		return nil, err
	}
	out := make([]*ParsedCommonMessage, 0, len(rawMsgs))
	for _, item := range rawMsgs {
		parsed, perr := ParseCommonMessage(item, opts)
		if perr != nil {
			return nil, perr
		}
		out = append(out, parsed)
	}
	return out, nil
}

func EncodeGetPeerSeqRequest(peerUID string) []byte {
	return pb.NewWriter().String(1, peerUID).Bytes()
}

func DecodeGetPeerSeqResponse(data []byte) (int64, error) {
	m, err := pb.Decode(data)
	if err != nil {
		return 0, err
	}
	if v, ok := m.Uint64(3); ok && v > 0 {
		return safeUINFromUint64(v), nil
	}
	if v, ok := m.Uint64(4); ok && v > 0 {
		return safeUINFromUint64(v), nil
	}
	return 0, nil
}

type ReadedReportRequest struct {
	GroupID   int64
	GroupSeq  uint32
	TargetUID string
	C2CSeq    uint32
	C2CTime   uint32
}

func EncodeReadedReportRequest(req ReadedReportRequest) []byte {
	w := pb.NewWriter()
	if req.GroupID > 0 {
		w.Message(1, func(g *pb.Writer) {
			g.Varint(1, uint64(req.GroupID)).Varint(2, uint64(req.GroupSeq))
		})
	}
	if req.TargetUID != "" {
		w.Message(2, func(c *pb.Writer) {
			c.String(1, req.TargetUID).
				Varint(2, uint64(req.C2CSeq)).
				Varint(3, uint64(req.C2CTime))
		})
	}
	return w.Bytes()
}

func DecodeReadedReportResponse(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	m, err := pb.Decode(data)
	if err != nil {
		return err
	}
	retcode, _ := m.Int32(1)
	errMsg, _ := m.String(2)
	if retcode != 0 {
		return &SSOBusinessError{Cmd: CmdReadedReport, Result: retcode, ErrMsg: errMsg}
	}
	return nil
}

// ============================================================================
// Poke / Like / Emoji Reaction
// ============================================================================

type SendPokeRequest struct {
	TargetUIN int64
	GroupID   int64
	FriendUIN int64
}

func EncodeSendPokeRequest(req SendPokeRequest) []byte {
	body := pb.NewWriter().Varint(1, uint64(req.TargetUIN))
	if req.GroupID > 0 {
		body.Varint(2, uint64(req.GroupID))
	} else {
		friend := req.FriendUIN
		if friend <= 0 {
			friend = req.TargetUIN
		}
		body.Varint(5, uint64(friend))
	}
	return EncodeOIDB(0xed3, 1, body.Bytes(), true)
}

func DecodeSendPokeResponse(data []byte) error {
	_, err := DecodeOIDBChecked(0xed3, 1, data)
	return err
}

// EncodeSendLikeRequest encodes OidbSvcTrpcTcp.0x7e5_104 (f11=targetUID, f12=71, f13=count[1..20]).
// Strictly omits OIDBSSOPkg.field 12 (isUID=false) and rejects empty or all-numeric fake UIDs.
func EncodeSendLikeRequest(targetUID string, times int) ([]byte, error) {
	uid := strings.TrimSpace(targetUID)
	if uid == "" || isAllDigits(uid) {
		return nil, fmt.Errorf("sendLike: invalid non-UID target %q", targetUID)
	}
	count := times
	if count < 1 {
		count = 1
	}
	if count > 20 {
		count = 20
	}
	body := pb.NewWriter().
		String(11, uid).
		Varint(12, 71).
		Varint(13, uint64(count)).
		Bytes()
	return EncodeOIDB(0x7e5, 104, body, false), nil
}

func DecodeSendLikeResponse(data []byte) error {
	_, err := DecodeOIDBChecked(0x7e5, 104, data)
	return err
}

type SetEmojiLikeRequest struct {
	GroupID   int64
	MsgSeq    uint32
	EmojiID   string
	EmojiType uint32
	Set       bool
}

func EncodeSetEmojiLikeRequest(req SetEmojiLikeRequest) []byte {
	body := pb.NewWriter().
		Varint(2, uint64(req.GroupID)).
		Varint(3, uint64(req.MsgSeq)).
		String(4, req.EmojiID).
		Varint(5, uint64(req.EmojiType)).
		Bytes()
	subType := uint32(2)
	if req.Set {
		subType = 1
	}
	return EncodeOIDB(0x9082, subType, body, true)
}

func DecodeSetEmojiLikeResponse(set bool, data []byte) (int32, string, error) {
	pkg, err := DecodeOIDB(data)
	if err != nil {
		return 0, "", err
	}
	if pkg.Result != 0 {
		if !set && (pkg.Result == 65011 || pkg.Result == 65009 || pkg.Result == 1200 || strings.Contains(pkg.ErrMsg, "未设置过该表情")) {
			return pkg.Result, pkg.ErrMsg, nil
		}
		subType := uint32(2)
		if set {
			subType = 1
		}
		return pkg.Result, pkg.ErrMsg, &OIDBError{Cmd: 0x9082, SubType: subType, Result: pkg.Result, ErrMsg: pkg.ErrMsg}
	}
	return 0, "", nil
}

type FetchEmojiLikeRequest struct {
	GroupID   int64
	MsgSeq    uint32
	EmojiID   string
	EmojiType uint32
	Cookie    string
	Count     uint32
}

type EmojiLikeUser struct {
	TinyID   string
	NickName string
	HeadURL  string
}

type FetchEmojiLikeResponse struct {
	Likes  []EmojiLikeUser
	Cookie string
	IsEnd  bool
}

func EncodeFetchEmojiLikeRequest(req FetchEmojiLikeRequest) []byte {
	count := req.Count
	if count == 0 {
		count = 20
	}
	body := pb.NewWriter().
		Varint(2, uint64(req.GroupID)).
		Varint(3, uint64(req.MsgSeq)).
		String(4, req.EmojiID).
		Varint(5, uint64(req.EmojiType))
	if req.Cookie != "" {
		body.String(6, req.Cookie)
	}
	body.Varint(7, uint64(count))
	return EncodeOIDB(0x9083, 1, body.Bytes(), false)
}

func DecodeFetchEmojiLikeResponse(data []byte) (*FetchEmojiLikeResponse, error) {
	m, err := UnwrapOIDB(0x9083, 1, data)
	if err != nil {
		return nil, err
	}
	rawList, err := m.Messages(1)
	if err != nil {
		return nil, err
	}
	if len(rawList) == 0 {
		rawList, err = m.Messages(2)
		if err != nil {
			return nil, err
		}
	}
	likes := make([]EmojiLikeUser, 0, len(rawList))
	for _, item := range rawList {
		tinyID, _ := item.String(1)
		if tinyID == "" {
			if u, ok := item.Uint64(1); ok {
				tinyID = strconv.FormatUint(u, 10)
			}
		}
		nick, _ := item.String(2)
		head, _ := item.String(3)
		likes = append(likes, EmojiLikeUser{TinyID: tinyID, NickName: nick, HeadURL: head})
	}
	// 实机 0x9083_1 空响应为 f3=1(varint), f4=1(varint)；仅当 f3 为字节串时作 cookie
	cookie := ""
	if cb, ok := m.Bytes(3); ok {
		cookie = string(cb)
	}
	end4, _ := m.Bool(4)
	end3, _ := m.Bool(3)
	return &FetchEmojiLikeResponse{
		Likes:  likes,
		Cookie: cookie,
		IsEnd:  end4 || end3,
	}, nil
}

// ============================================================================
// Contacts / User Profile / Groups / Group Members
// ============================================================================

type FriendEntry struct {
	Friend     model.Friend
	UID        string
	Sex        string
	Age        uint32
	QID        string
	LongNick   string
	Email      string
	CategoryID uint32
}

type FriendListPage struct {
	Friends    []FriendEntry
	NextCookie []byte
}

func EncodeGetFriendListRequest(friendCount uint32, nextCookie []byte) []byte {
	if friendCount == 0 {
		friendCount = 300
	}
	body := pb.NewWriter().Varint(2, uint64(friendCount))
	if len(nextCookie) > 0 {
		body.BytesField(4, nextCookie)
	}
	body.Message(10001, func(entry *pb.Writer) {
		entry.Varint(1, 1).Message(2, func(nums *pb.Writer) {
			for _, k := range defaultProfileKeys {
				nums.Varint(1, uint64(k))
			}
		})
	})
	return EncodeOIDB(0xfd4, 1, body.Bytes(), false)
}

func DecodeGetFriendListResponse(data []byte) (*FriendListPage, error) {
	m, err := UnwrapOIDB(0xfd4, 1, data)
	if err != nil {
		return nil, err
	}
	items, err := m.Messages(101)
	if err != nil {
		return nil, err
	}
	friends := make([]FriendEntry, 0, len(items))
	for _, item := range items {
		uid, _ := item.String(1)
		catID, _ := item.Uint32(2)
		uin64, _ := item.Uint64(3)
		uin := safeUINFromUint64(uin64)
		if uin <= 0 {
			continue
		}
		strProps := make(map[uint32]string)
		numProps := make(map[uint32]uint32)
		if adds, aerr := item.Messages(10001); aerr == nil {
			for _, add := range adds {
				layer1 := trySubMessage(add, 2)
				if layer1 == nil {
					continue
				}
				if nums, nerr := layer1.Messages(1); nerr == nil {
					for _, p := range nums {
						k, _ := p.Uint32(1)
						v, _ := p.Uint32(2)
						numProps[k] = v
					}
				}
				if strs, serr := layer1.Messages(2); serr == nil {
					for _, p := range strs {
						k, _ := p.Uint32(1)
						v, _ := p.String(2)
						strProps[k] = v
					}
				}
			}
		}
		friends = append(friends, FriendEntry{
			Friend: model.Friend{
				UIN:      uin,
				Nickname: strProps[20002],
				Remark:   strProps[103],
			},
			UID:        uid,
			Sex:        MapSex(numProps[20009]),
			Age:        numProps[20037],
			QID:        strProps[20020],
			LongNick:   strProps[102],
			Email:      strProps[20011],
			CategoryID: catID,
		})
	}
	nextCookie, _ := m.Bytes(2)
	return &FriendListPage{Friends: friends, NextCookie: nextCookie}, nil
}

type UserProfile struct {
	UIN      int64
	UID      string
	Nickname string
	Remark   string
	Sex      string
	Age      uint32
	QID      string
	LongNick string
	Country  string
	City     string
	Level    uint32
}

func EncodeGetUserInfoRequest(uin int64, uid string, keys []uint32) []byte {
	body := pb.NewWriter()
	hasUID := uid != ""
	if hasUID {
		body.String(1, uid)
	} else {
		body.Varint(1, uint64(uin))
	}
	if len(keys) == 0 {
		keys = defaultProfileKeys
	}
	for _, k := range keys {
		body.Message(3, func(kw *pb.Writer) {
			kw.Varint(1, uint64(k))
		})
	}
	// 实机验证：0xfe1_2 field 12 省略为 UID 字符串模式，1 为 uint64 UIN 模式
	return EncodeOIDB(0xfe1, 2, body.Bytes(), !hasUID)
}

func DecodeGetUserInfoResponse(data []byte, fallbackUIN int64) (*UserProfile, error) {
	m, err := UnwrapOIDB(0xfe1, 2, data)
	if err != nil {
		return nil, err
	}
	body, err := m.Message(1)
	if err != nil || body == nil {
		return nil, err
	}
	uid, _ := body.String(1)
	uin64, _ := body.Uint64(3)
	uin := safeUINFromUint64(uin64)
	if uin <= 0 {
		uin = fallbackUIN
	}
	if uin <= 0 {
		return nil, nil
	}
	numProps := make(map[uint32]uint32)
	strProps := make(map[uint32]string)
	if props := trySubMessage(body, 2); props != nil {
		if nums, nerr := props.Messages(1); nerr == nil {
			for _, p := range nums {
				k, _ := p.Uint32(1)
				v, _ := p.Uint32(2)
				numProps[k] = v
			}
		}
		if strs, serr := props.Messages(2); serr == nil {
			for _, p := range strs {
				k, _ := p.Uint32(1)
				v, _ := p.String(2)
				strProps[k] = v
			}
		}
	}
	return &UserProfile{
		UIN:      uin,
		UID:      uid,
		Nickname: strProps[20002],
		Remark:   strProps[103],
		Sex:      MapSex(numProps[20009]),
		Age:      numProps[20037],
		QID:      strProps[20020],
		LongNick: strProps[102],
		Country:  strProps[20003],
		City:     strProps[20014],
		Level:    numProps[105],
	}, nil
}

type GroupEntry struct {
	Group       model.Group
	OwnerID     int64
	OwnerUID    string
	CreateTime  int64
	Memo        string
	ActiveCount uint32
}

func EncodeGetGroupListRequest() []byte {
	body := pb.NewWriter().Message(1, func(cfg *pb.Writer) {
		cfg.Message(1, func(c1 *pb.Writer) {
			for _, f := range []uint32{1, 2, 3, 4, 5, 18, 29, 30} {
				c1.Bool(f, true)
			}
		})
	}).Bytes()
	return EncodeOIDB(0xfe5, 2, body, false)
}

func DecodeGetGroupListResponse(data []byte, resolveUIN func(uid string) (int64, bool)) ([]GroupEntry, error) {
	m, err := UnwrapOIDB(0xfe5, 2, data)
	if err != nil {
		return nil, err
	}
	items, err := m.Messages(2)
	if err != nil {
		return nil, err
	}
	groups := make([]GroupEntry, 0, len(items))
	for _, item := range items {
		gid64, _ := item.Uint64(3)
		gid := safeUINFromUint64(gid64)
		if gid <= 0 {
			continue
		}
		info := trySubMessage(item, 4)
		var ownerID int64
		var ownerUID, groupName, groupMemo string
		var createTime int64
		var maxMember, memberCount uint32
		if info != nil {
			ownerMsg := trySubMessage(info, 1)
			if ownerMsg != nil {
				ownerUID, _ = ownerMsg.String(2)
				if u, ok := ownerMsg.Uint64(4); ok {
					ownerID = safeUINFromUint64(u)
				}
			}
			if ownerUID == "" {
				ownerUID, _ = info.String(1)
			}
			if ownerID <= 0 && ownerUID != "" {
				if resolveUIN != nil {
					if u, ok := resolveUIN(ownerUID); ok && u > 0 {
						ownerID = u
					}
				}
				if ownerID <= 0 {
					ownerID, _ = parsePositiveInt64(ownerUID)
				}
			}
			if ct, ok := info.Uint32(2); ok {
				createTime = int64(ct)
			}
			maxMember, _ = info.Uint32(3)
			memberCount, _ = info.Uint32(4)
			groupName, _ = info.String(5)
			m30, _ := info.String(30)
			m18, _ := info.String(18)
			groupMemo = firstNonEmpty(m30, m18)
		}
		groups = append(groups, GroupEntry{
			Group: model.Group{
				Code:        gid,
				Name:        groupName,
				MemberCount: int32(memberCount),
				MaxMember:   int32(maxMember),
			},
			OwnerID:    ownerID,
			OwnerUID:   ownerUID,
			CreateTime: createTime,
			Memo:       groupMemo,
		})
	}
	return groups, nil
}

type GroupInfoResult struct {
	Entry      *GroupEntry
	LastMsgSeq int64
}

func EncodeGetGroupInfoRequest(groupID int64, appID uint32) []byte {
	if appID == 0 {
		appID = defaultGroupInfoAppID
	}
	body := pb.NewWriter().
		Varint(1, uint64(appID)).
		Message(2, func(cfg *pb.Writer) {
			cfg.Varint(1, uint64(groupID)).Message(2, func(flags *pb.Writer) {
				for _, f := range []uint32{1, 2, 5, 6, 22, 44, 48} {
					flags.Varint(f, 1)
				}
				flags.BytesField(15, nil).BytesField(16, nil)
			})
		}).Bytes()
	return EncodeOIDB(0x88d, 0, body, true)
}

func DecodeGetGroupInfoResponse(data []byte) (*GroupInfoResult, error) {
	m, err := UnwrapOIDB(0x88d, 0, data)
	if err != nil {
		return nil, err
	}
	entries, err := m.Messages(1)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return &GroupInfoResult{}, nil
	}
	first := entries[0]
	if subRes, _ := first.Int32(2); subRes != 0 {
		return nil, &OIDBError{Cmd: 0x88d, SubType: 0, Result: subRes, ErrMsg: "get_group_info entry failed"}
	}
	gid64, _ := first.Uint64(1)
	gid := safeUINFromUint64(gid64)
	info := trySubMessage(first, 3)
	if gid <= 0 || info == nil {
		return &GroupInfoResult{}, nil
	}
	owner64, _ := info.Uint64(1)
	createTime, _ := info.Uint32(2)
	maxMember, _ := info.Uint32(5)
	memberCount, _ := info.Uint32(6)
	groupName, _ := info.String(15)
	groupMemo, _ := info.String(16)
	seq22, _ := info.Uint64(22)
	seq48, _ := info.Uint64(48)
	lastSeq := safeUINFromUint64(seq22)
	if lastSeq == 0 {
		lastSeq = safeUINFromUint64(seq48)
	}
	activeCount, _ := info.Uint32(44)
	return &GroupInfoResult{
		Entry: &GroupEntry{
			Group: model.Group{
				Code:        gid,
				Name:        groupName,
				MemberCount: int32(memberCount),
				MaxMember:   int32(maxMember),
			},
			OwnerID:     safeUINFromUint64(owner64),
			CreateTime:  int64(createTime),
			Memo:        groupMemo,
			ActiveCount: activeCount,
		},
		LastMsgSeq: lastSeq,
	}, nil
}

type GroupMemberEntry struct {
	UID             string
	Member          model.GroupMember
	ShutUpTimestamp int64
	IsRobot         bool
	QQLevel         uint32
}

type GroupMembersPage struct {
	GroupID int64
	Members []GroupMemberEntry
	Token   string
}

func EncodeGetGroupMembersRequest(groupID int64, token, memberUID string) []byte {
	body := pb.NewWriter().
		Varint(1, uint64(groupID)).
		Varint(2, 5).
		Varint(3, 2).
		Message(4, func(params *pb.Writer) {
			for _, f := range []uint32{3, 8, 10, 11, 12, 13, 17, 18, 100, 101, 102, 103, 107, 108, 109, 110} {
				params.Bool(f, true)
			}
		})
	if token != "" {
		body.String(15, token)
	}
	if memberUID != "" {
		body.String(16, memberUID)
	}
	return EncodeOIDB(0xfe7, 3, body.Bytes(), false)
}

func mapOIDBGroupMemberRole(v uint32) string {
	switch v {
	case 1:
		return "owner"
	case 2:
		return "admin"
	default:
		return "member"
	}
}

func isCardNameElem(m *pb.Map) bool {
	if m == nil {
		return false
	}
	if _, ok := m.Bytes(2); !ok {
		return false
	}
	fields := m.Fields()
	if len(fields) == 0 {
		return false
	}
	for _, f := range fields {
		if f.Number != 1 && f.Number != 2 {
			return false
		}
	}
	return true
}

func DecodeGetGroupMembersResponse(data []byte, fallbackGroupID int64) (*GroupMembersPage, error) {
	m, err := UnwrapOIDB(0xfe7, 3, data)
	if err != nil {
		return nil, err
	}
	gid64, _ := m.Uint64(1)
	gid := safeUINFromUint64(gid64)
	if gid <= 0 {
		gid = fallbackGroupID
	}
	items, err := m.Messages(2)
	if err != nil {
		return nil, err
	}
	members := make([]GroupMemberEntry, 0, len(items))
	for _, item := range items {
		idMsg := trySubMessage(item, 1)
		if idMsg == nil {
			continue
		}
		uid, _ := idMsg.String(2)
		uin64, _ := idMsg.Uint64(4)
		uin := safeUINFromUint64(uin64)
		if uin <= 0 {
			continue
		}
		var card string
		if b11, ok := item.Bytes(11); ok {
			if cm11 := tryDecodePb(b11); isCardNameElem(cm11) {
				card, _ = cm11.String(2)
			} else {
				card = string(b11)
			}
		}
		if card == "" {
			if b3, ok := item.Bytes(3); ok {
				if cm3 := tryDecodePb(b3); cm3 != nil {
					if c, has := cm3.String(2); has {
						card = c
					}
				}
			}
		}
		t17, _ := item.String(17)
		t8, _ := item.String(8)
		title := firstNonEmpty(t17, t8)
		nickname, _ := item.String(10)
		joinTime, _ := item.Uint32(100)
		lastSentTime, _ := item.Uint32(101)
		shutUpTs, _ := item.Uint32(102)
		var levelNum uint32
		if b12, ok := item.Bytes(12); ok {
			if lm := tryDecodePb(b12); lm != nil {
				levelNum, _ = lm.Uint32(2)
			}
		}
		roleVal, _ := item.Uint32(107)
		titleExp, _ := item.Uint32(18)
		if titleExp == 0 {
			titleExp, _ = item.Uint32(108)
		}
		isRobot, _ := item.Bool(109)
		qqLevel, _ := item.Uint32(110)

		members = append(members, GroupMemberEntry{
			UID: uid,
			Member: model.GroupMember{
				UIN:            uin,
				Nickname:       nickname,
				Card:           card,
				Sex:            "unknown",
				Age:            0,
				Area:           "",
				JoinTime:       int64(joinTime),
				LastSentTime:   int64(lastSentTime),
				Level:          strconv.FormatUint(uint64(levelNum), 10),
				Role:           mapOIDBGroupMemberRole(roleVal),
				Unfriendly:     false,
				Title:          title,
				TitleExpire:    int64(titleExp),
				CardChangeable: true,
			},
			ShutUpTimestamp: int64(shutUpTs),
			IsRobot:         isRobot,
			QQLevel:         qqLevel,
		})
	}
	token, _ := m.String(15)
	return &GroupMembersPage{
		GroupID: gid,
		Members: members,
		Token:   token,
	}, nil
}

// ============================================================================
// Group Admin & Friend/Group Request Approvals
// ============================================================================

func EncodeSetGroupBanRequest(groupID int64, targetUID string, durationSec int64) []byte {
	d := durationSec
	if d < 0 {
		d = 0
	}
	if d > maxUint32Int64 {
		d = maxUint32Int64
	}
	body := pb.NewWriter().
		Varint(1, uint64(groupID)).
		Varint(2, 1).
		Message(3, func(b *pb.Writer) {
			b.String(1, targetUID).Varint(2, uint64(d))
		}).Bytes()
	return EncodeOIDB(0x1253, 1, body, false)
}

func DecodeSetGroupBanResponse(data []byte) error {
	_, err := DecodeOIDBChecked(0x1253, 1, data)
	return err
}

func EncodeSetGroupWholeBanRequest(groupID int64, enable bool) []byte {
	var val uint64
	if enable {
		val = 0xffffffff
	}
	body := pb.NewWriter().
		Varint(1, uint64(groupID)).
		Message(2, func(st *pb.Writer) {
			st.Varint(17, val)
		}).Bytes()
	return EncodeOIDB(0x89a, 0, body, true)
}

func DecodeSetGroupWholeBanResponse(data []byte) error {
	_, err := DecodeOIDBChecked(0x89a, 0, data)
	return err
}

func EncodeSetGroupKickRequest(groupID int64, targetUID string, rejectAddRequest bool, reason string) []byte {
	body := pb.NewWriter().
		Varint(1, uint64(groupID)).
		Bool(3, rejectAddRequest).
		String(4, reason).
		String(5, targetUID).
		Bytes()
	return EncodeOIDB(0x8a0, 1, body, true)
}

func DecodeSetGroupKickResponse(data []byte) error {
	_, err := DecodeOIDBChecked(0x8a0, 1, data)
	return err
}

func EncodeSetGroupCardRequest(groupID int64, targetUID, card string) []byte {
	body := pb.NewWriter().
		Varint(1, uint64(groupID)).
		Message(3, func(member *pb.Writer) {
			member.String(1, targetUID).String(8, card)
		}).Bytes()
	return EncodeOIDB(0x8fc, 3, body, false)
}

func DecodeSetGroupCardResponse(data []byte) error {
	_, err := DecodeOIDBChecked(0x8fc, 3, data)
	return err
}

func EncodeSetGroupNameRequest(groupID int64, groupName string) []byte {
	body := pb.NewWriter().
		Varint(1, uint64(groupID)).
		Message(2, func(st *pb.Writer) {
			st.String(3, groupName)
		}).Bytes()
	return EncodeOIDB(0x89a, 15, body, true)
}

func DecodeSetGroupNameResponse(data []byte) error {
	_, err := DecodeOIDBChecked(0x89a, 15, data)
	return err
}

func EncodeSetGroupAdminRequest(groupID int64, targetUID string, enable bool) []byte {
	body := pb.NewWriter().
		Varint(1, uint64(groupID)).
		String(2, targetUID).
		Bool(3, enable).
		Bytes()
	return EncodeOIDB(0x1096, 1, body, false)
}

func DecodeSetGroupAdminResponse(data []byte) error {
	_, err := DecodeOIDBChecked(0x1096, 1, data)
	return err
}

func EncodeSetGroupSpecialTitleRequest(groupID int64, targetUID, title string, durationSec int32) []byte {
	expire := durationSec
	if expire < 0 {
		expire = -1
	}
	body := pb.NewWriter().
		Varint(1, uint64(groupID)).
		Message(3, func(member *pb.Writer) {
			member.String(1, targetUID).String(5, title).Int32(6, expire).String(7, title)
		}).Bytes()
	return EncodeOIDB(0x8fc, 2, body, true)
}

func DecodeSetGroupSpecialTitleResponse(data []byte) error {
	_, err := DecodeOIDBChecked(0x8fc, 2, data)
	return err
}

func EncodeSetGroupLeaveRequest(groupID int64, dismiss bool) []byte {
	body := pb.NewWriter().
		Varint(1, uint64(groupID)).
		Bool(2, dismiss).
		Bytes()
	return EncodeOIDB(0x1097, 1, body, true)
}

func DecodeSetGroupLeaveResponse(data []byte) error {
	_, err := DecodeOIDBChecked(0x1097, 1, data)
	return err
}

func EncodeSetEssenceMsgRequest(groupID int64, msgSeq, msgRandom uint32) []byte {
	body := pb.NewWriter().
		Varint(1, uint64(groupID)).
		Varint(2, uint64(msgSeq)).
		Varint(3, uint64(msgRandom)).
		Bytes()
	return EncodeOIDB(0xeac, 1, body, true)
}

func EncodeDeleteEssenceMsgRequest(groupID int64, msgSeq, msgRandom uint32) []byte {
	body := pb.NewWriter().
		Varint(1, uint64(groupID)).
		Varint(2, uint64(msgSeq)).
		Varint(3, uint64(msgRandom)).
		Bytes()
	return EncodeOIDB(0xeac, 2, body, true)
}

func DecodeEssenceMsgResponse(isDelete bool, data []byte) error {
	sub := uint32(1)
	if isDelete {
		sub = 2
	}
	_, err := DecodeOIDBChecked(0xeac, sub, data)
	return err
}

func EncodeSetFriendAddRequest(targetUID string, approve bool, remark string) []byte {
	op := uint64(5)
	if approve {
		op = 3
	}
	body := pb.NewWriter().Varint(1, op).String(2, targetUID)
	if remark != "" {
		body.String(3, remark)
	}
	return EncodeOIDB(0xb5d, 44, body.Bytes(), true)
}

func DecodeSetFriendAddRequestResponse(data []byte) error {
	_, err := DecodeOIDBChecked(0xb5d, 44, data)
	return err
}

type SetGroupAddRequest struct {
	Seq       uint64
	GroupID   int64
	EventType uint32
	Approve   bool
	Reason    string
	IsInvite  bool
}

func EncodeSetGroupAddRequest(req SetGroupAddRequest) []byte {
	op := uint64(2)
	if req.Approve {
		op = 1
	}
	body := pb.NewWriter().
		Varint(1, op).
		Message(2, func(b *pb.Writer) {
			b.Varint(1, req.Seq).
				Varint(2, uint64(req.EventType)).
				Varint(3, uint64(req.GroupID))
			if req.Reason != "" {
				b.String(4, req.Reason)
			}
		}).Bytes()
	subType := uint32(1)
	if req.IsInvite {
		subType = 2
	}
	return EncodeOIDB(0x10c8, subType, body, true)
}

func DecodeSetGroupAddRequestResponse(isInvite bool, data []byte) error {
	subType := uint32(1)
	if isInvite {
		subType = 2
	}
	_, err := DecodeOIDBChecked(0x10c8, subType, data)
	return err
}

// ============================================================================
// Credentials (0x102a_0 / 0x102a_1) & DJB-5381 bkn
// ============================================================================

type DecodedCookies struct {
	PSKey    string
	SKey     string
	PT4Token string
}

func EncodeGetCookiesRequest(domain string) []byte {
	body := pb.NewWriter().String(1, domain).Bytes()
	return EncodeOIDB(0x102a, 0, body, true)
}

func DecodeGetCookiesResponse(data []byte, targetDomain string) (*DecodedCookies, error) {
	m, err := UnwrapOIDB(0x102a, 0, data)
	if err != nil {
		return nil, err
	}
	entries, err := m.Messages(1)
	if err != nil {
		return nil, err
	}
	want := strings.ToLower(strings.TrimSpace(targetDomain))
	out := &DecodedCookies{}
	for _, e := range entries {
		d, _ := e.String(1)
		dl := strings.ToLower(d)
		if dl == "" || dl == want {
			out.PSKey, _ = e.String(2)
			out.PT4Token, _ = e.String(3)
			if dl == want {
				break
			}
		}
	}
	out.SKey, _ = m.String(2)
	return out, nil
}

func EncodeGetClientKeyRequest() []byte {
	return EncodeOIDB(0x102a, 1, nil, true)
}

func DecodeGetClientKeyResponse(data []byte) (string, error) {
	m, err := UnwrapOIDB(0x102a, 1, data)
	if err != nil {
		return "", err
	}
	key, _ := m.String(3)
	return strings.TrimSpace(key), nil
}

// ComputeBkn computes the standard QQ DJB-5381 CSRF token from p_skey/skey.
func ComputeBkn(skey string) int32 {
	var h int32 = 5381
	for _, r := range skey {
		h += (h << 5) + int32(r)
	}
	return h & 0x7fffffff
}

func parsePositiveInt64(s string) (int64, bool) {
	trimmed := strings.TrimSpace(s)
	if !isAllDigits(trimmed) {
		return 0, false
	}
	v, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
