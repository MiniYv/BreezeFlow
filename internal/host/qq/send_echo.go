package qq

// send_echo.go — non-media send confirmation via the onAddSendMsg listener echo.
//
// The goq sendMsg atom is fire-and-forget now, so a text send returns before
// QQ commits it. The commit is observed through the onAddSendMsg event stream,
// which is delivered by the kernel listener (not the promise-await chain), so it
// arrives at native send time. The waiter here matches that echo to the send by
// conversation and element identity, and returns the server message id the
// recall path needs.

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// echoKey identifies one conversation for echo routing.
type echoKey struct {
	chat int
	peer string
}

// echoWaiter is one in-flight send waiting for its onAddSendMsg echo.
type echoWaiter struct {
	key string // nativeElementKey identity of the sent elements; "" matches any self echo
	ch  chan string
}

// sendEchoTimeout bounds how long a non-media send waits for the echo before
// falling back. The echo trails the native commit by roughly the kernel send
// time (measured 150-300ms, occasionally higher), so 800ms covers the normal
// jitter and only truly stalled sends hit the recentMsgs fallback.
const sendEchoTimeout = 800 * time.Millisecond

// echoFallbackTimeout bounds the recentMsgs reconciliation used when the echo
// lags behind (a slow native send). It only runs for fingerprintable messages.
const echoFallbackTimeout = 2 * time.Second

// sendTextConfirmed fires a non-media send and returns the server message id
// from its onAddSendMsg echo. A message whose elements are not fingerprintable
// (reply/market-face/custom-face) matches any self echo in the conversation
// instead, so it is still confirmed without a recentMsgs poll.
func (s *Service) sendTextConfirmed(ctx context.Context, chat int, peer string, elems []map[string]any) (string, error) {
	key := nativeElementKey(elems)
	waiter := s.registerEchoWaiter(chat, peer, key)
	defer s.unregisterEchoWaiter(waiter, chat, peer)

	var reply sendReply
	if err := s.Call("sendMsg", chat, peer, elems).Do(ctx, &reply); err != nil {
		return "", err
	}
	if reply.Result != 0 {
		return "", fmt.Errorf("QQ rejected the message: result=%d %s", reply.Result, reply.ErrMsg)
	}

	wait := sendEchoTimeout
	if key == "" {
		// Unidentifiable elements are rare; give them the media-style window.
		wait = echoFallbackTimeout
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case id := <-waiter.ch:
		return id, nil
	case <-ctx.Done():
		return "", ctx.Err()
	case <-timer.C:
	}

	if key != "" {
		// The echo can arrive after QQ accepted the message (a slow native send).
		// Reconcile from the local database so a committed message is not reported
		// as a failure the caller would then retry into a duplicate.
		return s.confirmSendByPoll(ctx, chat, peer, key)
	}
	return "", fmt.Errorf("send not confirmed: no echo for unidentifiable message")
}

// confirmSendByPoll reconciles a fingerprintable message from recent history.
// It never re-sends: the send already fired, this only confirms it landed. No
// baseline is needed because the message committed before the echo timeout, so
// the newest row matching the key is the just-sent message.
func (s *Service) confirmSendByPoll(ctx context.Context, chat int, peer, key string) (string, error) {
	deadline := time.Now().Add(echoFallbackTimeout)
	for time.Now().Before(deadline) {
		rows, err := s.videoRows(ctx, chat, peer)
		if err == nil {
			if id := newestCompletedID(rows, key); id != "" {
				return id, nil
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(videoConfirmInterval):
		}
	}
	return "", fmt.Errorf("message commit not confirmed in local history")
}

// newestCompletedID returns the server id of the newest self-sent completed
// message matching key. Rows are oldest-first, so the last match is the newest.
func newestCompletedID(rows []videoSendRow, key string) string {
	var id string
	for _, row := range rows {
		if row.MsgID == "" || row.SendType != 1 || row.SendStatus != 2 || stagedMessageKey(row.stagedMessage) != key {
			continue
		}
		id = row.MsgID
	}
	return id
}

// registerEchoWaiter installs a waiter for the next commit in this conversation.
func (s *Service) registerEchoWaiter(chat int, peer, key string) *echoWaiter {
	s.ensureEchoSubscription()
	w := &echoWaiter{key: key, ch: make(chan string, 1)}
	ek := echoKey{chat: chat, peer: peer}
	s.echoMu.Lock()
	if s.echoWaiters == nil {
		s.echoWaiters = make(map[echoKey][]*echoWaiter)
	}
	s.echoWaiters[ek] = append(s.echoWaiters[ek], w)
	s.echoMu.Unlock()
	return w
}

func (s *Service) unregisterEchoWaiter(w *echoWaiter, chat int, peer string) {
	ek := echoKey{chat: chat, peer: peer}
	s.echoMu.Lock()
	list := s.echoWaiters[ek]
	for i, x := range list {
		if x == w {
			s.echoWaiters[ek] = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(s.echoWaiters[ek]) == 0 {
		delete(s.echoWaiters, ek)
	}
	s.echoMu.Unlock()
}

// ensureEchoSubscription wires the Service into the goq event stream once. The
// goq client is a shared singleton, so every Service observes the same events;
// the waiter key disambiguates whose echo each one is.
func (s *Service) ensureEchoSubscription() {
	s.echoMu.Lock()
	if s.echoSubbed {
		s.echoMu.Unlock()
		return
	}
	s.echoSubbed = true
	g := s.goq
	s.echoMu.Unlock()
	if g != nil {
		g.SubscribeEvents(s.handleEcho)
	}
}

// handleEcho routes one onAddSendMsg event to any waiter that matches it. The
// onAddSendMsg record has no reliable sendStatus field (it is absent, so it
// reads 0), so matching is by conversation + element identity only; onAddSendMsg
// is by definition a self-sent message.
func (s *Service) handleEcho(ev RawEvent) {
	if ev.Name != "onAddSendMsg" {
		return
	}
	msg, ok := parseEchoMessage(ev.Payload)
	if !ok || msg.MsgID == "" {
		return
	}
	key := stagedMessageKey(msg)
	ek := echoKey{chat: msg.ChatType, peer: msg.PeerUID}
	s.echoMu.Lock()
	waiters := s.echoWaiters[ek]
	s.echoMu.Unlock()
	if len(waiters) == 0 {
		return
	}
	matched := false
	for _, w := range waiters {
		if w.key != "" && w.key != key {
			continue
		}
		select {
		case w.ch <- msg.MsgID:
			matched = true
		default:
		}
	}
	// Diagnostic: log every onAddSendMsg with a pending waiter so a key mismatch
	// is visible in obrtd.log instead of surfacing as a silent 400ms timeout.
	if !matched && s.log != nil {
		s.log.Infof("send echo unmatched: chat=%d peer=%s sendType=%d sendStatus=%d key=%q msgId=%s",
			msg.ChatType, msg.PeerUID, msg.SendType, msg.SendStatus, key, msg.MsgID)
		for _, w := range waiters {
			s.log.Infof("send echo waiter key=%q", w.key)
		}
	}
}

// parseEchoMessage decodes the onAddSendMsg argument array into a stagedMessage.
// The callback payload is a JSON array whose first element is the message
// record; some builds push the bare record, so both shapes are accepted.
func parseEchoMessage(payload []byte) (stagedMessage, bool) {
	var msg stagedMessage
	var arr []json.RawMessage
	if json.Unmarshal(payload, &arr) == nil && len(arr) > 0 {
		if json.Unmarshal(arr[0], &msg) == nil {
			return msg, true
		}
	}
	if json.Unmarshal(payload, &msg) == nil {
		return msg, true
	}
	return stagedMessage{}, false
}
