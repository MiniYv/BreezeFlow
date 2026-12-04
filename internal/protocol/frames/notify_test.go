package frames

import "testing"

// Real notification lines captured from the napi channel. The group name
// contains spaces and an ampersand, which is why parsing cannot split on
// whitespace.
func TestParseNotificationGroup(t *testing.T) {
	const line = `N8 [1795319027030][Main][QLogger][notification-audio-service/NotificationAudioService] ` +
		`[notificationAudioService] onRecentContactNotification triggered isArray=true length=1 ` +
		`name=华强北安卓表 & AI技术交流群 summary=Mon3tr：t3code`
	n := ParseNotification(line)
	if n == nil {
		t.Fatal("ParseNotification returned nil")
	}
	if n.Name != "华强北安卓表 & AI技术交流群" {
		t.Fatalf("name = %q", n.Name)
	}
	if n.Summary != "Mon3tr：t3code" {
		t.Fatalf("summary = %q", n.Summary)
	}
	sender, text := n.SplitSender()
	if sender != "Mon3tr" {
		t.Fatalf("sender = %q, want Mon3tr", sender)
	}
	if text != "t3code" {
		t.Fatalf("text = %q, want t3code", text)
	}
}

func TestParseNotificationPrivateNoSenderPrefix(t *testing.T) {
	const line = `[notificationAudioService] onRecentContactNotification triggered ` +
		`isArray=true length=1 name=αβγεδξτ summary=万一别人给你整个刷屏很火就完了。`
	n := ParseNotification(line)
	if n == nil {
		t.Fatal("nil")
	}
	if n.Name != "αβγεδξτ" {
		t.Fatalf("name = %q", n.Name)
	}
	sender, text := n.SplitSender()
	if sender != "" {
		t.Fatalf("sender = %q, want empty for a private message", sender)
	}
	if text != "万一别人给你整个刷屏很火就完了。" {
		t.Fatalf("text = %q", text)
	}
}

func TestParseNotificationIgnoresOtherLines(t *testing.T) {
	for _, s := range []string{
		`[QLogger][system-tray/TaskBarFlash] shouldFlashFrame, peerUid:  1`,
		`[QLogger][notification] [msgNotification] onRecentContactListChanged: showBuddyNotify=true`,
	} {
		if n := ParseNotification(s); n != nil {
			t.Fatalf("ParseNotification(%q) = %+v, want nil", s, n)
		}
	}
}

func TestNotificationToEventGroup(t *testing.T) {
	const line = `onRecentContactNotification triggered length=1 ` +
		`name=华强北安卓表 & AI技术交流群 summary=Mon3tr：t3code`
	n := ParseNotification(line)
	e := NotificationToEvent(n, 2, "1031894167")
	if e == nil {
		t.Fatal("nil event")
	}
	if e.Chat != "group" {
		t.Fatalf("chat = %q", e.Chat)
	}
	if e.Sender != "Mon3tr" {
		t.Fatalf("sender = %q", e.Sender)
	}
	if e.Content != "t3code" {
		t.Fatalf("content = %q", e.Content)
	}
	if e.Peer != 1031894167 {
		t.Fatalf("peer = %d", e.Peer)
	}
}

func TestNotificationToEventPrivate(t *testing.T) {
	const line = `onRecentContactNotification triggered length=1 ` +
		`name=αβγεδξτ summary=消息内容`
	n := ParseNotification(line)
	e := NotificationToEvent(n, 1, "u_0QUrlThuTDRhmg__N4OjXw")
	if e.Chat != "private" {
		t.Fatalf("chat = %q, want private", e.Chat)
	}
	if e.Content != "消息内容" {
		t.Fatalf("content = %q", e.Content)
	}
	if e.PeerUID != "u_0QUrlThuTDRhmg__N4OjXw" {
		t.Fatalf("peerUid = %q", e.PeerUID)
	}
}

func TestLooksLikeTime(t *testing.T) {
	if !looksLikeTime("12:30") {
		t.Fatal("12:30 should look like a time")
	}
	if looksLikeTime("Mon3tr") {
		t.Fatal("Mon3tr is a name, not a time")
	}
}