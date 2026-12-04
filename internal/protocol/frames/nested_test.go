package frames

import "testing"

func TestNotificationNestedBusinessInfo(t *testing.T) {
	entry := `electron067475][Main][QLogger][notification/SystemNotificationChannel] createNotification: info =  {"id":"msg","type":"text","title":"test-group","content":"alice：sample text","businessInfo":{"senderUin":"1410806787","peerUin":"40000","chatType":2,"sendNickName":"alice"}}`
	f := Classify(entry)
	if f == nil {
		t.Fatal("expected frame")
	}
	if f.Peer != 40000 {
		t.Errorf("peer = %d", f.Peer)
	}
	if f.Uin != 1410806787 {
		t.Errorf("uin = %d", f.Uin)
	}
	if f.Sender != "alice" {
		t.Errorf("sender = %q", f.Sender)
	}
}
