package manager

// events.go turns QQ's own listener notifications into runtime events.
//

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"obrt/internal/host/qq"
	"obrt/internal/model"
)

// ntElement is one element of a message. Only the fields that carry text or a
// recognisable payload are declared; QQ sends dozens of element kinds and an
// unknown one must not spoil the rest of the record.
type ntElement struct {
	ElementType int    `json:"elementType"`
	ElementID   string `json:"elementId"`
	Text        *struct {
		Content string `json:"content"`
		// QQ encodes an @ inside a text element: atType 1 is everyone, 2 is a
		// person, and the target id rides in atUid (uin) and atNtUid (uid).
		// Without these the mention collapses to its "@name" caption.
		AtType  int    `json:"atType"`
		AtUid   string `json:"atUid"`
		AtNtUid string `json:"atNtUid"`
	} `json:"textElement"`
	Face *struct {
		FaceIndex int    `json:"faceIndex"`
		FaceText  string `json:"faceText"`
	} `json:"faceElement"`
	Pic *struct {
		FileName       string `json:"fileName"`
		FileSize       string `json:"fileSize"`
		Width          int64  `json:"picWidth"`
		Height         int64  `json:"picHeight"`
		SourcePath     string `json:"sourcePath"`
		MD5            string `json:"md5HexStr"`
		FileUUID       string `json:"fileUuid"`
		TransferStatus int    `json:"transferStatus"`
	} `json:"picElement"`
	Ptt *struct {
		Duration   int64  `json:"duration"`
		FilePath   string `json:"filePath"`
		MD5        string `json:"md5HexStr"`
		FileSize   string `json:"fileSize"`
		FormatType int64  `json:"formatType"`
		FileUUID   string `json:"fileUuid"`
		FileID     int64  `json:"fileId"`
	} `json:"pttElement"`
	Video *struct {
		FileName string `json:"fileName"`
		FileSize string `json:"fileSize"`
		Duration int64  `json:"fileTime"`
		FilePath string `json:"filePath"`
	} `json:"videoElement"`
	File *struct {
		FileName string `json:"fileName"`
		FileSize string `json:"fileSize"`
		FileUUID string `json:"fileUuid"`
		FilePath string `json:"filePath"`
	} `json:"fileElement"`
	Gray *ntGray `json:"grayTipElement"`
	Ark  *struct {
		BytesData string `json:"bytesData"`
	} `json:"arkElement"`
	MultiForward *struct {
		XMLContent string `json:"xmlContent"`
		ResID      string `json:"resId"`
		FileName   string `json:"fileName"`
	} `json:"multiForwardMsgElement"`
	StructLongMsg json.RawMessage `json:"structLongMsgElement"`
	// Reply carries the quoted message; QQ uses elementType 7 for it.
	Reply *struct {
		ReplayMsgSeq        string `json:"replayMsgSeq"`
		SourceMsgIDInRecord string `json:"sourceMsgIdInRecords"`
		SourceMsgText       string `json:"sourceMsgText"`
		SenderUID           string `json:"senderUidStr"`
	} `json:"replyElement"`
}

// ntGray is the system record QQ attaches to a conversation instead of a message:
// a recall, a poke, a mute notice, a member change.
type ntGray struct {
	SubElementType int `json:"subElementType"`
	Revoke         *struct {
		OperatorUID       string `json:"operatorUid"`
		OperatorNick      string `json:"operatorNick"`
		OrigMsgSenderUID  string `json:"origMsgSenderUid"`
		OrigMsgSenderNick string `json:"origMsgSenderNick"`
	} `json:"revokeElement"`
	JSON *struct {
		BusiID  string `json:"busiId"`
		JSONStr string `json:"jsonStr"`
	} `json:"jsonGrayTipElement"`
	XML *struct {
		BusiID  string `json:"busiId"`
		TemplID string `json:"templId"`
		Content string `json:"content"`
	} `json:"xmlElement"`
	Group *struct {
		Type      int    `json:"type"`
		GroupName string `json:"groupName"`
		MemberUID string `json:"memberUid"`
		AdminUID  string `json:"adminUid"`
		ShutUp    *struct {
			Duration string `json:"duration"`
			Member   struct {
				UID string `json:"uid"`
			} `json:"member"`
			Admin struct {
				UID string `json:"uid"`
			} `json:"admin"`
		} `json:"shutUp"`
	} `json:"groupElement"`
}

// ntMsg is the part of a message record this runtime uses.
type ntRecord struct {
	MsgID string `json:"msgId"`
	// Elements are kept raw: the bridge's serializer collapses deep payloads to
	// the literal "[deep]", so strict element decoding here would make the whole
	// message unmarshal fail and drop ordinary replies.
	Elements []json.RawMessage `json:"elements"`
}

type ntMsg struct {
	MsgID      string `json:"msgId"`
	MsgSeq     string `json:"msgSeq"`
	MsgTime    string `json:"msgTime"`
	ChatType   int    `json:"chatType"`
	MsgType    int    `json:"msgType"`
	SendType   int    `json:"sendType"`
	SubMsgType int    `json:"subMsgType"`

	PeerUID   string `json:"peerUid"`
	PeerUin   string `json:"peerUin"`
	PeerName  string `json:"peerName"`
	SenderUID string `json:"senderUid"`
	SenderUin string `json:"senderUin"`

	SendNickName   string `json:"sendNickName"`
	SendMemberName string `json:"sendMemberName"`

	Elements []ntElement `json:"elements"`
	// Records carries the quoted messages a reply element points at; QQ keeps
	// their full element payload here, so a quoted forward's resid is recoverable.
	Records []ntRecord `json:"records"`
}

func bridgeRetryDelay(failures int) time.Duration {
	d := 4 * time.Second
	if failures >= 2 {
		d = 8 * time.Second
	}
	if failures >= 3 {
		d = 15 * time.Second
	}
	// 0..20% jitter prevents many clients waking and contending together.
	return d + time.Duration(rand.Int63n(int64(d/5)+1))
}

// watchEvents drains the listener ring until the context is cancelled.
//
// The interval is short because the ring drops anything larger than one slot: a
// slow reader loses events rather than seeing them late.
func (l *qqLink) watchEvents(ctx context.Context) {
	tick := time.NewTicker(700 * time.Millisecond)
	defer tick.Stop()

	seen := make(map[string]struct{})
	installed := false
	installs := 0
	consecutiveInstallFailures := 0
	nextInstall := time.Now()
	var tail *inboxTail
	l.mu.Lock()
	push := l.evCh
	l.mu.Unlock()

	// drainPush takes everything already queued, without blocking.
	drainPush := func() []qq.RawEvent {
		var out []qq.RawEvent
		for {
			select {
			case ev := <-push:
				out = append(out, ev)
			default:
				return out
			}
		}
	}

	for {
		var events []qq.RawEvent
		select {
		case <-ctx.Done():
			if l.log != nil {
				l.log.Infof("events: watch ctx cancelled, exiting")
			}
			return
		case ev := <-push:
			// Pushed events are the normal path and are handled immediately.
			events = append(events, ev)
			events = append(events, drainPush()...)
		case <-tick.C:
		}

		l.mu.Lock()
		svc, emit := l.svc, l.emit
		selfUIN := l.cfgUIN
		l.mu.Unlock()
		if svc == nil || emit == nil {
			continue
		}
		if !l.healthy.Load() {
			continue
		}

		// The listener has to exist before any event can arrive, but re-installing
		// it is the dangerous operation: the snippet runs on QQ's next napi call,
		// which is exactly when a send may be in flight. A bridge left by a previous
		// run still serves, so it is probed first and only a missing one is queued.
		if !installed && time.Now().After(nextInstall) {
			// A stale bridge is refreshed, not bypassed: the version check is what
			// lets a rebuilt binary update the script with QQ staying up.
			if func() bool {
				if l.log != nil {
					l.log.Debugf("events: step=responding")
				}
				return svc.BridgeResponding(ctx)
			}() {
				if func() bool {
					if l.log != nil {
						l.log.Debugf("events: step=version")
					}
					return svc.BridgeVersion(ctx) != qq.BridgeVersion
				}() {
					installs++
					if err := svc.InstallBridge(); err != nil {
						consecutiveInstallFailures++
						nextInstall = time.Now().Add(bridgeRetryDelay(consecutiveInstallFailures))
						if l.log != nil {
							l.log.Warnf("events: bridge refresh failed failures=%d next=%s: %v", consecutiveInstallFailures, nextInstall.Format(time.RFC3339), err)
						}
						continue
					}
					if l.log != nil {
						l.log.Infof("events: bridge refreshed to v%d", qq.BridgeVersion)
					}
					// The new script starts with an empty login state, so the cached
					// picture is stale the moment it loads.
					l.InvalidateQR("bridge refreshed")
				}
				alive := svc.BridgeAlive(ctx)
				if !alive {
					// A just-installed bridge can race the first status request; one
					// immediate retry separates a transient false negative from failure.
					alive = svc.BridgeAlive(ctx)
				}
				if alive {
					if releaser, ok := l.src.(proxySidecarReleaser); ok {
						releaser.ProxySidecarReady()
					}
					consecutiveInstallFailures = 0
					installed = true
					if l.log != nil {
						l.log.Infof("events: bridge already installed")
					}
				} else {
					// The script is running; only QQ's message service is missing.
					// Queueing another install here floods the njs queue and the
					// repeated writes crash QQ, so this branch only waits.
					consecutiveInstallFailures++
					nextInstall = time.Now().Add(bridgeRetryDelay(consecutiveInstallFailures))
					if l.log != nil {
						if st, err := svc.ProbeStatus(ctx); err == nil {
							l.log.Infof("events: %s bridge answers but listener not registered; failures=%d retry=%s status=%v", qq.ReasonNoListener, consecutiveInstallFailures, nextInstall.Format(time.RFC3339), st)
						} else {
							l.log.Infof("events: %s bridge answers but status probe failed; failures=%d retry=%s: %v", qq.ReasonNoListener, consecutiveInstallFailures, nextInstall.Format(time.RFC3339), err)
						}
					}
					continue
				}
			} else {
				// Keep enqueueing at the capped backoff. The native queue reclaims a
				// stale pending slot only when a later request arrives.
				installs++
				// Cold start: the install rides the njs queue and may sit there for
				// minutes until login completes. WaitForLogin cannot probe through
				// the same queue (it would race the install), so the install itself
				// waits with a long timeout that spans the login window.
				if err := svc.InstallBridge(); err != nil {
					consecutiveInstallFailures++
					nextInstall = time.Now().Add(bridgeRetryDelay(consecutiveInstallFailures))
					if l.log != nil {
						l.log.Warnf("events: %s installing bridge script failed failures=%d retry=%s: %v", qq.ReasonBridgeNoAck, consecutiveInstallFailures, nextInstall.Format(time.RFC3339), err)
					}
					continue
				}
				// The script can run and still fail to register the listener: with
				// early injection the client has no message service yet. Success is
				// therefore what the probe says, not that the script replied.
				alive := svc.BridgeAlive(ctx)
				if !alive {
					alive = svc.BridgeAlive(ctx)
				}
				if !alive {
					consecutiveInstallFailures++
					nextInstall = time.Now().Add(bridgeRetryDelay(consecutiveInstallFailures))
					if l.log != nil {
						if st, perr := svc.ProbeStatus(ctx); perr == nil {
							l.log.Infof("events: %s script ran but listener registration failed; failures=%d retry=%s status=%v", qq.ReasonNoListener, consecutiveInstallFailures, nextInstall.Format(time.RFC3339), st)
						} else {
							l.log.Infof("events: %s script ran but status probe failed; failures=%d retry=%s: %v", qq.ReasonBridgeNoPort, consecutiveInstallFailures, nextInstall.Format(time.RFC3339), perr)
						}
					}
					continue
				}
				consecutiveInstallFailures = 0
				installed = true
				if l.log != nil {
					l.log.Infof("events: listener installed")
				}
			} // Direction of every event is decided by comparing the sender uid with
			// this account's uid, and that comparison must not call into QQ. The
			// cache is therefore primed once here, as soon as the bridge answers:
			// without it a restart leaves the runtime blind to its own messages.
			l.primeSelfUID(svc, selfUIN)
		}

		// No per-tick self-uid lookup: each call waits on the JS channel and
		// starves the pipe. The cache is primed once, when the bridge is ready.

		// The file is the primary record now: the bridge appends every dispatch
		// before its HTTP push, so the tail runs each round and message ids
		// deduplicate the double delivery.
		{
			if tail == nil {
				t, err := openInboxTail(qq.InboxPath)
				if err != nil {
					if l.log != nil {
						l.log.Debugf("events: inbox: %v", err)
					}
					continue
				}
				tail = t
				defer tail.close()
			}
			fromFile, err := tail.read()
			if err != nil {
				if l.log != nil {
					l.log.Debugf("events: tail: %v", err)
				}
				continue
			}
			events = append(events, fromFile...)
		}
		if len(events) > 0 && l.log != nil {
			l.log.Debugf("events: %d drained", len(events))
			for _, e := range events {
				head := string(e.Payload)
				if len(head) > 160 {
					head = head[:160]
				}
				l.log.Debugf("events: %s %s", e.Name, head)
			}
		}
		for _, raw := range events {
			for _, ev := range l.project(raw, svc, selfUIN) {
				// One identity-completion point for every event: group title and
				// nicknames resolve from the caches synchronously, so a new event
				// only fills numeric ids and never resolves names itself.
				l.fillEventIdentity(&ev, svc)
				key := eventKey(ev)
				if key != "" {
					if _, dup := seen[key]; dup {
						continue
					}
					seen[key] = struct{}{}
					if len(seen) > 32768 {
						seen = make(map[string]struct{})
					}
				}
				emit(ev)
			}
		}
	}
}

// primeSelfUID resolves this account's uid once and stores it in the service
// cache. Every event direction test reads that cache, so a cold cache after a
// restart makes the runtime treat its own messages as incoming ones.
func (l *qqLink) primeSelfUID(svc *qq.Service, selfUIN int64) {
	if svc == nil || selfUIN == 0 {
		return
	}
	if svc.SelfUIDCached(selfUIN) != "" {
		return
	}
	uid, err := svc.ResolveUID(strconv.FormatInt(selfUIN, 10))
	if err != nil {
		if l.log != nil {
			l.log.Debugf("events: self uid unresolved: %v", err)
		}
		return
	}
	if l.log != nil {
		l.log.Infof("events: self uid cached")
	}
	_ = uid
}

// eventKey identifies an event so a repeated dispatch is not reported twice.
// QQ sends the same record through more than one callback (a recall arrives both
// as a gray tip and as onMsgRecall), and the projector must see it once.
func eventKey(ev model.Event) string {
	if ev.Kind.IsMessage() {
		return ""
	}
	if ev.Seq == 0 {
		return ""
	}
	return string(ev.Kind) + "|" + strconv.FormatInt(ev.GroupID, 10) + "|" +
		strconv.FormatInt(ev.PeerID, 10) + "|" + strconv.FormatInt(ev.Seq, 10)
}

// project turns one listener dispatch into zero or more runtime events.
func (l *qqLink) project(raw qq.RawEvent, svc *qq.Service, selfUIN int64) []model.Event {
	var payload []json.RawMessage
	if err := json.Unmarshal(raw.Payload, &payload); err != nil {
		return nil
	}

	// onMsgRecall carries only (chatType, peerUid, remainCount) — no message id
	// and no operator, so it can never produce a correct recall event on its
	// own. The gray tip (revokeElement with operatorNick) is the authoritative
	// source and arrives with the same trigger; dropping this path avoids the
	// "未知" lines its bare parameters used to fabricate.
	if strings.HasPrefix(raw.Name, "onMsgRecall") {
		return nil
	}

	// A profile like is not a message either: QQ delivers it as a system message
	// on 528/39, which this decodes.
	if strings.HasPrefix(raw.Name, "onRecvSysMsg") {
		if ev, ok := l.likeEvent(payload, selfUIN); ok {
			return []model.Event{ev}
		}
		return nil
	}

	// Group join requests are not messages: the bridge forwards the kernel's
	// notification list in one push, and each entry becomes a request event.
	if raw.Name == "groupNotify" || strings.Contains(strings.ToLower(raw.Name), "groupnotif") {
		return l.groupRequestEvents(payload, svc, selfUIN)
	}

	// "对方正在输入" is not a message: it is a one-shot typing indicator.
	if raw.Name == "onInputStatusPush" {
		if ev, ok := l.inputStatusEvent(payload, svc, selfUIN); ok {
			return []model.Event{ev}
		}
		return nil
	}

	// Device online/offline rides the same listener; it carries a status record,
	// not a message, so it must not fall through to the message projector.
	if strings.HasPrefix(raw.Name, "onUserOnlineStatusChanged") {
		if ev, ok := l.deviceStatusEvent(payload, svc, selfUIN); ok {
			return []model.Event{ev}
		}
		return nil
	}

	// Friend requests ride the buddy listener, not the message one; each entry
	// becomes a friend_request event.
	if raw.Name == "buddyReqChange" {
		return l.buddyReqEvents(payload, svc, selfUIN)
	}

	var out []model.Event
	// A startup or reconnect re-delivers the whole history through onRecvMsg and
	// the list-update callbacks alike; anything timestamped before this process
	// started is history, so it is dropped regardless of which callback carried
	// it. This is the single replay guard for the message path.
	for _, m := range collectMessages(payload, 0) {
		if l.isReplay(m) {
			if l.log != nil && l.mediaLog != nil {
				if ok, _ := l.mediaLog.allow("replay-" + raw.Name); ok && l.log != nil {
					l.log.Infof("skip replayed %s msgId=%s time=%s", raw.Name, m.MsgID, m.MsgTime)
				}
			}
			continue
		}
		// QQ reports one message through more than one callback, so the same
		// server id can arrive twice; the id is the only stable key.
		//
		// A recall tip reuses the recalled message's id, so it must not share
		// the dedup key: gray records get their own namespace or the tip is
		// silently swallowed as a duplicate of the message it replaced.
		seenKey := m.MsgID
		for _, el := range m.Elements {
			if el.Gray != nil {
				seenKey = m.MsgID + "|gray"
				break
			}
		}
		ev, ok := l.msgEvent(m, svc, selfUIN)
		if !ok {
			continue
		}
		for _, el := range ev.Elements {
			if el.Type == model.ElemForward {
				seenKey += "|forward:" + el.FileID
				break
			}
		}
		if !l.firstSeenMsg(seenKey) {
			continue
		}
		out = append(out, ev)
	}
	return out
}

// firstSeenMsg reports whether this message id is new, remembering it if so.
func (l *qqLink) firstSeenMsg(id string) bool {
	if id == "" {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seenMsgs == nil {
		l.seenMsgs = make(map[string]struct{})
	}
	if _, dup := l.seenMsgs[id]; dup {
		return false
	}
	if len(l.seenMsgs) > 16384 {
		l.seenMsgs = make(map[string]struct{})
	}
	l.seenMsgs[id] = struct{}{}
	return true
}

// collectMessages walks the payload and gathers every message-shaped object.
//
// QQ is inconsistent about argument shape: onRecvMsg passes one array, some
// callbacks pass a bare object, and a few wrap the payload in the receiver. A
// shape-agnostic walk handles all of them without a table of callbacks.
func collectMessages(v []json.RawMessage, depth int) []ntMsg {
	var out []ntMsg
	if depth > 3 {
		return out
	}
	for _, raw := range v {
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "" || trimmed[0] == '"' {
			continue
		}
		if trimmed[0] == '[' {
			var inner []json.RawMessage
			if json.Unmarshal(raw, &inner) == nil {
				out = append(out, collectMessages(inner, depth+1)...)
			}
			continue
		}
		if trimmed[0] != '{' {
			continue
		}
		var m ntMsg
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		if m.MsgID == "" || m.PeerUID == "" {
			// Not a message: still worth walking one level for wrappers.
			var inner map[string]json.RawMessage
			if json.Unmarshal(raw, &inner) == nil {
				var vals []json.RawMessage
				for _, w := range inner {
					if s := strings.TrimSpace(string(w)); s != "" && (s[0] == '{' || s[0] == '[') {
						vals = append(vals, w)
					}
				}
				out = append(out, collectMessages(vals, depth+1)...)
			}
			continue
		}
		out = append(out, m)
	}
	return out
}

// msgEvent projects one message record, or the system record attached to it.
func (l *qqLink) msgEvent(m ntMsg, svc *qq.Service, selfUIN int64) (model.Event, bool) {
	ev := model.Event{
		Time:        qq.MessageTime(parseNumericID(m.MsgTime)),
		SelfUIN:     selfUIN,
		ServerMsgID: m.MsgID,
		Seq:         parseNumericID(m.MsgSeq),
		Nick:        firstNonEmpty(m.SendNickName, m.SendMemberName),
		Card:        m.SendMemberName,
	}
	l.learnConv(m.ChatType, m.PeerUID)
	// A self-sent echo carries the account's own nickname, and that is the only
	// self-identity source this platform has (the Windows capture stream does
	// not exist here). Learn it the first time it appears rather than waiting
	// for a profile call that may never answer.
	if selfUIN > 0 && parseNumericID(m.SenderUin) == selfUIN {
		if selfNick := firstNonEmpty(m.SendNickName, m.SendMemberName); selfNick != "" {
			l.learnSelfNick(selfUIN, selfNick)
		}
	}
	// chatType 4 is a guild/temp-session channel: bot promo pushes arrive on
	// onMsgInfoListUpdate here and would otherwise surface as fake private
	// messages. Not part of the friend/group feed, drop them.
	if m.ChatType != qq.ChatGroup && m.ChatType != qq.ChatPrivate {
		return model.Event{}, false
	}
	isGroup := m.ChatType == qq.ChatGroup
	if isGroup {
		ev.GroupID = parseNumericID(m.PeerUID)
		ev.GroupName = m.PeerName
	} else {
		// QQ omits peerUin on its own-send echoes; the uid is always present, so
		// the account number is resolved from it instead of staying zero.
		ev.PeerID = parseNumericID(m.PeerUin)
		if ev.PeerID == 0 && svc != nil && m.PeerUID != "" {
			if uin, err := svc.ResolveUin(m.PeerUID); err == nil {
				ev.PeerID = parseNumericID(uin)
			}
		}
		// Peer nicknames resolve in fillEventIdentity (cache + async fill), not
		// here: a self-sent echo's PeerUin can be the account's own number, and
		// learning the remote nick under that key mislabels the operator.
	}

	for _, el := range m.Elements {
		// A system record replaces the message: recall, poke, mute and member
		// changes all arrive this way, with no text element at all.
		if el.Gray != nil {
			if ev2, ok := l.grayEvent(m, *el.Gray, svc, selfUIN, isGroup); ok {
				return ev2, true
			}
			continue
		}
		if e, ok := elementOf(el); ok {
			var urlRef string
			if src := l.mediaSource(svc, m, el, &urlRef); src != "" {
				e.FileID = src
			} else if el.File != nil {
				// Only a file segment resolves through get_file_url. Pictures,
				// voice and video are read by their data["file"] local path, so
				// setting a synthetic key on those would break them. The file's
				// background download archives under this same key.
				md5, _, _, _, _ := mediaFacts(el)
				if k := KeyFor(md5, ""); k != "" {
					e.FileID = mediaKeyPrefix + k
				}
			}
			if urlRef != "" {
				e.URL = urlRef
			}
			ev.Elements = append(ev.Elements, e)
		} else if el.ElementType != 1 {
			// An element kind we do not project used to vanish without a word,
			// which is exactly how a new client-side payload would go unnoticed.
			l.warnMedia("unknown-element", el, "", "", 0, " elementType="+itoa(el.ElementType))
		}
	}
	// A mention can arrive with only the uid; resolve it so the segment is a
	// person, not @everyone (OneBot reads qq=0 as "all").
	for i := range ev.Elements {
		if ev.Elements[i].Type == model.ElemAt && ev.Elements[i].UIN == 0 && ev.Elements[i].UID != "" {
			ev.Elements[i].UIN = l.uinOf(svc, ev.Elements[i].UID, selfUIN)
		}
	}
	for i := range ev.Elements {
		if ev.Elements[i].Type == model.ElemReply && ev.Elements[i].ReplyServerID != "" {
			if ref, ok := l.msgRefByServerID(ev.Elements[i].ReplyServerID); ok {
				// The server message id identifies the quoted record; prefer its
				// indexed seq over a stale or cross-record replayMsgSeq.
				ev.Elements[i].ReplySeq = ref.Seq
			}
			// A reply may quote a merged forward: surface the quoted card's resid
			// so the consumer can expand it instead of seeing a dead id.
			if resid := forwardResidFromRecords(m.Records, ev.Elements[i].ReplyServerID); resid != "" {
				ev.Elements = append(ev.Elements, model.Element{Type: model.ElemForward, FileID: resid, Name: "MultiMsg"})
			}
		}
	}
	if len(ev.Elements) == 0 {
		return model.Event{}, false
	}

	if isGroup {
		ev.Kind = model.KindGroupMessage
	} else {
		ev.Kind = model.KindFriendMessage
	}
	for _, e := range ev.Elements {
		switch e.Type {
		case model.ElemText:
			ev.Text += e.Text
		case model.ElemAt:
			// The caption keeps the mention readable in string format; the
			// structured form still carries the real qq id.
			ev.Text += e.Summary
		}
	}

	// Direction: a record whose sender is this account came from one of this
	// account's clients -- the phone, the desktop UI, or a send through the
	// service. That is what the projector turns into message_sent.
	//
	// Temp-session echoes swap the roles (sender = remote peer, peer = this
	// account), so a peer that matches this account flips the direction.
	selfUID := ""
	if svc != nil {
		selfUID = svc.SelfUIDCached(selfUIN)
	}
	switch {
	case m.SenderUID != "" && m.SenderUID == selfUID,
		m.SenderUin != "" && parseNumericID(m.SenderUin) == selfUIN:
		ev.UserID = selfUIN
	case m.PeerUID != "" && m.PeerUID == selfUID,
		m.PeerUin != "" && parseNumericID(m.PeerUin) == selfUIN:
		// Roles swapped: the record's sender is the remote peer.
		if ev.Nick == "" && m.PeerName != "" {
			ev.Nick = m.PeerName
		}
		if ev.Nick == "" {
			ev.Nick = m.SendNickName
		}
		if ev.UserID == 0 && m.SenderUID != "" && svc != nil {
			if uin, err := svc.ResolveUin(m.SenderUID); err == nil {
				ev.UserID = parseNumericID(uin)
			}
		}
		if ev.UserID == 0 && m.SenderUin != "" {
			ev.UserID = parseNumericID(m.SenderUin)
		}
	case m.SenderUin != "":
		ev.UserID = parseNumericID(m.SenderUin)
	}
	if ev.UserID == 0 && svc != nil && m.SenderUID != "" {
		if uin, err := svc.ResolveUin(m.SenderUID); err == nil {
			ev.UserID = parseNumericID(uin)
		}
	}
	// The peer id follows whichever side is not the sender: for swapped echoes
	// the peer field holds this account, and the real peer is the sender uid.
	if !isGroup && ev.PeerID == 0 && ev.UserID != 0 && m.PeerUID != "" && m.PeerUID != selfUID {
		if uin, err := svc.ResolveUin(m.SenderUID); err == nil {
			ev.PeerID = parseNumericID(uin)
		}
	}
	// Teach the service the pairs this record carries, so sending to the same
	// conversation later needs no conversion call.
	if svc != nil {
		if m.SenderUin != "" {
			svc.RememberPair(m.SenderUin, m.SenderUID)
		}
		if !isGroup && m.PeerUin != "" {
			svc.RememberPair(m.PeerUin, m.PeerUID)
		}
	}
	if ev.UserID == 0 {
		// A stranger's first line may arrive before any uin/uid pair is cached:
		// QQ resolves it server-side after a few exchanges. Dropping the record
		// hid the whole conversation, so it is kept with a zero id instead.
		l.log.Debugf("events: sender uin unresolved for %s, keeping with id=0", m.MsgID)
	}
	// The server id of this account's own message is what a recall needs, and
	// this is the only place that id exists. Every message is indexed the same
	// way, because a reply may point at anybody's message.
	var ptt pttMeta
	for _, el := range ev.Elements {
		if el.Type == model.ElemRecord {
			ptt = pttMeta{MD5: el.MD5, Size: el.Size, Duration: el.Duration, Format: el.Format, UUID: el.UUID, FileID: el.PttFileID}
			break
		}
	}
	l.rememberMsgRef(int32(ev.MessageID()), ev.Seq, m.MsgID, ev.Nick, m.SenderUin, m.SenderUID, ev.Text, ev.Time.Unix(), m.PeerUID, m.ChatType, ptt)
	if ev.UserID == selfUIN {
		l.rememberSent(ev.Seq, m.MsgID, m.PeerUID, m.ChatType, ev.Text)
	}
	return ev, true
}

// inputStatusEvent projects QQ's typing indicator into a notice event.
func (l *qqLink) inputStatusEvent(payload []json.RawMessage, svc *qq.Service, selfUIN int64) (model.Event, bool) {
	if len(payload) == 0 {
		return model.Event{}, false
	}
	var info struct {
		EventType  int64  `json:"eventType"`
		FromUin    string `json:"fromUin"`
		StatusText string `json:"statusText"`
		Timestamp  string `json:"timestamp"`
	}
	if json.Unmarshal(payload[0], &info) != nil {
		return model.Event{}, false
	}
	// QQ reports the peer as a uid here (not a numeric uin), so resolve it via
	// the uid cache; fall back to a raw numeric parse for builds that send the
	// uin directly.
	uin := l.uinOf(svc, info.FromUin, selfUIN)
	if uin == 0 {
		uin = parseNumericID(info.FromUin)
	}
	if uin == 0 || info.EventType == 0 {
		return model.Event{}, false
	}
	// Never report our own typing echo back as a notice.
	if selfUIN > 0 && uin == selfUIN {
		return model.Event{}, false
	}
	// QQ occasionally dispatches the same onInputStatusPush twice with an
	// identical timestamp. Drop that exact duplicate by (uin, eventType,
	// timestamp); a real state change always carries a new timestamp.
	l.mu.Lock()
	dup := l.lastInputUin == uin && l.lastInputType == info.EventType && l.lastInputTS == info.Timestamp
	l.lastInputUin, l.lastInputType, l.lastInputTS = uin, info.EventType, info.Timestamp
	l.mu.Unlock()
	if dup {
		return model.Event{}, false
	}
	text := "正在输入中..."
	if info.EventType == 3 {
		text = "正在讲话中..."
	}
	ts := parseNumericID(info.Timestamp)
	t := time.Now()
	if ts > 0 {
		if ts > 1e12 {
			t = time.UnixMilli(ts)
		} else {
			t = time.Unix(ts, 0)
		}
	}
	nick := ""
	if uin > 0 {
		nick = l.friendNick(strconv.FormatInt(uin, 10))
	}
	return model.Event{
		Kind:      model.KindInputStatus,
		Time:      t,
		SelfUIN:   selfUIN,
		UserID:    uin,
		Nick:      nick,
		EventType: info.EventType,
		Text:      text,
	}, true
}

// buddyReqEvents projects the buddy listener's friend-request push into one
// friend_request event per pending entry. The flag is "{uid}|{reqTime}", which
// set_friend_add_request accepts.
func (l *qqLink) buddyReqEvents(payload []json.RawMessage, svc *qq.Service, selfUIN int64) []model.Event {
	if len(payload) == 0 {
		return nil
	}
	var notify struct {
		BuddyReqs []struct {
			FriendUID  string `json:"friendUid"`
			FriendNick string `json:"friendNick"`
			ExtWords   string `json:"extWords"`
			ReqTime    string `json:"reqTime"`
			IsDecide   bool   `json:"isDecide"`
		} `json:"buddyReqs"`
	}
	if json.Unmarshal(payload[0], &notify) != nil {
		return nil
	}
	var out []model.Event
	for _, r := range notify.BuddyReqs {
		if r.IsDecide {
			continue
		}
		// A startup pull re-delivers the whole pending list; only requests made
		// after this process started are news, the rest are history.
		if rt := parseNumericID(r.ReqTime); rt > 0 && l.startedUni > 0 && rt < l.startedUni-120 {
			continue
		}
		if !l.firstSeenMsg("buddyreq|" + r.FriendUID + "|" + r.ReqTime) {
			continue
		}
		uin := int64(0)
		if svc != nil && r.FriendUID != "" {
			if u, err := svc.ResolveUin(r.FriendUID); err == nil {
				uin = parseNumericID(u)
			}
		}
		out = append(out, model.Event{
			Kind:   model.KindFriendRequest,
			UserID: uin,
			Nick:   r.FriendNick,
			Text:   r.ExtWords,
			Flag:   r.FriendUID + "|" + r.ReqTime,
			Time:   time.Unix(parseNumericID(r.ReqTime), 0),
		})
	}
	return out
}

// deviceStatusEvent projects onUserOnlineStatusChanged into a device notice.
// The callback's argument shape differs across builds (a bare record, an array,
// or a map keyed by uin), so the walk is shape-agnostic.
func (l *qqLink) deviceStatusEvent(payload []json.RawMessage, svc *qq.Service, selfUIN int64) (model.Event, bool) {
	var walk func(v any) (model.Event, bool)
	walk = func(v any) (model.Event, bool) {
		switch t := v.(type) {
		case []any:
			for _, it := range t {
				if ev, ok := walk(it); ok {
					return ev, true
				}
			}
		case map[string]any:
			if ev, ok := l.deviceFromMap(t, svc, selfUIN); ok {
				return ev, true
			}
			for _, it := range t {
				if ev, ok := walk(it); ok {
					return ev, true
				}
			}
		}
		return model.Event{}, false
	}
	for _, p := range payload {
		var v any
		if json.Unmarshal(p, &v) == nil {
			if ev, ok := walk(v); ok {
				ev.SelfUIN = selfUIN
				ev.Time = time.Now()
				return ev, true
			}
		}
	}
	return model.Event{}, false
}

// deviceFromMap reads one status record; only online (10) and offline (20)
// become notices, the rest are presence variants the feed does not report.
func (l *qqLink) deviceFromMap(t map[string]any, svc *qq.Service, selfUIN int64) (model.Event, bool) {
	uin := parseNumericID(anyStr(t["uin"]))
	if uin == 0 {
		uin = parseNumericID(anyStr(t["fromUin"]))
	}
	if uin == 0 {
		uin = l.uinOf(svc, anyStr(t["uid"]), selfUIN)
	}
	if uin == 0 {
		return model.Event{}, false
	}
	status := parseNumericID(anyStr(t["status"]))
	if status == 0 {
		status = parseNumericID(anyStr(t["extStatus"]))
	}
	if status != 10 && status != 20 {
		return model.Event{}, false
	}
	kind := model.KindDeviceOnline
	if status == 20 {
		kind = model.KindDeviceOffline
	}
	return model.Event{
		Kind:       kind,
		UserID:     uin,
		DeviceName: anyStr(t["deviceName"]),
		DeviceType: anyStr(t["platform"]),
	}, true
}

// forwardResidFromRecords returns the resid of a merged forward quoted by a
// reply element, read from QQ's per-message records list.
func forwardResidFromRecords(records []ntRecord, replyServerID string) string {
	for _, rec := range records {
		if rec.MsgID != replyServerID {
			continue
		}
		for _, raw := range rec.Elements {
			var el ntElement
			if json.Unmarshal(raw, &el) != nil {
				continue
			}
			if e, ok := elementOf(el); ok && e.Type == model.ElemForward && e.FileID != "" {
				return e.FileID
			}
		}
	}
	return ""
}

// elementOf converts one element, keeping anything with recognisable content.
func elementOf(el ntElement) (model.Element, bool) {
	switch {
	case el.Text != nil:
		if el.Text.AtType != 0 {
			// A mention. atType is unreliable: QQ marks a single-person mention
			// with atType 2 too, so @everyone is decided by the ids: a numeric
			// atUid is a person, an empty/all target is everyone.
			uin := parseNumericID(el.Text.AtUid)
			uid := el.Text.AtNtUid
			if uin == 0 && (uid == "" || uid == "all") {
				return model.Element{Type: model.ElemAt, UIN: 0, Summary: el.Text.Content}, true
			}
			name := strings.TrimPrefix(strings.TrimSpace(el.Text.Content), "@")
			return model.Element{Type: model.ElemAt, UIN: uin, UID: uid, AtName: name, Summary: el.Text.Content}, true
		}
		if el.Text.Content == "" {
			return model.Element{}, false
		}
		return model.Element{Type: model.ElemText, Text: el.Text.Content}, true
	case el.Reply != nil:
		// QQ exposes seq and server msgId as separate fields; keep both intact.
		// A reply to a message this process never indexed (e.g. the bot's own
		// older message) has no usable replayMsgSeq, so fall back to the server
		// id so the segment still resolves instead of vanishing.
		seq := parseNumericID(el.Reply.ReplayMsgSeq)
		if seq == 0 {
			seq = parseNumericID(el.Reply.SourceMsgIDInRecord)
		}
		return model.Element{Type: model.ElemReply, ReplySeq: seq,
			ReplyServerID: el.Reply.SourceMsgIDInRecord, Text: el.Reply.SourceMsgText}, true
	case el.Face != nil:
		return model.Element{Type: model.ElemFace, FaceID: int64(el.Face.FaceIndex), Text: el.Face.FaceText}, true
	case el.Pic != nil:
		// QQ downloads a received picture on demand: the recorded sourcePath
		// often does not exist yet. Only pass a path that is really there.
		imgPath := el.Pic.SourcePath
		if imgPath != "" && fileMissing(imgPath) {
			imgPath = ""
		}
		summary := "[image]"
		if el.Pic.FileSize != "" {
			summary = fmt.Sprintf("[image %sB]", el.Pic.FileSize)
		}
		return model.Element{
			Type: model.ElemImage, Name: el.Pic.FileName,
			FileID: imgPath,
			Size:   parseNumericID(el.Pic.FileSize),
			Width:  el.Pic.Width, Height: el.Pic.Height,
			Summary: summary,
		}, true
	case el.Ptt != nil:
		pttPath := el.Ptt.FilePath
		if pttPath != "" && fileMissing(pttPath) {
			pttPath = ""
		}
		return model.Element{Type: model.ElemRecord, Duration: el.Ptt.Duration, FileID: pttPath,
			MD5: el.Ptt.MD5, Format: el.Ptt.FormatType, UUID: el.Ptt.FileUUID,
			PttFileID: el.Ptt.FileID, Size: parseNumericID(el.Ptt.FileSize), Summary: "[voice]"}, true
	case el.Video != nil:
		vidPath := el.Video.FilePath
		if vidPath != "" && fileMissing(vidPath) {
			vidPath = ""
		}
		return model.Element{Type: model.ElemVideo, Name: el.Video.FileName,
			FileID: vidPath,
			Size:   parseNumericID(el.Video.FileSize), Duration: el.Video.Duration,
			Summary: "[video]"}, true
	case el.Ark != nil:
		var card struct {
			App  string `json:"app"`
			Meta struct {
				Detail struct {
					Resid   string `json:"resid"`
					Summary string `json:"summary"`
				} `json:"detail"`
			} `json:"meta"`
			Extra string `json:"extra"`
		}
		if json.Unmarshal([]byte(el.Ark.BytesData), &card) == nil && card.App == "com.tencent.multimsg" && card.Meta.Detail.Resid != "" {
			return model.Element{Type: model.ElemForward, FileID: card.Meta.Detail.Resid, Name: "MultiMsg", Text: el.Ark.BytesData, Summary: card.Meta.Detail.Summary}, true
		}
		return model.Element{}, false
	case len(el.StructLongMsg) > 0 && string(el.StructLongMsg) != "null":
		var raw struct {
			ResID    string `json:"resId"`
			FileName string `json:"fileName"`
		}
		_ = json.Unmarshal(el.StructLongMsg, &raw)
		return model.Element{Type: model.ElemForward, FileID: raw.ResID, Name: raw.FileName, Text: string(el.StructLongMsg), Summary: "[聊天记录]"}, true
	case el.MultiForward != nil:
		name := el.MultiForward.FileName
		if name == "" {
			name = "MultiMsg"
		}
		return model.Element{Type: model.ElemForward, FileID: el.MultiForward.ResID, Name: name, Text: el.MultiForward.XMLContent, Summary: "[聊天记录]"}, true
	case el.File != nil:
		filePath := el.File.FilePath
		if filePath != "" && fileMissing(filePath) {
			filePath = ""
		}
		return model.Element{
			Type: model.ElemFile, Name: el.File.FileName,
			FileID: filePath, Size: parseNumericID(el.File.FileSize),
			Summary: "[file]",
		}, true
	}
	return model.Element{}, false
}

func (l *qqLink) grayEvent(m ntMsg, g ntGray, svc *qq.Service, selfUIN int64, isGroup bool) (model.Event, bool) {
	ev := model.Event{
		Time:    qq.MessageTime(parseNumericID(m.MsgTime)),
		SelfUIN: selfUIN,
		Seq:     parseNumericID(m.MsgSeq),
	}
	if time.Since(ev.Time) > 10*time.Minute {
		return model.Event{}, false
	}
	if isGroup {
		ev.GroupID = parseNumericID(m.PeerUID)
		ev.GroupName = m.PeerName
	} else {
		ev.PeerID = parseNumericID(m.PeerUin)
	}

	// A real join carries the 10145 gtip: <qq uin=uid jp=number/> pairs with
	// 邀请 / 加入群聊 markers, the joiner's number arriving in plain jp form.
	// Member-list refreshes never produce this tip, so it is the only join
	// source that cannot be fabricated by a list replay.
	if g.XML != nil && g.XML.BusiID == "10145" && isGroup {
		content := g.XML.Content
		// Role follows the marker AFTER each qq: 邀请 names the inviter,
		// 加入群聊 names the joiner. Positions alone invert invite joins.
		joinerUin, joinerUID, inviterUin, inviterUID := "", "", "", ""
		pending := ""
		for _, seg := range qqSplitGtip(content) {
			switch seg.tag {
			case "qq":
				pending = seg.uid
				if joinerUID == "" {
					pending = seg.uid
				}
			case "nor":
				switch {
				case strings.Contains(seg.text, "邀请"):
					inviterUID, inviterUin = pending, gtipAttrOf(content, pending)
				case strings.Contains(seg.text, "加入"):
					joinerUID = pending
					joinerUin = gtipAttrOf(content, pending)
				}
				pending = ""
			}
		}
		if joinerUID == "" {
			return model.Event{}, false
		}
		ev.Kind = model.KindMemberJoin
		ev.SubType = "approve"
		if inviterUID != "" {
			ev.SubType = "invite"
			ev.TargetID = parseNumericID(inviterUin)
		}
		ev.UserID = parseNumericID(joinerUin)
		return ev, true
	}

	// Recall.
	if g.Revoke != nil {
		// QQ replays hours-old tips through list updates for as long as the
		// conversation stays open. Only a fresh recall is news; anything older
		// was already rendered when it happened.
		if time.Since(qq.MessageTime(parseNumericID(m.MsgTime))) > 10*time.Minute {
			return model.Event{}, false
		}
		ev.SubType = "recall"
		if isGroup {
			ev.Kind = model.KindGroupRecall
		} else {
			ev.Kind = model.KindFriendRecall
		}
		ev.UserID = l.uinOf(svc, g.Revoke.OrigMsgSenderUID, selfUIN)
		ev.OperatorID = l.uinOf(svc, g.Revoke.OperatorUID, selfUIN)
		// The tip's nick fields scramble across replays; the resolved
		// operator's cached nickname is the stable identity.
		ev.Nick = l.friendNick(strconv.FormatInt(ev.OperatorID, 10))
		if ev.Nick == "" {
			ev.Nick = g.Revoke.OperatorNick
		}
		return ev, true
	}

	// Poke: a JSON gray tip with business id 1061 carrying the two uids.
	if g.JSON != nil && g.JSON.BusiID == "1061" {
		var j struct {
			Items []struct {
				UID string `json:"uid"`
			} `json:"items"`
		}
		if json.Unmarshal([]byte(g.JSON.JSONStr), &j) == nil {
			var uids []string
			for _, it := range j.Items {
				if it.UID != "" {
					uids = append(uids, it.UID)
				}
			}
			if len(uids) >= 2 {
				ev.Kind = model.KindPoke
				ev.SubType = "poke"
				ev.UserID = l.uinOf(svc, uids[0], selfUIN)
				ev.TargetID = l.uinOf(svc, uids[1], selfUIN)
				ev.Action = "戳了戳"
				return ev, true
			}
		}
	}

	// Friend add: a private gray tip (xml templ 10229 or json busi 19324) that
	// marks the peer becoming a friend. Only the peer uin is carried.
	if !isGroup {
		if (g.XML != nil && (g.XML.TemplID == "10229" || g.XML.BusiID == "10229")) ||
			(g.JSON != nil && g.JSON.BusiID == "19324") {
			ev.Kind = model.KindFriendAdd
			ev.UserID = parseNumericID(m.PeerUin)
			if ev.UserID == 0 && m.PeerUID != "" {
				ev.UserID = l.uinOf(svc, m.PeerUID, selfUIN)
			}
			return ev, true
		}
	}

	// Group element: the TipGroupElementType enum is 1=MemberIncrease,
	// 3=Kicked, 8=Ban. A rename is not a group element — the group watch
	// diffs the title itself.
	if g.Group != nil {
		switch g.Group.Type {
		case 1: // MemberIncrease: someone joined
			memberUin := l.uinOf(svc, g.Group.MemberUID, selfUIN)
			if memberUin == 0 {
				return model.Event{}, false
			}
			ev.Kind = model.KindMemberJoin
			ev.UserID = memberUin
			ev.SubType = "approve"
			if g.Group.AdminUID != "" {
				ev.TargetID = l.uinOf(svc, g.Group.AdminUID, selfUIN)
				if ev.TargetID != 0 && ev.TargetID != memberUin {
					ev.SubType = "invite"
				}
			}
			return ev, true
		case 3: // Kicked: this account was removed or left
			ev.Kind = model.KindMemberLeave
			ev.SubType = "kick"
			if g.Group.AdminUID != "" {
				ev.OperatorID = l.uinOf(svc, g.Group.AdminUID, selfUIN)
			}
			ev.UserID = l.uinOf(svc, g.Group.MemberUID, selfUIN)
			if ev.UserID == 0 {
				ev.UserID = selfUIN
			}
			return ev, true
		case 5: // group name modified
			// List-update replays re-announce the unchanged name; a change is
			// only news when it differs from the cached title.
			if g.Group.GroupName == "" || g.Group.GroupName == l.groupName(ev.GroupID) {
				return model.Event{}, false
			}
			opUin := l.uinOf(svc, g.Group.MemberUID, selfUIN)
			ev.Kind = model.KindGroupNameChange
			ev.NewName = g.Group.GroupName
			ev.Text = l.groupName(ev.GroupID)
			ev.OperatorID = opUin
			return ev, true
		case 8: // Ban: a member was muted (or the whole group)
			if g.Group.ShutUp == nil {
				return model.Event{}, false
			}
			ev.Kind = model.KindGroupMute
			adminUin := l.uinOf(svc, g.Group.ShutUp.Admin.UID, selfUIN)
			ev.OperatorID = adminUin
			if g.Group.ShutUp.Member.UID == "" {
				// Whole-group mute: user 0 marks it, -1 duration keeps it
				// distinct from a per-member unban. A zero duration lifts it.
				ev.UserID = 0
				if parseNumericID(g.Group.ShutUp.Duration) > 0 {
					ev.Duration = -1
				} else {
					ev.Duration = 0
				}
			} else {
				memberUin := l.uinOf(svc, g.Group.ShutUp.Member.UID, selfUIN)
				ev.UserID = memberUin
				ev.Duration = parseNumericID(g.Group.ShutUp.Duration)
			}
			return ev, true
		}
	}

	// Title change: a JSON gray tip with business id 2407. items[1].param[0] is
	// the member number, items[3].txt the new title.
	if g.JSON != nil && g.JSON.BusiID == "2407" && isGroup {
		var j struct {
			Items []struct {
				Txt   string   `json:"txt"`
				Param []string `json:"param"`
			} `json:"items"`
		}
		if json.Unmarshal([]byte(g.JSON.JSONStr), &j) == nil {
			uin := ""
			if len(j.Items) > 1 && len(j.Items[1].Param) > 0 {
				uin = j.Items[1].Param[0]
			}
			if uin != "" {
				ev.Kind = model.KindTitleChange
				ev.SubType = "title"
				ev.UserID = parseNumericID(uin)
				ev.Nick = l.nickForUin(svc, uin)
				if len(j.Items) > 3 {
					ev.Title = j.Items[3].Txt
				}
				return ev, true
			}
		}
	}
	// Proclamation: gray tip subtype 2 announces a group bulletin change. The
	// text rides the xml/json payload and its shape varies by build, so it is
	// read defensively and dropped when nothing recognisable is present.
	if g.SubElementType == 2 && isGroup {
		text := ""
		if g.XML != nil {
			text = g.XML.Content
		}
		if text == "" && g.JSON != nil {
			text = g.JSON.JSONStr
		}
		if text == "" {
			return model.Event{}, false
		}
		ev.Kind = model.KindGroupAnnouncement
		ev.SubType = "group_announcement"
		ev.Text = text
		return ev, true
	}

	// Diagnostic: an unhandled tip is exactly what a missing template mapping
	// looks like, so its raw shape is logged to make the gap provable.
	if l.log != nil {
		if g.XML != nil {
			body := g.XML.Content
			if len(body) > 600 {
				body = body[:600]
			}
			l.log.Debugf("gtip unhandled xml busi=%s %s", g.XML.BusiID, body)
		}
		if g.JSON != nil {
			body := g.JSON.JSONStr
			if len(body) > 400 {
				body = body[:400]
			}
			l.log.Debugf("gtip unhandled json busi=%s %s", g.JSON.BusiID, body)
		}
		if g.Group != nil {
			l.log.Debugf("gtip unhandled group type=%d name=%q", g.Group.Type, g.Group.GroupName)
		}
	}
	return model.Event{}, false
}

// recallEvent builds a recall notice from onMsgRecall(chatType, peerUid, msgSeq).
func (l *qqLink) uinOf(svc *qq.Service, uid string, selfUIN int64) int64 {
	if uid == "" {
		return 0
	}
	if svc != nil && uid == svc.SelfUIDCached(selfUIN) {
		return selfUIN
	}
	if svc == nil {
		return 0
	}
	if uin, err := svc.ResolveUin(uid); err == nil {
		return parseNumericID(uin)
	}
	return 0
}

// nickForUin resolves a nickname for a bare account number: the cache first,
// then a uid lookup plus the same profile probe peerNickSync uses. It is the
// uin-only counterpart of peerNickSync, reusing the same cache and probe.
func (l *qqLink) nickForUin(svc *qq.Service, uin string) string {
	if uin == "" {
		return ""
	}
	if n := l.friendNick(uin); n != "" {
		return n
	}
	if svc == nil {
		return ""
	}
	uid := svc.UIDCached(parseNumericID(uin))
	if uid == "" {
		if u, err := svc.ResolveUID(uin); err == nil {
			uid = u
		}
	}
	if uid == "" {
		return ""
	}
	return l.peerNickSync(svc, uid, uin)
}

// reportSent emits the event for a message this account just sent.
//
// QQ never reports these: its listener delivers records for messages from other
// people only. The send call does report that the server accepted it, so the
// event is built from what was actually sent.
func (l *qqLink) reportSent(req model.SendRequest, text string, sent *qq.Sent) {
	l.mu.Lock()
	emit := l.emit
	selfUIN := l.cfgUIN
	l.mu.Unlock()
	if emit == nil || selfUIN == 0 || sent == nil {
		if l.log != nil {
			l.log.Debugf("sent event skipped: emit=%v self=%d sent=%v", emit != nil, selfUIN, sent != nil)
		}
		return
	}
	ev := model.Event{
		Time:     time.Now(),
		SelfUIN:  selfUIN,
		UserID:   selfUIN, // this account is the sender, which marks it as sent
		Seq:      sent.MessageID,
		Text:     text,
		Elements: []model.Element{{Type: model.ElemText, Text: text}},
	}
	if req.GroupID > 0 {
		ev.Kind = model.KindGroupMessage
		ev.GroupID = req.GroupID
	} else {
		ev.Kind = model.KindFriendMessage
		ev.PeerID = req.PeerID
	}
	emit(ev)
	if l.log != nil {
		l.log.Debugf("sent event emitted kind=%s seq=%d", ev.Kind, ev.Seq)
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// gtipSeg is one element of a 10145 gtip body.
type gtipSeg struct {
	tag  string
	uid  string
	jp   string
	text string
}

// qqSplitGtip walks a gtip body and yields its qq/nor pieces in order.
func qqSplitGtip(content string) []gtipSeg {
	var out []gtipSeg
	for i := 0; i < len(content); {
		lt := strings.IndexByte(content[i:], '<')
		if lt < 0 {
			break
		}
		i += lt
		gt := strings.IndexByte(content[i:], '>')
		if gt < 0 {
			break
		}
		seg := content[i+1 : i+gt]
		i += gt + 1
		switch {
		case strings.HasPrefix(seg, "qq "):
			out = append(out, gtipSeg{tag: "qq",
				uid: gtipAttr(seg, "uin="), jp: gtipAttr(seg, "jp=")})
		case strings.HasPrefix(seg, "nor "):
			out = append(out, gtipSeg{tag: "nor", text: gtipAttr(seg, "txt=")})
		}
	}
	return out
}

// gtipAttr pulls one attribute value out of a tag body.
func gtipAttr(seg, name string) string {
	i := strings.Index(seg, name+`"`)
	if i < 0 {
		return ""
	}
	rest := seg[i+len(name)+1:]
	e := strings.IndexByte(rest, '"')
	if e < 0 {
		return rest
	}
	return rest[:e]
}

// arkCardLabel digs a display label out of an ark card JSON: the meta title
// plus description when present, otherwise the prompt line.
func arkCardLabel(data string) string {
	var v struct {
		Prompt string `json:"prompt"`
		Meta   map[string]struct {
			Title string `json:"title"`
			Desc  string `json:"desc"`
		} `json:"meta"`
	}
	if json.Unmarshal([]byte(data), &v) != nil {
		return ""
	}
	for _, m := range v.Meta {
		switch {
		case m.Title != "" && m.Desc != "":
			return m.Title + "·" + m.Desc
		case m.Title != "":
			return m.Title
		case m.Desc != "":
			return m.Desc
		}
	}
	return v.Prompt
}

// gtipAttrOf finds the jp (account number) attribute of the qq element whose
// uin attribute matches uid, scanning the raw gtip body.
func gtipAttrOf(content, uid string) string {
	if uid == "" {
		return ""
	}
	for _, seg := range qqSplitGtip(content) {
		if seg.tag == "qq" && seg.uid == uid {
			return seg.jp
		}
	}
	return ""
}

// ntDataRoot caches the nt_qq directory QQ resolves relative media paths
// against (data\\Pic under it), discovered once from an absolute path.
var ntDataRoot string
var ntDataOnce sync.Once

// resolveMediaPath turns QQ media paths into absolute ones. New records carry
// relative paths like data\Pic\...\Ori\x.jpg.
func resolveMediaPath(path string) string {
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	ntDataOnce.Do(discoverNTDataRoot)
	if ntDataRoot == "" {
		return path
	}
	trimmed := strings.TrimPrefix(path, "data\\")
	return filepath.Join(ntDataRoot, trimmed)
}

func discoverNTDataRoot() {
	base := filepath.Join(os.Getenv("USERPROFILE"), "Documents", "Tencent Files")
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		cand := filepath.Join(base, e.Name(), "nt_qq", "nt_data")
		if _, err := os.Stat(cand); err == nil {
			ntDataRoot = cand
			return
		}
	}
}

// fileMissing reports whether a non-empty path points at nothing.
func fileMissing(path string) bool {
	_, err := os.Stat(resolveMediaPath(path))
	return err != nil
}

// groupRequestEvents turns kernel notify entries into group_add_request events.
// The payload is walked generically because the service nests the list in a
// wrapper whose exact shape differs between builds.
func (l *qqLink) groupRequestEvents(payload []json.RawMessage, svc *qq.Service, selfUIN int64) []model.Event {
	var out []model.Event
	seen := map[string]bool{}
	var walk func(v any, depth int)
	walk = func(v any, depth int) {
		if depth > 6 {
			return
		}
		switch t := v.(type) {
		case []any:
			for _, it := range t {
				walk(it, depth+1)
			}
		case map[string]any:
			if _, hasUser := t["user1"]; hasUser {
				if _, direct := t["groupCode"]; direct || t["group"] != nil {
					// A startup pull re-delivers the whole pending notify list; the
					// seq is a microsecond timestamp (16 digits) in this build, so
					// normalise to seconds and drop anything older than the
					// process start. actionTime is "0" here and not usable.
					if l.startedUni > 0 {
						if seqN := parseNumericID(anyStr(t["seq"])); seqN > 0 {
							sec := seqN
							if sec > 1e15 {
								sec /= 1e6
							} else if sec > 1e12 {
								sec /= 1000
							}
							if sec < l.startedUni-120 {
								return
							}
						}
					}
					if ev, ok := l.groupRequestEvent(t, svc, selfUIN); ok {
						key := fmt.Sprintf("%v|%v|%v", t["groupCode"], t["seq"], anyStr(t["user1"]))
						if !seen[key] && l.firstSeenMsg("grpnotify|"+key) {
							seen[key] = true
							out = append(out, ev)
						}
					}
					return
				}
			}
			for _, it := range t {
				walk(it, depth+1)
			}
		}
	}
	for _, p := range payload {
		var v any
		if json.Unmarshal(p, &v) == nil {
			walk(v, 0)
		}
	}
	return out
}

// groupRequestEvent maps one notify entry. The kernel notify list mixes join
// requests, invites, admin changes and member removals, so the entry type picks
// the event; a bare join-request assumption would report an admin grant as an
// applicant.
func (l *qqLink) groupRequestEvent(t map[string]any, svc *qq.Service, selfUIN int64) (model.Event, bool) {
	groupCode := parseNumericID(anyStr(t["groupCode"]))
	if groupCode == 0 {
		if g, ok := t["group"].(map[string]any); ok {
			groupCode = parseNumericID(anyStr(g["groupCode"]))
		}
	}
	seq := anyStr(t["seq"])
	typ := anyStr(t["type"])
	user, _ := t["user1"].(map[string]any)
	uid := anyStr(user["uid"])
	nick := anyStr(user["nickName"])
	if groupCode == 0 || seq == "" {
		return model.Event{}, false
	}
	// The kernel notify list mixes join requests, kicks and leaves; type is the
	// 1-based GroupNotifyType enum. Only the request and leave kinds map here,
	// everything else (invites, admin changes) is left to the group watch.
	ev := model.Event{
		GroupID: groupCode,
		Nick:    nick,
		Text:    anyStr(t["postscript"]),
	}
	if uid != "" {
		ev.UserID = l.uinOf(svc, uid, selfUIN)
	}
	switch parseNumericID(typ) {
	case 7: // REQUEST_JOIN_NEED_ADMINI_STRATOR_PASS: join request
		ev.Kind = model.KindGroupAddRequest
		ev.SubType = "add"
		ev.Flag = model.EncodeGroupFlag(groupCode, seq, typ)
	case 11: // MEMBER_LEAVE_NOTIFY_ADMIN: member left on their own
		ev.Kind = model.KindMemberLeave
		ev.SubType = "leave"
	case 9, 10: // KICK_MEMBER_NOTIFY_*: member was kicked
		ev.Kind = model.KindMemberLeave
		ev.SubType = "kick"
	default:
		return model.Event{}, false
	}
	return ev, true
}

// anyStr renders a JSON scalar as text; QQ mixes numbers and strings here.
func anyStr(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return strconv.FormatInt(int64(t), 10)
	case json.Number:
		return t.String()
	case nil:
		return ""
	default:
		return fmt.Sprint(t)
	}
}

// setNTDataRoot overrides the discovered root (test hook).
func setNTDataRoot(root string) {
	ntDataOnce.Do(func() {}) // mark as done so discovery does not overwrite
	ntDataRoot = root
}

// isListUpdateCallback reports whether the callback is a batch/list form rather
// than a single new message. Those replay history on every view refresh.
func isListUpdateCallback(name string) bool {
	switch name {
	case "onMsgInfoListUpdate", "onMsgInfoListAdd", "onMsgBoxChanged", "onMsgAbstractUpdate":
		return true
	}
	return false
}

// replayGrace tolerates clock skew between the client and this process.
const replayGrace = 120

// isReplay reports whether one message predates this process by more than the
// grace window, which means the client is re-reporting the existing history.
func (l *qqLink) isReplay(m ntMsg) bool {
	if l.startedUni == 0 || m.MsgTime == "" {
		return false
	}
	t, err := strconv.ParseInt(m.MsgTime, 10, 64)
	if err != nil || t <= 0 {
		return false
	}
	// Some builds report milliseconds; normalise before comparing.
	if t > 1e12 {
		t /= 1000
	}
	return t < l.startedUni-replayGrace
}
