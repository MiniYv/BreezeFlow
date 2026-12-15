package qqsrc

import (
	"testing"

	"obrt/internal/model"
	"obrt/internal/protocol/frames"
)

// Records shaped like the pair QQ writes when this account sends to a group:
// the tray decision pairs the conversation with the chat kind, and the
// notification prefixes the summary with the sender name.
const (
	sentHintLine = `[1795350775708][Main][QLogger][system-tray/TaskBarFlash] [TaskBarFlash] getIfNeedNotify:  10003 2 1 1 false false`
	sentNotify   = `[1795350775708][Main][QLogger][notification-audio-service/NotificationAudioService] [notificationAudioService] onRecentContactNotification triggered isArray=true length=1 name=某群 summary=miniyv：捕获源自测769`
)

func TestNotificationBecomesGroupWithSelfSender(t *testing.T) {
	h := newHintState()
	h.observe(sentHintLine)

	std := frames.Classify(sentNotify)
	if std == nil {
		t.Fatal("notification was not classified")
	}
	h.apply(std)
	if std.Peer != 10003 {
		t.Fatalf("peer not filled from the hint: %+v", std)
	}
	if std.Chat != "group" {
		t.Fatalf("chat kind not filled from the hint: %q", std.Chat)
	}

	ev, ok := toModelEventSelf(std, 10001, "miniyv", nil)
	if !ok {
		t.Fatal("no event")
	}
	if ev.Kind != model.KindGroupMessage {
		t.Fatalf("kind = %s, want group_message", ev.Kind)
	}
	if ev.GroupID != 10003 {
		t.Fatalf("group id = %d", ev.GroupID)
	}
	if ev.UserID != 10001 {
		t.Fatalf("user id = %d, want self uin (message_sent)", ev.UserID)
	}
	if !ev.IsSelfSent() {
		t.Fatalf("IsSelfSent false: %+v", ev)
	}
}

func TestNotificationWithoutSenderPrefixIsNotSelfSent(t *testing.T) {
	std := frames.Classify(`[1795350775708][Main][QLogger][notification-audio-service/NotificationAudioService] [notificationAudioService] onRecentContactNotification triggered isArray=true length=1 name=某群 summary=：捕获源自测769`)
	if std == nil {
		t.Fatal("notification was not classified")
	}
	std.Peer, std.Chat = 10003, "group"
	ev, ok := toModelEventSelf(std, 10001, "", nil)
	if !ok {
		t.Fatal("no event")
	}
	if ev.UserID != 0 || ev.IsSelfSent() {
		t.Fatalf("blank sender must not be claimed as self-sent: %+v", ev)
	}
}
