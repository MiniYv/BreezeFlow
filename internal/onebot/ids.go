package onebot

import (
	"encoding/json"

	"obrt/internal/model"
)

type statusData struct {
	Online bool  `json:"online"`
	Good   bool  `json:"good"`
	Time   int64 `json:"time"`
}

// sentMemo links a placeholder record id to its conversation, so the listener
// echo can rewrite the seq with QQ's real value.
type sentMemo struct {
	group int64
	peer  int64
	text  string
	ts    int64
}

type pendingEchoRef struct {
	seq  int64
	text string
}

// convKey identifies a conversation for echo pairing.
type convKey struct {
	group int64
	peer  int64
}

// maxSeqIDs bounds the seq -> message_id map. It only serves recent recall and
// echo pairing, so a full reset on overflow is fine.
const maxSeqIDs = 16384

// putSeqID records a seq -> message_id mapping, resetting the map once it grows
// past maxSeqIDs. Caller holds e.mu.
func (e *Engine) putSeqID(seq int64, id int32) {
	if len(e.seqIDs) >= maxSeqIDs {
		e.seqIDs = make(map[int64]int32)
	}
	e.seqIDs[seq] = id
}

func (e *Engine) rememberMessage(ev model.Event, payload map[string]any) {
	if e.st == nil {
		return
	}
	id := ev.MessageID()
	rec := model.MessageRecord{
		MessageID:   id,
		Namespace:   ev.MessageNamespace(),
		GroupID:     ev.GroupID,
		PeerID:      ev.PeerID,
		UserID:      ev.UserID,
		Seq:         ev.CanonicalSeq(),
		ServerMsgID: ev.ServerMsgID,
		Time:        ev.Time.Unix(),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		if e.log != nil {
			e.log.Warnf("remember message: marshal payload: %v", err)
		}
		return
	}
	rec.Payload = raw
	if err := e.st.PutMessage(rec); err != nil && e.log != nil {
		e.log.Warnf("remember message %d: %v", id, err)
	}
}

func (e *Engine) rememberForward(req model.ForwardRequest, res model.SendResult) {
	if e.st == nil || res.MessageID == 0 || res.ServerMsgID == "" || res.ForwardResid == "" {
		return
	}
	namespace := model.NSGroup
	session := req.GroupID
	payload := map[string]any{
		"message_id":  res.MessageID,
		"message_seq": res.Seq,
		"message":     []any{map[string]any{"type": "forward", "data": map[string]any{"id": res.ForwardResid}}},
		"raw_message": "[CQ:forward,id=" + res.ForwardResid + "]",
		"font":        0,
		"user_id":     e.SelfID(),
		"time":        nowUnix(),
	}
	if req.GroupID > 0 {
		payload["message_type"] = "group"
		payload["sub_type"] = "normal"
		payload["group_id"] = req.GroupID
		payload["sender"] = map[string]any{"user_id": e.SelfID(), "nickname": e.Login().Nickname, "card": "", "role": "member", "sex": "unknown", "age": 0}
		payload["anonymous"] = nil
	} else {
		namespace = model.NSPrivateSent
		session = req.PeerID
		payload["message_type"] = "private"
		payload["sub_type"] = "friend"
		payload["target_id"] = req.PeerID
		payload["sender"] = map[string]any{"user_id": e.SelfID(), "nickname": e.Login().Nickname, "sex": "unknown", "age": 0}
	}
	id := model.MessageID(res.Seq, session, namespace)
	payload["message_id"] = id
	encoded, err := json.Marshal(payload)
	if err != nil {
		return
	}
	if err := e.st.PutMessage(model.MessageRecord{
		MessageID: id, Namespace: namespace, GroupID: req.GroupID, PeerID: req.PeerID,
		UserID: e.SelfID(), Seq: res.Seq, ServerMsgID: res.ServerMsgID,
		Time: nowUnix(), Payload: encoded,
	}); err != nil && e.log != nil {
		e.log.Warnf("remember forward %d: %v", id, err)
	}
}

func (e *Engine) rememberSent(req model.SendRequest, res model.SendResult, payload map[string]any) {
	if e.st == nil {
		return
	}
	rec := model.MessageRecord{
		MessageID: res.MessageID,
		Namespace: model.NSGroup,
		GroupID:   req.GroupID,
		PeerID:    req.PeerID,
		UserID:    e.SelfID(),
		Seq:       res.Seq,
		Payload:   nil,
	}
	if req.GroupID == 0 {
		rec.Namespace = model.PrivateNamespace(true, false)
	}
	if payload != nil {
		if raw, err := json.Marshal(payload); err == nil {
			rec.Payload = raw
		}
	}
	rec.Time = nowUnix()
	if err := e.st.PutMessage(rec); err != nil && e.log != nil {
		e.log.Warnf("remember sent message %d: %v", res.MessageID, err)
	}
	// Remember the placeholder so the echo can rewrite it with QQ's real seq.
	e.mu.Lock()
	e.syntheticSends[res.MessageID] = sentMemo{group: req.GroupID, peer: req.PeerID, text: plainOf(req.Elements), ts: nowUnix()}
	if len(e.syntheticSends) > 128 {
		e.syntheticSends = map[int32]sentMemo{}
	}
	// The echo often arrives before this point, so a seq waiting unclaimed in
	// this conversation is taken now instead of never.
	key := convKey{group: req.GroupID, peer: req.PeerID}
	match := -1
	for i, echo := range e.pendingEcho[key] {
		if echo.text != plainOf(req.Elements) {
			continue
		}
		if match != -1 {
			match = -2
			break
		}
		match = i
	}
	if match >= 0 {
		echo := e.pendingEcho[key][match]
		e.pendingEcho[key] = append(e.pendingEcho[key][:match], e.pendingEcho[key][match+1:]...)
		rec.Seq = echo.seq
		if err := e.st.PutMessage(rec); err == nil {
			e.putSeqID(echo.seq, res.MessageID)
			delete(e.syntheticSends, res.MessageID)
		}
	}
	e.mu.Unlock()
}

// updateSentSeq rewrites the placeholder seq of the newest still-synthetic send
// in the echo's conversation. The echo can beat the send reply, so the pairing
// cannot rely on ordering between the two calls.
func (e *Engine) updateSentSeq(ev model.Event) {
	if ev.Seq <= 0 || e.st == nil {
		return
	}
	key := convKey{group: ev.GroupID, peer: ev.PeerID}
	text := plainOf(ev.Elements)
	e.mu.Lock()
	var id int32
	for cand, memo := range e.syntheticSends {
		if memo.group != key.group || memo.peer != key.peer || memo.text != text {
			continue
		}
		if id != 0 {
			id = -1
			break
		}
		id = cand
	}
	if id <= 0 {
		// No unique send is registered yet; defer instead of pairing another message.
		e.pendingEcho[key] = append(e.pendingEcho[key], pendingEchoRef{seq: ev.Seq, text: text})
		if len(e.pendingEcho[key]) > 32 {
			e.pendingEcho[key] = e.pendingEcho[key][1:]
		}
		e.mu.Unlock()
		return
	}
	delete(e.syntheticSends, id)
	e.mu.Unlock()

	rec, ok := e.lookupMessage(id)
	if !ok {
		return
	}
	rec.Seq = ev.Seq
	if err := e.st.PutMessage(rec); err != nil && e.log != nil {
		e.log.Warnf("update sent seq %d: %v", ev.Seq, err)
	}
	e.mu.Lock()
	e.putSeqID(ev.Seq, id)
	e.mu.Unlock()
}

// recentSynthetic lists candidate ids of sends in a conversation whose stored
// seq still looks like the local placeholder.
func (e *Engine) recentSynthetic(group, peer int64) []int32 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	var out []int32
	for id, memo := range e.syntheticSends {
		if memo.group == group && memo.peer == peer {
			out = append(out, id)
		}
	}
	return out
}
func (e *Engine) lookupMessage(id int32) (model.MessageRecord, bool) {
	if e.st == nil {
		return model.MessageRecord{}, false
	}
	rec, err := e.st.GetMessage(id)
	if err != nil {
		return model.MessageRecord{}, false
	}
	return rec, true
}
