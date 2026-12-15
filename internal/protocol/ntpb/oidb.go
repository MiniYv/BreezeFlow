package ntpb

import (
	"context"
	"fmt"
	"strings"

	"obrt/internal/model"
)

// PacketSender is the minimal RPC boundary satisfied by the native MSF hook client.
type PacketSender interface {
	SendSSO(ctx context.Context, cmd string, body []byte) ([]byte, error)
}

// OIDBResponse is the decoded outer OIDB envelope.
type OIDBResponse struct {
	Command    uint32
	SubCommand uint32
	ErrorCode  uint32
	Body       []byte
	ErrorMsg   string
}

// OIDBCommandName formats the standard SSO service command name for an OIDB call.
func OIDBCommandName(cmd, subCmd uint32) string {
	return fmt.Sprintf("OidbSvcTrpcTcp.0x%x_%d", cmd, subCmd)
}

// EncodeOIDB wraps body in the standard OidbBase protobuf envelope.
func EncodeOIDB(cmd, subCmd uint32, body []byte, uinForm bool) []byte {
	var b Builder
	b.Varint(1, uint64(cmd))
	b.Varint(2, uint64(subCmd))
	b.RawBytesAlways(4, body)
	if uinForm {
		b.Varint(12, 1)
	}
	return b.Bytes()
}

// DecodeOIDB decodes an OidbBase protobuf response envelope.
func DecodeOIDB(raw []byte) (OIDBResponse, error) {
	fields, err := ParseFields(raw)
	if err != nil {
		return OIDBResponse{}, fmt.Errorf("ntpb: decode oidb envelope: %w", err)
	}
	var resp OIDBResponse
	if v, ok := FirstVarint(fields, 1); ok {
		resp.Command = uint32(v)
	}
	if v, ok := FirstVarint(fields, 2); ok {
		resp.SubCommand = uint32(v)
	}
	if v, ok := FirstVarint(fields, 3); ok {
		resp.ErrorCode = uint32(v)
	}
	if b, ok := FirstBytes(fields, 4); ok {
		resp.Body = b
	}
	resp.ErrorMsg = FirstString(fields, 5)
	return resp, nil
}

// CallOIDB sends an OIDB request over sender and validates the envelope error code.
func CallOIDB(ctx context.Context, sender PacketSender, cmd, subCmd uint32, body []byte, uinForm bool) ([]byte, error) {
	req := EncodeOIDB(cmd, subCmd, body, uinForm)
	raw, err := sender.SendSSO(ctx, OIDBCommandName(cmd, subCmd), req)
	if err != nil {
		return nil, err
	}
	resp, err := DecodeOIDB(raw)
	if err != nil {
		return nil, err
	}
	if resp.ErrorCode != 0 {
		msg := strings.TrimSpace(resp.ErrorMsg)
		if msg == "" {
			return nil, fmt.Errorf("oidb 0x%x_%d failed: errorCode=%d", cmd, subCmd, resp.ErrorCode)
		}
		return nil, fmt.Errorf("oidb 0x%x_%d failed (%d): %s", cmd, subCmd, resp.ErrorCode, msg)
	}
	return resp.Body, nil
}

// GroupDetail extends model.Group with extra metadata returned by 0xfe5_2.
type GroupDetail struct {
	model.Group
	MemberCount int32
	MaxMembers  int32
	OwnerUID    string
	Remark      string
	Description string
	CreatedTime int64
}

// BuildFetchGroupsBody constructs the 0xFE5_2 group list request body.
func BuildFetchGroupsBody() []byte {
	var b Builder
	b.SubMessage(1, func(cfg *Builder) {
		cfg.SubMessage(1, func(c1 *Builder) {
			for _, tag := range []uint32{1, 2, 3, 4, 5, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32, 5001} {
				c1.Bool(tag, true)
			}
		})
		cfg.SubMessage(2, func(c2 *Builder) {
			c2.Bool(3, true) // remark
		})
		cfg.SubMessage(3, func(c3 *Builder) {
			c3.Bool(5, true)
			c3.Bool(6, true)
		})
	})
	return b.Bytes()
}

// ParseFetchGroupsBody decodes the 0xFE5_2 response body.
func ParseFetchGroupsBody(body []byte) ([]GroupDetail, error) {
	fields, err := ParseFields(body)
	if err != nil {
		return nil, err
	}
	var out []GroupDetail
	for _, grpRaw := range AllBytes(fields, 2) {
		gf, err := ParseFields(grpRaw)
		if err != nil {
			continue
		}
		code, _ := FirstVarint(gf, 3)
		if code == 0 {
			continue
		}
		g := GroupDetail{Group: model.Group{Code: int64(code)}}
		if infoRaw, ok := FirstBytes(gf, 4); ok {
			if inf, err := ParseFields(infoRaw); err == nil {
				g.Name = FirstString(inf, 5)
				g.Description = FirstString(inf, 18)
				if v, ok := FirstVarint(inf, 2); ok {
					g.CreatedTime = int64(v)
				}
				if v, ok := FirstVarint(inf, 3); ok {
					g.MaxMembers = int32(v)
				}
				if v, ok := FirstVarint(inf, 4); ok {
					g.MemberCount = int32(v)
				}
				if ownerRaw, ok := FirstBytes(inf, 1); ok {
					if of, err := ParseFields(ownerRaw); err == nil {
						g.OwnerUID = FirstString(of, 2)
					}
				}
			}
		}
		if custRaw, ok := FirstBytes(gf, 5); ok {
			if cf, err := ParseFields(custRaw); err == nil {
				g.Remark = FirstString(cf, 3)
			}
		}
		out = append(out, g)
	}
	return out, nil
}

// FriendEntry carries one friend record plus its NT UID for identity caching.
type FriendEntry struct {
	model.Friend
	UID string
}

// FriendListPage is one paginated response from 0xFD4_1.
type FriendListPage struct {
	Friends []FriendEntry
	Cookie  []byte
}

// BuildFetchFriendsBody constructs one 0xFD4_1 request page.
func BuildFetchFriendsBody(cookie []byte) []byte {
	var b Builder
	b.Varint(2, 300) // friendCount
	b.VarintAlways(4, 0)
	if len(cookie) > 0 {
		b.RawBytes(5, cookie)
	}
	b.Varint(6, 1)
	b.Varint(7, 0x7fffffff)
	b.SubMessage(10001, func(item *Builder) {
		item.Varint(1, 1)
		item.SubMessage(2, func(nums *Builder) {
			for _, k := range []uint32{102, 103, 20002, 20009, 27394} {
				nums.Varint(1, uint64(k))
			}
		})
	})
	b.SubMessage(10001, func(item *Builder) {
		item.Varint(1, 4)
		item.SubMessage(2, func(nums *Builder) {
			for _, k := range []uint32{100, 101, 102} {
				nums.Varint(1, uint64(k))
			}
		})
	})
	for _, n := range []uint32{13578, 13579, 13573, 13572, 13568} {
		b.Varint(10002, uint64(n))
	}
	b.Varint(10003, 4051)
	return b.Bytes()
}

// ParseFetchFriendsBody decodes one 0xFD4_1 response page.
func ParseFetchFriendsBody(body []byte) (FriendListPage, error) {
	fields, err := ParseFields(body)
	if err != nil {
		return FriendListPage{}, err
	}
	var page FriendListPage
	if c, ok := FirstBytes(fields, 2); ok && len(c) > 0 {
		page.Cookie = append([]byte(nil), c...)
	}
	for _, raw := range AllBytes(fields, 101) {
		ff, err := ParseFields(raw)
		if err != nil {
			continue
		}
		uid := FirstString(ff, 1)
		uin, _ := FirstVarint(ff, 3)
		if uin == 0 {
			continue
		}
		entry := FriendEntry{
			Friend: model.Friend{UIN: int64(uin)},
			UID:    uid,
		}
		for _, addRaw := range AllBytes(ff, 10001) {
			af, err := ParseFields(addRaw)
			if err != nil {
				continue
			}
			typ, _ := FirstVarint(af, 1)
			if typ != 1 {
				continue
			}
			layerRaw, ok := FirstBytes(af, 2)
			if !ok {
				continue
			}
			lf, err := ParseFields(layerRaw)
			if err != nil {
				continue
			}
			for _, propRaw := range AllBytes(lf, 2) {
				pf, err := ParseFields(propRaw)
				if err != nil {
					continue
				}
				code, _ := FirstVarint(pf, 1)
				val := FirstString(pf, 2)
				switch code {
				case 20002:
					entry.Nickname = val
				case 103:
					entry.Remark = val
				}
			}
		}
		if entry.Nickname == "" {
			entry.Nickname = fmt.Sprintf("%d", uin)
		}
		page.Friends = append(page.Friends, entry)
	}
	return page, nil
}

// GroupMemberEntry carries a group member record plus its NT UID.
type GroupMemberEntry struct {
	model.GroupMember
	UID string
}

// GroupMemberPage is one paginated response from 0xFE7_3.
type GroupMemberPage struct {
	Members []GroupMemberEntry
	Token   string
}

// BuildFetchGroupMembersBody constructs one 0xFE7_3 request page.
func BuildFetchGroupMembersBody(groupID int64, token string) []byte {
	var b Builder
	b.Varint(1, uint64(groupID))
	b.Varint(2, 5)
	b.Varint(3, 2)
	b.SubMessage(4, func(m *Builder) {
		for _, tag := range []uint32{10, 11, 12, 13, 16, 17, 18, 20, 21, 100, 101, 102, 103, 104, 105, 106, 107, 200, 201} {
			m.Bool(tag, true)
		}
	})
	b.String(15, token)
	return b.Bytes()
}

// ParseFetchGroupMembersBody decodes one 0xFE7_3 response page.
func ParseFetchGroupMembersBody(body []byte) (GroupMemberPage, error) {
	fields, err := ParseFields(body)
	if err != nil {
		return GroupMemberPage{}, err
	}
	page := GroupMemberPage{Token: FirstString(fields, 15)}
	for _, mRaw := range AllBytes(fields, 2) {
		mf, err := ParseFields(mRaw)
		if err != nil {
			continue
		}
		var uin uint64
		var uid string
		if idRaw, ok := FirstBytes(mf, 1); ok {
			if idf, err := ParseFields(idRaw); err == nil {
				uid = FirstString(idf, 2)
				uin, _ = FirstVarint(idf, 4)
			}
		}
		if uin == 0 {
			continue
		}
		role := "member"
		if perm, ok := FirstVarint(mf, 107); ok {
			switch perm {
			case 1:
				role = "owner"
			case 2:
				role = "admin"
			}
		}
		card := ""
		if cardRaw, ok := FirstBytes(mf, 11); ok {
			if cf, err := ParseFields(cardRaw); err == nil {
				if rawCard, ok := FirstBytes(cf, 2); ok {
					card = decodeGroupCardBytes(rawCard)
				}
			}
		}
		level := ""
		if lvlRaw, ok := FirstBytes(mf, 12); ok {
			if lf, err := ParseFields(lvlRaw); err == nil {
				if lv, ok := FirstVarint(lf, 2); ok && lv > 0 {
					level = fmt.Sprintf("%d", lv)
				}
			}
		}
		joinTime, _ := FirstVarint(mf, 100)
		lastSent, _ := FirstVarint(mf, 101)
		page.Members = append(page.Members, GroupMemberEntry{
			GroupMember: model.GroupMember{
				UIN:          int64(uin),
				Nickname:     FirstString(mf, 10),
				Card:         card,
				Title:        FirstString(mf, 17),
				Level:        level,
				Role:         role,
				JoinTime:     int64(joinTime),
				LastSentTime: int64(lastSent),
			},
			UID: uid,
		})
	}
	return page, nil
}

// decodeGroupCardBytes handles either plain UTF-8 or RichGroupCard protobuf bytes.
func decodeGroupCardBytes(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	if raw[0] == 0x0a {
		if outer, err := ParseFields(raw); err == nil {
			var parts []string
			for _, partRaw := range AllBytes(outer, 1) {
				if pf, err := ParseFields(partRaw); err == nil {
					if txt := FirstString(pf, 2); txt != "" {
						parts = append(parts, txt)
					}
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, "")
			}
		}
	}
	return string(raw)
}

// UserProfile is the decoded response of 0xFE1_2.
type UserProfile struct {
	UIN      int64
	UID      string
	Nickname string
	Bio      string
	Sex      string
}

// BuildFetchUserProfileByUIN builds a 0xFE1_2 request keyed by UIN.
func BuildFetchUserProfileByUIN(uin int64) []byte {
	var b Builder
	b.Varint(1, uint64(uin))
	for _, key := range []uint32{20002, 20009, 102} {
		b.SubMessage(3, func(k *Builder) { k.Varint(1, uint64(key)) })
	}
	return b.Bytes()
}

// BuildFetchUserProfileByUID builds a 0xFE1_2 request keyed by UID.
func BuildFetchUserProfileByUID(uid string) []byte {
	var b Builder
	b.String(1, uid)
	for _, key := range []uint32{20002, 20009, 102} {
		b.SubMessage(3, func(k *Builder) { k.Varint(1, uint64(key)) })
	}
	return b.Bytes()
}

// ParseFetchUserProfile decodes a 0xFE1_2 response body.
func ParseFetchUserProfile(body []byte) (UserProfile, error) {
	fields, err := ParseFields(body)
	if err != nil {
		return UserProfile{}, err
	}
	innerRaw, ok := FirstBytes(fields, 1)
	if !ok {
		return UserProfile{}, nil
	}
	inf, err := ParseFields(innerRaw)
	if err != nil {
		return UserProfile{}, err
	}
	var out UserProfile
	out.UID = FirstString(inf, 1)
	if u, ok := FirstVarint(inf, 3); ok {
		out.UIN = int64(u)
	}
	if propsRaw, ok := FirstBytes(inf, 2); ok {
		if pf, err := ParseFields(propsRaw); err == nil {
			for _, numRaw := range AllBytes(pf, 1) {
				if nf, err := ParseFields(numRaw); err == nil {
					k, _ := FirstVarint(nf, 1)
					v, _ := FirstVarint(nf, 2)
					if k == 20009 {
						switch v {
						case 1:
							out.Sex = "male"
						case 2:
							out.Sex = "female"
						default:
							out.Sex = "unknown"
						}
					}
				}
			}
			for _, byteRaw := range AllBytes(pf, 2) {
				if bf, err := ParseFields(byteRaw); err == nil {
					k, _ := FirstVarint(bf, 1)
					val := FirstString(bf, 2)
					switch k {
					case 20002:
						out.Nickname = val
					case 102:
						out.Bio = val
					}
				}
			}
		}
	}
	return out, nil
}

// BuildPokeBody constructs 0xED3_1 (group or friend nudge).
func BuildPokeBody(groupID, peerID, targetID int64) []byte {
	var b Builder
	if targetID <= 0 {
		targetID = peerID
	}
	b.Varint(1, uint64(targetID))
	if groupID > 0 {
		b.Varint(2, uint64(groupID))
	} else {
		b.Varint(5, uint64(peerID))
	}
	b.VarintAlways(6, 0)
	return b.Bytes()
}

// BuildLikeBody constructs 0x7E5_104 (profile card like).
func BuildLikeBody(targetUID string, times int) []byte {
	if times <= 0 {
		times = 1
	}
	var b Builder
	b.String(11, targetUID)
	b.Varint(12, 71)
	b.Varint(13, uint64(times))
	return b.Bytes()
}

// BuildKickMemberBody constructs 0x8A0_1.
func BuildKickMemberBody(groupID int64, targetUID string, rejectAdd bool) []byte {
	var b Builder
	b.Varint(1, uint64(groupID))
	b.String(3, targetUID)
	b.Bool(4, rejectAdd)
	return b.Bytes()
}

// BuildMuteMemberBody constructs 0x1253_1 (duration=0 unmutes).
func BuildMuteMemberBody(groupID int64, targetUID string, durationSec int32) []byte {
	var b Builder
	b.Varint(1, uint64(groupID))
	b.Varint(2, 1)
	b.SubMessage(3, func(inner *Builder) {
		inner.String(1, targetUID)
		inner.VarintAlways(2, uint64(durationSec))
	})
	return b.Bytes()
}

// BuildMuteAllBody constructs 0x89A_0 (group whole mute/unmute).
func BuildMuteAllBody(groupID int64, enable bool) []byte {
	var b Builder
	b.Varint(1, uint64(groupID))
	b.SubMessageAlways(2, func(st *Builder) {
		if enable {
			st.VarintAlways(17, 0xffffffff)
		} else {
			st.VarintAlways(17, 0)
		}
	})
	return b.Bytes()
}

// BuildRenameGroupBody constructs 0x89A_15.
func BuildRenameGroupBody(groupID int64, name string) []byte {
	var b Builder
	b.Varint(1, uint64(groupID))
	b.SubMessage(2, func(inner *Builder) {
		inner.String(3, name)
	})
	return b.Bytes()
}

// BuildSetMemberCardBody constructs 0x8FC_3 (explicit empty string clears card).
func BuildSetMemberCardBody(groupID int64, targetUID, card string) []byte {
	var b Builder
	b.Varint(1, uint64(groupID))
	b.SubMessage(3, func(inner *Builder) {
		inner.String(1, targetUID)
		inner.StringAlways(8, card)
	})
	return b.Bytes()
}

// BuildSetSpecialTitleBody constructs 0x8FC_2.
func BuildSetSpecialTitleBody(groupID int64, targetUID, title string) []byte {
	var b Builder
	b.Varint(1, uint64(groupID))
	b.SubMessage(3, func(inner *Builder) {
		inner.String(1, targetUID)
		inner.StringAlways(5, title)
		inner.Varint(6, 0xffffffff)
		inner.StringAlways(7, title)
	})
	return b.Bytes()
}

// BuildSetGroupAdminBody constructs 0x1096_1.
func BuildSetGroupAdminBody(groupID int64, targetUID string, enable bool) []byte {
	var b Builder
	b.Varint(1, uint64(groupID))
	b.String(2, targetUID)
	b.BoolAlways(3, enable)
	return b.Bytes()
}

// BuildLeaveGroupBody constructs 0x1097_1.
func BuildLeaveGroupBody(groupID int64) []byte {
	var b Builder
	b.Varint(1, uint64(groupID))
	return b.Bytes()
}

// BuildHandleGroupRequestBody constructs 0x10C8_1 (or 0x10C8_2 for invite).
func BuildHandleGroupRequestBody(groupID, seq int64, eventType uint32, approve bool, reason string) []byte {
	accept := uint64(2) // reject
	if approve {
		accept = 1
	}
	var b Builder
	b.Varint(1, accept)
	b.SubMessage(2, func(inner *Builder) {
		inner.Varint(1, uint64(seq))
		inner.Varint(2, uint64(eventType))
		inner.Varint(3, uint64(groupID))
		inner.StringAlways(4, reason)
	})
	return b.Bytes()
}

// BuildHandleFriendRequestBody constructs 0xB5D_44.
func BuildHandleFriendRequestBody(targetUID string, approve bool) []byte {
	accept := uint64(5) // reject
	if approve {
		accept = 3
	}
	var b Builder
	b.Varint(1, accept)
	b.String(2, targetUID)
	return b.Bytes()
}

// BuildGetPSKeyBody constructs 0x102A_0 for retrieving domain p_skey cookies.
func BuildGetPSKeyBody(domains []string) []byte {
	var b Builder
	for _, d := range domains {
		b.String(1, d)
	}
	return b.Bytes()
}

// ParseGetPSKeyBody decodes 0x102A_0 response into domain -> p_skey map.
func ParseGetPSKeyBody(body []byte) (map[string]string, error) {
	fields, err := ParseFields(body)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string)
	for _, itemRaw := range AllBytes(fields, 1) {
		if itf, err := ParseFields(itemRaw); err == nil {
			dom := FirstString(itf, 1)
			pskey := FirstString(itf, 2)
			if dom != "" && pskey != "" {
				out[dom] = pskey
			}
		}
	}
	return out, nil
}
