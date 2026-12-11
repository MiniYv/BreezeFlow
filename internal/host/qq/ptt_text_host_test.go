package qq

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// pttTextTransport records one pttText call and returns a canned reply, so a
// test asserts the SSO args and response parsing without a live bridge.
type pttTextTransport func(*http.Request) (*http.Response, error)

func (f pttTextTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func pttTextService(reply string, inspect func(name string, args []json.RawMessage)) *Service {
	return &Service{http: &http.Client{Transport: pttTextTransport(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Name string            `json:"name"`
			Args []json.RawMessage `json:"args"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		if inspect != nil {
			inspect(req.Name, req.Args)
		}
		body, err := json.Marshal(map[string]any{"ok": true, "json": reply})
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header),
			Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})}}
}

func TestPttTextUnresolvableAtServiceLayer(t *testing.T) {
	svc := pttTextService(`{}`, nil)
	_, err := svc.PttText(context.Background(), 42)
	if err == nil || !strings.Contains(err.Error(), "not resolvable") {
		t.Fatalf("PttText must report the resolution gap: %v", err)
	}
}

func TestPttTransRequiresMsgID(t *testing.T) {
	svc := pttTextService(`{}`, nil)
	if _, err := svc.PttTrans(context.Background(), PttTransInput{}); err == nil ||
		!strings.Contains(err.Error(), "msgId") {
		t.Fatalf("empty msgId must be rejected: %v", err)
	}
}

func TestPttTransSendsSSOArgs(t *testing.T) {
	var got map[string]any
	var name string
	svc := pttTextService(`{"result":0,"errMsg":"","text":"hello text"}`, func(n string, args []json.RawMessage) {
		name = n
		if len(args) != 1 {
			t.Fatalf("pttText must take one arg, got %d", len(args))
		}
		if err := json.Unmarshal(args[0], &got); err != nil {
			t.Fatalf("arg decode: %v", err)
		}
	})
	text, err := svc.PttTrans(context.Background(), PttTransInput{
		IsGroup: true, MsgID: "7715972130115815020", SenderUin: 10001,
		PeerUin: 10003, MD5Hex: "abcdef0123456789abcdef0123456789",
		Duration: 3, Size: 4096, Format: 1, UUID: "ptt-uuid", FileID: 7,
	})
	if err != nil || text != "hello text" {
		t.Fatalf("PttTrans: text=%q err=%v", text, err)
	}
	if name != "pttText" {
		t.Fatalf("bridge atom name: %q", name)
	}
	if got["msgId"] != "7715972130115815020" || got["senderUin"] != float64(10001) ||
		got["peerUin"] != float64(10003) || got["md5Hex"] != "abcdef0123456789abcdef0123456789" ||
		got["isGroup"] != true || got["fileId"] != float64(7) {
		t.Fatalf("SSO args not forwarded: %+v", got)
	}
}

func TestPttTransMapsNativeFailure(t *testing.T) {
	svc := pttTextService(`{"result":-1079,"errMsg":"bad md5","text":""}`, nil)
	_, err := svc.PttTrans(context.Background(), PttTransInput{MsgID: "1", MD5Hex: "00"})
	if err == nil || !strings.Contains(err.Error(), "-1079") {
		t.Fatalf("native failure must be surfaced: %v", err)
	}
}

func TestPttTransPendingIsError(t *testing.T) {
	svc := pttTextService(`{"result":0,"errMsg":"","text":""}`, nil)
	_, err := svc.PttTrans(context.Background(), PttTransInput{MsgID: "1"})
	if err == nil || !strings.Contains(err.Error(), "pending") {
		t.Fatalf("empty inline text must be reported: %v", err)
	}
}
