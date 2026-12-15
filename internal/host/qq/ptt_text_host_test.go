package qq

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func pttTestService(t *testing.T, reply map[string]any) (*Service, *pipeHarness) {
	t.Helper()
	return startPipeService(t, func(action string, _ []json.RawMessage) (any, error) {
		if action != "pttText" {
			return nil, fmt.Errorf("unexpected action %s", action)
		}
		return reply, nil
	})
}

func TestPttTextUnresolvableAtServiceLayer(t *testing.T) {
	svc, _ := pttTestService(t, map[string]any{})
	_, err := svc.PttText(context.Background(), 42)
	if err == nil || !strings.Contains(err.Error(), "not resolvable") {
		t.Fatalf("PttText must report the resolution gap: %v", err)
	}
}

func TestPttTransRequiresMsgID(t *testing.T) {
	svc, _ := pttTestService(t, map[string]any{})
	if _, err := svc.PttTrans(context.Background(), PttTransInput{}); err == nil ||
		!strings.Contains(err.Error(), "msgId") {
		t.Fatalf("empty msgId must be rejected: %v", err)
	}
}

func TestPttTransSendsSSOArgs(t *testing.T) {
	svc, h := pttTestService(t, map[string]any{"result": 0, "errMsg": "", "text": "hello text"})
	text, err := svc.PttTrans(context.Background(), PttTransInput{
		IsGroup: true, MsgID: "7715972130115815020", SenderUin: 10001,
		PeerUin: 10003, MD5Hex: "abcdef0123456789abcdef0123456789",
		Duration: 3, Size: 4096, Format: 1, UUID: "ptt-uuid", FileID: 7,
	})
	if err != nil || text != "hello text" {
		t.Fatalf("PttTrans: text=%q err=%v", text, err)
	}
	calls := h.paramsFor("pttText")
	if len(calls) != 1 || len(calls[0]) != 1 {
		t.Fatalf("pttText must take one arg, got %v", calls)
	}
	var got map[string]any
	if err := json.Unmarshal(calls[0][0], &got); err != nil {
		t.Fatalf("arg decode: %v", err)
	}
	if got["msgId"] != "7715972130115815020" || got["senderUin"] != float64(10001) ||
		got["peerUin"] != float64(10003) || got["md5Hex"] != "abcdef0123456789abcdef0123456789" ||
		got["isGroup"] != true || got["fileId"] != float64(7) {
		t.Fatalf("SSO args not forwarded: %+v", got)
	}
}

func TestPttTransMapsNativeFailure(t *testing.T) {
	svc, _ := pttTestService(t, map[string]any{"result": -1079, "errMsg": "bad md5", "text": ""})
	_, err := svc.PttTrans(context.Background(), PttTransInput{MsgID: "1", MD5Hex: "00"})
	if err == nil || !strings.Contains(err.Error(), "-1079") {
		t.Fatalf("native failure must be surfaced: %v", err)
	}
}

func TestPttTransPendingIsError(t *testing.T) {
	svc, _ := pttTestService(t, map[string]any{"result": 0, "errMsg": "", "text": ""})
	_, err := svc.PttTrans(context.Background(), PttTransInput{MsgID: "1"})
	if err == nil || !strings.Contains(err.Error(), "pending") {
		t.Fatalf("empty inline text must be reported: %v", err)
	}
}
