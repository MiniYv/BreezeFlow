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
	"strconv"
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
// checking the native sendMsg promise outcome and then recent history.
const sendEchoTimeout = 800 * time.Millisecond

// echoFallbackTimeout bounds the recentMsgs reconciliation used when the echo
// lags behind (a slow native send). It only runs for fingerprintable messages.
const echoFallbackTimeout = 2 * time.Second

// sendTextConfirmed fires a non-media send and returns the server message id
// from its onAddSendMsg echo. Elements without a stable identity match any self
// echo in the conversation as a last resort.
func (s *Service) sendTextConfirmed(ctx context.Context, chat int, peer string, elems []map[string]any) (string, error) {
	key := nativeElementKey(elems)
	waiter := s.registerEchoWaiter(chat, peer, key)
	defer s.unregisterEchoWaiter(waiter, chat, peer)

	// Filter fallback rows by send time instead of a pre-read snapshot: a slow
	// recentMsgs read can return rows committed after the send started.
	sendStart := time.Now().Unix()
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

	if reply.SendToken != "" {
		if out, aerr := s.awaitSendOutcome(ctx, reply.SendToken); aerr == nil && out.Done {
			if out.Err != "" {
				return "", fmt.Errorf("QQ sendMsg failed: %s", out.Err)
			}
			if out.Result != 0 {
				return "", fmt.Errorf("QQ rejected the message: result=%d %s", out.Result, out.ErrMsg)
			}
			return out.MsgID, nil
		}
	}
	if key != "" {
		// The echo can arrive after QQ accepted the message (a slow native send).
		// Reconcile from local history and keep listening for the late echo.
		return s.confirmSendByPoll(ctx, chat, peer, key, sendStart, waiter)
	}
	return "", fmt.Errorf("send not confirmed: no echo for unidentifiable message")
}

// sendOutcomeReply is the native sendMsg promise result recorded by goq after
// the fire-and-forget helper call; awaitSend blocks until it settles or times out.
type sendOutcomeReply struct {
	Done   bool   `json:"done"`
	Result int    `json:"result"`
	ErrMsg string `json:"errMsg"`
	MsgID  string `json:"msgId"`
	Err    string `json:"err"`
}

func (s *Service) awaitSendOutcome(ctx context.Context, token string) (sendOutcomeReply, error) {
	var out sendOutcomeReply
	err := s.Call("awaitSend", token).Do(ctx, &out)
	return out, err
}

// confirmSendByPoll reconciles a fingerprintable message from recent history.
// It never re-sends: the send already fired, this only confirms it landed.
func (s *Service) confirmSendByPoll(ctx context.Context, chat int, peer, key string, sendStart int64, waiter *echoWaiter) (string, error) {
	deadline := time.Now().Add(echoFallbackTimeout)
	var lastRows []videoSendRow
	var lastErr error
	for time.Now().Before(deadline) {
		// The history read can take seconds, so race it with the late echo.
		type readResult struct {
			rows []videoSendRow
			err  error
		}
		readCh := make(chan readResult, 1)
		readCtx, cancelRead := context.WithCancel(ctx)
		go func() {
			rows, err := s.videoRows(readCtx, chat, peer)
			readCh <- readResult{rows, err}
		}()
		var res readResult
		select {
		case id := <-waiter.ch:
			cancelRead()
			return id, nil
		case <-ctx.Done():
			cancelRead()
			return "", ctx.Err()
		case res = <-readCh:
			cancelRead()
		}
		lastRows, lastErr = res.rows, res.err
		if res.err == nil {
			if id := newestCompletedID(res.rows, key, sendStart); id != "" {
				return id, nil
			}
		}
		select {
		case id := <-waiter.ch:
			return id, nil
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(videoConfirmInterval):
		}
	}
	s.logSendPollFailure(chat, peer, key, sendStart, lastRows, lastErr)
	return "", fmt.Errorf("message commit not confirmed in local history")
}

// logSendPollFailure records candidate rows so a key or status mismatch is
// visible in the service log instead of only as a timeout error.
func (s *Service) logSendPollFailure(chat int, peer, key string, sendStart int64, rows []videoSendRow, readErr error) {
	if s.log == nil {
		return
	}
	if readErr != nil {
		s.log.Warnf("send poll failed: chat=%d peer=%s key=%q readErr=%v", chat, peer, key, readErr)
		return
	}
	s.log.Warnf("send poll failed: chat=%d peer=%s key=%q sendStart=%d rows=%d", chat, peer, key, sendStart, len(rows))
	for _, row := range rows {
		rowKey := stagedMessageKey(row.stagedMessage)
		ts, _ := strconv.ParseInt(row.MsgTime, 10, 64)
		s.log.Infof("send poll candidate msgId=%s sendType=%d sendStatus=%d key=%q msgTime=%d afterStart=%v",
			row.MsgID, row.SendType, row.SendStatus, rowKey, ts, ts >= sendStart)
	}
}

// newestCompletedID returns the server id of the newest self-sent message
// matching key that was committed at or after sendStart (unix seconds). Rows
// are oldest-first, so the last match is the newest. A new row may still report
// sendStatus != 2.
func newestCompletedID(rows []videoSendRow, key string, sendStart int64) string {
	var id string
	for _, row := range rows {
		if row.MsgID == "" || row.SendType != 1 || stagedMessageKey(row.stagedMessage) != key {
			continue
		}
		if ts, err := strconv.ParseInt(row.MsgTime, 10, 64); err != nil || ts < sendStart {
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
	uin := s.goqUIN
	s.echoMu.Unlock()
	if g != nil {
		g.SubscribeEvents(uin, s.handleEcho)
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
	// A keyed waiter claims first; only one waiter receives each echo.
	for _, w := range waiters {
		if w.key == "" || w.key != key {
			continue
		}
		select {
		case w.ch <- msg.MsgID:
			matched = true
		default:
		}
		if matched {
			break
		}
	}
	// Wildcard waiters (unknown elements) are the last resort. Delivering to a
	// single wildcard avoids two concurrent senders claiming the same echo.
	if !matched {
		for _, w := range waiters {
			if w.key != "" {
				continue
			}
			select {
			case w.ch <- msg.MsgID:
				matched = true
			default:
			}
			break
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
