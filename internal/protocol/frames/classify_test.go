package frames

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestClassifyNotificationFullJSON(t *testing.T) {
	entry := `[1795206189726][Main][QLogger][notification] showMsgNotification: [0:2,2] {"id":"40000","contactId":"7694751997099183263","chatType":2,"senderUid":"u_eNsz4v3vDoIhpZ0N57e0SA","senderUin":"1410806787","peerUid":"40000","peerUin":"40000","msgSeq":"15668","msgTime":"1795206190","sendRemarkName":"","sendMemberName":"","sendNickName":"alice","peerName":"test-group","abstractContent":[{"elementType":1,"content":"sample text"}]}`
	f := Classify(entry)
	if f == nil {
		t.Fatal("expected frame")
	}
	if f.Kind != "message" {
		t.Errorf("kind = %s", f.Kind)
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
	if f.Time != 1795206189 {
		t.Errorf("time = %d", f.Time)
	}
}

func TestClassifyCutOffJSON(t *testing.T) {
	entry := `electron043250 createNotification: info =  {"id":"msg","type":"text","title":"test-group","content":"alice：sample text","icon":{"uid":"40000"},"businessInfo":{"senderUin":"1410806787","peerUin":"40000","sendNickName":"alice","msgTime":"1795206067`
	f := Classify(entry)
	if f == nil {
		t.Fatal("expected frame")
	}
	if f.Sender != "alice" {
		t.Errorf("sender = %q", f.Sender)
	}
	if f.Peer != 40000 {
		t.Errorf("peer = %d", f.Peer)
	}
	if f.Uin != 1410806787 {
		t.Errorf("uin = %d", f.Uin)
	}
}

func TestClassifyEventName(t *testing.T) {
	f := Classify(`electronnodeIKernelMsgListener-onRecvActiveMsgkBarFlash] shouldFlashFrame`)
	if f == nil || f.Name != "onRecvActiveMsg" {
		t.Fatalf("frame=%v name=%v", f, f.Name)
	}
	if f.Kind != "event" {
		t.Errorf("kind = %s", f.Kind)
	}
}

func TestClassifyContents(t *testing.T) {
	entry := `[1795206076908][Render] [AIO][ChatStore][setMsgCache][Recv] key->40000 newMsgList:->length->20  contents->["我是谁 (15642 | 7710350923047223443 | kMix | kText)`
	f := Classify(entry)
	if f == nil {
		t.Fatal("expected frame")
	}
	if f.Name != "msgHistory" {
		t.Errorf("name = %s", f.Name)
	}
	if f.Peer != 40000 {
		t.Errorf("peer = %d", f.Peer)
	}
}

func TestRenderObjectAndArray(t *testing.T) {
	f := &StandardEventFrame{
		Name: "onRecvMsg", Peer: 40000, Uin: 1410806787,
		Sender: "alice", Content: "sample text", Time: 1795206190, Kind: "message",
	}
	obj, err := f.Render(FormatObject)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(obj), `"name":"onRecvMsg"`) {
		t.Errorf("object missing name: %s", obj)
	}
	arr, err := f.Render(FormatArray)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("array: %s", arr)
	var elements []json.RawMessage
	if err := json.Unmarshal(arr, &elements); err != nil {
		t.Fatal(err)
	}
	if len(elements) != 8 {
		t.Errorf("array element count = %d", len(elements))
	}
}
