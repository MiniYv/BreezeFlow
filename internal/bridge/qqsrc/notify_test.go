package qqsrc

import (
	"testing"

	"obrt/internal/model"
	"obrt/internal/protocol/frames"
)

// The two records QQ writes when this account sends to a group, captured
// verbatim: the tray decision pairs the conversation with the chat kind, and the
// notification carries the summary prefixed with the sender.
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