package qq

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func TestStickerDetectionWithReplyElement(t *testing.T) {
	sticker := map[string]any{
		"picElement": map[string]any{"md5HexStr": "abc123", "fileName": "abc123.png", "picSubType": 1},
	}
	plainPic := map[string]any{
		"picElement": map[string]any{"md5HexStr": "abc123", "fileName": "abc123.png"},
	}
	reply := map[string]any{"replyElement": map[string]any{"sourceMsgIdInRecords": "src-1"}}
	if !isStickerElems([]map[string]any{reply, sticker}) {
		t.Fatal("reply+sticker must use sticker confirmation")
	}
	if isStickerElems([]map[string]any{reply, plainPic}) {
		t.Fatal("reply+image must stay on the media confirmation path")
	}
	pic := stickerPic([]map[string]any{reply, sticker})
	if pic == nil || pic["md5HexStr"] != "abc123" {
		t.Fatalf("sticker pic not found: %+v", pic)
	}
}

func TestReplyStickerConfirmationDoesNotHangOnEchoMismatch(t *testing.T) {
	elems := []map[string]any{
		{"elementType": 7, "replyElement": map[string]any{"sourceMsgIdInRecords": "src-1"}},
		{"elementType": 8, "picElement": map[string]any{
			"md5HexStr": "abc123", "fileName": "abc123.png", "picSubType": 1, "summary": "[动画表情]",
		}},
	}
	var sends atomic.Int32
	svc, h := startPipeService(t, func(action string, _ []json.RawMessage) (any, error) {
		switch action {
		case "sendMsg":
			sends.Add(1)
			return map[string]any{"result": 0}, nil
		case "recentMsgs":
			oldRow := map[string]any{
				"msgId": "old", "sendType": 1, "sendStatus": 2,
				"elements": []any{map[string]any{"picElement": map[string]any{
					"md5HexStr": "abc123", "fileName": "abc123.png", "picSubType": 1,
				}}},
			}
			if sends.Load() == 0 {
				return map[string]any{"result": 0, "msgList": []any{oldRow}}, nil
			}
			// QQ rewrites the reply target on echo and leaves the sticker row pending;
			// the strict media key would never match this row.
			newRow := map[string]any{
				"msgId": "new", "sendType": 1, "sendStatus": 1,
				"elements": []any{
					map[string]any{"replyElement": map[string]any{
						"sourceMsgIdInRecords": "src-rewritten", "sourceMsgText": "quoted",
					}},
					map[string]any{"picElement": map[string]any{
						"md5HexStr": "abc123", "fileName": "abc123.png", "picSubType": 1,
					}},
				},
			}
			return map[string]any{"result": 0, "msgList": []any{oldRow, newRow}}, nil
		default:
			return nil, fmt.Errorf("unexpected call %s", action)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sent, err := svc.SendElements(ctx, ChatGroup, "10003", elems)
	if err != nil {
		t.Fatalf("reply+sticker send timed out or failed: %v", err)
	}
	if sent.ServerMsgID != "new" {
		t.Fatalf("server msg id=%q want new", sent.ServerMsgID)
	}
	if sends.Load() != 1 {
		t.Fatalf("sendMsg called %d times", sends.Load())
	}
	params := h.paramsFor("sendMsg")
	if len(params) != 1 || len(params[0]) < 3 {
		t.Fatalf("sendMsg params missing: %+v", params)
	}
	var sentElems []map[string]any
	if err := json.Unmarshal(params[0][2], &sentElems); err != nil {
		t.Fatalf("decode sent elems: %v", err)
	}
	if len(sentElems) != 2 {
		t.Fatalf("sent element count=%d want 2", len(sentElems))
	}
	if sentElems[0]["replyElement"] == nil || sentElems[1]["picElement"] == nil {
		t.Fatalf("sent elements missing reply or sticker: %+v", sentElems)
	}
}
