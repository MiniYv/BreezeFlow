package main

// atoms_listener_test.go — proves the pure-Go listener logic (revokeElement
// tail scan and event frame building) without cgo or a live QQ. The napi
// registration path is exercised end-to-end only inside QQ.

import (
	"encoding/json"
	"testing"
)

func revokeRec() map[string]any {
	return map[string]any{
		"msgId": "1",
		"elements": []any{
			map[string]any{
				"grayTipElement": map[string]any{
					"revokeElement": map[string]any{"operator": "123"},
				},
			},
		},
	}
}

func textRec() map[string]any {
	return map[string]any{
		"msgId": "2",
		"elements": []any{
			map[string]any{
				"textElement": map[string]any{"content": "hi"},
			},
		},
	}
}

func TestHasRevokeElement(t *testing.T) {
	if !hasRevokeElement(revokeRec()) {
		t.Fatal("revoke record not detected")
	}
	if hasRevokeElement(textRec()) {
		t.Fatal("text record wrongly detected as revoke")
	}
	// A null revokeElement is falsy, matching goq's truthy check.
	nullRec := map[string]any{
		"elements": []any{
			map[string]any{"grayTipElement": map[string]any{"revokeElement": nil}},
		},
	}
	if hasRevokeElement(nullRec) {
		t.Fatal("null revokeElement must not match")
	}
}

func TestFindRevokeScansTail(t *testing.T) {
	list := make([]any, 0, 60)
	for i := 0; i < 59; i++ {
		list = append(list, textRec())
	}
	list = append(list, revokeRec())
	if got := findRevoke(list); got == nil || got["msgId"] != "1" {
		t.Fatalf("tail revoke not found: %+v", got)
	}
}

func TestFindRevokeSkipsHead(t *testing.T) {
	// A revoke older than the 50-record tail is a stale replay, not a live
	// recall, so it must be dropped.
	list := make([]any, 0, 60)
	list = append(list, revokeRec())
	for i := 0; i < 59; i++ {
		list = append(list, textRec())
	}
	if got := findRevoke(list); got != nil {
		t.Fatalf("stale head revoke must be dropped, got %+v", got)
	}
}

func TestFindRevokeNonArray(t *testing.T) {
	if got := findRevoke(nil); got != nil {
		t.Fatalf("nil list must yield nil, got %+v", got)
	}
}

func TestBuildEventFrame(t *testing.T) {
	raw, err := buildEventFrame("onRecvMsg", json.RawMessage(`[{"msgId":"1"}]`))
	if err != nil {
		t.Fatalf("buildEventFrame: %v", err)
	}
	var f frame
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("unmarshal frame: %v", err)
	}
	if f.V != 1 || f.T != tEvent {
		t.Fatalf("frame v/t = %d/%q, want 1/%q", f.V, f.T, tEvent)
	}
	var body listenerEventBody
	if err := json.Unmarshal(f.Body, &body); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	if body.Name != "onRecvMsg" {
		t.Fatalf("body name = %q, want onRecvMsg", body.Name)
	}
	if string(body.Payload) != `[{"msgId":"1"}]` {
		t.Fatalf("body payload = %s", body.Payload)
	}
}

func TestMsgListenerNamesCount(t *testing.T) {
	if len(msgListenerNames) != 17 {
		t.Fatalf("msg listener count = %d, want 17", len(msgListenerNames))
	}
	seen := map[string]bool{}
	for _, n := range msgListenerNames {
		if seen[n] {
			t.Fatalf("duplicate listener name %q", n)
		}
		seen[n] = true
	}
}

// TestListenerNameSetsPinned locks the exact registration lists so a name added
// or removed in atoms_listener.go / atoms_av.go fails here, forcing the
// developer to also update internal/eventpipeline's completeness table. Without
// this pin, a newly registered name could silently lack a projection.
func TestListenerNameSetsPinned(t *testing.T) {
	wantMsg := []string{
		"onRecvMsg", "onRecvSysMsg", "onMsgInfoListUpdate", "onMsgInfoListAdd",
		"onAddSendMsg", "onMsgRecall", "onMsgDelete", "onMsgBoxChanged",
		"onMsgAbstractUpdate", "onKickedOffLine", "onRecvOnlineFileMsg",
		"onRichMediaDownloadComplete", "onGroupFileInfoUpdate", "onContactUnreadCntUpdate",
		"onInputStatusPush", "onUserOnlineStatusChanged", "onLineDev",
	}
	if len(msgListenerNames) != len(wantMsg) {
		t.Fatalf("msg listener count = %d, want %d", len(msgListenerNames), len(wantMsg))
	}
	for i, n := range wantMsg {
		if msgListenerNames[i] != n {
			t.Fatalf("msg listener[%d] = %q, want %q", i, msgListenerNames[i], n)
		}
	}

	wantAv := []string{
		"onActionToAVSDK", "OnInviteActionToAVSDK", "OnGroupVideoActionToAVSDK",
		"onPushInviteMemberEvent", "onPushInvitedToSpeak", "onPushAVRoomOptChange",
		"OnModifyInviteStatus", "onPushAudioChannelUserEnter", "onPushAudioChannelUserExit",
		"onPushAudioChannelUserPlatSwitch", "onPushAVChannelAppMsg", "OnPushAVChannelConfigUpdate",
		"onPushAVChannelPlayListChange", "OnPushAVHeartbeatRsp", "onPushAVUserStateChange",
		"onPushKickOutAudioChannel", "OnPushLeaveChannel", "onUserAVStateResetNotifyForAll",
		"onUserLeaveListNotifyForAll", "onGroupVideoInviteMemberUpdate",
		"OnGroupVideoServerPushToAVSDK", "enterRoomReply",
	}
	if len(avsdkListenerNames) != len(wantAv) {
		t.Fatalf("avsdk listener count = %d, want %d", len(avsdkListenerNames), len(wantAv))
	}
	for i, n := range wantAv {
		if avsdkListenerNames[i] != n {
			t.Fatalf("avsdk listener[%d] = %q, want %q", i, avsdkListenerNames[i], n)
		}
	}
}
