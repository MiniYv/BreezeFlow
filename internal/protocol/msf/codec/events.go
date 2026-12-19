package codec

import (
	"encoding/binary"
	"fmt"
	"regexp"
	"strings"
	"time"

	"obrt/internal/model"
	"obrt/internal/protocol/msf/pb"
)

// UidResolver decouples inbound push decoding from internal/msf/state.
type UidResolver interface {
	GetUIN(uid string) (int64, bool)
	GetUID(uin int64) (string, bool)
}

// UIDBinding captures a UIN<->UID association observed inside a push payload.
type UIDBinding struct {
	UIN int64
	UID string
}

// DecodedRecallInfo identifies a recalled message for state store cleanup.
type DecodedRecallInfo struct {
	ChatType int // 1 = private, 2 = group
	PeerID   int64
	MsgSeq   int64
	MsgUID   string
}

// TargetMsgRef identifies a referenced message for reaction/essence events.
type TargetMsgRef struct {
	ChatType int // 1 = private, 2 = group
	PeerID   int64
	MsgSeq   int64
}

// DecodedRequestInfo captures request metadata for RequestStore persistence.
type DecodedRequestInfo struct {
	Kind       string // "friend" | "group"
	SubType    string // "", "add", "invite"
	Flag       string
	GroupID    int64
	UserID     int64
	UserUID    string
	InvitorID  int64
	InvitorUID string
	Comment    string
	ReqSeq     uint64
	EventType  uint32
	Time       int64
}

// DecodedPushResult is the pure output of DecodeInboundPush.
type DecodedPushResult struct {
	Event       model.Event
	DedupKey    string
	IsSelf      bool
	UIDBindings []UIDBinding
	Message     *ParsedCommonMessage
	Request     *DecodedRequestInfo
	Recall      *DecodedRecallInfo
	TargetMsg   *TargetMsgRef
}

var grayTipQQAttrRe = regexp.MustCompile(`(?i)<qq\s+[^>]*uin="([^"]+)"`)

func resolvePushUIN(explicitUIN int64, uid string, resolver UidResolver) int64 {
	if explicitUIN > 0 {
		return explicitUIN
	}
	if uid == "" {
		return 0
	}
	if resolver != nil {
		if uin, ok := resolver.GetUIN(uid); ok && uin > 0 {
			return uin
		}
	}
	if uin, ok := parsePositiveInt64(uid); ok {
		return uin
	}
	return 0
}

// unwrapGroupSysContent strips the optional 7-byte fixed header on type-732
// group system notifications: groupCode(u32be) + type(u8) + pbLen(u16be).
func unwrapGroupSysContent(raw []byte, expectedType uint32) (groupCodeHint int64, payload []byte) {
	if len(raw) >= 7 && uint32(raw[4]) == expectedType {
		pbLen := int(binary.BigEndian.Uint16(raw[5:7]))
		if pbLen == len(raw)-7 {
			return int64(binary.BigEndian.Uint32(raw[0:4])), raw[7:]
		}
	}
	return 0, raw
}

func pushTimestamp(sec int64) (int64, time.Time) {
	if sec > 0 {
		return sec, time.Unix(sec, 0)
	}
	now := time.Now()
	return now.Unix(), now
}

func decodeC2CSysEvent(parsed *ParsedCommonMessage, selfUIN int64, resolver UidResolver) (*DecodedPushResult, error) {
	raw, ok := parsed.Body.Bytes(2)
	if !ok || len(raw) == 0 {
		return nil, nil
	}
	subCmd := parsed.C2CCmd
	if subCmd == 0 {
		subCmd = parsed.SubType
	}
	nowSec, nowTS := pushTimestamp(parsed.MsgTime)

	switch subCmd {
	case 138:
		// 528/138 -> friend_recall
		sub, err := pb.Decode(raw)
		if err != nil {
			return nil, err
		}
		infos, err := sub.Messages(1)
		if err != nil || len(infos) == 0 {
			return nil, err
		}
		info := infos[0]
		fromUIN64, _ := info.Uint64(1)
		toUIN64, _ := info.Uint64(2)
		msgSeq64, _ := info.Uint64(3)
		msgUID64, _ := info.Uint64(4)
		recallTime32, _ := info.Uint32(5)

		fromUIN := safeUINFromUint64(fromUIN64)
		toUIN := safeUINFromUint64(toUIN64)
		msgSeq := safeUINFromUint64(msgSeq64)
		msgUID := ""
		if msgUID64 > 0 {
			msgUID = fmt.Sprintf("%d", msgUID64)
		}
		recallSec := nowSec
		recallTS := nowTS
		if recallTime32 > 0 {
			recallSec = int64(recallTime32)
			recallTS = time.Unix(recallSec, 0)
		}
		bySelf := selfUIN > 0 && fromUIN == selfUIN
		peerID := fromUIN
		if bySelf && toUIN > 0 {
			peerID = toUIN
		}
		userID := fromUIN
		if userID <= 0 {
			userID = toUIN
		}
		if userID <= 0 || msgSeq <= 0 {
			return nil, nil
		}
		if peerID <= 0 {
			peerID = userID
		}
		idToken := msgUID
		if idToken == "" {
			idToken = fmt.Sprintf("%d", msgSeq)
		}
		return &DecodedPushResult{
			DedupKey: fmt.Sprintf("recall:1:%d:%s", peerID, idToken),
			Recall:   &DecodedRecallInfo{ChatType: 1, PeerID: peerID, MsgSeq: msgSeq, MsgUID: msgUID},
			Event: model.Event{
				Kind:    model.KindFriendRecall,
				Time:    recallTS,
				SelfUIN: selfUIN,
				PeerID:  peerID,
				UserID:  userID,
				Seq:     msgSeq,
				BySelf:  bySelf,
			},
		}, nil

	case 35, 68:
		// 528/35 | 528/68 -> friend_request
		sub, err := pb.Decode(raw)
		if err != nil {
			return nil, err
		}
		body, err := sub.Message(1)
		if err != nil {
			return nil, err
		}
		if body == nil {
			body = sub
		}
		userUID, _ := body.String(2)
		if userUID == "" {
			userUID = parsed.FromUID
		}
		explicitUIN64, _ := body.Uint64(3)
		explicitUIN := safeUINFromUint64(explicitUIN64)
		if explicitUIN <= 0 {
			explicitUIN = parsed.FromUIN
		}
		userUIN := resolvePushUIN(explicitUIN, userUID, resolver)
		comment, _ := body.String(10)
		via, _ := body.String(11)
		seq64, _ := body.Uint64(12)
		if seq64 == 0 {
			if parsed.MsgSeq > 0 {
				seq64 = uint64(parsed.MsgSeq)
			} else {
				seq64 = uint64(nowSec)
			}
		}
		if userUIN <= 0 && userUID == "" {
			return nil, nil
		}
		var bindings []UIDBinding
		if userUIN > 0 && userUID != "" {
			bindings = append(bindings, UIDBinding{UIN: userUIN, UID: userUID})
		}
		flag := EncodeFriendRequestFlag(userUIN, userUID, seq64)
		return &DecodedPushResult{
			DedupKey:    fmt.Sprintf("freq:%s:%d", flag, userUIN),
			UIDBindings: bindings,
			Request: &DecodedRequestInfo{
				Kind:    "friend",
				Flag:    flag,
				UserID:  userUIN,
				UserUID: userUID,
				Comment: comment,
				ReqSeq:  seq64,
				Time:    nowSec,
			},
			Event: model.Event{
				Kind:    model.KindFriendRequest,
				Time:    nowTS,
				SelfUIN: selfUIN,
				PeerID:  userUIN,
				UserID:  userUIN,
				Seq:     safeUINFromUint64(seq64),
				Text:    comment,
				Tag:     via,
				Flag:    flag,
			},
		}, nil
	}

	return nil, nil
}

func decodeGroupSysEvent(parsed *ParsedCommonMessage, selfUIN int64, resolver UidResolver) (*DecodedPushResult, error) {
	raw, ok := parsed.Body.Bytes(2)
	if !ok || len(raw) == 0 {
		return nil, nil
	}
	subType := parsed.SubType
	if subType == 0 {
		subType = parsed.C2CCmd
	}
	nowSec, nowTS := pushTimestamp(parsed.MsgTime)
	groupCodeHint, payload := unwrapGroupSysContent(raw, subType)
	notify, err := pb.Decode(payload)
	if err != nil {
		return nil, err
	}

	resolveGroupID := func(fields ...uint32) int64 {
		for _, f := range fields {
			if v, ok := notify.Uint64(f); ok {
				if g := safeUINFromUint64(v); g > 0 {
					return g
				}
			}
		}
		if parsed.GroupID > 0 {
			return parsed.GroupID
		}
		return groupCodeHint
	}

	switch subType {
	case 17:
		// 732/17 -> group_recall
		groupID := resolveGroupID(4)
		recall, err := notify.Message(11)
		if err != nil || recall == nil || groupID <= 0 {
			return nil, err
		}
		entries, err := recall.Messages(3)
		if err != nil || len(entries) == 0 {
			return nil, err
		}
		first := entries[0]
		opUID, _ := recall.String(1)
		authorUID, _ := first.String(6)
		if authorUID == "" {
			authorUID = opUID
		}
		msgSeq64, _ := first.Uint64(1)
		msgSeq := safeUINFromUint64(msgSeq64)
		if msgSeq <= 0 {
			return nil, nil
		}
		recallTime32, _ := first.Uint32(2)
		recallTS := nowTS
		if recallTime32 > 0 {
			recallTS = time.Unix(int64(recallTime32), 0)
		}
		opUIN := resolvePushUIN(0, opUID, resolver)
		authorUIN := resolvePushUIN(0, authorUID, resolver)
		userID := authorUIN
		if userID <= 0 {
			userID = opUIN
		}
		operatorID := opUIN
		if operatorID <= 0 {
			operatorID = authorUIN
		}
		return &DecodedPushResult{
			DedupKey: fmt.Sprintf("recall:2:%d:%d", groupID, msgSeq),
			Recall:   &DecodedRecallInfo{ChatType: 2, PeerID: groupID, MsgSeq: msgSeq},
			Event: model.Event{
				Kind:       model.KindGroupRecall,
				Time:       recallTS,
				SelfUIN:    selfUIN,
				GroupID:    groupID,
				PeerID:     groupID,
				UserID:     userID,
				OperatorID: operatorID,
				Seq:        msgSeq,
			},
		}, nil

	case 12:
		// 732/12 -> group_ban (member mute & whole-group mute)
		groupID := resolveGroupID(1, 4)
		opUID, _ := notify.String(4)
		data, err := notify.Message(5)
		if err != nil || data == nil || groupID <= 0 {
			return nil, err
		}
		state, err := data.Message(3)
		if err != nil || state == nil {
			return nil, err
		}
		curTime32, _ := data.Uint32(1)
		curTime := nowSec
		if curTime32 > 0 {
			curTime = int64(curTime32)
		}
		targetUID, _ := state.String(1)
		rawDur32, _ := state.Uint32(2)
		rawDur := int64(rawDur32)
		isWhole := targetUID == "" || targetUID == "0" || targetUID == "all"
		var targetUIN int64
		if !isWhole {
			targetUIN = resolvePushUIN(0, targetUID, resolver)
		}
		opUIN := resolvePushUIN(0, opUID, resolver)
		duration := rawDur
		if isWhole {
			if rawDur > 0 {
				duration = -1
			} else {
				duration = 0
			}
		}
		evSub := "lift_ban"
		if rawDur > 0 {
			evSub = "ban"
		}
		return &DecodedPushResult{
			DedupKey: fmt.Sprintf("ban:%d:%d:%d:%d", groupID, targetUIN, curTime, rawDur),
			Event: model.Event{
				Kind:       model.KindGroupMute,
				Time:       nowTS,
				SelfUIN:    selfUIN,
				GroupID:    groupID,
				PeerID:     groupID,
				OperatorID: opUIN,
				UserID:     targetUIN,
				Duration:   duration,
				SubType:    evSub,
			},
		}, nil

	case 16:
		// 732/16 -> group_msg_emoji_like (notify.f44.f1.f1)
		groupID := resolveGroupID(4)
		f44, err := notify.Message(44)
		if err != nil || f44 == nil || groupID <= 0 {
			return nil, err
		}
		f44f1, err := f44.Message(1)
		if err != nil || f44f1 == nil {
			return nil, err
		}
		reaction, err := f44f1.Message(1)
		if err != nil || reaction == nil {
			return nil, err
		}
		msgInfo, err := reaction.Message(2)
		if err != nil || msgInfo == nil {
			return nil, err
		}
		msgSeq64, _ := msgInfo.Uint64(1)
		msgSeq := safeUINFromUint64(msgSeq64)
		data, err := reaction.Message(3)
		if err != nil || data == nil {
			return nil, err
		}
		emojiID, _ := data.String(1)
		if msgSeq <= 0 || emojiID == "" {
			return nil, nil
		}
		eventSeq, _ := reaction.Uint64(1)
		count32, _ := data.Uint32(3)
		opUID, _ := data.String(4)
		opType, _ := data.Uint32(5) // 1=add, 2=remove
		isAdd := count32 > 0
		if opType == 2 {
			isAdd = false
		} else if opType == 1 {
			isAdd = true
		}
		opUIN := resolvePushUIN(0, opUID, resolver)
		dedupSuffix := fmt.Sprintf("%s:%d:%d:%d", emojiID, opUIN, boolToInt(isAdd), count32)
		if eventSeq > 0 {
			dedupSuffix = fmt.Sprintf("%d", eventSeq)
		}
		evSub := "remove"
		if isAdd {
			evSub = "add"
		}
		return &DecodedPushResult{
			DedupKey:  fmt.Sprintf("emoji_like:%d:%d:%s", groupID, msgSeq, dedupSuffix),
			TargetMsg: &TargetMsgRef{ChatType: 2, PeerID: groupID, MsgSeq: msgSeq},
			Event: model.Event{
				Kind:       model.KindReaction,
				Time:       nowTS,
				SelfUIN:    selfUIN,
				GroupID:    groupID,
				PeerID:     groupID,
				UserID:     opUIN,
				OperatorID: opUIN,
				Seq:        msgSeq,
				EmojiID:    emojiID,
				Count:      int64(count32),
				Add:        isAdd,
				SubType:    evSub,
			},
		}, nil

	case 21:
		// 732/21 -> essence (notify.f33)
		ess, err := notify.Message(33)
		if err != nil || ess == nil {
			return nil, err
		}
		gid64, _ := ess.Uint64(1)
		groupID := safeUINFromUint64(gid64)
		if groupID <= 0 {
			groupID = resolveGroupID(4)
		}
		msgSeq64, _ := ess.Uint64(2)
		msgSeq := safeUINFromUint64(msgSeq64)
		setFlag, _ := ess.Uint32(4)
		if groupID <= 0 || msgSeq <= 0 || (setFlag != 1 && setFlag != 2) {
			return nil, nil
		}
		senderUIN64, _ := ess.Uint64(5)
		opUIN64, _ := ess.Uint64(6)
		opTime32, _ := ess.Uint32(7)
		senderUIN := safeUINFromUint64(senderUIN64)
		opUIN := safeUINFromUint64(opUIN64)
		opSec := nowSec
		opTS := nowTS
		if opTime32 > 0 {
			opSec = int64(opTime32)
			opTS = time.Unix(opSec, 0)
		}
		isAdd := setFlag == 1
		mode := "del"
		evSub := "delete"
		if isAdd {
			mode = "add"
			evSub = "add"
		}
		return &DecodedPushResult{
			DedupKey:  fmt.Sprintf("essence:%d:%d:%s:%d:%d", groupID, msgSeq, mode, opSec, opUIN),
			TargetMsg: &TargetMsgRef{ChatType: 2, PeerID: groupID, MsgSeq: msgSeq},
			Event: model.Event{
				Kind:       model.KindEssence,
				Time:       opTS,
				SelfUIN:    selfUIN,
				GroupID:    groupID,
				PeerID:     groupID,
				UserID:     senderUIN,
				OperatorID: opUIN,
				Seq:        msgSeq,
				Set:        isAdd,
				SubType:    evSub,
			},
		}, nil

	case 20:
		// 732/20 -> GeneralGrayTipInfo (notify.f26; busiId=1061 -> poke / poke_recall)
		groupID := resolveGroupID(4)
		gray, err := notify.Message(26)
		if err != nil || gray == nil || groupID <= 0 {
			return nil, err
		}
		busiID, _ := gray.Uint32(2)
		if busiID != 1061 {
			return nil, nil
		}
		params := make(map[string]string)
		if templParams, perr := gray.Messages(7); perr == nil {
			for _, p := range templParams {
				k, _ := p.String(1)
				if k != "" {
					v, _ := p.String(2)
					params[k] = v
				}
			}
		}
		xmlStr, _ := gray.String(8)
		tipSeq, _ := gray.Uint64(10)

		rawActor := params["uin_str1"]
		rawTarget := params["uin_str2"]
		if rawActor == "" && xmlStr != "" {
			matches := grayTipQQAttrRe.FindAllStringSubmatch(xmlStr, 2)
			if len(matches) >= 1 && len(matches[0]) >= 2 {
				rawActor = matches[0][1]
			}
			if rawTarget == "" && len(matches) >= 2 && len(matches[1]) >= 2 {
				rawTarget = matches[1][1]
			}
		}
		var actorUIN int64
		if rawActor != "" {
			explicit, _ := parsePositiveInt64(rawActor)
			actorUIN = resolvePushUIN(explicit, rawActor, resolver)
		}
		targetUIN := selfUIN
		if rawTarget != "" {
			explicit, _ := parsePositiveInt64(rawTarget)
			targetUIN = resolvePushUIN(explicit, rawTarget, resolver)
		}
		if actorUIN <= 0 && targetUIN <= 0 {
			return nil, nil
		}
		actionStr := params["action_str"]
		suffixStr := params["suffix_str"]
		isRecall := strings.Contains(xmlStr, "撤回") || strings.Contains(actionStr, "撤回")
		evSub := "poke"
		if isRecall {
			evSub = "poke_recall"
		}
		seqPart := fmt.Sprintf("%d:%d:%d", nowSec, actorUIN, targetUIN)
		if tipSeq > 0 {
			seqPart = fmt.Sprintf("%d", tipSeq)
		}
		return &DecodedPushResult{
			DedupKey: fmt.Sprintf("poke:%d:%s:%d", groupID, seqPart, boolToInt(isRecall)),
			Event: model.Event{
				Kind:     model.KindPoke,
				Time:     nowTS,
				SelfUIN:  selfUIN,
				GroupID:  groupID,
				PeerID:   groupID,
				UserID:   actorUIN,
				TargetID: targetUIN,
				Action:   actionStr,
				Suffix:   suffixStr,
				Text:     xmlStr,
				SubType:  evSub,
			},
		}, nil
	}

	return nil, nil
}

func decodeGroupMemberChange(parsed *ParsedCommonMessage, selfUIN int64, resolver UidResolver) (*DecodedPushResult, error) {
	raw, ok := parsed.Body.Bytes(2)
	if !ok || len(raw) == 0 {
		return nil, nil
	}
	info, err := pb.Decode(raw)
	if err != nil {
		return nil, err
	}
	gid64, _ := info.Uint64(1)
	groupID := safeUINFromUint64(gid64)
	if groupID <= 0 {
		groupID = parsed.GroupID
	}
	memberUID, _ := info.String(3)
	actionType, _ := info.Uint32(4)
	opBytes, _ := info.Bytes(5)
	var opUID string
	if opNested := tryDecodePb(opBytes); opNested != nil {
		if b, has := opNested.Bytes(1); has {
			opUID = string(b)
		}
	}
	if opUID == "" && len(opBytes) > 0 {
		opUID = string(opBytes)
	}
	userUIN := resolvePushUIN(0, memberUID, resolver)
	opUIN := resolvePushUIN(0, opUID, resolver)
	nowSec, nowTS := pushTimestamp(parsed.MsgTime)
	if groupID <= 0 || userUIN <= 0 {
		return nil, nil
	}
	operatorID := opUIN
	if operatorID <= 0 {
		operatorID = userUIN
	}
	seqPart := parsed.MsgSeq
	if seqPart <= 0 {
		seqPart = nowSec
	}

	if parsed.MsgType == 33 {
		subType := "approve"
		var invitorID int64
		if actionType == 131 || (opUIN > 0 && opUIN != userUIN) {
			subType = "invite"
			invitorID = opUIN
		}
		return &DecodedPushResult{
			DedupKey: fmt.Sprintf("inc:%d:%d:%d", groupID, userUIN, seqPart),
			Event: model.Event{
				Kind:       model.KindMemberJoin,
				Time:       nowTS,
				SelfUIN:    selfUIN,
				GroupID:    groupID,
				PeerID:     groupID,
				UserID:     userUIN,
				OperatorID: operatorID,
				InvitorID:  invitorID,
				SubType:    subType,
			},
		}, nil
	}

	subType := "kick"
	if actionType == 130 {
		subType = "leave"
	} else if selfUIN > 0 && userUIN == selfUIN {
		subType = "kick_me"
	}
	return &DecodedPushResult{
		DedupKey: fmt.Sprintf("dec:%d:%d:%d", groupID, userUIN, seqPart),
		Event: model.Event{
			Kind:       model.KindMemberLeave,
			Time:       nowTS,
			SelfUIN:    selfUIN,
			GroupID:    groupID,
			PeerID:     groupID,
			UserID:     userUIN,
			OperatorID: operatorID,
			SubType:    subType,
		},
	}, nil
}

func decodeGroupRequestEvent(parsed *ParsedCommonMessage, selfUIN int64, resolver UidResolver) (*DecodedPushResult, error) {
	if parsed.MsgType == 525 && parsed.SubType != 22 {
		return nil, nil
	}
	raw, ok := parsed.Body.Bytes(2)
	if !ok || len(raw) == 0 {
		return nil, nil
	}
	info, err := pb.Decode(raw)
	if err != nil {
		return nil, err
	}
	nowSec, nowTS := pushTimestamp(parsed.MsgTime)
	gid64, _ := info.Uint64(1)
	groupID := safeUINFromUint64(gid64)
	if groupID <= 0 {
		groupID = parsed.GroupID
	}
	if groupID <= 0 {
		return nil, nil
	}

	if parsed.MsgType == 84 {
		userUID, _ := info.String(3)
		invitorUID, _ := info.String(4)
		comment, _ := info.String(5)
		seq64, _ := info.Uint64(6)
		if seq64 == 0 {
			if parsed.MsgSeq > 0 {
				seq64 = uint64(parsed.MsgSeq)
			} else {
				seq64 = uint64(nowSec)
			}
		}
		userUIN := resolvePushUIN(0, userUID, resolver)
		invitorUIN := resolvePushUIN(0, invitorUID, resolver)
		flag := EncodeGroupRequestFlag("add", groupID, seq64, 1, userUIN)
		return &DecodedPushResult{
			DedupKey: "greq:" + flag,
			Request: &DecodedRequestInfo{
				Kind:       "group",
				SubType:    "add",
				Flag:       flag,
				GroupID:    groupID,
				UserID:     userUIN,
				UserUID:    userUID,
				InvitorID:  invitorUIN,
				InvitorUID: invitorUID,
				Comment:    comment,
				ReqSeq:     seq64,
				EventType:  1,
				Time:       nowSec,
			},
			Event: model.Event{
				Kind:      model.KindGroupAddRequest,
				Time:      nowTS,
				SelfUIN:   selfUIN,
				GroupID:   groupID,
				PeerID:    groupID,
				UserID:    userUIN,
				InvitorID: invitorUIN,
				Seq:       safeUINFromUint64(seq64),
				Text:      comment,
				Flag:      flag,
				SubType:   "add",
				EventType: 1,
			},
		}, nil
	}

	// 525/22 & 87 -> group invite request
	seq64, _ := info.Uint64(2)
	if seq64 == 0 {
		if parsed.MsgSeq > 0 {
			seq64 = uint64(parsed.MsgSeq)
		} else {
			seq64 = uint64(nowSec)
		}
	}
	invitorUID, _ := info.String(5)
	if invitorUID == "" {
		invitorUID, _ = info.String(4)
	}
	targetUID, _ := info.String(6)
	comment, _ := info.String(10)
	invitorUIN := resolvePushUIN(0, invitorUID, resolver)
	targetUIN := resolvePushUIN(0, targetUID, resolver)
	actorUIN := invitorUIN
	if actorUIN <= 0 {
		actorUIN = targetUIN
	}
	reqUserID := targetUIN
	if reqUserID <= 0 {
		reqUserID = actorUIN
	}
	var eventType uint32 = 2
	if parsed.MsgType == 525 {
		eventType = 22
	}
	flag := EncodeGroupRequestFlag("invite", groupID, seq64, eventType, actorUIN)
	return &DecodedPushResult{
		DedupKey: "greq:" + flag,
		Request: &DecodedRequestInfo{
			Kind:       "group",
			SubType:    "invite",
			Flag:       flag,
			GroupID:    groupID,
			UserID:     reqUserID,
			UserUID:    targetUID,
			InvitorID:  invitorUIN,
			InvitorUID: invitorUID,
			Comment:    comment,
			ReqSeq:     seq64,
			EventType:  eventType,
			Time:       nowSec,
		},
		Event: model.Event{
			Kind:      model.KindGroupInvite,
			Time:      nowTS,
			SelfUIN:   selfUIN,
			GroupID:   groupID,
			PeerID:    groupID,
			UserID:    actorUIN,
			InvitorID: actorUIN,
			InvitedID: targetUIN,
			Seq:       safeUINFromUint64(seq64),
			Text:      comment,
			Flag:      flag,
			SubType:   "invite",
			EventType: int64(eventType),
		},
	}, nil
}

// DecodeInboundPush purely decodes an OlPushService.MsgPush wire payload into a
// normalized BreezeFlow model.Event without mutating resolver or any external state.
// Returns (nil, nil) for syntactically valid pushes that are unsupported or ignored,
// and (nil, *pb.DecodeError) for malformed protobuf bytes.
func DecodeInboundPush(body []byte, selfUIN int64, resolver UidResolver) (*DecodedPushResult, error) {
	if len(body) == 0 {
		return nil, nil
	}
	outer, err := pb.Decode(body)
	if err != nil {
		return nil, err
	}
	msg, err := outer.Message(1)
	if err != nil || msg == nil {
		return nil, err
	}

	var resolveUIN func(string) (int64, bool)
	if resolver != nil {
		resolveUIN = resolver.GetUIN
	}
	parsed, err := ParseCommonMessage(msg, InboundElemOptions{ResolveUIN: resolveUIN})
	if err != nil {
		return nil, err
	}

	var baseBindings []UIDBinding
	if parsed.FromUIN > 0 && parsed.FromUID != "" {
		baseBindings = append(baseBindings, UIDBinding{UIN: parsed.FromUIN, UID: parsed.FromUID})
	}
	if parsed.ToUIN > 0 && parsed.ToUID != "" {
		baseBindings = append(baseBindings, UIDBinding{UIN: parsed.ToUIN, UID: parsed.ToUID})
	}

	switch parsed.MsgType {
	case 166, 141, 208, 82:
		chatType := 1
		if parsed.MsgType == 82 {
			chatType = 2
		}
		if chatType == 2 && parsed.GroupID <= 0 {
			return nil, nil
		}
		if parsed.FromUIN <= 0 {
			return nil, nil
		}
		isSelf := selfUIN > 0 && parsed.FromUIN == selfUIN
		peerID := parsed.GroupID
		if chatType == 1 {
			if isSelf {
				peerID = parsed.ToUIN
			} else {
				peerID = parsed.FromUIN
			}
		}
		ev := BuildMessageEvent(parsed, selfUIN, chatType)
		idToken := parsed.MsgUID
		if idToken == "" {
			if parsed.MsgSeq > 0 {
				idToken = fmt.Sprintf("%d", parsed.MsgSeq)
			} else {
				idToken = fmt.Sprintf("%d:%d", parsed.MsgTime, parsed.MsgRandom)
			}
		}
		return &DecodedPushResult{
			Event:       ev,
			DedupKey:    fmt.Sprintf("msg:%d:%d:%s", chatType, peerID, idToken),
			IsSelf:      isSelf,
			UIDBindings: baseBindings,
			Message:     parsed,
		}, nil

	case 528:
		res, err := decodeC2CSysEvent(parsed, selfUIN, resolver)
		if err != nil || res == nil {
			return nil, err
		}
		res.UIDBindings = append(res.UIDBindings, baseBindings...)
		return res, nil

	case 732:
		res, err := decodeGroupSysEvent(parsed, selfUIN, resolver)
		if err != nil || res == nil {
			return nil, err
		}
		res.UIDBindings = append(res.UIDBindings, baseBindings...)
		return res, nil

	case 33, 34:
		res, err := decodeGroupMemberChange(parsed, selfUIN, resolver)
		if err != nil || res == nil {
			return nil, err
		}
		res.UIDBindings = append(res.UIDBindings, baseBindings...)
		return res, nil

	case 84, 525, 87:
		res, err := decodeGroupRequestEvent(parsed, selfUIN, resolver)
		if err != nil || res == nil {
			return nil, err
		}
		res.UIDBindings = append(res.UIDBindings, baseBindings...)
		return res, nil

	default:
		return nil, nil
	}
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
