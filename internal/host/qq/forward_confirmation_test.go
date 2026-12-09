package qq

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type forwardTestTransport func(*http.Request) (*http.Response, error)

func (f forwardTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNativeForwardDoesNotRetryAfterNotReady(t *testing.T) {
	calls := 0
	s := &Service{http: &http.Client{Transport: forwardTestTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":false,"err":"msg service is nullptr"}`)), Header: make(http.Header)}, nil
	})}}
	err := s.MultiForwardMsgWithComment(context.Background(), Peer{ChatType: ChatGroup, PeerUID: "10002"}, Peer{ChatType: ChatGroup, PeerUID: "10003"}, []string{"source"}, []string{"test"}, []map[string]any{nil})
	if err == nil {
		t.Fatal("native error ignored")
	}
	if calls != 1 {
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
			sends := 0
			s := &Service{uidCache: map[string]string{"10001": "u_self"}, http: &http.Client{Transport: forwardTestTransport(func(r *http.Request) (*http.Response, error) {
				var req struct {
					Name string `json:"name"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					return nil, err
				}
				if req.Name != "messageById" {
					sends++
					return nil, fmt.Errorf("unexpected call %s", req.Name)
				}
				ack, _ := json.Marshal(map[string]any{"ok": true, "json": payload})
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(ack))), Header: make(http.Header)}, nil
			})}}
			_, err := s.ForwardExisting(context.Background(), Peer{ChatType: ChatGroup, PeerUID: "10002"}, Peer{ChatType: ChatGroup, PeerUID: "10003"}, []string{"source"}, []string{"test"}, []map[string]any{nil}, 10001)
			if err == nil {
				t.Fatal("unverifiable source accepted")
			}
			if sends != 0 {
				t.Fatalf("triggered %d calls before source validation", sends)
			}
		})
	}
}

func TestForwardExistingReadsRequestedSourceID(t *testing.T) {
	targeted := false
	baseline := false
	s := &Service{uidCache: map[string]string{"10001": "u_self"}, http: &http.Client{Transport: forwardTestTransport(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Name string            `json:"name"`
			Args []json.RawMessage `json:"args"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		if req.Name == "messageById" {
			var id string
			if len(req.Args) != 3 {
				t.Fatalf("unexpected source arguments: %s", req.Args)
			}
			if err := json.Unmarshal(req.Args[2], &id); err != nil || id != "old-source" {
				t.Fatalf("wrong source ID: %q", id)
			}
			targeted = true
			ack, _ := json.Marshal(map[string]any{"ok": true, "json": `{"result":0,"msgList":[{"msgId":"old-source","elements":[{"textElement":{"content":"old content"}}]}]}`})
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(ack))), Header: make(http.Header)}, nil
		}
		if req.Name == "recentMsgs" {
			var peer string
			_ = json.Unmarshal(req.Args[1], &peer)
			if peer != "10002" {
				t.Fatalf("source incorrectly queried through recent history: %s", peer)
			}
			baseline = true
			return nil, fmt.Errorf("stop at destination baseline")
		}
		return nil, fmt.Errorf("unexpected call %s", req.Name)
	})}}
	_, err := s.ForwardExisting(context.Background(), Peer{ChatType: ChatGroup, PeerUID: "10002"}, Peer{ChatType: ChatGroup, PeerUID: "10003"}, []string{"old-source"}, []string{"test"}, []map[string]any{nil}, 10001)
	if err == nil || !targeted || !baseline {
		t.Fatalf("source lookup did not reach destination baseline: targeted=%v baseline=%v err=%v", targeted, baseline, err)
	}
}

func TestForwardConfirmationSettlesHangingNativeCall(t *testing.T) {
	var sends atomic.Int32
	s := &Service{http: &http.Client{Transport: forwardTestTransport(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		var value any
		switch req.Name {
		case "multiForwardMsgWithComment":
			sends.Add(1)
			<-r.Context().Done()
			return nil, r.Context().Err()
		case "recentMsgs":
			rows := []any{}
			if sends.Load() > 0 {
				rows = append(rows, map[string]any{"msgId": "completed-card", "senderUid": "u_self", "sendStatus": 2, "sendType": 5, "msgType": 11, "elements": []any{map[string]any{"arkElement": map[string]any{"bytesData": `{"app":"com.tencent.multimsg","meta":{"detail":{"resid":"resid"}}}`}}}})
			}
			value = map[string]any{"result": 0, "msgList": rows}
		case "fetchMultiMsgRaw":
			value = map[string]any{"result": 0, "msgList": []any{map[string]any{"elements": []any{map[string]any{"textElement": map[string]any{"content": "wanted"}}}}}}
		default:
			return nil, fmt.Errorf("unexpected call %s", req.Name)
		}
		encoded, _ := json.Marshal(value)
		ack, _ := json.Marshal(map[string]any{"ok": true, "json": string(encoded)})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(ack))), Header: make(http.Header)}, nil
	})}}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	card, err := s.sendForwardConfirmed(ctx, Peer{ChatType: ChatGroup, PeerUID: "10002"}, Peer{ChatType: ChatGroup, PeerUID: "10003"}, []string{"source"}, []string{"test"}, []map[string]any{nil}, map[string]struct{}{}, "u_self", []string{"T:wanted\x00"})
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
	fetched := []string{}
	s := &Service{http: &http.Client{Transport: forwardTestTransport(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Name string            `json:"name"`
			Args []json.RawMessage `json:"args"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		var value any
		switch req.Name {
		case "recentMsgs":
			value = map[string]any{"result": 0, "msgList": []any{makeCard("good", "self", 2), makeCard("wrong-content", "self", 2), makeCard("pending", "self", 0), makeCard("incoming", "other", 2), makeCard("old", "self", 2)}}
		case "fetchMultiMsgRaw":
			var id string
			_ = json.Unmarshal(req.Args[2], &id)
			fetched = append(fetched, id)
			text := "wanted"
			if id == "wrong-content" {
				text = "other"
			}
			value = map[string]any{"result": 0, "msgList": []any{map[string]any{"elements": []any{map[string]any{"textElement": map[string]any{"content": text}}}}}}
		default:
			return nil, fmt.Errorf("unexpected call %s", req.Name)
		}
		text, _ := json.Marshal(value)
		ack, _ := json.Marshal(map[string]any{"ok": true, "json": string(text)})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(ack))), Header: make(http.Header)}, nil
	})}}
	card, err := s.waitForwardCard(context.Background(), Peer{ChatType: ChatPrivate, PeerUID: "peer"}, map[string]struct{}{"old": {}}, "self", []string{"T:wanted\x00"})
	if err != nil {
		t.Fatal(err)
	}
	if card.ServerMsgID != "good" || strings.Join(fetched, ",") != "wrong-content,good" {
		t.Fatalf("wrong card or unsafe fetches: card=%+v fetched=%v", card, fetched)
	}
}
