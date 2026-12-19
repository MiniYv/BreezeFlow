package driver

import (
	"strings"
	"sync"

	"obrt/internal/model"
	"obrt/internal/msf/ams"
	"obrt/internal/msf/state"
	"obrt/internal/protocol/msf/codec"
)

const defaultResIDPeerCap = 1000

// Peer identifies a private (C2C) or group conversation target for MSF operations.
type Peer struct {
	ChatType state.ChatType
	GroupID  int64
	UserID   int64
	UserUID  string
}

// GroupPeer constructs a group Peer target.
func GroupPeer(groupID int64) Peer {
	return Peer{
		ChatType: state.ChatTypeGroup,
		GroupID:  groupID,
	}
}

// PrivatePeer constructs a private (C2C) Peer target.
func PrivatePeer(userID int64) Peer {
	return Peer{
		ChatType: state.ChatTypePrivate,
		UserID:   userID,
	}
}

// PeerFromSendRequest adapts a BreezeFlow model.SendRequest into a driver Peer.
func PeerFromSendRequest(req model.SendRequest) Peer {
	if req.GroupID > 0 {
		return GroupPeer(req.GroupID)
	}
	return PrivatePeer(req.PeerID)
}

// IsGroup reports whether p addresses a group conversation.
func (p Peer) IsGroup() bool {
	if p.ChatType == state.ChatTypeGroup {
		return true
	}
	if p.ChatType == state.ChatTypePrivate {
		return false
	}
	return p.GroupID > 0
}

func (p Peer) normalize() Peer {
	if p.IsGroup() {
		p.ChatType = state.ChatTypeGroup
		if p.GroupID <= 0 && p.UserID > 0 {
			p.GroupID = p.UserID
		}
	} else {
		p.ChatType = state.ChatTypePrivate
		if p.UserID <= 0 && p.GroupID > 0 {
			p.UserID = p.GroupID
		}
	}
	p.UserUID = strings.TrimSpace(p.UserUID)
	return p
}

func (p Peer) peerID() int64 {
	if p.IsGroup() {
		return p.GroupID
	}
	return p.UserID
}

type resIDPeerNode struct {
	resID string
	peer  Peer
	prev  *resIDPeerNode
	next  *resIDPeerNode
}

// resIDPeerStore is a concurrency-safe bounded LRU mapping merged-forward resIDs
// back to the originating Peer so GetForward can supply the right peer UID.
type resIDPeerStore struct {
	mu      sync.Mutex
	maxCap  int
	entries map[string]*resIDPeerNode
	head    *resIDPeerNode
	tail    *resIDPeerNode
}

func newResIDPeerStore(maxCap int) *resIDPeerStore {
	if maxCap < 1 {
		maxCap = defaultResIDPeerCap
	}
	return &resIDPeerStore{
		maxCap:  maxCap,
		entries: make(map[string]*resIDPeerNode),
	}
}

func (s *resIDPeerStore) remember(resID string, peer Peer) {
	key := strings.TrimSpace(resID)
	if key == "" {
		return
	}
	peer = peer.normalize()

	s.mu.Lock()
	defer s.mu.Unlock()

	if node, ok := s.entries[key]; ok {
		node.peer = peer
		s.moveToTailLocked(node)
		return
	}
	node := &resIDPeerNode{resID: key, peer: peer}
	s.entries[key] = node
	s.pushTailLocked(node)
	for len(s.entries) > s.maxCap {
		oldest := s.head
		if oldest == nil {
			break
		}
		s.unlinkLocked(oldest)
		delete(s.entries, oldest.resID)
	}
}

func (s *resIDPeerStore) get(resID string) (Peer, bool) {
	key := strings.TrimSpace(resID)
	if key == "" {
		return Peer{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	node, ok := s.entries[key]
	if !ok {
		return Peer{}, false
	}
	s.moveToTailLocked(node)
	return node.peer, true
}

func (s *resIDPeerStore) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = make(map[string]*resIDPeerNode)
	s.head = nil
	s.tail = nil
}

func (s *resIDPeerStore) pushTailLocked(n *resIDPeerNode) {
	n.prev = s.tail
	n.next = nil
	if s.tail != nil {
		s.tail.next = n
	} else {
		s.head = n
	}
	s.tail = n
}

func (s *resIDPeerStore) unlinkLocked(n *resIDPeerNode) {
	if n.prev != nil {
		n.prev.next = n.next
	} else {
		s.head = n.next
	}
	if n.next != nil {
		n.next.prev = n.prev
	} else {
		s.tail = n.prev
	}
	n.prev = nil
	n.next = nil
}

func (s *resIDPeerStore) moveToTailLocked(n *resIDPeerNode) {
	if s.tail == n {
		return
	}
	s.unlinkLocked(n)
	s.pushTailLocked(n)
}

func (d *Driver) handleInboundFrame(lcGen, connGen uint64, frame ams.Frame) {
	d.pushMu.Lock()
	defer d.pushMu.Unlock()
	d.processInboundFrameLocked(lcGen, connGen, frame)
}

func (d *Driver) processInboundFrameLocked(lcGen, connGen uint64, frame ams.Frame) {
	if d.lifecycleGen.Load() != lcGen || d.activeGen.Load() != connGen {
		return
	}
	if !isPushCmd(frame.Cmd) {
		return
	}
	if _, _, err := d.dispatchInboundPushLocked(frame.Body); err != nil && d.log != nil {
		d.log.Warnf("msf inbound push decode failed (cmd=%s): %v", frame.Cmd, err)
	}
}

// dispatchInboundPushLocked executes the strict 9-step inbound push transaction:
//  1. codec.DecodeInboundPush(body, selfUIN, uidMap)
//  2. Persist observed UIDBindings into state.UidMap
//  3. Deduplicate via state.SeenEventDeduper
//  4. Remap reply segment ReplySeq -> ReplyMsgID via state.MessageStore
//  5. Remember message in state.MessageStore (allocating/reusing positive 32-bit MessageID)
//  6. Register InboundMediaRefs (and media elements) into state.MediaTokenStore
//  7. Remap recall / targetMsg references to MessageID (and MarkDeleted on recall)
//  8. Remember friend/group requests into state.RequestStore
//  9. Emit the normalized model.Event to EventSink
func (d *Driver) dispatchInboundPushLocked(body []byte) (*model.Event, bool, error) {
	selfUIN := d.SelfUIN()

	// Step 1: Pure decode of OlPushService.MsgPush / MsgPushService.PushMsg.
	res, err := codec.DecodeInboundPush(body, selfUIN, d.uidMap)
	if err != nil || res == nil {
		return nil, false, err
	}

	// Step 2: Persist UID <-> UIN bindings into UidMap before any downstream lookup.
	for _, b := range res.UIDBindings {
		d.uidMap.Remember(b.UIN, b.UID)
	}

	// Step 3: Deduplicate via bounded LRU SeenEventDeduper.
	if res.DedupKey != "" && d.seenDeduper.Seen(res.DedupKey) {
		return nil, false, nil
	}

	ev := res.Event.Clone()

	// Determine chat context for message/reply/media indexing.
	chatType := state.ChatTypePrivate
	peerID := ev.PeerID
	peerUID := ""
	if ev.Kind == model.KindGroupMessage || (res.Message != nil && (res.Message.MsgType == 82 || res.Message.GroupID > 0)) {
		chatType = state.ChatTypeGroup
		if ev.GroupID > 0 {
			peerID = ev.GroupID
		}
	} else if res.Message != nil {
		if res.IsSelf {
			peerUID = res.Message.ToUID
		} else {
			peerUID = res.Message.FromUID
		}
	}

	// Step 4: Remap reply segments (ReplySeq -> ReplyMsgID) and record forward resIDs.
	d.remapInboundElements(&ev, chatType, peerID, peerUID)

	// Step 5: Remember inbound message in MessageStore to allocate/reuse monotonic 32-bit MessageID.
	if res.Message != nil {
		msgTime := res.Message.MsgTime
		if msgTime <= 0 {
			msgTime = ev.Time.Unix()
		}
		stored := d.msgStore.Remember(state.StoredMessage{
			ChatType:   chatType,
			PeerID:     peerID,
			PeerUID:    peerUID,
			MsgSeq:     res.Message.MsgSeq,
			MsgRandom:  int64(res.Message.MsgRandom),
			MsgUID:     res.Message.MsgUID,
			MsgTime:    msgTime,
			SenderUIN:  res.Message.FromUIN,
			SenderUID:  res.Message.FromUID,
			SenderNick: res.Message.SenderNickname,
			Payload:    ev.Clone(),
		})
		ev.ClientSeq = int64(stored.MessageID)

		// Step 6: Register InboundMediaRefs (internal unsigned NTV2 URLs) and media elements
		// into MediaTokenStore without leaking unsigned NTV2 URLs into external segments.
		d.registerInboundMedia(res.Message, &ev, chatType, peerID, peerUID)
	}

	// Step 7: Remap recall & targetMsg (reaction/essence) references to MessageID.
	if res.Recall != nil {
		rcChatType := state.ChatType(res.Recall.ChatType)
		var (
			stored state.StoredMessage
			found  bool
		)
		if res.Recall.MsgUID != "" {
			stored, found = d.msgStore.GetByUID(res.Recall.MsgUID)
		}
		if !found && res.Recall.MsgSeq > 0 {
			stored, found = d.msgStore.GetBySeq(rcChatType, res.Recall.PeerID, res.Recall.MsgSeq)
		}
		if found {
			d.msgStore.MarkDeleted(stored.MessageID)
			ev.ClientSeq = int64(stored.MessageID)
			if ev.UserID <= 0 && stored.SenderUIN > 0 {
				ev.UserID = stored.SenderUIN
			}
			if ev.Seq <= 0 && stored.MsgSeq > 0 {
				ev.Seq = stored.MsgSeq
			}
		} else if res.Recall.MsgUID != "" {
			d.msgStore.MarkDeletedByKey(res.Recall.MsgUID)
		}
	}

	if res.TargetMsg != nil {
		tmChatType := state.ChatType(res.TargetMsg.ChatType)
		if stored, ok := d.msgStore.GetBySeq(tmChatType, res.TargetMsg.PeerID, res.TargetMsg.MsgSeq); ok {
			ev.ClientSeq = int64(stored.MessageID)
			if ev.UserID <= 0 && stored.SenderUIN > 0 {
				ev.UserID = stored.SenderUIN
			}
		}
	}

	// Step 8: Persist pending friend/group requests into RequestStore.
	if res.Request != nil {
		d.reqStore.Remember(state.StoredRequest{
			Kind:       state.RequestKind(res.Request.Kind),
			SubType:    state.GroupRequestSubType(res.Request.SubType),
			Flag:       res.Request.Flag,
			GroupID:    res.Request.GroupID,
			UserID:     res.Request.UserID,
			UserUID:    res.Request.UserUID,
			InvitorID:  res.Request.InvitorID,
			InvitorUID: res.Request.InvitorUID,
			Comment:    res.Request.Comment,
			ReqSeq:     res.Request.ReqSeq,
			EventType:  int(res.Request.EventType),
			Time:       res.Request.Time,
		})
	}

	// Step 9: Emit normalized model.Event to upper layer.
	d.enqueueEventSink(ev)
	return &ev, true, nil
}

func (d *Driver) remapInboundElements(ev *model.Event, chatType state.ChatType, peerID int64, peerUID string) {
	if ev == nil || len(ev.Elements) == 0 {
		return
	}
	for i := range ev.Elements {
		el := &ev.Elements[i]
		switch el.Type {
		case model.ElemReply:
			if el.ReplySeq > 0 && el.ReplyMsgID == 0 {
				if target, ok := d.msgStore.GetBySeq(chatType, peerID, el.ReplySeq); ok {
					el.ReplyMsgID = target.MessageID
					if el.ReplySender == 0 && target.SenderUIN > 0 {
						el.ReplySender = target.SenderUIN
					}
				}
			}
		case model.ElemForward:
			if strings.TrimSpace(el.FileID) != "" {
				var p Peer
				if chatType == state.ChatTypeGroup {
					p = GroupPeer(peerID)
				} else {
					p = Peer{ChatType: state.ChatTypePrivate, UserID: peerID, UserUID: peerUID}
				}
				d.resIDPeers.remember(el.FileID, p)
			}
		}
	}
}

func (d *Driver) registerInboundMedia(parsed *codec.ParsedCommonMessage, ev *model.Event, chatType state.ChatType, peerID int64, peerUID string) {
	if parsed == nil || ev == nil {
		return
	}
	registeredElems := make(map[int]struct{}, len(parsed.MediaRefs))
	for _, ref := range parsed.MediaRefs {
		var el model.Element
		if ref.ElemIndex >= 0 && ref.ElemIndex < len(ev.Elements) {
			el = ev.Elements[ref.ElemIndex]
			registeredElems[ref.ElemIndex] = struct{}{}
		}
		fileKey := firstNonEmptyStr(ref.FileID, ref.MD5, el.FileID, ref.UnsignedURL)
		if fileKey == "" {
			continue
		}
		d.mediaTokens.Remember(state.MediaTokenEntry{
			FileKey:  fileKey,
			FileUUID: firstNonEmptyStr(ref.FileID, el.FileID),
			FileID:   firstNonEmptyStr(el.FileID, ref.FileID),
			URL:      firstNonEmptyStr(ref.UnsignedURL, el.URL),
			FileName: el.Name,
			FileSize: el.Size,
			MD5:      ref.MD5,
			ChatType: chatType,
			PeerID:   peerID,
			PeerUID:  peerUID,
			Kind:     string(el.Type),
		})
	}

	for idx, el := range ev.Elements {
		if _, done := registeredElems[idx]; done {
			continue
		}
		switch el.Type {
		case model.ElemImage, model.ElemRecord, model.ElemVideo, model.ElemFile:
			fileKey := firstNonEmptyStr(el.FileID, el.URL, el.Name)
			if fileKey == "" {
				continue
			}
			d.mediaTokens.Remember(state.MediaTokenEntry{
				FileKey:  fileKey,
				FileUUID: el.FileID,
				FileID:   el.FileID,
				URL:      el.URL,
				FileName: el.Name,
				FileSize: el.Size,
				ChatType: chatType,
				PeerID:   peerID,
				PeerUID:  peerUID,
				Kind:     string(el.Type),
			})
		}
	}
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
