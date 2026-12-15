package ntpb

import (
	"bytes"
	"compress/zlib"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"time"

	"obrt/internal/model"
)

// SSO service command constants used on the native MSF packet transport.
const (
	CmdSendMsg         = "MessageSvc.PbSendMsg"
	CmdMsgPush         = "trpc.msg.olpush.OlPushService.MsgPush"
	CmdGroupRecallMsg  = "trpc.msg.msg_svc.MsgService.SsoGroupRecallMsg"
	CmdC2CRecallMsg    = "trpc.msg.msg_svc.MsgService.SsoC2CRecallMsg"
	CmdGetGroupHistory = "trpc.msg.register_proxy.RegisterProxy.SsoGetGroupMsg"
	CmdGetC2CHistory   = "trpc.msg.register_proxy.RegisterProxy.SsoGetC2cMsg"
	CmdGetRoamHistory  = "trpc.msg.register_proxy.RegisterProxy.SsoGetRoamMsg"
)

// PkgType values in ContentHead.msgType.
const (
	PkgPrivateMessage            = 166
	PkgGroupMessage              = 82
	PkgTempMessage               = 141
	PkgPrivateRecordMessage      = 208
	PkgPrivateFileMessage        = 529
	PkgEvent0x210                = 528
	PkgEvent0x2DC                = 732
	PkgGroupMemberIncreaseNotice = 33
	PkgGroupMemberDecreaseNotice = 34
	PkgGroupAdminChangedNotice   = 44
	PkgGroupRequestJoinNotice    = 84
	PkgGroupSelfJoinedNotice     = 85
	PkgGroupInviteNotice         = 87
	PkgGroupRequestInvitation    = 525
)

// UIDResolver maps between NT UIDs and numeric UINs during push decoding.
type UIDResolver interface {
	ResolveUIN(uid string, groupID int64) int64
	RememberIdentity(uin int64, uid string)
	LookupGroupName(groupID int64) string
	LookupFriendNick(uin int64) string
	LookupMember(groupID, uin int64) (nick, card, role string, ok bool)
}

// SendMsgParams configures an outgoing MessageSvc.PbSendMsg packet.
type SendMsgParams struct {
	GroupID     int64
	PeerUIN     int64
	PeerUID     string
	TempGroupID int64
	ClientSeq   uint32
	Random      uint32
	Elements    []model.Element
	ResolveUID  func(uin int64) string
}

// SendMsgResult is the decoded MessageSvc.PbSendMsg response.
type SendMsgResult struct {
	Result          int32
	ErrMsg          string
	Timestamp       int64
	GroupSequence   int64
	PrivateSequence int64
}

// BuildSendMsgRequest encodes MessageSvc.PbSendMsg for group, private, or temp chat.
func BuildSendMsgRequest(p SendMsgParams) []byte {
	var b Builder
	// Field 1: RoutingHead
	b.SubMessage(1, func(rh *Builder) {
		switch {
		case p.GroupID > 0:
			rh.SubMessage(2, func(grp *Builder) {
				grp.Varint(1, uint64(p.GroupID))
			})
		case p.TempGroupID > 0:
			rh.SubMessage(3, func(tmp *Builder) {
				tmp.Varint(3, uint64(p.TempGroupID))
				tmp.String(4, p.PeerUID)
			})
		default:
			rh.SubMessage(1, func(c2c *Builder) {
				if p.PeerUIN > 0 {
					c2c.Varint(1, uint64(p.PeerUIN))
				}
				c2c.String(2, p.PeerUID)
			})
		}
	})
	// Field 2: ContentHead
	b.SubMessage(2, func(ch *Builder) {
		ch.Varint(1, 1) // type = 1
	})
	// Field 3: MessageBody -> RichText (field 1) -> elems (repeated field 2)
	b.SubMessage(3, func(mb *Builder) {
		mb.SubMessage(1, func(rt *Builder) {
			for _, el := range p.Elements {
				appendOutgoingElem(rt, el, p.ResolveUID)
			}
		})
	})
	b.Varint(4, uint64(p.ClientSeq))
	b.Varint(5, uint64(p.Random))
	if p.GroupID == 0 {
		b.SubMessage(12, func(ctrl *Builder) {
			ctrl.Varint(1, 1)
		})
	}
	return b.Bytes()
}

func appendOutgoingElem(rt *Builder, el model.Element, resolveUID func(int64) string) {
	switch el.Type {
	case model.ElemText:
		if el.Text == "" {
			return
		}
		rt.SubMessage(2, func(elem *Builder) {
			elem.SubMessage(1, func(txt *Builder) {
				txt.String(1, el.Text)
			})
		})
	case model.ElemAt:
		label := el.Summary
		if label == "" {
			if el.UIN == 0 {
				label = "@全体成员"
			} else {
				label = fmt.Sprintf("@%d", el.UIN)
			}
		}
		var reserve Builder
		if el.UIN == 0 {
			reserve.Varint(3, 1) // @all
		} else {
			reserve.Varint(3, 2) // @member
			reserve.Varint(4, uint64(el.UIN))
			uid := el.UID
			if uid == "" && resolveUID != nil {
				uid = resolveUID(el.UIN)
			}
			reserve.String(9, uid)
		}
		rt.SubMessage(2, func(elem *Builder) {
			elem.SubMessage(1, func(txt *Builder) {
				txt.String(1, label)
				txt.RawBytes(12, reserve.Bytes())
			})
		})
	case model.ElemFace:
		rt.SubMessage(2, func(elem *Builder) {
			elem.SubMessage(2, func(face *Builder) {
				face.VarintAlways(1, uint64(el.FaceID))
			})
		})
	case model.ElemReply:
		if el.ReplySeq <= 0 {
			return
		}
		rt.SubMessage(2, func(elem *Builder) {
			elem.SubMessage(45, func(src *Builder) {
				src.Varint(1, uint64(el.ReplySeq))
				if el.ReplySender > 0 {
					src.Varint(2, uint64(el.ReplySender))
				}
				src.Varint(3, uint64(time.Now().Unix()))
				src.Varint(4, 1)
				if el.Text != "" {
					var inner Builder
					inner.SubMessage(1, func(txt *Builder) { txt.String(1, el.Text) })
					src.RawBytes(5, inner.Bytes())
				}
			})
		})
	case model.ElemJSON:
		if el.Text == "" {
			return
		}
		payload := compressLightApp([]byte(el.Text))
		rt.SubMessage(2, func(elem *Builder) {
			elem.SubMessage(51, func(la *Builder) {
				la.RawBytes(1, payload)
			})
		})
	case model.ElemMarkdown:
		if el.Text == "" {
			return
		}
		var md Builder
		md.String(1, el.Text)
		rt.SubMessage(2, func(elem *Builder) {
			elem.SubMessage(53, func(ce *Builder) {
				ce.Varint(1, 45)
				ce.RawBytes(2, md.Bytes())
				ce.Varint(3, 1)
			})
		})
	default:
		// Graceful text fallback for elements that lack an uploaded NTv2 handle.
		if el.Text != "" {
			rt.SubMessage(2, func(elem *Builder) {
				elem.SubMessage(1, func(txt *Builder) { txt.String(1, el.Text) })
			})
		}
	}
}

func compressLightApp(raw []byte) []byte {
	var buf bytes.Buffer
	buf.WriteByte(0x01)
	zw := zlib.NewWriter(&buf)
	_, _ = zw.Write(raw)
	_ = zw.Close()
	return buf.Bytes()
}

// ParseSendMsgResponse decodes the response of MessageSvc.PbSendMsg.
func ParseSendMsgResponse(raw []byte) (SendMsgResult, error) {
	fields, err := ParseFields(raw)
	if err != nil {
		return SendMsgResult{}, err
	}
	var out SendMsgResult
	if v, ok := FirstVarint(fields, 1); ok {
		out.Result = int32(v)
	}
	out.ErrMsg = FirstString(fields, 2)
	if v, ok := FirstVarint(fields, 3); ok {
		out.Timestamp = int64(v)
	}
	if v, ok := FirstVarint(fields, 11); ok {
		out.GroupSequence = int64(v)
	}
	if v, ok := FirstVarint(fields, 14); ok {
		out.PrivateSequence = int64(v)
	}
	return out, nil
}

// BuildGroupRecallRequest builds trpc.msg.msg_svc.MsgService.SsoGroupRecallMsg.
func BuildGroupRecallRequest(groupID, seq int64) []byte {
	var b Builder
	b.Varint(1, 1)
	b.Varint(2, uint64(groupID))
	b.SubMessage(3, func(info *Builder) {
		info.Varint(1, uint64(seq))
		info.VarintAlways(2, 0)
		info.VarintAlways(3, 0)
	})
	b.SubMessageAlways(4, func(st *Builder) {
		st.VarintAlways(1, 0)
	})
	return b.Bytes()
}

// BuildC2CRecallRequest builds trpc.msg.msg_svc.MsgService.SsoC2CRecallMsg.
func BuildC2CRecallRequest(targetUID string, clientSeq, msgSeq, random, timestamp uint64) []byte {
	var b Builder
	b.Varint(1, 1)
	b.String(3, targetUID)
	b.SubMessage(4, func(info *Builder) {
		info.Varint(1, clientSeq)
		info.Varint(2, random)
		info.Varint(3, (uint64(0x01000000)<<32)|(random&0xffffffff))
		info.Varint(4, timestamp)
		info.VarintAlways(5, 0)
		info.Varint(6, msgSeq)
	})
	b.SubMessageAlways(5, func(st *Builder) {
		st.BoolAlways(1, false)
		st.BoolAlways(2, false)
	})
	b.BoolAlways(6, false)
	return b.Bytes()
}

// BuildGetGroupHistoryRequest builds SsoGetGroupMsg.
func BuildGetGroupHistoryRequest(groupID, startSeq, endSeq int64) []byte {
	var b Builder
	b.SubMessage(1, func(info *Builder) {
		info.Varint(1, uint64(groupID))
		info.Varint(2, uint64(startSeq))
		info.Varint(3, uint64(endSeq))
	})
	b.Bool(2, true)
	return b.Bytes()
}

// ParseGetGroupHistoryResponse decodes SsoGetGroupMsgResponse into model events.
func ParseGetGroupHistoryResponse(raw []byte, selfUIN int64, res UIDResolver) ([]model.Event, error) {
	fields, err := ParseFields(raw)
	if err != nil {
		return nil, err
	}
	bodyRaw, ok := FirstBytes(fields, 3)
	if !ok {
		return nil, nil
	}
	bf, err := ParseFields(bodyRaw)
	if err != nil {
		return nil, err
	}
	var out []model.Event
	for _, msgRaw := range AllBytes(bf, 6) {
		if evs, err := DecodePushMsgBody(msgRaw, selfUIN, res); err == nil {
			out = append(out, evs...)
		}
	}
	return out, nil
}

// BuildGetRoamHistoryRequest builds SsoGetRoamMsg for C2C history.
func BuildGetRoamHistoryRequest(friendUID string, beforeTime uint64, count int) []byte {
	if beforeTime == 0 {
		beforeTime = uint64(time.Now().Unix())
	}
	if count <= 0 {
		count = 20
	}
	var b Builder
	b.String(1, friendUID)
	b.Varint(2, beforeTime)
	b.VarintAlways(3, 0)
	b.Varint(4, uint64(count))
	b.Bool(5, true)
	return b.Bytes()
}

// ParseGetRoamHistoryResponse decodes SsoGetRoamMsgResponse into model events.
func ParseGetRoamHistoryResponse(raw []byte, selfUIN int64, res UIDResolver) ([]model.Event, error) {
	fields, err := ParseFields(raw)
	if err != nil {
		return nil, err
	}
	var out []model.Event
	for _, msgRaw := range AllBytes(fields, 7) {
		if evs, err := DecodePushMsgBody(msgRaw, selfUIN, res); err == nil {
			out = append(out, evs...)
		}
	}
	return out, nil
}

// DecodeMsgPush decodes a top-level trpc.msg.olpush.OlPushService.MsgPush packet.
func DecodeMsgPush(raw []byte, selfUIN int64, res UIDResolver) ([]model.Event, error) {
	fields, err := ParseFields(raw)
	if err != nil {
		return nil, err
	}
	bodyRaw, ok := FirstBytes(fields, 1)
	if !ok {
		return nil, nil
	}
	return DecodePushMsgBody(bodyRaw, selfUIN, res)
}

type parsedHead struct {
	fromUIN      int64
	fromUID      string
	toUIN        int64
	toUID        string
	groupID      int64
	groupName    string
	memberName   string
	memberCard   string
	memberCardTp uint32
	friendName   string
	tempGroupID  int64

	msgType   uint32
	subType   uint32
	msgID     uint32
	sequence  int64
	ntSeq     int64
	timestamp int64
}

// DecodePushMsgBody decodes a PushMsgBody into zero or more domain events.
func DecodePushMsgBody(raw []byte, selfUIN int64, res UIDResolver) ([]model.Event, error) {
	fields, err := ParseFields(raw)
	if err != nil {
		return nil, err
	}
	var h parsedHead
	if rhRaw, ok := FirstBytes(fields, 1); ok {
		if rhf, err := ParseFields(rhRaw); err == nil {
			if v, ok := FirstVarint(rhf, 1); ok {
				h.fromUIN = int64(v)
			}
			h.fromUID = FirstString(rhf, 2)
			if v, ok := FirstVarint(rhf, 5); ok {
				h.toUIN = int64(v)
			}
			h.toUID = FirstString(rhf, 6)
			if fwdRaw, ok := FirstBytes(rhf, 7); ok {
				if fwdf, err := ParseFields(fwdRaw); err == nil {
					if v, ok := FirstVarint(fwdf, 5); ok {
						h.tempGroupID = int64(v)
					}
					h.friendName = FirstString(fwdf, 6)
				}
			}
			if grpRaw, ok := FirstBytes(rhf, 8); ok {
				if gf, err := ParseFields(grpRaw); err == nil {
					if v, ok := FirstVarint(gf, 1); ok {
						h.groupID = int64(v)
					}
					h.memberName = FirstString(gf, 2)
					if cardBytes, ok := FirstBytes(gf, 4); ok {
						h.memberCard = decodeGroupCardBytes(cardBytes)
					}
					if v, ok := FirstVarint(gf, 5); ok {
						h.memberCardTp = uint32(v)
					}
					h.groupName = FirstString(gf, 7)
				}
			}
		}
	}
	if res != nil {
		if h.fromUIN > 0 && h.fromUID != "" {
			res.RememberIdentity(h.fromUIN, h.fromUID)
		}
		if h.toUIN > 0 && h.toUID != "" {
			res.RememberIdentity(h.toUIN, h.toUID)
		}
	}

	if chRaw, ok := FirstBytes(fields, 2); ok {
		if chf, err := ParseFields(chRaw); err == nil {
			if v, ok := FirstVarint(chf, 1); ok {
				h.msgType = uint32(v)
			}
			if v, ok := FirstVarint(chf, 2); ok {
				h.subType = uint32(v)
			}
			if v, ok := FirstVarint(chf, 4); ok {
				h.msgID = uint32(v)
			}
			if v, ok := FirstVarint(chf, 5); ok {
				h.sequence = int64(v)
			}
			if v, ok := FirstVarint(chf, 6); ok {
				h.timestamp = int64(v)
			}
			if v, ok := FirstVarint(chf, 11); ok {
				h.ntSeq = int64(v)
			}
		}
	}
	if h.timestamp == 0 {
		h.timestamp = time.Now().Unix()
	}

	var richRaw, contentRaw []byte
	if mbRaw, ok := FirstBytes(fields, 3); ok {
		if mbf, err := ParseFields(mbRaw); err == nil {
			richRaw, _ = FirstBytes(mbf, 1)
			contentRaw, _ = FirstBytes(mbf, 2)
		}
	}

	switch h.msgType {
	case PkgGroupMessage:
		return decodeGroupMessagePush(h, richRaw, selfUIN, res), nil
	case PkgPrivateMessage, PkgPrivateRecordMessage, PkgPrivateFileMessage:
		return decodeFriendMessagePush(h, richRaw, selfUIN, res), nil
	case PkgTempMessage:
		return decodeTempMessagePush(h, richRaw, selfUIN, res), nil
	case PkgEvent0x2DC:
		return decodeEvent0x2DC(h, contentRaw, selfUIN, res), nil
	case PkgEvent0x210:
		return decodeEvent0x210(h, contentRaw, selfUIN, res), nil
	case PkgGroupMemberIncreaseNotice:
		return decodeGroupMemberChange(h, contentRaw, selfUIN, true, res), nil
	case PkgGroupMemberDecreaseNotice:
		return decodeGroupMemberChange(h, contentRaw, selfUIN, false, res), nil
	case PkgGroupAdminChangedNotice:
		return decodeGroupAdminChange(h, contentRaw, selfUIN, res), nil
	case PkgGroupRequestJoinNotice, PkgGroupRequestInvitation, PkgGroupInviteNotice:
		return decodeGroupRequestPush(h, contentRaw, selfUIN, res), nil
	}
	return nil, nil
}

func decodeGroupMessagePush(h parsedHead, richRaw []byte, selfUIN int64, res UIDResolver) []model.Event {
	elems := decodeRichText(richRaw, true, res, h.groupID)
	if len(elems) == 0 {
		return nil
	}
	nick := h.memberName
	card := ""
	role := ""
	if h.memberCardTp == 2 && nick == "" {
		nick = h.memberCard
	}
	if res != nil {
		if mn, mc, mr, ok := res.LookupMember(h.groupID, h.fromUIN); ok {
			if nick == "" {
				nick = mn
			}
			card = mc
			role = mr
		}
		if h.groupName == "" {
			h.groupName = res.LookupGroupName(h.groupID)
		}
	}
	if h.memberCardTp != 2 && h.memberCard != "" && h.memberCard != nick {
		card = h.memberCard
	}
	if nick == "" {
		nick = h.memberCard
	}
	ev := model.Event{
		Kind:      model.KindGroupMessage,
		Time:      time.Unix(h.timestamp, 0),
		SelfUIN:   selfUIN,
		GroupID:   h.groupID,
		GroupName: h.groupName,
		UserID:    h.fromUIN,
		Nick:      nick,
		Card:      card,
		Role:      role,
		Seq:       h.sequence,
		Elements:  elems,
		Text:      plainTextOf(elems),
	}
	return []model.Event{ev}
}

func decodeFriendMessagePush(h parsedHead, richRaw []byte, selfUIN int64, res UIDResolver) []model.Event {
	elems := decodeRichText(richRaw, false, res, 0)
	if len(elems) == 0 {
		return nil
	}
	sentBySelf := selfUIN > 0 && h.fromUIN == selfUIN
	peerID := h.fromUIN
	if sentBySelf && h.toUIN > 0 {
		peerID = h.toUIN
	}
	nick := h.friendName
	if nick == "" && res != nil {
		nick = res.LookupFriendNick(peerID)
	}
	seq := h.ntSeq
	if seq == 0 {
		seq = h.sequence
	}
	ev := model.Event{
		Kind:             model.KindFriendMessage,
		Time:             time.Unix(h.timestamp, 0),
		SelfUIN:          selfUIN,
		PeerID:           peerID,
		UserID:           h.fromUIN,
		Nick:             nick,
		Seq:              seq,
		NTSeq:            h.ntSeq,
		ClientSeq:        h.sequence,
		SeqAuthoritative: h.ntSeq > 0,
		Elements:         elems,
		Text:             plainTextOf(elems),
	}
	return []model.Event{ev}
}

func decodeTempMessagePush(h parsedHead, richRaw []byte, selfUIN int64, res UIDResolver) []model.Event {
	elems := decodeRichText(richRaw, false, res, h.tempGroupID)
	if len(elems) == 0 {
		return nil
	}
	ev := model.Event{
		Kind:     model.KindTempMessage,
		Time:     time.Unix(h.timestamp, 0),
		SelfUIN:  selfUIN,
		GroupID:  h.tempGroupID,
		PeerID:   h.fromUIN,
		UserID:   h.fromUIN,
		Nick:     h.friendName,
		Seq:      h.sequence,
		Elements: elems,
		Text:     plainTextOf(elems),
	}
	return []model.Event{ev}
}

func decodeRichText(richRaw []byte, isGroup bool, res UIDResolver, groupID int64) []model.Element {
	return decodeRichElements(richRaw, isGroup, res, groupID)
}

// decodeRichElements parses RichText (elems, notOnlineFile, ptt) into model.Element slices.
func decodeRichElements(richRaw []byte, isGroup bool, res UIDResolver, groupID int64) []model.Element {
	if len(richRaw) == 0 {
		return nil
	}
	rf, err := ParseFields(richRaw)
	if err != nil {
		return nil
	}
	var out []model.Element

	// Field 3: NotOnlineFile (C2C offline file)
	if nofRaw, ok := FirstBytes(rf, 3); ok {
		if nf, err := ParseFields(nofRaw); err == nil {
			dlFlag, _ := FirstVarint(nf, 12)
			if dlFlag != 2 {
				sz, _ := FirstVarint(nf, 6)
				out = append(out, model.Element{
					Type:   model.ElemFile,
					FileID: FirstString(nf, 3),
					Name:   FirstString(nf, 5),
					Size:   int64(sz),
				})
			}
		}
	}
	// Field 4: Ptt (voice)
	if pttRaw, ok := FirstBytes(rf, 4); ok {
		if pf, err := ParseFields(pttRaw); err == nil {
			dur, _ := FirstVarint(pf, 19)
			sz, _ := FirstVarint(pf, 6)
			out = append(out, model.Element{
				Type:     model.ElemRecord,
				FileID:   FirstString(pf, 3),
				Name:     FirstString(pf, 5),
				Size:     int64(sz),
				Duration: int64(dur),
			})
		}
	}

	// Field 2: repeated Elem
	for _, elemRaw := range AllBytes(rf, 2) {
		ef, err := ParseFields(elemRaw)
		if err != nil {
			continue
		}
		// 1: TextElem (plain text or @mention)
		if txtRaw, ok := FirstBytes(ef, 1); ok {
			if tf, err := ParseFields(txtRaw); err == nil {
				content := FirstString(tf, 1)
				if pbRes, ok := FirstBytes(tf, 12); ok && len(pbRes) > 0 {
					if mf, err := ParseFields(pbRes); err == nil {
						atType, hasAt := FirstVarint(mf, 3)
						if hasAt && (atType == 1 || atType == 2) {
							var uin int64
							uid := FirstString(mf, 9)
							if atType == 2 {
								if u, ok := FirstVarint(mf, 4); ok {
									uin = int64(u)
								}
								if uin == 0 && uid != "" && res != nil {
									uin = res.ResolveUIN(uid, groupID)
								}
							}
							out = append(out, model.Element{
								Type:    model.ElemAt,
								UIN:     uin,
								UID:     uid,
								Summary: content,
							})
							continue
						}
					}
				}
				if content != "" {
					out = append(out, model.Element{Type: model.ElemText, Text: content})
				}
			}
		}
		// 2: FaceElem
		if faceRaw, ok := FirstBytes(ef, 2); ok {
			if ff, err := ParseFields(faceRaw); err == nil {
				idx, _ := FirstVarint(ff, 1)
				out = append(out, model.Element{Type: model.ElemFace, FaceID: int64(idx)})
			}
		}
		// 4: NotOnlineImage (private image)
		if imgRaw, ok := FirstBytes(ef, 4); ok {
			if imf, err := ParseFields(imgRaw); err == nil {
				out = append(out, decodeNotOnlineImage(imf))
			}
		}
		// 6: MarketFace
		if mfRaw, ok := FirstBytes(ef, 6); ok {
			if mff, err := ParseFields(mfRaw); err == nil {
				faceIDBytes, _ := FirstBytes(mff, 4)
				out = append(out, model.Element{
					Type:    model.ElemMface,
					Summary: FirstString(mff, 1),
					EmojiID: hex.EncodeToString(faceIDBytes),
				})
			}
		}
		// 8: CustomFace (group image)
		if cfRaw, ok := FirstBytes(ef, 8); ok {
			if cff, err := ParseFields(cfRaw); err == nil {
				out = append(out, decodeCustomFace(cff))
			}
		}
		// 12: RichMsg (XML / forward)
		if rmRaw, ok := FirstBytes(ef, 12); ok {
			if rmf, err := ParseFields(rmRaw); err == nil {
				if tpl, ok := FirstBytes(rmf, 1); ok {
					if text := decompressData(tpl); text != "" {
						out = append(out, model.Element{Type: model.ElemXML, Text: text})
					}
				}
			}
		}
		// 13: GroupFileElem
		if gfRaw, ok := FirstBytes(ef, 13); ok {
			if gff, err := ParseFields(gfRaw); err == nil {
				sz, _ := FirstVarint(gff, 2)
				out = append(out, model.Element{
					Type:   model.ElemFile,
					Name:   FirstString(gff, 1),
					Size:   int64(sz),
					FileID: FirstString(gff, 3),
				})
			}
		}
		// 19: VideoFile
		if vfRaw, ok := FirstBytes(ef, 19); ok {
			if vff, err := ParseFields(vfRaw); err == nil {
				dur, _ := FirstVarint(vff, 5)
				sz, _ := FirstVarint(vff, 6)
				out = append(out, model.Element{
					Type:     model.ElemVideo,
					FileID:   FirstString(vff, 1),
					Name:     FirstString(vff, 3),
					Duration: int64(dur),
					Size:     int64(sz),
				})
			}
		}
		// 45: SrcMsg (Reply)
		if srcRaw, ok := FirstBytes(ef, 45); ok {
			if sf, err := ParseFields(srcRaw); err == nil {
				seqs := AllVarints(sf, 1)
				var replySeq int64
				if len(seqs) > 0 {
					replySeq = int64(seqs[0])
				}
				sender, _ := FirstVarint(sf, 2)
				out = append(out, model.Element{
					Type:        model.ElemReply,
					ReplySeq:    replySeq,
					ReplySender: int64(sender),
				})
			}
		}
		// 51: LightAppElem (JSON card)
		if laRaw, ok := FirstBytes(ef, 51); ok {
			if laf, err := ParseFields(laRaw); err == nil {
				if data, ok := FirstBytes(laf, 1); ok {
					if text := decompressData(data); text != "" {
						out = append(out, model.Element{Type: model.ElemJSON, Text: text})
					}
				}
			}
		}
		// 53: CommonElem (NTv2 image/ptt/video svc=48, markdown svc=45, qface svc=33/37)
		if ceRaw, ok := FirstBytes(ef, 53); ok {
			if cef, err := ParseFields(ceRaw); err == nil {
				if el, ok := decodeCommonElem(cef, isGroup); ok {
					out = append(out, el)
				}
			}
		}
	}
	return out
}

func decodeNotOnlineImage(f []Field) model.Element {
	md5b, _ := FirstBytes(f, 7)
	md5Hex := hex.EncodeToString(md5b)
	w, _ := FirstVarint(f, 9)
	h, _ := FirstVarint(f, 8)
	sz, _ := FirstVarint(f, 2)
	u := makeImageURL(FirstString(f, 15))
	if u == "" {
		u = makeImageURL(FirstString(f, 14))
	}
	if u == "" && len(md5Hex) == 32 {
		u = fmt.Sprintf("http://gchat.qpic.cn/gchatpic_new/0/0-0-%s/0", strings.ToUpper(md5Hex))
	}
	return model.Element{
		Type:   model.ElemImage,
		Name:   FirstString(f, 1),
		FileID: FirstString(f, 10),
		URL:    u,
		Width:  int64(w),
		Height: int64(h),
		Size:   int64(sz),
	}
}

func decodeCustomFace(f []Field) model.Element {
	md5b, _ := FirstBytes(f, 13)
	md5Hex := hex.EncodeToString(md5b)
	w, _ := FirstVarint(f, 22)
	h, _ := FirstVarint(f, 23)
	sz, _ := FirstVarint(f, 25)
	u := makeImageURL(FirstString(f, 16))
	if u == "" {
		u = makeImageURL(FirstString(f, 15))
	}
	if u == "" && len(md5Hex) == 32 {
		u = fmt.Sprintf("http://gchat.qpic.cn/gchatpic_new/0/0-0-%s/0", strings.ToUpper(md5Hex))
	}
	return model.Element{
		Type:   model.ElemImage,
		Name:   FirstString(f, 2),
		FileID: md5Hex,
		URL:    u,
		Width:  int64(w),
		Height: int64(h),
		Size:   int64(sz),
	}
}

func decodeCommonElem(cef []Field, isGroup bool) (model.Element, bool) {
	svcType, _ := FirstVarint(cef, 1)
	pbElem, ok := FirstBytes(cef, 2)
	if !ok {
		return model.Element{}, false
	}
	bizType, _ := FirstVarint(cef, 3)

	switch svcType {
	case 33: // QSmallFace
		if pf, err := ParseFields(pbElem); err == nil {
			fid, _ := FirstVarint(pf, 1)
			return model.Element{Type: model.ElemFace, FaceID: int64(fid), Text: FirstString(pf, 2)}, true
		}
	case 37: // QFace
		if pf, err := ParseFields(pbElem); err == nil {
			qsid, _ := FirstVarint(pf, 3)
			return model.Element{Type: model.ElemFace, FaceID: int64(qsid), Text: FirstString(pf, 7)}, true
		}
	case 45: // Markdown
		if pf, err := ParseFields(pbElem); err == nil {
			if content := FirstString(pf, 1); content != "" {
				return model.Element{Type: model.ElemMarkdown, Text: content}, true
			}
		}
	case 48: // NTQQ MsgInfo (image / ptt / video)
		return decodeMsgInfo(pbElem, bizType, isGroup)
	}
	return model.Element{}, false
}

func decodeMsgInfo(pbElem []byte, bizType uint64, isGroup bool) (model.Element, bool) {
	mf, err := ParseFields(pbElem)
	if err != nil {
		return model.Element{}, false
	}
	bodyRaw, ok := FirstBytes(mf, 1)
	if !ok {
		return model.Element{}, false
	}
	bf, err := ParseFields(bodyRaw)
	if err != nil {
		return model.Element{}, false
	}
	var fileUUID, fileName, urlPath, domain, origParam string
	var width, height, size, dur, fileKind uint64
	if idxRaw, ok := FirstBytes(bf, 1); ok {
		if idf, err := ParseFields(idxRaw); err == nil {
			fileUUID = FirstString(idf, 2)
			if infoRaw, ok := FirstBytes(idf, 1); ok {
				if inf, err := ParseFields(infoRaw); err == nil {
					size, _ = FirstVarint(inf, 1)
					fileName = FirstString(inf, 4)
					width, _ = FirstVarint(inf, 6)
					height, _ = FirstVarint(inf, 7)
					dur, _ = FirstVarint(inf, 8)
					if ftRaw, ok := FirstBytes(inf, 5); ok {
						if ftf, err := ParseFields(ftRaw); err == nil {
							fileKind, _ = FirstVarint(ftf, 1)
						}
					}
				}
			}
		}
	}
	if picRaw, ok := FirstBytes(bf, 2); ok {
		if pf, err := ParseFields(picRaw); err == nil {
			urlPath = FirstString(pf, 1)
			domain = FirstString(pf, 3)
			if extRaw, ok := FirstBytes(pf, 2); ok {
				if ef, err := ParseFields(extRaw); err == nil {
					origParam = FirstString(ef, 1)
				}
			}
		}
	}

	mediaURL := ""
	if urlPath != "" {
		if domain == "" {
			domain = "multimedia.nt.qq.com.cn"
		}
		mediaURL = "https://" + domain + urlPath + origParam
	} else if fileUUID != "" {
		appid := 1406
		if isGroup {
			appid = 1407
		}
		mediaURL = fmt.Sprintf("https://multimedia.nt.qq.com.cn/download?appid=%d&fileid=%s", appid, url.QueryEscape(fileUUID))
	}

	elemType := model.ElemImage
	switch {
	case fileKind == 3 || bizType == 12 || bizType == 22:
		elemType = model.ElemRecord
	case fileKind == 2 || bizType == 11 || bizType == 21:
		elemType = model.ElemVideo
	}
	return model.Element{
		Type:     elemType,
		FileID:   fileUUID,
		Name:     fileName,
		URL:      mediaURL,
		Width:    int64(width),
		Height:   int64(height),
		Size:     int64(size),
		Duration: int64(dur),
	}, true
}

func makeImageURL(orig string) string {
	if orig == "" {
		return ""
	}
	if strings.HasPrefix(orig, "http://") || strings.HasPrefix(orig, "https://") {
		return orig
	}
	if !strings.HasPrefix(orig, "/") {
		return ""
	}
	if strings.Contains(orig, "rkey") || strings.Contains(orig, "fileid") {
		return "https://multimedia.nt.qq.com.cn" + orig
	}
	return "http://gchat.qpic.cn" + orig
}

func decompressData(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	if data[0] == 0x01 && len(data) > 1 {
		r, err := zlib.NewReader(bytes.NewReader(data[1:]))
		if err != nil {
			return ""
		}
		defer r.Close()
		out, err := io.ReadAll(io.LimitReader(r, 4<<20))
		if err != nil {
			return ""
		}
		return string(out)
	}
	if data[0] == 0x00 && len(data) > 1 {
		return string(data[1:])
	}
	return string(data)
}

func unwrapGroupNotifyPayload(content []byte) []byte {
	if len(content) <= 7 {
		return nil
	}
	lenBE := int(content[5])<<8 | int(content[6])
	if 7+lenBE <= len(content) {
		return content[7 : 7+lenBE]
	}
	lenLE := int(content[5]) | int(content[6])<<8
	if 7+lenLE <= len(content) {
		return content[7 : 7+lenLE]
	}
	return content[7:]
}

func decodeEvent0x2DC(h parsedHead, content []byte, selfUIN int64, res UIDResolver) []model.Event {
	switch h.subType {
	case 12: // GroupMute
		gf, err := ParseFields(content)
		if err != nil {
			return nil
		}
		groupUIN, _ := FirstVarint(gf, 1)
		opUID := FirstString(gf, 4)
		dataRaw, ok := FirstBytes(gf, 5)
		if !ok {
			return nil
		}
		df, err := ParseFields(dataRaw)
		if err != nil {
			return nil
		}
		ts, _ := FirstVarint(df, 1)
		if ts == 0 {
			ts = uint64(h.timestamp)
		}
		stateRaw, ok := FirstBytes(df, 3)
		if !ok {
			return nil
		}
		sf, err := ParseFields(stateRaw)
		if err != nil {
			return nil
		}
		targetUID := FirstString(sf, 1)
		dur, _ := FirstVarint(sf, 2)
		if dur == 0xffffffff {
			dur = 0x7fffffff
		}
		return []model.Event{{
			Kind:       model.KindGroupMute,
			Time:       time.Unix(int64(ts), 0),
			SelfUIN:    selfUIN,
			GroupID:    int64(groupUIN),
			OperatorID: resolveUIN(res, opUID, int64(groupUIN)),
			UserID:     resolveUIN(res, targetUID, int64(groupUIN)),
			Duration:   int64(dur),
		}}
	case 17: // GroupRecall
		payload := unwrapGroupNotifyPayload(content)
		nf, err := ParseFields(payload)
		if err != nil {
			return nil
		}
		groupUIN, _ := FirstVarint(nf, 4)
		topOpUID := FirstString(nf, 21)
		recRaw, ok := FirstBytes(nf, 11)
		if !ok {
			return nil
		}
		rf, err := ParseFields(recRaw)
		if err != nil {
			return nil
		}
		opUID := FirstString(rf, 1)
		if opUID == "" {
			opUID = topOpUID
		}
		msgs := AllBytes(rf, 3)
		if len(msgs) == 0 {
			return nil
		}
		mf, err := ParseFields(msgs[0])
		if err != nil {
			return nil
		}
		seq, _ := FirstVarint(mf, 1)
		ts, _ := FirstVarint(mf, 2)
		if ts == 0 {
			ts = uint64(h.timestamp)
		}
		authorUID := FirstString(mf, 6)
		return []model.Event{{
			Kind:       model.KindGroupRecall,
			Time:       time.Unix(int64(ts), 0),
			SelfUIN:    selfUIN,
			GroupID:    int64(groupUIN),
			OperatorID: resolveUIN(res, opUID, int64(groupUIN)),
			UserID:     resolveUIN(res, authorUID, int64(groupUIN)),
			Seq:        int64(seq),
		}}
	case 20: // GroupGreyTip (Poke)
		payload := unwrapGroupNotifyPayload(content)
		nf, err := ParseFields(payload)
		if err != nil {
			return nil
		}
		groupUIN, _ := FirstVarint(nf, 4)
		gtRaw, ok := FirstBytes(nf, 26)
		if !ok {
			return nil
		}
		gtf, err := ParseFields(gtRaw)
		if err != nil {
			return nil
		}
		busiType, _ := FirstVarint(gtf, 1)
		if busiType != 12 {
			return nil
		}
		params := parseTemplParams(gtf)
		return []model.Event{{
			Kind:      model.KindPoke,
			Time:      time.Unix(h.timestamp, 0),
			SelfUIN:   selfUIN,
			GroupID:   int64(groupUIN),
			UserID:    resolveUINOrNum(res, params["uin_str1"], int64(groupUIN)),
			TargetID:  resolveUINOrNum(res, params["uin_str2"], int64(groupUIN)),
			Action:    firstNonEmptyStr(params["action_str"], params["alt_str1"]),
			Suffix:    params["suffix_str"],
			ActionImg: params["action_img_url"],
		}}
	}
	return nil
}

func decodeEvent0x210(h parsedHead, content []byte, selfUIN int64, res UIDResolver) []model.Event {
	switch h.subType {
	case 138, 139: // FriendRecall
		ff, err := ParseFields(content)
		if err != nil {
			return nil
		}
		infoRaw, ok := FirstBytes(ff, 1)
		if !ok {
			return nil
		}
		inf, err := ParseFields(infoRaw)
		if err != nil {
			return nil
		}
		fromUID := FirstString(inf, 1)
		toUID := FirstString(inf, 2)
		seq, _ := FirstVarint(inf, 3)
		ts, _ := FirstVarint(inf, 5)
		if ts == 0 {
			ts = uint64(h.timestamp)
		}
		uid := fromUID
		if h.subType == 139 {
			uid = toUID
		}
		return []model.Event{{
			Kind:    model.KindFriendRecall,
			Time:    time.Unix(int64(ts), 0),
			SelfUIN: selfUIN,
			PeerID:  resolveUIN(res, uid, 0),
			UserID:  resolveUIN(res, fromUID, 0),
			Seq:     int64(seq),
		}}
	case 290: // FriendPoke
		gtf, err := ParseFields(content)
		if err != nil {
			return nil
		}
		params := parseTemplParams(gtf)
		return []model.Event{{
			Kind:      model.KindPoke,
			Time:      time.Unix(h.timestamp, 0),
			SelfUIN:   selfUIN,
			UserID:    resolveUINOrNum(res, params["uin_str1"], 0),
			TargetID:  resolveUINOrNum(res, params["uin_str2"], 0),
			Action:    firstNonEmptyStr(params["action_str"], params["alt_str1"]),
			Suffix:    params["suffix_str"],
			ActionImg: params["action_img_url"],
		}}
	case 35: // FriendRequest
		ff, err := ParseFields(content)
		if err != nil {
			return nil
		}
		infoRaw, ok := FirstBytes(ff, 1)
		if !ok {
			return nil
		}
		inf, err := ParseFields(infoRaw)
		if err != nil {
			return nil
		}
		srcUID := FirstString(inf, 2)
		return []model.Event{{
			Kind:    model.KindFriendRequest,
			Time:    time.Unix(h.timestamp, 0),
			SelfUIN: selfUIN,
			UserID:  resolveUIN(res, srcUID, 0),
			Text:    FirstString(inf, 10),
			Flag:    srcUID,
		}}
	case 179, 226: // NewFriend
		ff, err := ParseFields(content)
		if err != nil {
			return nil
		}
		infoRaw, ok := FirstBytes(ff, 2)
		if !ok {
			return nil
		}
		inf, err := ParseFields(infoRaw)
		if err != nil {
			return nil
		}
		uid := FirstString(inf, 1)
		return []model.Event{{
			Kind:    model.KindFriendAdd,
			Time:    time.Unix(h.timestamp, 0),
			SelfUIN: selfUIN,
			UserID:  resolveUIN(res, uid, 0),
			Nick:    FirstString(inf, 5),
		}}
	}
	return nil
}

func decodeGroupMemberChange(h parsedHead, content []byte, selfUIN int64, increase bool, res UIDResolver) []model.Event {
	cf, err := ParseFields(content)
	if err != nil {
		return nil
	}
	groupUIN, _ := FirstVarint(cf, 1)
	memberUID := FirstString(cf, 3)
	var opUID string
	if opBytes, ok := FirstBytes(cf, 5); ok && len(opBytes) > 0 {
		if opBytes[0] == 0x0a {
			if of, err := ParseFields(opBytes); err == nil {
				if f1, ok := FirstBytes(of, 1); ok {
					if f1f, err := ParseFields(f1); err == nil {
						opUID = FirstString(f1f, 1)
					}
				}
			}
		} else {
			opUID = string(opBytes)
		}
	}
	kind := model.KindMemberLeave
	sub := "leave"
	if increase {
		kind = model.KindMemberJoin
		sub = "approve"
	} else if opUID != "" && opUID != memberUID {
		sub = "kick"
	}
	return []model.Event{{
		Kind:       kind,
		SubType:    sub,
		Time:       time.Unix(h.timestamp, 0),
		SelfUIN:    selfUIN,
		GroupID:    int64(groupUIN),
		UserID:     resolveUIN(res, memberUID, int64(groupUIN)),
		OperatorID: resolveUIN(res, opUID, int64(groupUIN)),
	}}
}

func decodeGroupAdminChange(h parsedHead, content []byte, selfUIN int64, res UIDResolver) []model.Event {
	af, err := ParseFields(content)
	if err != nil {
		return nil
	}
	groupUIN, _ := FirstVarint(af, 1)
	bodyRaw, ok := FirstBytes(af, 4)
	if !ok {
		return nil
	}
	bf, err := ParseFields(bodyRaw)
	if err != nil {
		return nil
	}
	var adminUID string
	var set bool
	if enRaw, ok := FirstBytes(bf, 2); ok {
		if ef, err := ParseFields(enRaw); err == nil {
			adminUID = FirstString(ef, 1)
			set = true
		}
	} else if disRaw, ok := FirstBytes(bf, 1); ok {
		if df, err := ParseFields(disRaw); err == nil {
			adminUID = FirstString(df, 1)
			set = false
		}
	}
	if adminUID == "" {
		return nil
	}
	return []model.Event{{
		Kind:    model.KindGroupAdmin,
		Time:    time.Unix(h.timestamp, 0),
		SelfUIN: selfUIN,
		GroupID: int64(groupUIN),
		UserID:  resolveUIN(res, adminUID, int64(groupUIN)),
		Set:     set,
	}}
}

func decodeGroupRequestPush(h parsedHead, content []byte, selfUIN int64, res UIDResolver) []model.Event {
	rf, err := ParseFields(content)
	if err != nil {
		return nil
	}
	groupUIN, _ := FirstVarint(rf, 1)
	targetUID := FirstString(rf, 3)
	comment := FirstString(rf, 7)
	kind := model.KindGroupAddRequest
	if h.msgType == PkgGroupInviteNotice || h.msgType == PkgGroupRequestInvitation {
		kind = model.KindGroupInvite
	}
	return []model.Event{{
		Kind:    kind,
		Time:    time.Unix(h.timestamp, 0),
		SelfUIN: selfUIN,
		GroupID: int64(groupUIN),
		UserID:  resolveUIN(res, targetUID, int64(groupUIN)),
		Seq:     h.sequence,
		Text:    comment,
		Flag:    fmt.Sprintf("%d:%d:%d", groupUIN, h.sequence, h.msgType),
	}}
}

func parseTemplParams(gtf []Field) map[string]string {
	out := make(map[string]string)
	for _, raw := range AllBytes(gtf, 7) {
		if pf, err := ParseFields(raw); err == nil {
			k := FirstString(pf, 1)
			if k != "" {
				out[k] = FirstString(pf, 2)
			}
		}
	}
	return out
}

func resolveUIN(res UIDResolver, uid string, groupID int64) int64 {
	if uid == "" || res == nil {
		return 0
	}
	return res.ResolveUIN(uid, groupID)
}

func resolveUINOrNum(res UIDResolver, s string, groupID int64) int64 {
	if s == "" {
		return 0
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
		return n
	}
	return resolveUIN(res, s, groupID)
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func plainTextOf(elems []model.Element) string {
	var sb strings.Builder
	for _, el := range elems {
		switch el.Type {
		case model.ElemText:
			sb.WriteString(el.Text)
		case model.ElemAt:
			sb.WriteString(el.Summary)
		}
	}
	return sb.String()
}
