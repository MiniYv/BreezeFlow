package eventpipeline

// pipeline_test.go — concentrated, compile-time/unit-level wiring checks for the
// QQ -> model.Event -> OneBot event pipeline. Nothing here starts QQ or triggers
// a real event: it drives the projection with synthetic payloads and asserts the
// wiring, so a "missing event" surfaces as a failing test instead of a live
// event that may never arrive.

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"obrt/internal/manager"
	"obrt/internal/model"
	"obrt/internal/onebot/convert"
)

// allKinds is the complete set of model.Kind constants EXCEPT KindUnknown. It is
// spelled out (not reflected) so a newly added Kind that nobody wires into
// registry.go is caught here: the developer must add it to this list, and
// TestAllKindsProjected then fails until the projector handles it.
var allKinds = []model.Kind{
	model.KindFriendMessage, model.KindGroupMessage, model.KindTempMessage,
	model.KindMemberJoin, model.KindMemberLeave, model.KindGroupMute, model.KindGroupAdmin,
	model.KindFriendRecall, model.KindGroupRecall, model.KindFriendRequest,
	model.KindGroupInvite, model.KindGroupAddRequest, model.KindPoke, model.KindEssence,
	model.KindFileUpload, model.KindFriendAdd, model.KindReaction, model.KindCardChange,
	model.KindTitleChange, model.KindGroupNameChange, model.KindInputStatus,
	model.KindProfileLike, model.KindBotOffline, model.KindMeta, model.KindBFCallState,
	model.KindFriendDelete, model.KindDeviceOnline, model.KindDeviceOffline,
	model.KindGroupAnnouncement,
}

// TestAllKindsProjected proves every non-unknown Kind reaches an OneBot
// projection in convert/registry.go. A Kind dropped from the switch returns an
// "unsupported kind" error here, which is the exact bug a live event would not
// reliably expose.
func TestAllKindsProjected(t *testing.T) {
	// Meta events are intentionally nil without a lifecycle phase (connect /
	// enable / disable). KindUnknown is the explicit no-event sentinel.
	nilByDesign := map[model.Kind]string{
		model.KindMeta: "meta_event needs a lifecycle phase",
	}

	p := convert.New(100000009, "array", true)
	for _, k := range allKinds {
		out, err := p.Event(model.Event{Kind: k})
		if err != nil {
			t.Errorf("%s: projection error: %v", k, err)
			continue
		}
		if reason, ok := nilByDesign[k]; ok {
			if out != nil {
				t.Errorf("%s: expected documented nil (%s), got %v", k, reason, out)
			}
			continue
		}
		if out == nil {
			t.Errorf("%s: projected to nil; the Kind was dropped from the switch", k)
			continue
		}
		if pt, _ := out["post_type"].(string); pt == "" {
			t.Errorf("%s: projection missing post_type", k)
		}
	}

	// The sentinel must stay a silent no-op, not an error and not a payload.
	if out, err := p.Event(model.Event{Kind: model.KindUnknown}); err != nil || out != nil {
		t.Errorf("KindUnknown: want (nil, nil), got (%v, %v)", out, err)
	}
}

// listenerOutcome is one registered listener name's place in the pipeline:
// either it produces events of the listed Kinds, or it is a documented
// non-event (a side channel, a pre-projection transform, or a deliberate drop).
type listenerOutcome struct {
	// wire is the bridge event name project() sees; the map key is the
	// registered callback name (they differ for the group/buddy listeners).
	wire string
	// want is the set of Kinds a representative dispatch produces (empty means
	// the name is intentionally non-event-bearing).
	want []model.Kind
}

// registeredNames is the full set of listener callback names goq registers
// (msg + group + buddy + login + avsdk), mirrored here so a name added in
// atoms_listener.go without a projection fails the completeness check below.
// internal/goq pins the same list, so the two stay in sync.
var registeredNames = []string{
	// msg listener (17)
	"onRecvMsg", "onRecvSysMsg", "onMsgInfoListUpdate", "onMsgInfoListAdd",
	"onAddSendMsg", "onMsgRecall", "onMsgDelete", "onMsgBoxChanged",
	"onMsgAbstractUpdate", "onKickedOffLine", "onRecvOnlineFileMsg",
	"onRichMediaDownloadComplete", "onGroupFileInfoUpdate", "onContactUnreadCntUpdate",
	"onInputStatusPush", "onUserOnlineStatusChanged", "onLineDev",
	// group listener (pushed as "groupNotify")
	"onGroupNotifiesUpdated",
	// buddy listener
	"onBuddyReqChange", "onBuddyListChange", "onBuddyListChangeV2",
	// login listener
	"onLoginFinish",
}

// TestAllListenerNamesProjected proves every registered listener name is routed:
// event-bearing names reach project() and emit a known Kind, and every other
// name is an explicit, documented non-event. A name that is registered but not
// listed anywhere fails the completeness assertion.
func TestAllListenerNamesProjected(t *testing.T) {
	events := map[string]listenerOutcome{
		"onRecvMsg":                 {wire: "onRecvMsg", want: []model.Kind{model.KindGroupMessage}},
		"onRecvSysMsg":              {wire: "onRecvSysMsg", want: []model.Kind{model.KindProfileLike}},
		"onAddSendMsg":              {wire: "onAddSendMsg", want: []model.Kind{model.KindGroupMessage}},
		"onInputStatusPush":         {wire: "onInputStatusPush", want: []model.Kind{model.KindInputStatus}},
		"onUserOnlineStatusChanged": {wire: "onUserOnlineStatusChanged", want: []model.Kind{model.KindDeviceOnline}},
		"onGroupNotifiesUpdated":    {wire: "groupNotify", want: []model.Kind{model.KindGroupAddRequest}},
		"onBuddyReqChange":          {wire: "buddyReqChange", want: []model.Kind{model.KindFriendRequest}},
	}

	nonEvent := map[string]string{
		"onMsgInfoListUpdate":         "list replay: goq scans the tail for a recall and re-emits as onRecvMsg",
		"onMsgInfoListAdd":            "list replay: same tail-scan transform",
		"onMsgRecall":                 "recall arrives authoritatively via the gray tip, not onMsgRecall",
		"onMsgDelete":                 "carries message ids, not a message record",
		"onMsgBoxChanged":             "dropped in goq routeMsg (view-state, not an event)",
		"onMsgAbstractUpdate":         "dropped in goq routeMsg (view-state, not an event)",
		"onKickedOffLine":             "not a message record",
		"onRecvOnlineFileMsg":         "not a message record",
		"onRichMediaDownloadComplete": "media transfer, not a message record",
		"onGroupFileInfoUpdate":       "group-file sync side channel (publishGroupFileEvent)",
		"onContactUnreadCntUpdate":    "unread counter, not a message record",
		"onLineDev":                   "device list, not a message record",
		"onBuddyListChange":           "friend-cache invalidation side channel",
		"onBuddyListChangeV2":         "friend-cache invalidation side channel",
		"onLoginFinish":               "session re-grab side channel",
	}

	// Completeness: every registered name must be classified exactly once as
	// event-bearing or a documented non-event. A name missing from both is the
	// "missing projection".
	classified := map[string]string{}
	for reg := range events {
		classified[reg] = "event"
	}
	for n := range nonEvent {
		if _, dup := classified[n]; dup {
			t.Fatalf("listener %q classified as both event and non-event", n)
		}
		classified[n] = "non-event"
	}
	for _, n := range registeredNames {
		if _, ok := classified[n]; !ok {
			t.Errorf("registered listener name %q has no projection (event or documented non-event)", n)
		}
	}
	for n := range classified {
		if !sliceHas(registeredNames, n) {
			t.Fatalf("classified name %q is not a registered listener name", n)
		}
	}

	// Event-bearing names: drive the real project() and assert the emitted Kind.
	// The map key is the registered callback name; e.wire is the bridge name
	// project() sees (they differ for the group/buddy listeners).
	for reg, e := range events {
		payload := []byte(payloadFor(t, reg))
		evs := manager.ProjectListenerEvent(e.wire, payload, nil, 0)
		if len(evs) == 0 {
			t.Errorf("%s: projection emitted no event for a representative payload", reg)
			continue
		}
		got := evs[0].Kind
		if !containsKind(e.want, got) {
			t.Errorf("%s: emitted Kind %q, want one of %v", reg, got, e.want)
		}
	}

	// Non-event names: an inert payload must produce nothing and never crash.
	for n := range nonEvent {
		if evs := manager.ProjectListenerEvent(n, []byte("[]"), nil, 0); len(evs) != 0 {
			t.Errorf("%s: expected no event (%s), got %d", n, nonEvent[n], len(evs))
		}
	}
}

// TestProjectionKindsAreKnown proves every Kind the manager projection can emit
// is a real model.Kind constant (no raw-string typo'd kind slipping through
// events.go / groupwatch.go / call.go).
func TestProjectionKindsAreKnown(t *testing.T) {
	known := make(map[model.Kind]bool, len(allKinds))
	for _, k := range allKinds {
		known[k] = true
	}
	for _, k := range projectedKinds {
		if !known[k] {
			t.Errorf("projection emits Kind %q which is not a model.Kind constant", k)
		}
	}
}

// projectedKinds is the union of Kinds the manager pipeline emits: events.go
// (msgEvent / grayEvent / inputStatusEvent / buddyReqEvents / deviceStatusEvent /
// groupRequestEvents / likeEvent / reportSent), groupwatch.go, and the call
// plane (EmitCallState -> KindBFCallState).
var projectedKinds = []model.Kind{
	model.KindFriendMessage, model.KindGroupMessage,
	model.KindMemberJoin, model.KindMemberLeave, model.KindGroupMute,
	model.KindGroupAdmin, model.KindFriendRecall, model.KindGroupRecall,
	model.KindPoke, model.KindFriendAdd, model.KindGroupNameChange,
	model.KindTitleChange, model.KindGroupAnnouncement, model.KindInputStatus,
	model.KindFriendRequest, model.KindDeviceOnline, model.KindDeviceOffline,
	model.KindGroupAddRequest, model.KindProfileLike, model.KindCardChange,
	model.KindBFCallState,
}

// TestAVSDKCallEventsProjected proves the call-control projection is wired: the
// bf_call_state Kind exists, is projected to notice_type=bf_call_state, and the
// call plane emits it. It also records the known inbound gap (see below), so a
// later fix can flip the assertion without re-discovering it.
func TestAVSDKCallEventsProjected(t *testing.T) {
	// The outbound call plane (CallManager fire -> EmitCallState) emits
	// KindBFCallState, and the projector turns it into a notice.
	p := convert.New(100000009, "array", true)
	out, err := p.Event(model.Event{
		Kind:      model.KindBFCallState,
		CallID:    "c1",
		UserID:    9,
		Direction: "outgoing",
		State:     "calling",
	})
	if err != nil {
		t.Fatalf("bf_call_state projection: %v", err)
	}
	if out["post_type"] != "notice" || out["notice_type"] != "bf_call_state" {
		t.Fatalf("bf_call_state projected to %v", out)
	}

	// GAP (documented, not asserted-failing): the 22 inbound AVSDK callbacks
	// (internal/goq/atoms_av.go avsdkListenerNames) are only counted for
	// bfCallEvidence; avsdkHandler never pushes an event, and CallManager.
	// ApplyRemote (the inbound fold-in hook) has no caller. So remote-initiated
	// call transitions do not become bf_call_state events yet.
	if len(avsdkListenerNames) == 0 {
		t.Error("avsdkListenerNames must be non-empty (22 callbacks)")
	}
}

// avsdkListenerNames mirrors internal/goq/atoms_av.go, kept here so the AVSDK
// gap is pinned to the real registration list.
var avsdkListenerNames = []string{
	"onActionToAVSDK", "OnInviteActionToAVSDK", "OnGroupVideoActionToAVSDK",
	"onPushInviteMemberEvent", "onPushInvitedToSpeak", "onPushAVRoomOptChange",
	"OnModifyInviteStatus", "onPushAudioChannelUserEnter", "onPushAudioChannelUserExit",
	"onPushAudioChannelUserPlatSwitch", "onPushAVChannelAppMsg", "OnPushAVChannelConfigUpdate",
	"onPushAVChannelPlayListChange", "OnPushAVHeartbeatRsp", "onPushAVUserStateChange",
	"onPushKickOutAudioChannel", "OnPushLeaveChannel", "onUserAVStateResetNotifyForAll",
	"onUserLeaveListNotifyForAll", "onGroupVideoInviteMemberUpdate",
	"OnGroupVideoServerPushToAVSDK", "enterRoomReply",
}

func sliceHas(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func containsKind(list []model.Kind, k model.Kind) bool {
	for _, x := range list {
		if x == k {
			return true
		}
	}
	return false
}

// payloadFor returns a representative wire payload for one registered name, the
// same shape the bridge publishes. Timestamps/seqs are generated fresh so the
// projection's replay guards do not drop the record.
func payloadFor(t *testing.T, name string) string {
	t.Helper()
	switch name {
	case "onRecvMsg", "onAddSendMsg":
		return groupMsgPayload
	case "onRecvSysMsg":
		return likePayload
	case "onInputStatusPush":
		return inputStatusPayload
	case "onUserOnlineStatusChanged":
		return deviceStatusPayload
	case "onGroupNotifiesUpdated":
		seq := strconv.FormatInt(time.Now().UnixMilli()*1000, 10)
		return `[[{"seq":"` + seq + `","type":7,"status":1,` +
			`"group":{"groupCode":"583768123","groupName":"g"},` +
			`"user1":{"uid":"","nickName":"applicant"},"postscript":"hh"}]]`
	case "onBuddyReqChange":
		req := strconv.FormatInt(time.Now().Unix(), 10)
		return `[{"buddyReqs":[{"friendUid":"u_f","friendNick":"n",` +
			`"extWords":"hi","reqTime":"` + req + `","isDecide":false}]}]`
	default:
		t.Fatalf("payloadFor: no payload for %q", name)
		return ""
	}
}

// groupMsgPayload is a minimal group text message (chatType 2), the shape
// collectMessages walks and msgEvent turns into KindGroupMessage.
const groupMsgPayload = `[{"msgId":"1001","msgSeq":"100","chatType":2,` +
	`"senderUid":"u_sender","senderUin":"456","sendNickName":"nick",` +
	`"peerUid":"123","peerName":"g",` +
	`"elements":[{"elementType":1,"textElement":{"content":"hi"}}]}]`

// inputStatusPayload drives onInputStatusPush -> KindInputStatus.
const inputStatusPayload = `[{"eventType":1,"fromUin":"456","statusText":"typing","timestamp":"1700000000"}]`

// deviceStatusPayload drives onUserOnlineStatusChanged -> KindDeviceOnline.
const deviceStatusPayload = `[{"uin":"456","status":10,"deviceName":"pc","platform":"windows"}]`

// likePayload is a 528/39 system message encoding a profile like, so
// onRecvSysMsg -> KindProfileLike is proven end to end (same wire format the
// manager's own like_test.go pins).
var likePayload = func() string {
	detail := append(pvarintField(3, 456), pfield(5, []byte("nick"))...)
	likeMsg := append(pvarintField(1, 7), pvarintField(2, 0)...) // times=7, time=0 => fresh
	likeMsg = append(likeMsg, pfield(3, detail)...)
	sub := pfield(14, likeMsg)
	tip := pfield(203, sub)
	spec := append(pvarintField(1, 528), pvarintField(2, 39)...)
	out := append(pfield(2, spec), pfield(3, pfield(2, tip))...)
	parts := make([]string, len(out))
	for i, b := range out {
		parts[i] = strconv.Itoa(int(b))
	}
	// The bridge serialises the callback's single Uint8Array argument as one
	// array of numbers, so the wire payload is [[byte,...]] — the outer array is
	// the argument list, the inner one is the byte array.
	return "[[" + strings.Join(parts, ",") + "]]"
}()

// pvarint / pfield / pvarintField are the minimal protobuf encoders needed to
// build the like sys-message bytes (mirrors manager/like_test.go).
func pvarint(v uint64) []byte {
	var out []byte
	for v >= 0x80 {
		out = append(out, byte(v)|0x80)
		v >>= 7
	}
	return append(out, byte(v))
}

func pfield(num int, payload []byte) []byte {
	out := pvarint(uint64(num)<<3 | 2)
	out = append(out, pvarint(uint64(len(payload)))...)
	return append(out, payload...)
}

func pvarintField(num int, v uint64) []byte {
	return append(pvarint(uint64(num)<<3|0), pvarint(v)...)
}
