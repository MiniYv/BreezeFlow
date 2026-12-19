package driver

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"obrt/internal/model"
	"obrt/internal/msf/ams"
	"obrt/internal/msf/fsm"
	"obrt/internal/msf/state"
	"obrt/internal/netsec"
	"obrt/internal/protocol/msf/codec"
	"obrt/internal/protocol/msf/highway"
)

const (
	maxPaginationPages = 100
	defaultHistoryCnt  = 20
	maxHistoryCnt      = 100
)

var (
	// ErrMessageNotFound is returned when Delete cannot locate the referenced message in MessageStore.
	ErrMessageNotFound = errors.New("msf/driver: message not found")
	// ErrMemberNotFound is returned when GroupMember cannot locate the target user in the group.
	ErrMemberNotFound = errors.New("msf/driver: group member not found")
	// ErrInvalidFlag is returned when HandleGroupRequest or HandleFriendRequest receives an unparseable flag.
	ErrInvalidFlag = errors.New("msf/driver: invalid request flag")
)

var outboundSeqCounter atomic.Uint32

func nextOutboundMsgSeq() uint32 {
	v := outboundSeqCounter.Add(1)
	if v == 0 {
		v = outboundSeqCounter.Add(1)
	}
	return v
}

func randomPositiveUint32() uint32 {
	var b [4]byte
	if _, err := rand.Read(b[:]); err == nil {
		v := binary.BigEndian.Uint32(b[:]) & 0x7fffffff
		if v > 0 {
			return v
		}
	}
	return 1
}

func (d *Driver) requireReadySSO(ctx context.Context, cmd string, body []byte) (*ams.SSOResponse, error) {
	d.stateMu.RLock()
	st := d.snapshot
	tr := d.activeTransport
	d.stateMu.RUnlock()

	if st.Phase != fsm.PhaseReady || tr == nil || !tr.IsConnected() {
		return nil, fmt.Errorf("%w: phase=%s", model.ErrOffline, st.Phase)
	}
	return tr.SendSSO(ctx, cmd, body, nil)
}

func cacheGetOrLoad[T any](
	ctx context.Context,
	cache *state.SingleFlightCache[any],
	key string,
	loader func(context.Context) (T, error),
	opts ...state.LoadOptions,
) (T, error) {
	var zero T
	raw, err := cache.GetOrLoad(ctx, key, func(loadCtx context.Context) (any, error) {
		return loader(loadCtx)
	}, opts...)
	if err != nil {
		return zero, err
	}
	if raw == nil {
		return zero, nil
	}
	val, ok := raw.(T)
	if !ok {
		return zero, fmt.Errorf("msf/driver: cache type mismatch for key %q", key)
	}
	return val, nil
}

// ============================================================================
// UID Resolution
// ============================================================================

func (d *Driver) resolveUserUID(ctx context.Context, uin int64) (string, error) {
	if uin <= 0 {
		return "", fmt.Errorf("msf/driver: invalid uin %d", uin)
	}
	if uid, ok := d.uidMap.GetUID(uin); ok && uid != "" {
		return uid, nil
	}
	prof, err := d.UserProfile(ctx, uin)
	if err != nil {
		return "", err
	}
	if prof != nil && strings.TrimSpace(prof.UID) != "" {
		d.uidMap.Remember(uin, prof.UID)
		return strings.TrimSpace(prof.UID), nil
	}
	return "", fmt.Errorf("msf/driver: unable to resolve uid for uin %d", uin)
}

func (d *Driver) resolveGroupMemberUID(ctx context.Context, groupID, uin int64) (string, error) {
	if uin <= 0 {
		return "", fmt.Errorf("msf/driver: invalid uin %d", uin)
	}
	if uid, ok := d.uidMap.GetUID(uin); ok && uid != "" {
		return uid, nil
	}
	if groupID > 0 {
		if _, err := d.GroupMembers(ctx, groupID, false); err == nil {
			if uid, ok := d.uidMap.GetUID(uin); ok && uid != "" {
				return uid, nil
			}
		}
	}
	return d.resolveUserUID(ctx, uin)
}

// ============================================================================
// Messaging & Interaction Operations
// ============================================================================

// Send encodes and delivers a message to peer. Image, record, and video segments
// are safely resolved via netsec, uploaded over NTV2 + Highway (unless instant-uploaded),
// packed into CommonElem #53, and injected via codec.OutboundElemOptions.PreencodedElems.
// Successful sends are recorded in MessageStore.
func (d *Driver) Send(ctx context.Context, peer Peer, elems []model.Element) (model.SendResult, error) {
	peer = peer.normalize()
	if peer.peerID() <= 0 {
		return model.SendResult{}, errors.New("msf/driver: send requires positive group or user id")
	}
	if len(elems) == 0 {
		return model.SendResult{}, errors.New("msf/driver: send requires at least one element")
	}

	peerUID := peer.UserUID
	if !peer.IsGroup() && peerUID == "" {
		if uid, ok := d.uidMap.GetUID(peer.UserID); ok {
			peerUID = uid
		} else if uid, err := d.resolveUserUID(ctx, peer.UserID); err == nil {
			peerUID = uid
		}
	}
	peer.UserUID = peerUID

	preencoded := make(map[int][]byte)
	for i, el := range elems {
		switch el.Type {
		case model.ElemImage, model.ElemRecord, model.ElemVideo:
			rawElem, err := d.prepareNTV2MediaElem(ctx, peer, el)
			if err != nil {
				return model.SendResult{}, err
			}
			preencoded[i] = rawElem
		case model.ElemForward:
			if strings.TrimSpace(el.FileID) != "" {
				rawElem, err := codec.EncodeForwardElem(el.FileID, el.Summary, "", "", nil)
				if err != nil {
					return model.SendResult{}, err
				}
				preencoded[i] = rawElem
			}
		}
	}

	outOpts := d.buildOutboundElemOptions(peer, preencoded)
	wireElems, err := codec.EncodeOutboundElems(elems, outOpts)
	if err != nil {
		return model.SendResult{}, err
	}
	if len(wireElems) == 0 {
		return model.SendResult{}, errors.New("msf/driver: encoded message has zero elements")
	}

	return d.sendWireElems(ctx, peer, wireElems, elems)
}

func (d *Driver) buildOutboundElemOptions(peer Peer, preencoded map[int][]byte) codec.OutboundElemOptions {
	chatType := peer.ChatType
	peerID := peer.peerID()
	return codec.OutboundElemOptions{
		PreencodedElems: preencoded,
		ResolveUID: func(uin int64) string {
			uid, _ := d.uidMap.GetUID(uin)
			return uid
		},
		ResolveReply: func(msgID int32, replySeq int64) *codec.ResolvedReplyTarget {
			var (
				rec state.StoredMessage
				ok  bool
			)
			if replySeq > 0 {
				rec, ok = d.msgStore.GetBySeq(chatType, peerID, replySeq)
			}
			if !ok && msgID > 0 {
				if byID, found := d.msgStore.GetByID(msgID); found && (replySeq <= 0 || byID.MsgSeq == replySeq) {
					rec, ok = byID, true
				}
			}
			if !ok {
				return nil
			}
			return &codec.ResolvedReplyTarget{
				MsgSeq:    rec.MsgSeq,
				SenderUIN: rec.SenderUIN,
				SenderUID: rec.SenderUID,
				Time:      rec.MsgTime,
				MsgRandom: uint32(rec.MsgRandom),
			}
		},
	}
}

func (d *Driver) sendWireElems(ctx context.Context, peer Peer, wireElems [][]byte, srcElems []model.Element) (model.SendResult, error) {
	msgSeq := nextOutboundMsgSeq()
	msgRand := randomPositiveUint32()

	chatTypeInt := 1
	if peer.IsGroup() {
		chatTypeInt = 2
	}
	reqBytes := codec.EncodePbSendMsgRequest(codec.PbSendMsgRequest{
		ChatType:  chatTypeInt,
		UserID:    peer.UserID,
		UserUID:   peer.UserUID,
		GroupID:   peer.GroupID,
		Elems:     wireElems,
		MsgSeq:    msgSeq,
		MsgRandom: msgRand,
	})

	resp, err := d.requireReadySSO(ctx, codec.CmdPbSendMsg, reqBytes)
	if err != nil {
		return model.SendResult{}, err
	}
	decoded, err := codec.DecodePbSendMsgResponse(resp.Body)
	if err != nil {
		return model.SendResult{}, err
	}

	finalSeq := decoded.MsgSeq
	if finalSeq <= 0 {
		finalSeq = int64(msgSeq)
	}
	sendTime := decoded.SendTime
	if sendTime <= 0 {
		sendTime = time.Now().Unix()
	}

	selfUIN := d.SelfUIN()
	selfUID, _ := d.uidMap.GetUID(selfUIN)
	stored := d.msgStore.Remember(state.StoredMessage{
		ChatType:   peer.ChatType,
		PeerID:     peer.peerID(),
		PeerUID:    peer.UserUID,
		MsgSeq:     finalSeq,
		MsgRandom:  int64(msgRand),
		MsgTime:    sendTime,
		SenderUIN:  selfUIN,
		SenderUID:  selfUID,
		SenderNick: d.SelfNick(),
		Payload:    srcElems,
	})
	return model.SendResult{
		MessageID: stored.MessageID,
		Seq:       finalSeq,
	}, nil
}

// Delete recalls a previously sent or received message identified by its MessageStore ID.
func (d *Driver) Delete(ctx context.Context, msgID int32) error {
	if msgID < 1 {
		return fmt.Errorf("%w: invalid id %d", ErrMessageNotFound, msgID)
	}
	rec, ok := d.msgStore.GetByID(msgID)
	if !ok {
		return fmt.Errorf("%w: id=%d", ErrMessageNotFound, msgID)
	}
	if err := d.recallStoredMessage(ctx, rec); err != nil {
		return err
	}
	d.msgStore.MarkDeleted(msgID)
	return nil
}

// DeleteBySeq recalls a message specified by OneBot/BreezeFlow model.DeleteRequest
// (group or private conversation + server seq), enriching random/uid metadata from
// MessageStore when available.
func (d *Driver) DeleteBySeq(ctx context.Context, req model.DeleteRequest) error {
	if req.Seq <= 0 {
		return errors.New("msf/driver: delete requires positive seq")
	}
	chatType := state.ChatTypePrivate
	peerID := req.PeerID
	if req.GroupID > 0 {
		chatType = state.ChatTypeGroup
		peerID = req.GroupID
	}
	if peerID <= 0 {
		return errors.New("msf/driver: delete requires positive group or peer id")
	}

	rec, found := d.msgStore.GetBySeq(chatType, peerID, req.Seq)
	if !found {
		rec = state.StoredMessage{
			ChatType: chatType,
			PeerID:   peerID,
			MsgSeq:   req.Seq,
			MsgTime:  time.Now().Unix(),
		}
	}
	if err := d.recallStoredMessage(ctx, rec); err != nil {
		return err
	}
	if found {
		d.msgStore.MarkDeleted(rec.MessageID)
	}
	return nil
}

func (d *Driver) recallStoredMessage(ctx context.Context, rec state.StoredMessage) error {
	if rec.ChatType == state.ChatTypeGroup {
		body := codec.EncodeGroupRecallRequest(codec.GroupRecallRequest{
			GroupID:   rec.PeerID,
			MsgSeq:    uint32(rec.MsgSeq),
			MsgRandom: uint32(rec.MsgRandom),
		})
		resp, err := d.requireReadySSO(ctx, codec.CmdGroupRecallMsg, body)
		if err != nil {
			return err
		}
		return codec.DecodeSSORecallResponse(codec.CmdGroupRecallMsg, resp.Body)
	}

	targetUID := strings.TrimSpace(rec.PeerUID)
	if targetUID == "" {
		var err error
		targetUID, err = d.resolveUserUID(ctx, rec.PeerID)
		if err != nil {
			return err
		}
	}
	var msgUID uint64
	if rec.MsgUID != "" {
		msgUID, _ = strconv.ParseUint(rec.MsgUID, 10, 64)
	}
	msgTime := rec.MsgTime
	if msgTime <= 0 {
		msgTime = time.Now().Unix()
	}
	body := codec.EncodeC2CRecallRequest(codec.C2CRecallRequest{
		TargetUID: targetUID,
		ClientSeq: uint32(rec.MsgSeq),
		MsgSeq:    uint32(rec.MsgSeq),
		MsgUID:    msgUID,
		MsgTime:   uint32(msgTime),
		MsgRandom: uint32(rec.MsgRandom),
	})
	resp, err := d.requireReadySSO(ctx, codec.CmdC2CRecallMsg, body)
	if err != nil {
		return err
	}
	return codec.DecodeSSORecallResponse(codec.CmdC2CRecallMsg, resp.Body)
}

// Poke sends a group or private nudge (OidbSvcTrpcTcp.0xed3_1).
func (d *Driver) Poke(ctx context.Context, peer Peer, target int64) error {
	peer = peer.normalize()
	req := codec.SendPokeRequest{TargetUIN: target}
	if peer.IsGroup() {
		if peer.GroupID <= 0 || target <= 0 {
			return errors.New("msf/driver: group poke requires positive group and target id")
		}
		req.GroupID = peer.GroupID
	} else {
		friend := peer.UserID
		if friend <= 0 {
			friend = target
		}
		if target <= 0 {
			target = friend
		}
		if friend <= 0 {
			return errors.New("msf/driver: private poke requires positive target id")
		}
		req.TargetUIN = target
		req.FriendUIN = friend
	}
	body := codec.EncodeSendPokeRequest(req)
	resp, err := d.requireReadySSO(ctx, codec.CmdSendPoke, body)
	if err != nil {
		return err
	}
	return codec.DecodeSendPokeResponse(resp.Body)
}

// Like thumbs up userID's profile via OidbSvcTrpcTcp.0x7e5_104 (clamping times to 1..20
// and strictly resolving a non-numeric UID).
func (d *Driver) Like(ctx context.Context, userID int64, times int) (model.LikeResult, error) {
	if userID <= 0 {
		return model.LikeResult{}, errors.New("msf/driver: like requires positive user id")
	}
	uid, err := d.resolveUserUID(ctx, userID)
	if err != nil {
		return model.LikeResult{}, err
	}
	clamped := times
	if clamped < 1 {
		clamped = 1
	}
	if clamped > 20 {
		clamped = 20
	}
	body, err := codec.EncodeSendLikeRequest(uid, clamped)
	if err != nil {
		return model.LikeResult{}, err
	}
	resp, err := d.requireReadySSO(ctx, codec.CmdSendLike, body)
	if err != nil {
		return model.LikeResult{}, err
	}
	if err := codec.DecodeSendLikeResponse(resp.Body); err != nil {
		return model.LikeResult{}, err
	}
	return model.LikeResult{Succ: clamped}, nil
}

// ReplyTarget resolves a MessageStore message ID back to its server message sequence.
func (d *Driver) ReplyTarget(_ context.Context, msgID int32) (int64, bool) {
	rec, ok := d.msgStore.GetByID(msgID)
	if !ok || rec.MsgSeq <= 0 {
		return 0, false
	}
	return rec.MsgSeq, true
}

// History fetches group message history strictly gated through state.HistoryRequestGate.
func (d *Driver) History(ctx context.Context, groupID int64, count int, beforeSeq int64) ([]model.Event, error) {
	if groupID <= 0 {
		return nil, errors.New("msf/driver: history requires positive group id")
	}
	count = clampHistoryCount(count)
	peerKey := fmt.Sprintf("group:%d", groupID)
	cursorKey := fmt.Sprintf("c=%d:before=%d", count, beforeSeq)

	return state.RunHistory(ctx, d.historyGate, peerKey, cursorKey, func(runCtx context.Context) ([]model.Event, error) {
		endSeq := beforeSeq - 1
		if beforeSeq <= 0 {
			infoReq := codec.EncodeGetGroupInfoRequest(groupID, 0)
			infoResp, err := d.requireReadySSO(runCtx, codec.CmdGetGroupInfo, infoReq)
			if err != nil {
				return nil, err
			}
			info, err := codec.DecodeGetGroupInfoResponse(infoResp.Body)
			if err != nil {
				return nil, err
			}
			if info == nil || info.LastMsgSeq <= 0 {
				return nil, nil
			}
			endSeq = info.LastMsgSeq
		}
		if endSeq <= 0 {
			return nil, nil
		}
		startSeq := endSeq - int64(count) + 1
		if startSeq < 1 {
			startSeq = 1
		}

		reqBytes := codec.EncodeGetGroupMsgRequest(codec.GetGroupMsgRequest{
			GroupID:  groupID,
			StartSeq: uint32(startSeq),
			EndSeq:   uint32(endSeq),
			Filter:   1,
		})
		resp, err := d.requireReadySSO(runCtx, codec.CmdGetGroupMsg, reqBytes)
		if err != nil {
			return nil, err
		}
		msgs, err := codec.DecodeGetGroupMsgResponse(resp.Body, codec.InboundElemOptions{
			ResolveUIN: d.uidMap.GetUIN,
		})
		if err != nil {
			return nil, err
		}
		return d.projectHistoryMessages(msgs, state.ChatTypeGroup, groupID, "", count), nil
	})
}

// HistoryPrivate fetches private (C2C) message history strictly gated through state.HistoryRequestGate.
func (d *Driver) HistoryPrivate(ctx context.Context, userID int64, count int, beforeSeq int64) ([]model.Event, error) {
	if userID <= 0 {
		return nil, errors.New("msf/driver: private history requires positive user id")
	}
	count = clampHistoryCount(count)
	peerKey := fmt.Sprintf("private:%d", userID)
	cursorKey := fmt.Sprintf("c=%d:before=%d", count, beforeSeq)

	return state.RunHistory(ctx, d.historyGate, peerKey, cursorKey, func(runCtx context.Context) ([]model.Event, error) {
		peerUID, err := d.resolveUserUID(runCtx, userID)
		if err != nil {
			return nil, err
		}
		endSeq := beforeSeq - 1
		if beforeSeq <= 0 {
			seqReq := codec.EncodeGetPeerSeqRequest(peerUID)
			seqResp, err := d.requireReadySSO(runCtx, codec.CmdGetPeerSeq, seqReq)
			if err != nil {
				return nil, err
			}
			latestSeq, err := codec.DecodeGetPeerSeqResponse(seqResp.Body)
			if err != nil {
				return nil, err
			}
			if latestSeq <= 0 {
				return nil, nil
			}
			endSeq = latestSeq
		}
		if endSeq <= 0 {
			return nil, nil
		}
		startSeq := endSeq - int64(count) + 1
		if startSeq < 1 {
			startSeq = 1
		}

		reqBytes := codec.EncodeGetC2CMsgRequest(codec.GetC2CMsgRequest{
			PeerUID:  peerUID,
			StartSeq: uint32(startSeq),
			EndSeq:   uint32(endSeq),
		})
		resp, err := d.requireReadySSO(runCtx, codec.CmdGetC2CMsg, reqBytes)
		if err != nil {
			return nil, err
		}
		msgs, err := codec.DecodeGetC2CMsgResponse(resp.Body, codec.InboundElemOptions{
			ResolveUIN: d.uidMap.GetUIN,
		})
		if err != nil {
			return nil, err
		}
		return d.projectHistoryMessages(msgs, state.ChatTypePrivate, userID, peerUID, count), nil
	})
}

func (d *Driver) projectHistoryMessages(
	msgs []*codec.ParsedCommonMessage,
	chatType state.ChatType,
	peerID int64,
	peerUID string,
	limit int,
) []model.Event {
	if len(msgs) == 0 {
		return nil
	}
	selfUIN := d.SelfUIN()
	out := make([]model.Event, 0, len(msgs))
	for _, parsed := range msgs {
		if parsed == nil {
			continue
		}
		if parsed.FromUIN > 0 && parsed.FromUID != "" {
			d.uidMap.Remember(parsed.FromUIN, parsed.FromUID)
		}
		if parsed.ToUIN > 0 && parsed.ToUID != "" {
			d.uidMap.Remember(parsed.ToUIN, parsed.ToUID)
		}
		ev := codec.BuildMessageEvent(parsed, selfUIN, int(chatType))
		d.remapInboundElements(&ev, chatType, peerID, peerUID)
		msgTime := parsed.MsgTime
		if msgTime <= 0 {
			msgTime = ev.Time.Unix()
		}
		stored := d.msgStore.Remember(state.StoredMessage{
			ChatType:   chatType,
			PeerID:     peerID,
			PeerUID:    peerUID,
			MsgSeq:     parsed.MsgSeq,
			MsgRandom:  int64(parsed.MsgRandom),
			MsgUID:     parsed.MsgUID,
			MsgTime:    msgTime,
			SenderUIN:  parsed.FromUIN,
			SenderUID:  parsed.FromUID,
			SenderNick: parsed.SenderNickname,
			Payload:    ev.Clone(),
		})
		ev.ClientSeq = int64(stored.MessageID)
		d.registerInboundMedia(parsed, &ev, chatType, peerID, peerUID)
		out = append(out, ev)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Seq != out[j].Seq {
			return out[i].Seq < out[j].Seq
		}
		return out[i].Time.Before(out[j].Time)
	})
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

func clampHistoryCount(count int) int {
	if count <= 0 {
		return defaultHistoryCnt
	}
	if count > maxHistoryCnt {
		return maxHistoryCnt
	}
	return count
}

// SendForward uploads a merged-forward message tree via SsoSendLongMsg and sends the
// resulting com.tencent.multimsg LightAppElem (#51) card to peer.
func (d *Driver) SendForward(ctx context.Context, peer Peer, nodes []codec.ForwardNode) (model.SendResult, string, error) {
	peer = peer.normalize()
	if peer.peerID() <= 0 {
		return model.SendResult{}, "", errors.New("msf/driver: sendForward requires positive peer id")
	}
	if len(nodes) == 0 {
		return model.SendResult{}, "", errors.New("msf/driver: sendForward requires non-empty nodes")
	}

	peerUID := peer.UserUID
	if !peer.IsGroup() && peerUID == "" {
		uid, err := d.resolveUserUID(ctx, peer.UserID)
		if err != nil {
			return model.SendResult{}, "", err
		}
		peerUID = uid
		peer.UserUID = peerUID
	}

	chatTypeInt := 1
	if peer.IsGroup() {
		chatTypeInt = 2
	}
	actions, news, err := codec.BuildForwardActions(nodes, codec.ForwardBuildOptions{
		ChatType:     chatTypeInt,
		GroupID:      peer.GroupID,
		PeerID:       peer.peerID(),
		SelfUIN:      d.SelfUIN(),
		SelfNickname: d.SelfNick(),
		Resolver:     d.uidMap,
		OutboundOpts: d.buildOutboundElemOptions(peer, nil),
		EncodeExtraSegment: func(el model.Element) ([]byte, error) {
			switch el.Type {
			case model.ElemImage, model.ElemRecord, model.ElemVideo:
				return d.prepareNTV2MediaElem(ctx, peer, el)
			default:
				return nil, nil
			}
		},
	})
	if err != nil {
		return model.SendResult{}, "", err
	}

	longReq, err := codec.EncodeSendLongMsgRequest(codec.SendLongMsgRequest{
		ChatType: chatTypeInt,
		PeerUID:  peerUID,
		GroupID:  peer.GroupID,
		Actions:  actions,
	})
	if err != nil {
		return model.SendResult{}, "", err
	}
	longResp, err := d.requireReadySSO(ctx, codec.CmdSendLongMsg, longReq)
	if err != nil {
		return model.SendResult{}, "", err
	}
	resID, err := codec.DecodeSendLongMsgResponse(longResp.Body)
	if err != nil {
		return model.SendResult{}, "", err
	}
	d.resIDPeers.remember(resID, peer)

	source := "聊天记录"
	if peer.IsGroup() {
		source = "群聊的聊天记录"
	}
	summary := fmt.Sprintf("查看%d条转发消息", len(nodes))
	cardElem, err := codec.EncodeForwardElem(resID, summary, "[聊天记录]", source, news)
	if err != nil {
		return model.SendResult{}, "", err
	}

	sendRes, err := d.sendWireElems(ctx, peer, [][]byte{cardElem}, []model.Element{{
		Type:    model.ElemForward,
		FileID:  resID,
		Summary: summary,
	}})
	if err != nil {
		return model.SendResult{}, "", err
	}
	return sendRes, resID, nil
}

// GetForward fetches and expands a merged-forward message tree via SsoRecvLongMsg,
// enforcing 8 MiB gunzip, depth <= 8, node budget <= 10,000, and cycle detection.
func (d *Driver) GetForward(ctx context.Context, resID string) ([]codec.ExpandedForwardNode, error) {
	cleanID := strings.TrimSpace(resID)
	if cleanID == "" {
		return nil, errors.New("msf/driver: getForward requires non-empty resID")
	}

	peerUID := ""
	if p, ok := d.resIDPeers.get(cleanID); ok {
		if p.UserUID != "" {
			peerUID = p.UserUID
		} else if !p.IsGroup() && p.UserID > 0 {
			peerUID, _ = d.uidMap.GetUID(p.UserID)
		}
	}
	if peerUID == "" {
		if selfUIN := d.SelfUIN(); selfUIN > 0 {
			peerUID, _ = d.uidMap.GetUID(selfUIN)
		}
	}

	reqBytes := codec.EncodeRecvLongMsgRequest(peerUID, cleanID)
	resp, err := d.requireReadySSO(ctx, codec.CmdRecvLongMsg, reqBytes)
	if err != nil {
		return nil, err
	}
	actions, err := codec.DecodeRecvLongMsgResponse(resp.Body, codec.ForwardMaxGunzipBytes)
	if err != nil {
		return nil, err
	}
	return codec.ExpandForwardActions(actions, "", d.SelfUIN(), d.uidMap)
}

// ============================================================================
// Contacts & Profiles (backed by SingleFlightCache)
// ============================================================================

// UserProfile fetches (with SingleFlightCache coalescing) a user's profile via 0xfe1_2.
func (d *Driver) UserProfile(ctx context.Context, uin int64) (*codec.UserProfile, error) {
	if uin <= 0 {
		return nil, errors.New("msf/driver: userProfile requires positive uin")
	}
	key := fmt.Sprintf("user:%d:profile", uin)
	prof, err := cacheGetOrLoad(ctx, d.readCache, key, func(loadCtx context.Context) (*codec.UserProfile, error) {
		knownUID, _ := d.uidMap.GetUID(uin)
		reqBytes := codec.EncodeGetUserInfoRequest(uin, knownUID, nil)
		resp, err := d.requireReadySSO(loadCtx, codec.CmdGetUserInfo, reqBytes)
		if err != nil {
			return nil, err
		}
		p, err := codec.DecodeGetUserInfoResponse(resp.Body, uin)
		if err != nil {
			return nil, err
		}
		if p != nil && p.UIN > 0 && p.UID != "" {
			d.uidMap.Remember(p.UIN, p.UID)
		}
		return p, nil
	})
	if err != nil || prof == nil {
		return prof, err
	}
	cp := *prof
	return &cp, nil
}

// UserNick returns a user's nickname via cached 0xfe1_2 lookup.
func (d *Driver) UserNick(ctx context.Context, uin int64) (string, error) {
	prof, err := d.UserProfile(ctx, uin)
	if err != nil {
		return "", err
	}
	if prof == nil {
		return "", nil
	}
	if prof.Nickname != "" {
		return prof.Nickname, nil
	}
	return prof.Remark, nil
}

// Friends returns the friend list via paginated 0xfd4_1, coalesced and cached in SingleFlightCache.
func (d *Driver) Friends(ctx context.Context) ([]model.Friend, error) {
	return d.FriendsForce(ctx, false)
}

// FriendsForce returns the friend list, bypassing cache read when force is true.
func (d *Driver) FriendsForce(ctx context.Context, force bool) ([]model.Friend, error) {
	list, err := cacheGetOrLoad(ctx, d.readCache, "friends:list", func(loadCtx context.Context) ([]model.Friend, error) {
		var (
			out        []model.Friend
			seenUIN    = make(map[int64]struct{})
			nextCookie []byte
		)
		for page := 0; page < maxPaginationPages; page++ {
			reqBytes := codec.EncodeGetFriendListRequest(300, nextCookie)
			resp, err := d.requireReadySSO(loadCtx, codec.CmdGetFriendList, reqBytes)
			if err != nil {
				return nil, err
			}
			decoded, err := codec.DecodeGetFriendListResponse(resp.Body)
			if err != nil {
				return nil, err
			}
			for _, item := range decoded.Friends {
				if item.Friend.UIN > 0 && item.UID != "" {
					d.uidMap.Remember(item.Friend.UIN, item.UID)
				}
				if _, dup := seenUIN[item.Friend.UIN]; dup {
					continue
				}
				seenUIN[item.Friend.UIN] = struct{}{}
				out = append(out, item.Friend)
			}
			if len(decoded.NextCookie) == 0 || bytes.Equal(decoded.NextCookie, nextCookie) {
				break
			}
			nextCookie = decoded.NextCookie
		}
		return out, nil
	}, state.LoadOptions{NoCache: force})
	if err != nil {
		return nil, err
	}
	cp := make([]model.Friend, len(list))
	copy(cp, list)
	return cp, nil
}

// Groups returns the joined group list via 0xfe5_2, cached in SingleFlightCache.
func (d *Driver) Groups(ctx context.Context, force bool) ([]model.Group, error) {
	list, err := cacheGetOrLoad(ctx, d.readCache, "groups:list", func(loadCtx context.Context) ([]model.Group, error) {
		reqBytes := codec.EncodeGetGroupListRequest()
		resp, err := d.requireReadySSO(loadCtx, codec.CmdGetGroupList, reqBytes)
		if err != nil {
			return nil, err
		}
		entries, err := codec.DecodeGetGroupListResponse(resp.Body, d.uidMap.GetUIN)
		if err != nil {
			return nil, err
		}
		out := make([]model.Group, 0, len(entries))
		for _, e := range entries {
			if e.OwnerID > 0 && e.OwnerUID != "" {
				d.uidMap.Remember(e.OwnerID, e.OwnerUID)
			}
			out = append(out, e.Group)
		}
		return out, nil
	}, state.LoadOptions{NoCache: force})
	if err != nil {
		return nil, err
	}
	cp := make([]model.Group, len(list))
	copy(cp, list)
	return cp, nil
}

// GroupMembers returns the full member list for groupID via paginated 0xfe7_3,
// coalesced and cached in SingleFlightCache.
func (d *Driver) GroupMembers(ctx context.Context, groupID int64, force bool) ([]model.GroupMember, error) {
	if groupID <= 0 {
		return nil, errors.New("msf/driver: groupMembers requires positive group id")
	}
	key := fmt.Sprintf("group:%d:members", groupID)
	list, err := cacheGetOrLoad(ctx, d.readCache, key, func(loadCtx context.Context) ([]model.GroupMember, error) {
		var (
			out     []model.GroupMember
			seenUIN = make(map[int64]struct{})
			token   string
		)
		for page := 0; page < maxPaginationPages; page++ {
			reqBytes := codec.EncodeGetGroupMembersRequest(groupID, token, "")
			resp, err := d.requireReadySSO(loadCtx, codec.CmdGetGroupMembers, reqBytes)
			if err != nil {
				return nil, err
			}
			decoded, err := codec.DecodeGetGroupMembersResponse(resp.Body, groupID)
			if err != nil {
				return nil, err
			}
			for _, item := range decoded.Members {
				if item.Member.UIN > 0 && item.UID != "" {
					d.uidMap.Remember(item.Member.UIN, item.UID)
				}
				if _, dup := seenUIN[item.Member.UIN]; dup {
					continue
				}
				seenUIN[item.Member.UIN] = struct{}{}
				out = append(out, item.Member)
			}
			if decoded.Token == "" || decoded.Token == token {
				break
			}
			token = decoded.Token
		}
		return out, nil
	}, state.LoadOptions{NoCache: force})
	if err != nil {
		return nil, err
	}
	cp := make([]model.GroupMember, len(list))
	copy(cp, list)
	return cp, nil
}

// GroupMember returns one member's info for (groupID, userID), backed by SingleFlightCache.
func (d *Driver) GroupMember(ctx context.Context, groupID, userID int64, force bool) (model.GroupMember, error) {
	if groupID <= 0 || userID <= 0 {
		return model.GroupMember{}, errors.New("msf/driver: groupMember requires positive group and user id")
	}
	key := fmt.Sprintf("group:%d:member:%d", groupID, userID)
	return cacheGetOrLoad(ctx, d.readCache, key, func(loadCtx context.Context) (model.GroupMember, error) {
		if uid, ok := d.uidMap.GetUID(userID); ok && uid != "" {
			reqBytes := codec.EncodeGetGroupMembersRequest(groupID, "", uid)
			if resp, err := d.requireReadySSO(loadCtx, codec.CmdGetGroupMembers, reqBytes); err == nil {
				if page, derr := codec.DecodeGetGroupMembersResponse(resp.Body, groupID); derr == nil {
					for _, item := range page.Members {
						if item.Member.UIN > 0 && item.UID != "" {
							d.uidMap.Remember(item.Member.UIN, item.UID)
						}
						if item.Member.UIN == userID {
							return item.Member, nil
						}
					}
				}
			}
		}
		members, err := d.GroupMembers(loadCtx, groupID, force)
		if err != nil {
			return model.GroupMember{}, err
		}
		for _, m := range members {
			if m.UIN == userID {
				return m, nil
			}
		}
		return model.GroupMember{}, fmt.Errorf("%w: group=%d user=%d", ErrMemberNotFound, groupID, userID)
	}, state.LoadOptions{NoCache: force})
}

// ============================================================================
// Group Administration (with precise SingleFlightCache.Invalidate on success)
// ============================================================================

// KickMember removes userID from groupID via 0x8a0_1 and invalidates group caches.
func (d *Driver) KickMember(ctx context.Context, groupID, userID int64, rejectAdd bool) error {
	if groupID <= 0 || userID <= 0 {
		return errors.New("msf/driver: kickMember requires positive group and user id")
	}
	targetUID, err := d.resolveGroupMemberUID(ctx, groupID, userID)
	if err != nil {
		return err
	}
	reqBytes := codec.EncodeSetGroupKickRequest(groupID, targetUID, rejectAdd, "")
	resp, err := d.requireReadySSO(ctx, codec.CmdSetGroupKick, reqBytes)
	if err != nil {
		return err
	}
	if err := codec.DecodeSetGroupKickResponse(resp.Body); err != nil {
		return err
	}
	d.readCache.Invalidate(fmt.Sprintf("group:%d:", groupID))
	d.readCache.Invalidate("groups:")
	return nil
}

// BanMember mutes or unmutes userID in groupID via 0x1253_1 and invalidates group caches.
func (d *Driver) BanMember(ctx context.Context, groupID, userID int64, durationSec int32) error {
	if groupID <= 0 || userID <= 0 {
		return errors.New("msf/driver: banMember requires positive group and user id")
	}
	targetUID, err := d.resolveGroupMemberUID(ctx, groupID, userID)
	if err != nil {
		return err
	}
	reqBytes := codec.EncodeSetGroupBanRequest(groupID, targetUID, int64(durationSec))
	resp, err := d.requireReadySSO(ctx, codec.CmdSetGroupBan, reqBytes)
	if err != nil {
		return err
	}
	if err := codec.DecodeSetGroupBanResponse(resp.Body); err != nil {
		return err
	}
	d.readCache.Invalidate(fmt.Sprintf("group:%d:", groupID))
	return nil
}

// WholeBan toggles whole-group mute via 0x89a_0 and invalidates group caches.
func (d *Driver) WholeBan(ctx context.Context, groupID int64, enable bool) error {
	if groupID <= 0 {
		return errors.New("msf/driver: wholeBan requires positive group id")
	}
	reqBytes := codec.EncodeSetGroupWholeBanRequest(groupID, enable)
	resp, err := d.requireReadySSO(ctx, codec.CmdSetGroupWholeBan, reqBytes)
	if err != nil {
		return err
	}
	if err := codec.DecodeSetGroupWholeBanResponse(resp.Body); err != nil {
		return err
	}
	d.readCache.Invalidate(fmt.Sprintf("group:%d:", groupID))
	return nil
}

// RenameGroup changes the group name via 0x89a_15 and invalidates group caches.
func (d *Driver) RenameGroup(ctx context.Context, groupID int64, name string) error {
	if groupID <= 0 {
		return errors.New("msf/driver: renameGroup requires positive group id")
	}
	reqBytes := codec.EncodeSetGroupNameRequest(groupID, name)
	resp, err := d.requireReadySSO(ctx, codec.CmdSetGroupName, reqBytes)
	if err != nil {
		return err
	}
	if err := codec.DecodeSetGroupNameResponse(resp.Body); err != nil {
		return err
	}
	d.readCache.Invalidate(fmt.Sprintf("group:%d:", groupID))
	d.readCache.Invalidate("groups:")
	return nil
}

// SetMemberCard updates a member's group card via 0x8fc_3 and invalidates group caches.
func (d *Driver) SetMemberCard(ctx context.Context, groupID, userID int64, card string) error {
	if groupID <= 0 || userID <= 0 {
		return errors.New("msf/driver: setMemberCard requires positive group and user id")
	}
	targetUID, err := d.resolveGroupMemberUID(ctx, groupID, userID)
	if err != nil {
		return err
	}
	reqBytes := codec.EncodeSetGroupCardRequest(groupID, targetUID, card)
	resp, err := d.requireReadySSO(ctx, codec.CmdSetGroupCard, reqBytes)
	if err != nil {
		return err
	}
	if err := codec.DecodeSetGroupCardResponse(resp.Body); err != nil {
		return err
	}
	d.readCache.Invalidate(fmt.Sprintf("group:%d:", groupID))
	return nil
}

// SetGroupAdmin promotes or demotes a group admin via 0x1096_1 and invalidates group caches.
func (d *Driver) SetGroupAdmin(ctx context.Context, groupID, userID int64, enable bool) error {
	if groupID <= 0 || userID <= 0 {
		return errors.New("msf/driver: setGroupAdmin requires positive group and user id")
	}
	targetUID, err := d.resolveGroupMemberUID(ctx, groupID, userID)
	if err != nil {
		return err
	}
	reqBytes := codec.EncodeSetGroupAdminRequest(groupID, targetUID, enable)
	resp, err := d.requireReadySSO(ctx, codec.CmdSetGroupAdmin, reqBytes)
	if err != nil {
		return err
	}
	if err := codec.DecodeSetGroupAdminResponse(resp.Body); err != nil {
		return err
	}
	d.readCache.Invalidate(fmt.Sprintf("group:%d:", groupID))
	return nil
}

// LeaveGroup leaves or dismisses groupID via 0x1097_1 and invalidates group caches.
func (d *Driver) LeaveGroup(ctx context.Context, groupID int64, dismiss bool) error {
	if groupID <= 0 {
		return errors.New("msf/driver: leaveGroup requires positive group id")
	}
	reqBytes := codec.EncodeSetGroupLeaveRequest(groupID, dismiss)
	resp, err := d.requireReadySSO(ctx, codec.CmdSetGroupLeave, reqBytes)
	if err != nil {
		return err
	}
	if err := codec.DecodeSetGroupLeaveResponse(resp.Body); err != nil {
		return err
	}
	d.readCache.Invalidate(fmt.Sprintf("group:%d:", groupID))
	d.readCache.Invalidate("groups:")
	return nil
}

// HandleGroupRequest approves or rejects a group join/invite request via 0x10c8_1/2,
// falling back to stateless flag decoding if the request was evicted from RequestStore.
func (d *Driver) HandleGroupRequest(ctx context.Context, flag string, approve bool, reason string) error {
	cleanFlag := strings.TrimSpace(flag)
	if cleanFlag == "" {
		return fmt.Errorf("%w: empty group request flag", ErrInvalidFlag)
	}

	var (
		groupID   int64
		seq       uint64
		eventType uint32
		isInvite  bool
	)
	if stored, ok := d.reqStore.Get(cleanFlag); ok && stored.Kind == state.RequestKindGroup {
		groupID = stored.GroupID
		seq = stored.ReqSeq
		eventType = uint32(stored.EventType)
		isInvite = stored.SubType == state.GroupRequestInvite
	} else if parsed, ok := codec.ParseGroupRequestFlag(cleanFlag); ok {
		groupID = parsed.GroupID
		seq = parsed.Seq
		if parsed.HasEventType {
			eventType = parsed.EventType
		}
		isInvite = parsed.SubType == "invite" || eventType == 2 || eventType == 22
	} else {
		return fmt.Errorf("%w: %q", ErrInvalidFlag, cleanFlag)
	}

	if eventType == 0 {
		if isInvite {
			eventType = 2
		} else {
			eventType = 1
		}
	}

	cmd := codec.CmdSetGroupAddRequest
	if isInvite {
		cmd = codec.CmdSetGroupInviteReq
	}
	reqBytes := codec.EncodeSetGroupAddRequest(codec.SetGroupAddRequest{
		Seq:       seq,
		GroupID:   groupID,
		EventType: eventType,
		Approve:   approve,
		Reason:    reason,
		IsInvite:  isInvite,
	})
	resp, err := d.requireReadySSO(ctx, cmd, reqBytes)
	if err != nil {
		return err
	}
	if err := codec.DecodeSetGroupAddRequestResponse(isInvite, resp.Body); err != nil {
		return err
	}
	d.reqStore.Delete(cleanFlag)
	d.readCache.Invalidate(fmt.Sprintf("group:%d:", groupID))
	d.readCache.Invalidate("groups:")
	return nil
}

// HandleFriendRequest approves or rejects a friend add request via 0xb5d_44 and
// invalidates cached friend lists on success.
func (d *Driver) HandleFriendRequest(ctx context.Context, flag string, approve bool, remark string) error {
	cleanFlag := strings.TrimSpace(flag)
	if cleanFlag == "" {
		return fmt.Errorf("%w: empty friend request flag", ErrInvalidFlag)
	}

	var (
		userID  int64
		userUID string
	)
	if stored, ok := d.reqStore.Get(cleanFlag); ok && stored.Kind == state.RequestKindFriend {
		userID = stored.UserID
		userUID = stored.UserUID
	} else if parsed, ok := codec.ParseFriendRequestFlag(cleanFlag); ok {
		userID = parsed.UserID
		userUID = parsed.UserUID
	} else {
		return fmt.Errorf("%w: %q", ErrInvalidFlag, cleanFlag)
	}

	if strings.TrimSpace(userUID) == "" && userID > 0 {
		var err error
		userUID, err = d.resolveUserUID(ctx, userID)
		if err != nil {
			return err
		}
	}
	if strings.TrimSpace(userUID) == "" {
		return fmt.Errorf("%w: missing target uid", ErrInvalidFlag)
	}

	reqBytes := codec.EncodeSetFriendAddRequest(userUID, approve, remark)
	resp, err := d.requireReadySSO(ctx, codec.CmdSetFriendAddRequest, reqBytes)
	if err != nil {
		return err
	}
	if err := codec.DecodeSetFriendAddRequestResponse(resp.Body); err != nil {
		return err
	}
	d.reqStore.Delete(cleanFlag)
	d.readCache.Invalidate("friends:")
	return nil
}

// ============================================================================
// Credentials & Media Rkey Helpers
// ============================================================================

// Credentials fetches domain-scoped cookies (0x102a_0) and computes the DJB-5381 bkn token.
func (d *Driver) Credentials(ctx context.Context, domain string) (*codec.DecodedCookies, int32, error) {
	reqBytes := codec.EncodeGetCookiesRequest(domain)
	resp, err := d.requireReadySSO(ctx, codec.CmdGetCookies, reqBytes)
	if err != nil {
		return nil, 0, err
	}
	cookies, err := codec.DecodeGetCookiesResponse(resp.Body, domain)
	if err != nil {
		return nil, 0, err
	}
	keyForBkn := cookies.PSKey
	if keyForBkn == "" {
		keyForBkn = cookies.SKey
	}
	return cookies, codec.ComputeBkn(keyForBkn), nil
}

// GetRkey fetches (and caches) private/group NTV2 media rkeys via OidbSvcTrpcTcp.0x9067_202.
func (d *Driver) GetRkey(ctx context.Context, force bool) (*highway.RkeyResponse, error) {
	rk, err := cacheGetOrLoad(ctx, d.readCache, "media:rkey", func(loadCtx context.Context) (*highway.RkeyResponse, error) {
		reqBytes := highway.EncodeGetRkeyRequest()
		resp, err := d.requireReadySSO(loadCtx, highway.CmdGetRkey, reqBytes)
		if err != nil {
			return nil, err
		}
		nowFn := time.Now
		if d.hooks != nil && d.hooks.Now != nil {
			nowFn = d.hooks.Now
		}
		return highway.DecodeGetRkeyResponse(resp.Body, nowFn())
	}, state.LoadOptions{NoCache: force})
	if err != nil || rk == nil {
		return rk, err
	}
	cp := *rk
	return &cp, nil
}

// ResolveMediaURL resolves a cached MediaTokenStore reference into a downloadable URL,
// appending an NTV2 rkey ONLY for trusted https://*.nt.qq.com.cn/download endpoints.
func (d *Driver) ResolveMediaURL(ctx context.Context, ref string) (string, state.MediaTokenEntry, bool, error) {
	entry, ok := d.mediaTokens.Get(ref)
	if !ok {
		return "", state.MediaTokenEntry{}, false, nil
	}
	rawURL := strings.TrimSpace(entry.URL)
	if rawURL != "" && highway.NeedsNTV2Rkey(rawURL) {
		rk, err := d.GetRkey(ctx, false)
		if err != nil {
			return "", entry, true, err
		}
		keyParam := rk.PrivateKey
		if entry.ChatType == state.ChatTypeGroup && rk.GroupKey != "" {
			keyParam = rk.GroupKey
		}
		return highway.AppendRkeyToURL(rawURL, keyParam), entry, true, nil
	}
	return rawURL, entry, true, nil
}

// ============================================================================
// NTV2 RichMedia Upload Pipeline (netsec + Highway + CommonElem #53)
// ============================================================================

type resolvedMediaInput struct {
	localPath string
	memBytes  []byte
	header    []byte
	fileName  string
	digests   *highway.FileDigests
}

func (d *Driver) prepareNTV2MediaElem(ctx context.Context, peer Peer, el model.Element) ([]byte, error) {
	kind, err := mediaKindFromElement(el.Type)
	if err != nil {
		return nil, err
	}
	chatType := highway.ChatTypeC2C
	if peer.IsGroup() {
		chatType = highway.ChatTypeGroup
	}
	spec, err := highway.GetNTV2MediaSpec(kind, chatType)
	if err != nil {
		return nil, err
	}

	rawRef := firstNonEmptyStr(el.URL, el.FileID)
	if rawRef == "" {
		return nil, fmt.Errorf("msf/driver: %s segment missing file/url source", el.Type)
	}
	src, err := d.resolveMediaSource(ctx, rawRef, el.Name)
	if err != nil {
		return nil, err
	}

	fileInfo := buildNTV2UploadFileInfo(kind, src, el)
	uploadCmd, _, uploadPacket, err := highway.EncodeNTV2UploadRequest(highway.NTV2UploadRequest{
		Kind:     kind,
		ChatType: chatType,
		PeerID:   uint64(peer.peerID()),
		PeerUID:  peer.UserUID,
		File:     fileInfo,
		Summary:  el.Summary,
		SubType:  uint32(max(el.SubType, 0)),
	})
	if err != nil {
		return nil, err
	}

	resp, err := d.requireReadySSO(ctx, uploadCmd, uploadPacket)
	if err != nil {
		return nil, err
	}
	upResp, err := highway.DecodeNTV2UploadResponse(kind, chatType, resp.Body)
	if err != nil {
		return nil, err
	}

	// Skip Highway HTTP transfer on instant-upload (uKey=="" or MsgInfoBody.fileExist==true).
	needUpload := strings.TrimSpace(upResp.UKey) != "" && !highway.IsMsgInfoBodyFileExist(upResp.MsgInfoRaw, 0)
	if needUpload {
		extInfo := highway.BuildNTV2HighwayExtendInfo(highway.NTV2HighwayExtParams{
			UKey:       upResp.UKey,
			MsgInfoRaw: upResp.MsgInfoRaw,
			SHA1:       src.digests.SHA1[:],
			SHA1Blocks: src.digests.SHA1Blocks,
			Endpoints:  upResp.Endpoints,
		})
		upParams := highway.UploadParams{
			CommandID:   spec.HighwayCmdID,
			ExtendInfo:  extInfo,
			Precomputed: src.digests,
		}
		if src.localPath != "" {
			upParams.FilePath = src.localPath
		} else {
			upParams.ReaderAt = bytes.NewReader(src.memBytes)
			upParams.FileSize = int64(len(src.memBytes))
		}
		if _, err := d.highwayClient.UploadWithSession(ctx, upParams, upResp.Endpoints...); err != nil {
			return nil, err
		}
	}

	return highway.BuildUploadedMediaElem(highway.UploadedMediaElemInput{
		Kind:         kind,
		BusinessType: spec.ElemBusinessType,
		FileName:     fileInfo.FileName,
		MsgInfoRaw:   upResp.MsgInfoRaw,
	})
}

func (d *Driver) resolveMediaSource(ctx context.Context, rawRef, explicitName string) (*resolvedMediaInput, error) {
	trimmed := strings.TrimSpace(rawRef)
	lower := strings.ToLower(trimmed)

	// 1. base64:// or data:...;base64,
	if strings.HasPrefix(lower, "base64://") || (strings.HasPrefix(lower, "data:") && strings.Contains(lower, ";base64,")) {
		b64 := trimmed
		if strings.HasPrefix(lower, "base64://") {
			b64 = trimmed[len("base64://"):]
		} else if idx := strings.Index(lower, ";base64,"); idx >= 0 {
			b64 = trimmed[idx+len(";base64,"):]
		}
		b64 = strings.TrimSpace(b64)
		maxEncoded := (netsec.DefaultMaxBase64Bytes*4)/3 + 16
		if int64(len(b64)) > maxEncoded {
			return nil, fmt.Errorf("msf/driver: base64 payload exceeds %d byte cap", netsec.DefaultMaxBase64Bytes)
		}
		decoded, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			decoded, err = base64.RawStdEncoding.DecodeString(b64)
			if err != nil {
				return nil, fmt.Errorf("msf/driver: decode base64 media: %w", err)
			}
		}
		if len(decoded) == 0 || int64(len(decoded)) > netsec.DefaultMaxBase64Bytes {
			return nil, errors.New("msf/driver: invalid decoded base64 media size")
		}
		digests, err := highway.StreamFileDigests(bytes.NewReader(decoded))
		if err != nil {
			return nil, err
		}
		hdr := decoded
		if len(hdr) > 64 {
			hdr = hdr[:64]
		}
		return &resolvedMediaInput{
			memBytes: decoded,
			header:   hdr,
			fileName: explicitName,
			digests:  digests,
		}, nil
	}

	// 2. Remote http(s):// via netsec.SafeGetBytes (SSRF + DNS pinning + size cap).
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		data, dlRes, err := netsec.SafeGetBytes(ctx, trimmed, netsec.DownloadOptions{
			Policy:   d.cfg.MediaURLPolicy,
			MaxBytes: netsec.DefaultMaxRemoteBytes,
		})
		if err != nil {
			return nil, fmt.Errorf("msf/driver: download remote media: %w", err)
		}
		if len(data) == 0 {
			return nil, errors.New("msf/driver: remote media is empty")
		}
		digests, err := highway.StreamFileDigests(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		return &resolvedMediaInput{
			memBytes: data,
			header:   dlRes.HeaderBytes,
			fileName: explicitName,
			digests:  digests,
		}, nil
	}

	// 3. Local file (file:// or filesystem path) strictly validated via netsec.ResolveSafeLocalFile.
	safePath, err := netsec.ResolveSafeLocalFile(trimmed, d.cfg.LocalFilePolicy)
	if err != nil {
		return nil, fmt.Errorf("msf/driver: resolve local media: %w", err)
	}
	digests, err := highway.ComputeFileDigests(safePath, &highway.DigestOptions{
		IncludeSha1Blocks: true,
		MaxFileBytes:      highway.MaxFileBytes,
	})
	if err != nil {
		return nil, err
	}
	hdr, err := readFileHeader(safePath, 64)
	if err != nil {
		return nil, err
	}
	name := explicitName
	if name == "" {
		name = safePath
	}
	return &resolvedMediaInput{
		localPath: safePath,
		header:    hdr,
		fileName:  name,
		digests:   digests,
	}, nil
}

func readFileHeader(path string, maxBytes int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, maxBytes)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	return buf[:n], nil
}

func mediaKindFromElement(t model.ElementType) (highway.MediaKind, error) {
	switch t {
	case model.ElemImage:
		return highway.MediaKindImage, nil
	case model.ElemRecord:
		return highway.MediaKindRecord, nil
	case model.ElemVideo:
		return highway.MediaKindVideo, nil
	default:
		return "", fmt.Errorf("msf/driver: unsupported media element type %q", t)
	}
}

func buildNTV2UploadFileInfo(kind highway.MediaKind, src *resolvedMediaInput, el model.Element) highway.NTV2UploadFileInfo {
	ext := netsec.SniffImageExt(src.header)
	mime, _ := netsec.SafeInlineMIME(src.header, src.fileName)
	defaultExt := ".bin"
	switch kind {
	case highway.MediaKindImage:
		if ext != "" {
			defaultExt = ext
		} else {
			defaultExt = ".jpg"
		}
	case highway.MediaKindRecord:
		if mime == "audio/mpeg" {
			defaultExt = ".mp3"
		} else if mime == "audio/amr" {
			defaultExt = ".amr"
		} else {
			defaultExt = ".silk"
		}
	case highway.MediaKindVideo:
		defaultExt = ".mp4"
	}

	rawName := strings.TrimSpace(src.fileName)
	if rawName == "" {
		rawName = src.digests.MD5Hex + defaultExt
	}
	safeName := netsec.SanitizeFilename(rawName)

	info := highway.NTV2UploadFileInfo{
		FileSize: uint64(src.digests.Size),
		MD5Hex:   src.digests.MD5Hex,
		SHA1Hex:  src.digests.SHA1Hex,
		FileName: safeName,
		Width:    uint32(max(el.Width, 0)),
		Height:   uint32(max(el.Height, 0)),
		Original: true,
	}

	switch kind {
	case highway.MediaKindImage:
		info.HasPicFmt = true
		switch ext {
		case ".png":
			info.PicFormat = 1001
			if info.Width == 0 && info.Height == 0 && len(src.header) >= 24 {
				info.Width = binary.BigEndian.Uint32(src.header[16:20])
				info.Height = binary.BigEndian.Uint32(src.header[20:24])
			}
		case ".gif":
			info.PicFormat = 2000
			if info.Width == 0 && info.Height == 0 && len(src.header) >= 10 {
				info.Width = uint32(binary.LittleEndian.Uint16(src.header[6:8]))
				info.Height = uint32(binary.LittleEndian.Uint16(src.header[8:10]))
			}
		case ".webp":
			info.PicFormat = 1002
		case ".bmp":
			info.PicFormat = 1005
		default:
			info.PicFormat = 1000
		}
	case highway.MediaKindRecord:
		info.HasVoiceFmt = true
		if mime == "audio/mpeg" {
			info.VoiceFormat = 2
		} else {
			info.VoiceFormat = 1
		}
		if el.Duration > 0 {
			info.DurationSec = uint32(el.Duration)
		} else {
			info.DurationSec = 1
		}
	case highway.MediaKindVideo:
		info.HasVideoFmt = true
		info.VideoFormat = 2
		if el.Duration > 0 {
			info.DurationSec = uint32(el.Duration)
		} else {
			info.DurationSec = 1
		}
	}
	return info
}
