package transport

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"obrt/internal/model"
)

type milkyTestBackend struct {
	uin  int64
	nick string
	ch   chan model.Event
}

func (b *milkyTestBackend) SelfID() int64                    { return b.uin }
func (b *milkyTestBackend) Identity() (int64, string)        { return b.uin, b.nick }
func (b *milkyTestBackend) StatusTuple() (bool, bool, int64) { return true, true, 10 }
func (b *milkyTestBackend) AppVersion() string               { return "0.4.0" }
func (b *milkyTestBackend) SubscribeRaw(int) (<-chan model.Event, func()) {
	return b.ch, func() {}
}
func (b *milkyTestBackend) Send(context.Context, model.SendRequest) (model.SendResult, error) {
	return model.SendResult{MessageID: 10, Seq: 777}, nil
}
func (b *milkyTestBackend) Delete(context.Context, model.DeleteRequest) error { return nil }
func (b *milkyTestBackend) Poke(context.Context, model.PokeRequest) error     { return nil }
func (b *milkyTestBackend) Like(context.Context, model.LikeRequest) (model.LikeResult, error) {
	return model.LikeResult{Succ: 1}, nil
}
func (b *milkyTestBackend) UserNick(context.Context, int64) (string, error) { return "Bob", nil }
func (b *milkyTestBackend) Friends(context.Context) ([]model.Friend, error) { return nil, nil }
func (b *milkyTestBackend) Groups(context.Context, bool) ([]model.Group, error) {
	return []model.Group{{Code: 12345, Name: "MilkyGroup"}}, nil
}
func (b *milkyTestBackend) GroupMembers(context.Context, int64, bool) ([]model.GroupMember, error) {
	return nil, nil
}
func (b *milkyTestBackend) GroupMember(context.Context, int64, int64, bool) (model.GroupMember, error) {
	return model.GroupMember{}, nil
}
func (b *milkyTestBackend) KickMember(context.Context, int64, int64, bool) error          { return nil }
func (b *milkyTestBackend) BanMember(context.Context, int64, int64, int32) error          { return nil }
func (b *milkyTestBackend) WholeBan(context.Context, int64, bool) error                   { return nil }
func (b *milkyTestBackend) RenameGroup(context.Context, int64, string) error              { return nil }
func (b *milkyTestBackend) SetMemberCard(context.Context, int64, int64, string) error     { return nil }
func (b *milkyTestBackend) SetGroupAdmin(context.Context, int64, int64, bool) error       { return nil }
func (b *milkyTestBackend) LeaveGroup(context.Context, int64, bool) error                 { return nil }
func (b *milkyTestBackend) HandleGroupRequest(context.Context, string, bool, string) error { return nil }
func (b *milkyTestBackend) HistoryEvents(context.Context, int64, int) ([]model.Event, error) {
	return nil, nil
}
func (b *milkyTestBackend) PrivateHistoryEvents(context.Context, int64, int) ([]model.Event, error) {
	return nil, nil
}
func (b *milkyTestBackend) Lookup(int32) (model.MessageRecord, bool)      { return model.MessageRecord{}, false }
func (b *milkyTestBackend) MediaURL(string) (string, bool)                { return "", false }
func (b *milkyTestBackend) PSKey(context.Context, string) (string, error) { return "testkey", nil }

func TestMilkyHTTPWebSocketAndSSE(t *testing.T) {
	be := &milkyTestBackend{uin: 10001, nick: "BreezeBot", ch: make(chan model.Event, 8)}
	srv := NewMilky(MilkyConfig{
		Host:        "127.0.0.1",
		Port:        0,
		AccessToken: "secret-milky",
	}, be, nil)
	if err := srv.Start(); err != nil {
		t.Fatalf("start milky: %v", err)
	}
	defer srv.Stop(context.Background())

	addr := srv.ln.Addr().String()

	// 1. Unauthorized call rejected.
	resp, err := http.Post("http://"+addr+"/api/get_login_info", "application/json", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		t.Fatalf("post unauth: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}

	// 2. Authorized POST /api/send_group_message succeeds.
	req, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/api/send_group_message",
		bytes.NewReader([]byte(`{"group_id":12345,"message":[{"type":"text","data":{"text":"hi"}}]}`)))
	req.Header.Set("Authorization", "Bearer secret-milky")
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post send: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"message_seq":777`) {
		t.Fatalf("unexpected send response (%d): %s", resp.StatusCode, raw)
	}

	// 3. WebSocket /event receives pushed Milky event.
	wsHeader := http.Header{"Authorization": []string{"Bearer secret-milky"}}
	wsConn, _, err := websocket.DefaultDialer.Dial("ws://"+addr+"/event", wsHeader)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	defer wsConn.Close()

	be.ch <- model.Event{
		Kind:     model.KindGroupMessage,
		Time:     time.Unix(1730000000, 0),
		SelfUIN:  10001,
		GroupID:  12345,
		UserID:   20002,
		Seq:      88,
		Elements: []model.Element{{Type: model.ElemText, Text: "ws-hello"}},
	}

	_ = wsConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, msg, err := wsConn.ReadMessage()
	if err != nil {
		t.Fatalf("read ws event: %v", err)
	}
	var env map[string]any
	if err := json.Unmarshal(msg, &env); err != nil {
		t.Fatalf("unmarshal ws event: %v", err)
	}
	if env["event_type"] != "message_receive" {
		t.Fatalf("unexpected ws event: %s", msg)
	}

	wsConn.Close()

	// 4. SSE GET /event streams milky_event frame.
	sseCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, "http://"+addr+"/event?access_token=secret-milky", nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("get sse: %v", err)
	}
	defer sseResp.Body.Close()

	be.ch <- model.Event{
		Kind:     model.KindFriendMessage,
		Time:     time.Unix(1730000001, 0),
		SelfUIN:  10001,
		PeerID:   20002,
		UserID:   20002,
		Seq:      89,
		Elements: []model.Element{{Type: model.ElemText, Text: "sse-hello"}},
	}

	sc := bufio.NewScanner(sseResp.Body)
	foundSSE := false
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "data: ") && strings.Contains(line, `"sse-hello"`) {
			foundSSE = true
			break
		}
	}
	if !foundSSE {
		t.Fatal("did not receive expected SSE milky_event frame")
	}
}
