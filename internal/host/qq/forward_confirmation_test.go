package qq

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNativeForwardDoesNotRetryAfterNotReady(t *testing.T) {
	svc, h := startPipeService(t, func(action string, _ []json.RawMessage) (any, error) {
		return nil, fmt.Errorf("%s: msg service is nullptr", action)
	})
	err := svc.MultiForwardMsgWithComment(context.Background(), Peer{ChatType: ChatGroup, PeerUID: "10002"}, Peer{ChatType: ChatGroup, PeerUID: "10003"}, []string{"source"}, []string{"test"}, []map[string]any{nil})
	if err == nil {
		t.Fatal("native error ignored")
	}
	if calls := h.count("multiForwardMsgWithComment"); calls != 1 {
		t.Fatalf("non-idempotent forward called %d times", calls)
	}
}

func TestForwardExpansionMatches(t *testing.T) {
	var row stagedMessage
	if err := json.Unmarshal([]byte(`{"elements":[{"videoElement":{"videoMd5":"hash"}}]}`), &row); err != nil {
		t.Fatal(err)
	}
	if !forwardExpansionMatches([]stagedMessage{row}, []string{"V:hash\x00"}) {
		t.Fatal("valid expanded video rejected")
	}
	for _, rows := range [][]stagedMessage{nil, {{MsgID: "empty"}}, {row, row}} {
		if forwardExpansionMatches(rows, []string{"V:hash\x00"}) {
			t.Fatal("empty, missing or extra nodes accepted")
		}
	}
	if forwardExpansionMatches([]stagedMessage{row}, []string{"V:other\x00"}) {
		t.Fatal("different video accepted")
	}
}

func TestForwardExpansionPreservesMixedSegmentsInOneNode(t *testing.T) {
	const content = `{"elements":[{"textElement":{"content":"mixed"}},{"faceElement":{"faceIndex":277}},{"picElement":{"md5HexStr":"image-hash"}},{"pttElement":{"md5HexStr":"voice-hash"}},{"videoElement":{"videoMd5":"video-hash"}},{"fileElement":{"fileMd5":"file-hash","fileName":"sample.txt"}}]}`
	decode := func(raw string) stagedMessage {
		t.Helper()
		var row stagedMessage
		if err := json.Unmarshal([]byte(raw), &row); err != nil {
			t.Fatal(err)
		}
		return row
	}
	want := []string{"T:mixed\x00F:277\x00I:image-hash\x00R:voice-hash\x00V:video-hash\x00L:file-hash:sample.txt\x00"}
	if err := forwardExpansionError([]stagedMessage{decode(content)}, want); err != nil {
		t.Fatalf("complete mixed message rejected: %v", err)
	}
	for _, change := range []struct{ name, old, replacement string }{
		{"voice replaced with text", `{"pttElement":{"md5HexStr":"voice-hash"}}`, `{"textElement":{"content":"[语音] 4\""}}`},
		{"missing image", `{"picElement":{"md5HexStr":"image-hash"}},`, ``},
		{"different video", `video-hash`, `other-hash`},
		{"unrecognized extra segment", `"elements":[`, `"elements":[{"elementType":999},`},
	} {
		t.Run(change.name, func(t *testing.T) {
			row := decode(strings.Replace(content, change.old, change.replacement, 1))
			if err := forwardExpansionError([]stagedMessage{row}, want); err == nil {
				t.Fatal("changed mixed message accepted")
			}
		})
	}
	row := decode(content)
	row.Elements[0], row.Elements[1] = row.Elements[1], row.Elements[0]
	if forwardExpansionMatches([]stagedMessage{row}, want) {
		t.Fatal("reordered segments accepted")
	}
	row = decode(content)
	if forwardExpansionMatches([]stagedMessage{{Elements: row.Elements[:3]}, {Elements: row.Elements[3:]}}, want) {
		t.Fatal("one mixed message split into separate nodes accepted")
	}
}

func TestForwardExistingRejectsUnverifiableSourceBeforeSending(t *testing.T) {
	for _, payload := range []string{`{"result":0,"msgList":[]}`, `{"result":1,"errMsg":"unavailable"}`, `{"result":0,"msgList":[{"msgId":"source","elements":[{"elementType":999}]}]}`} {
		t.Run(payload, func(t *testing.T) {
			var reply any
			if err := json.Unmarshal([]byte(payload), &reply); err != nil {
				t.Fatal(err)
			}
			svc, h := startPipeService(t, func(action string, _ []json.RawMessage) (any, error) {
				if action == "messageById" {
					return reply, nil
				}
				return nil, fmt.Errorf("unexpected call %s", action)
			})
			svc.uidCache = map[string]string{"10001": "u_self"}
			_, err := svc.ForwardExisting(context.Background(), Peer{ChatType: ChatGroup, PeerUID: "10002"}, Peer{ChatType: ChatGroup, PeerUID: "10003"}, []string{"source"}, []string{"test"}, []map[string]any{nil}, 10001)
			if err == nil {
				t.Fatal("unverifiable source accepted")
			}
			calls := h.snapshot()
			if len(calls) != 1 || calls[0].action != "messageById" {
				t.Fatalf("calls before source validation: %+v", calls)
			}
		})
	}
}

func TestForwardExistingReadsRequestedSourceID(t *testing.T) {
	svc, h := startPipeService(t, func(action string, _ []json.RawMessage) (any, error) {
		switch action {
		case "messageById":
			return map[string]any{
				"result": 0,
				"msgList": []any{map[string]any{
					"msgId":    "old-source",
					"elements": []any{map[string]any{"textElement": map[string]any{"content": "old content"}}},
				}},
			}, nil
		case "recentMsgs":
			return nil, fmt.Errorf("stop at destination baseline")
		default:
			return nil, fmt.Errorf("unexpected call %s", action)
		}
	})
	svc.uidCache = map[string]string{"10001": "u_self"}
	_, err := svc.ForwardExisting(context.Background(), Peer{ChatType: ChatGroup, PeerUID: "10002"}, Peer{ChatType: ChatGroup, PeerUID: "10003"}, []string{"old-source"}, []string{"test"}, []map[string]any{nil}, 10001)
	if err == nil {
		t.Fatal("baseline failure was not returned")
	}
	targeted := h.paramsFor("messageById")
	if len(targeted) != 1 || len(targeted[0]) != 3 || string(targeted[0][2]) != `"old-source"` {
		t.Fatalf("unexpected source arguments: %v", targeted)
	}
	baseline := h.paramsFor("recentMsgs")
	if len(baseline) != 1 || len(baseline[0]) != 3 || string(baseline[0][1]) != `"10002"` {
		t.Fatalf("source lookup did not reach destination baseline: %v", baseline)
	}
}

func TestForwardConfirmationSettlesHangingNativeCall(t *testing.T) {
	var sends atomic.Int32
	svc, _ := startPipeService(t, func(action string, _ []json.RawMessage) (any, error) {
		switch action {
		case "multiForwardMsgWithComment":
			sends.Add(1)
			return nil, errNoAck
		case "recentMsgs":
			rows := []any{}
			if sends.Load() > 0 {
				rows = append(rows, map[string]any{"msgId": "completed-card", "senderUid": "u_self", "sendStatus": 2, "sendType": 5, "msgType": 11, "elements": []any{map[string]any{"arkElement": map[string]any{"bytesData": `{"app":"com.tencent.multimsg","meta":{"detail":{"resid":"resid"}}}`}}}})
			}
			return map[string]any{"result": 0, "msgList": rows}, nil
		case "fetchMultiMsgRaw":
			return map[string]any{"result": 0, "msgList": []any{map[string]any{"elements": []any{map[string]any{"textElement": map[string]any{"content": "wanted"}}}}}}, nil
		default:
			return nil, fmt.Errorf("unexpected call %s", action)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	card, err := svc.sendForwardConfirmed(ctx, Peer{ChatType: ChatGroup, PeerUID: "10002"}, Peer{ChatType: ChatGroup, PeerUID: "10003"}, []string{"source"}, []string{"test"}, []map[string]any{nil}, map[string]struct{}{}, "u_self", []string{"T:wanted\x00"})
	if err != nil || card.ServerMsgID != "completed-card" {
		t.Fatalf("card=%+v err=%v", card, err)
	}
	if sends.Load() != 1 {
		t.Fatalf("native forward called %d times", sends.Load())
	}
}

func TestWaitForwardCardRequiresOwnCompletedExpandedContent(t *testing.T) {
	makeCard := func(id, sender string, status int) map[string]any {
		return map[string]any{"msgId": id, "senderUid": sender, "sendStatus": status, "sendType": 5, "msgType": 11,
			"elements": []any{map[string]any{"arkElement": map[string]any{"bytesData": `{"app":"com.tencent.multimsg","meta":{"detail":{"resid":"resid"}}}`}}}}
	}
	svc, h := startPipeService(t, func(action string, params []json.RawMessage) (any, error) {
		switch action {
		case "recentMsgs":
			return map[string]any{"result": 0, "msgList": []any{makeCard("good", "self", 2), makeCard("wrong-content", "self", 2), makeCard("pending", "self", 0), makeCard("incoming", "other", 2), makeCard("old", "self", 2)}}, nil
		case "fetchMultiMsgRaw":
			var id string
			if len(params) >= 3 {
				_ = json.Unmarshal(params[2], &id)
			}
			text := "wanted"
			if id == "wrong-content" {
				text = "other"
			}
			return map[string]any{"result": 0, "msgList": []any{map[string]any{"elements": []any{map[string]any{"textElement": map[string]any{"content": text}}}}}}, nil
		default:
			return nil, fmt.Errorf("unexpected call %s", action)
		}
	})
	card, err := svc.waitForwardCard(context.Background(), Peer{ChatType: ChatPrivate, PeerUID: "peer"}, map[string]struct{}{"old": {}}, "self", []string{"T:wanted\x00"})
	if err != nil {
		t.Fatal(err)
	}
	fetched := make([]string, 0, 2)
	for _, call := range h.paramsFor("fetchMultiMsgRaw") {
		var id string
		if len(call) >= 3 {
			_ = json.Unmarshal(call[2], &id)
		}
		fetched = append(fetched, id)
	}
	if card.ServerMsgID != "good" || strings.Join(fetched, ",") != "wrong-content,good" {
		t.Fatalf("wrong card or unsafe fetches: card=%+v fetched=%v", card, fetched)
	}
}
