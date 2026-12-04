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
	ts    int64
}

// convKey identifies a conversation for echo pairing.
type convKey struct {
	group int64
	peer  int64
}

func (e *Engine) rememberMessage(ev model.Event, payload map[string]any) {
	if e.st == nil {
		return
	}
	id := ev.MessageID()
	rec := model.MessageRecord{
		MessageID: id,
		Namespace: ev.MessageNamespace(),
		GroupID:   ev.GroupID,
		PeerID:    ev.PeerID,
		UserID:    ev.UserID,
		Seq:       ev.CanonicalSeq(),
		Time:      ev.Time.Unix(),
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
	e.syntheticSends[res.MessageID] = sentMemo{group: req.GroupID, peer: req.PeerID, ts: nowUnix()}
	if len(e.syntheticSends) > 128 {
		e.syntheticSends = map[int32]sentMemo{}
	}
	// The echo often arrives before this point, so a seq waiting unclaimed in
	// this conversation is taken now instead of never.
	key := convKey{group: req.GroupID, peer: req.PeerID}
	if waiting := e.pendingEcho[key]; len(waiting) > 0 {
		seq := waiting[0]
		e.pendingEcho[key] = waiting[1:]
		rec.Seq = seq
		if err := e.st.PutMessage(rec); err == nil {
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
	e.mu.Lock()
	var id int32
	for cand, memo := range e.syntheticSends {
		if memo.group == key.group && memo.peer == key.peer {
			id = cand
			break
		}
	}
	if id == 0 {
		// No send is registered yet; keep the seq for the reply that is about to
		// arrive instead of dropping it.
		e.pendingEcho[key] = append(e.pendingEcho[key], ev.Seq)
		if len(e.pendingEcho[key]) > 8 {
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
		e.log.Warnf("update sent seq %d: %v", id, err)
	}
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
