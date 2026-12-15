package qq

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func TestConfirmedVideoRejectsOldPendingAndIncoming(t *testing.T) {
	var row videoSendRow
	if err := json.Unmarshal([]byte(`{"msgId":"new","sendType":1,"sendStatus":2,"elements":[{"videoElement":{"videoMd5":"abc"}}]}`), &row); err != nil {
		t.Fatal(err)
	}
	key := nativeElementKey([]map[string]any{{"videoElement": map[string]any{"videoMd5": "abc"}}})
	if !confirmedVideo([]videoSendRow{row}, map[string]bool{}, key) {
		t.Fatal("new sent video not recognized")
	}
	if confirmedVideo([]videoSendRow{row}, map[string]bool{"new": true}, key) {
		t.Fatal("old video accepted")
	}
	row.SendStatus = 1
	if confirmedVideo([]videoSendRow{row}, nil, key) {
		t.Fatal("pending video accepted")
	}
	row.SendStatus = 2
	row.SendType = 0
	if confirmedVideo([]videoSendRow{row}, nil, key) {
		t.Fatal("incoming video accepted")
	}
	row.SendType = 1
	if confirmedVideo([]videoSendRow{row}, nil, "V:other\x00") {
		t.Fatal("wrong video accepted")
	}
}

func TestMediaNativeAcceptanceDoesNotConfirmCompletion(t *testing.T) {
	svc, h := startPipeService(t, func(action string, _ []json.RawMessage) (any, error) {
		switch action {
		case "sendMsg":
			return map[string]any{"result": 0}, nil
		case "recentMsgs":
			return map[string]any{"result": 0, "msgList": []any{}}, nil
		default:
			return nil, fmt.Errorf("unexpected call %s", action)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := svc.sendMediaConfirmed(ctx, ChatPrivate, "u_peer", []map[string]any{{"videoElement": map[string]any{"videoMd5": "abc"}}}); err == nil {
		t.Fatal("native acceptance without a completed message was reported as success")
	}
	if sends := h.count("sendMsg"); sends != 1 {
		t.Fatalf("sent %d times", sends)
	}
}

func TestVideoConfirmationSettlesHangingNativeSend(t *testing.T) {
	var sends atomic.Int32
	svc, _ := startPipeService(t, func(action string, _ []json.RawMessage) (any, error) {
		switch action {
		case "sendMsg":
			sends.Add(1)
			return nil, errNoAck
		case "recentMsgs":
			rows := []any{map[string]any{"msgId": "old", "sendType": 1, "sendStatus": 2, "elements": []any{map[string]any{"videoElement": map[string]any{"videoMd5": "abc"}}}}}
			if sends.Load() > 0 {
				rows = []any{map[string]any{"msgId": "new", "sendType": 1, "sendStatus": 2, "elements": []any{map[string]any{"videoElement": map[string]any{"videoMd5": "abc"}}}}}
			}
			return map[string]any{"result": 0, "msgList": rows}, nil
		default:
			return nil, fmt.Errorf("unexpected call %s", action)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	id, err := svc.sendMediaConfirmed(ctx, 1, "u_peer", []map[string]any{{"videoElement": map[string]any{"videoMd5": "abc"}}})
	if err != nil {
		t.Fatal(err)
	}
	if id != "new" {
		t.Fatalf("confirmed server message ID=%q, want new", id)
	}
	if sends.Load() != 1 {
		t.Fatalf("sent %d times", sends.Load())
	}
}
