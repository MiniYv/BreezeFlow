package frames

import "testing"

// Real line captured from the napi string channel. Keeping the original
// spacing and escape sequences matters: the parser relies on the " | " tail
// form that QQ actually emits, not an idealized one.
const realCacheLine = `N8 [1795313983400][Render][HiddenPoolBaseWin][QLogger][Aio/ChatStore] ` +
	`[AIO][ChatStore][setMsgCache][Recv] key->10004 newMsgList:->length->20  contents->[` +
	`\"kEmoticon (19672 | 7710814547209181859  | kMix | kEmoticon)\",` +
	`\"就算判29 (19673 | 7710814560704669430  | kMix | kText)\",` +
	`\"接受了11 (19674 | 7710814621761210920  | kMix | kText)\",` +
	`\"kFace (19679 | 7710814662738617749  | kMix | kFace)\",` +
	`\"然后呢3 (19690 | 7710814834730248342  | kMix | kText)\"] ` +
	`cacheMsgMaxCountPerChat->20`

func TestParseMsgCacheRealLine(t *testing.T) {
	mc := ParseMsgCache(realCacheLine)
	if mc == nil {
		t.Fatal("ParseMsgCache returned nil for a real setMsgCache line")
	}
	if mc.Peer != 10004 {
		t.Fatalf("peer = %d, want 10004", mc.Peer)
	}
	if len(mc.Entries) != 5 {
		t.Fatalf("entries = %d, want 5", len(mc.Entries))
	}
	// The first element is an emoticon and carries no text.
	if mc.Entries[0].Elem != "kEmoticon" {
		t.Fatalf("first elem = %q, want kEmoticon", mc.Entries[0].Elem)
	}
	if mc.Entries[1].Text != "就算判29" {
		t.Fatalf("first text = %q, want 就算判29", mc.Entries[1].Text)
	}
	if mc.Entries[1].MsgID != "7710814560704669430" {
		t.Fatalf("msgId = %q", mc.Entries[1].MsgID)
	}
	if mc.Entries[1].Seq != "19673" {
		t.Fatalf("seq = %q, want 19673", mc.Entries[1].Seq)
	}
	texts := mc.Texts()
	if len(texts) != 3 {
		t.Fatalf("texts = %d, want 3 (emoticon and face dropped)", len(texts))
	}
	if texts[2] != "然后呢3" {
		t.Fatalf("last text = %q, want 然后呢3", texts[2])
	}
}

func TestParseMsgCacheIgnoresNonCacheLines(t *testing.T) {
	for _, s := range []string{
		"N8 nt emit nodeIKernelMsgListener-onRecvMsg",
		"N8 [AIO][ChatStore][setMsgCache]type->0 cacheKey->undefined list->1",
		// Send direction must not produce receive events.
		`[AIO][ChatStore][setMsgCache][Send] key->10004 contents->["hi (1 | 2 | kMix | kText)"]`,
	} {
		if mc := ParseMsgCache(s); mc != nil {
			t.Fatalf("ParseMsgCache(%q) = %+v, want nil", s, mc)
		}
	}
}

func TestScanChatTypesPairsAdjacentLines(t *testing.T) {
	batch := []string{
		"N8 [Main][QLogger][TaskBarFlash] shouldFlashFrame, peerUid:  10004 shouldFlashFrame:  true",
		"N8 [Main][QLogger][NotificationAudio] chatType=2 contactId=7702428133841756891",
		"N8 [Main][QLogger][TaskBarFlash] shouldFlashFrame, peerUid:  516146012 shouldFlashFrame:  false",
		"N8 [Main][QLogger][NotificationAudio] chatType=1 contactId=123",
	}
	got := map[string]int{}
	ScanChatTypes(batch, got)
	if got["10004"] != 2 {
		t.Fatalf("peer 10004 chat = %d, want 2", got["10004"])
	}
	if got["516146012"] != 1 {
		t.Fatalf("peer 516146012 chat = %d, want 1", got["516146012"])
	}
}

func TestMsgCacheToEventsFiltersNonText(t *testing.T) {
	mc := ParseMsgCache(realCacheLine)
	types := map[string]int{"10004": 2}
	events := MsgCacheToEvents(mc, types, nil)
	if len(events) != 3 {
		t.Fatalf("events = %d, want 3", len(events))
	}
	for _, e := range events {
		if e.Chat != "group" {
			t.Fatalf("chat = %q, want group", e.Chat)
		}
		if e.Peer != 10004 {
			t.Fatalf("peer = %d", e.Peer)
		}
		if e.MsgID == "" {
			t.Fatal("msgId must be set: dedup depends on it")
		}
		if e.Content == "" {
			t.Fatal("content must not be empty")
		}
	}
	if events[0].Content != "就算判29" {
		t.Fatalf("first event content = %q", events[0].Content)
	}
}

func TestMsgCacheToEventsPrivateChat(t *testing.T) {
	mc := ParseMsgCache(realCacheLine)
	events := MsgCacheToEvents(mc, map[string]int{"10004": 1}, nil)
	if len(events) == 0 {
		t.Fatal("want events")
	}
	if events[0].Chat != "private" {
		t.Fatalf("chat = %q, want private", events[0].Chat)
	}
}

// Real private-chat line: the conversation id is a u_xxx uid, not a number.
const realPrivateLine = `N8 [1795315241324][Render][HiddenPoolBaseWin][QLogger][Aio/ChatStore] ` +
	`[AIO][ChatStore][setMsgCache][Recv] key->u_0QUrlThuTDRhmg__N4OjXw newMsgList:->length->20  ` +
	`contents->[\"WS反6 (50785 | 7710819757569405052  | kMix | kText)\",` +
	`\"做一个13 (50787 | 7710819804582049404  | kMix | kText)\"] ` +
	`cacheMsgMaxCountPerChat->20`

func TestParseMsgCachePrivateUID(t *testing.T) {
	mc := ParseMsgCache(realPrivateLine)
	if mc == nil {
		t.Fatal("ParseMsgCache returned nil for a private-chat line")
	}
	if mc.PeerUID != "u_0QUrlThuTDRhmg__N4OjXw" {
		t.Fatalf("peerUID = %q", mc.PeerUID)
	}
	// A uid has no numeric form; Peer stays zero rather than being mangled.
	if mc.Peer != 0 {
		t.Fatalf("Peer = %d, want 0 for a uid conversation", mc.Peer)
	}
	if len(mc.Entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(mc.Entries))
	}
}

func TestChatKindOfDistinguishesUIDFromGroupNumber(t *testing.T) {
	cases := map[string]int{
		"10004":             2, // group number
		"516146012":              2, // group number
		"u_0QUrlThuTDRhmg__N4OjXw": 1,
		"u-AbCdEf":               1,
	}
	for uid, want := range cases {
		if got := ChatKindOf(uid); got != want {
			t.Fatalf("ChatKindOf(%q) = %d, want %d", uid, got, want)
		}
	}
}

func TestMsgCacheToEventsPrivateUID(t *testing.T) {
	mc := ParseMsgCache(realPrivateLine)
	events := MsgCacheToEvents(mc, nil, nil)
	if len(events) != 2 {
		t.Fatalf("events = %d, want 2", len(events))
	}
	for _, e := range events {
		if e.Chat != "private" {
			t.Fatalf("chat = %q, want private", e.Chat)
		}
		if e.PeerUID != "u_0QUrlThuTDRhmg__N4OjXw" {
			t.Fatalf("peerUID = %q", e.PeerUID)
		}
	}
	if events[0].Content != "WS反6" {
		t.Fatalf("first content = %q", events[0].Content)
	}
}

func TestScanChatTypesHandlesUIDPeer(t *testing.T) {
	batch := []string{
		"N8 [Main] shouldFlashFrame, peerUid:  u_0QUrlThuTDRhmg__N4OjXw shouldFlashFrame: false",
		"N8 [Main] shouldPlayAudio chatType=1 contactId=7626894933334428554",
	}
	got := map[string]int{}
	ScanChatTypes(batch, got)
	if got["u_0QUrlThuTDRhmg__N4OjXw"] != 1 {
		t.Fatalf("uid chat = %d, want 1 (map=%v)", got["u_0QUrlThuTDRhmg__N4OjXw"], got)
	}
}