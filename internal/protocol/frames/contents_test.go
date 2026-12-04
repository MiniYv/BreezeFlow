package frames

import "testing"

func TestParseContentsExtractsNewestText(t *testing.T) {
	entry := `[1795218157168][Render][HiddenPoolBaseWin][QLogger][Aio/ChatStore] [AIO][ChatStore][setMsgCache][Recv] key->992330806 newMsgList:->length->20  contents->["kEmoticon (61361 | 7710402630150039107  | kMix | kEmoticon)","wo xian zai 12 (61362 | 7710402698774525256  | kMix | kText)","wo you ban 4 (61363 | 7710402784343201111  | kMix | kText)`
	f := Classify(entry)
	if f == nil {
		t.Fatal("expected frame")
	}
	if f.Name != "msgHistory" || f.Kind != "message" {
		t.Errorf("name=%s kind=%s", f.Name, f.Kind)
	}
	if f.Peer != 992330806 {
		t.Errorf("peer=%d", f.Peer)
	}
	if f.Content != "wo you ban 4" {
		t.Errorf("content=%q", f.Content)
	}
}

func TestParseContentsNoText(t *testing.T) {
	entry := `key->123 contents->["pic (1 | 2 | kMix | kPic)"`
	f := Classify(entry)
	if f == nil {
		t.Fatal("expected frame")
	}
	if f.Content != "" {
		t.Errorf("content should be empty, got %q", f.Content)
	}
}

func TestParseRecentNotificationSelfSent(t *testing.T) {
	entry := "[1795235975121][Main][QLogger][notification-audio-service/NotificationAudioService] [notificationAudioService] onRecentContactNotification triggered isArray=true length=1 name=xuejie summary=final test 666"
	f := Classify(entry)
	if f == nil {
		t.Fatal("expected frame")
	}
	if f.Name != "recentContactNotification" || f.Kind != "message" {
		t.Errorf("name=%s kind=%s", f.Name, f.Kind)
	}
	if f.Sender != "xuejie" {
		t.Errorf("sender=%q", f.Sender)
	}
	if f.Content != "final test 666" {
		t.Errorf("content=%q", f.Content)
	}
}