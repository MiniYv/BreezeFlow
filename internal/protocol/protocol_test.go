package protocol

import (
	"encoding/json"
	"errors"
	"io"
	"testing"
	"time"

	"obrt/internal/model"
	"obrt/internal/protocol/wire"
)

func decodeOne(t *testing.T, frames ...[]byte) ([]model.Event, error) {
	t.Helper()
	i := 0
	d := NewDecoder(func() ([]byte, error) {
		if i >= len(frames) {
			return nil, io.EOF
		}
		f := frames[i]
		i++
		return f, nil
	}, nil)
	var out []model.Event
	for {
		ev, _, err := d.NextEvent()
		if err != nil {
			return out, err
		}
		out = append(out, ev)
	}
}

func helloFrame(t *testing.T, uin int64) []byte {
	t.Helper()
	body, _ := json.Marshal(wire.Hello{UIN: uin, Nickname: "n", Protocol: "wire/1"})
	raw, _ := wire.MarshalFrame(wire.Frame{V: 1, T: wire.THello, Body: body, TS: time.Now().UnixMilli()})
	return raw
}

func eventFrame(t *testing.T, body map[string]any) []byte {
	t.Helper()
	raw, _ := json.Marshal(body)
	f, _ := wire.MarshalFrame(wire.Frame{V: 1, T: wire.TEvent, Body: raw, TS: time.Now().UnixMilli()})
	return f
}

func TestDecodeGroupMessage(t *testing.T) {
	evs, err := decodeOne(t,
		helloFrame(t, 10001),
		eventFrame(t, map[string]any{
			"kind": "group_message", "time": 1700000000000,
			"group":  map[string]any{"id": "20001", "name": "g"},
			"sender": map[string]any{"uin": 10002, "nick": "a", "card": "c", "role": "owner"},
			"seq":    9,
			"elements": []any{
				map[string]any{"type": "text", "text": "hi"},
				map[string]any{"type": "at", "uin": 10001},
				map[string]any{"type": "reply", "seq": "8", "messageId": 77, "sender": 10003},
				map[string]any{"type": "unknown-kind"},
			},
		}),
	)
	if !errors.Is(err, io.EOF) {
		t.Fatalf("unexpected decode error: %v", err)
	}
	if len(evs) != 1 {
		t.Fatalf("want 1 event, got %d", len(evs))
	}
	ev := evs[0]
	if ev.Kind != model.KindGroupMessage || ev.GroupID != 20001 || ev.UserID != 10002 {
		t.Fatalf("bad event: %+v", ev)
	}
	if ev.SelfUIN != 10001 {
		t.Fatalf("self not filled from hello: %d", ev.SelfUIN)
	}
	if len(ev.Elements) != 3 {
		t.Fatalf("unknown element must be skipped, got %d elements", len(ev.Elements))
	}
	if ev.Elements[2].ReplyMsgID != 77 {
		t.Fatalf("reply msg id: %+v", ev.Elements[2])
	}
	if ev.MessageID() == 0 {
		t.Fatal("message id must be non-zero")
	}
}

func TestDecodeLenientNumbers(t *testing.T) {
	evs, err := decodeOne(t, helloFrame(t, 1), eventFrame(t, map[string]any{
		"kind": "friend_message",
		"sender": map[string]any{"uin": "12345", "nick": "x"},
		"seq":    "3",
		"elements": []any{map[string]any{"type": "text", "text": "t"}},
	}))
	if !errors.Is(err, io.EOF) {
		t.Fatalf("decode: %v", err)
	}
	if evs[0].UserID != 12345 {
		t.Fatalf("string uin not parsed: %+v", evs[0])
	}
}

func TestBadFramesAreToleratedThenFatal(t *testing.T) {
	i := 0
	d := NewDecoder(func() ([]byte, error) {
		if i >= wire.BadFrameLimit {
			return nil, io.EOF
		}
		i++
		return []byte("not-json"), nil
	}, nil)
	_, _, err := d.NextEvent()
	if !errors.Is(err, ErrFatalAfterBadFrames) {
		t.Fatalf("want fatal after %d bad frames, got %v", wire.BadFrameLimit, err)
	}
	if d.Stats().BadFrames == 0 {
		t.Fatal("bad frame stat not incremented")
	}
}

func TestUnknownKindKeepsRaw(t *testing.T) {
	evs, err := decodeOne(t, helloFrame(t, 1), eventFrame(t, map[string]any{
		"kind": "future_thing", "time": 1, "x": 1,
	}))
	if !errors.Is(err, io.EOF) {
		t.Fatalf("decode: %v", err)
	}
	if evs[0].Kind != model.KindUnknown || len(evs[0].Raw) == 0 {
		t.Fatalf("unknown kind must retain raw body: %+v", evs[0])
	}
}

func TestCommandEncodingAndAck(t *testing.T) {
	raw, err := EncodeSend("c-1", model.SendRequest{
		GroupID: 20001,
		Elements: []model.Element{{Type: model.ElemText, Text: "hi"}},
	})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	f, err := wire.Parse(raw)
	if err != nil || f.T != wire.TCommand || f.ID != "c-1" {
		t.Fatalf("bad command frame: %+v err=%v", f, err)
	}
	var body struct {
		Op      string `json:"op"`
		Session struct {
			GroupID int64 `json:"groupId"`
		} `json:"session"`
	}
	if err := json.Unmarshal(f.Body, &body); err != nil {
		t.Fatalf("body: %v", err)
	}
	if body.Op != OpSendMessage || body.Session.GroupID != 20001 {
		t.Fatalf("bad body: %+v", body)
	}

	ackFrame, _ := wire.MarshalFrame(wire.Frame{V: 1, T: wire.TAck, ID: "c-1",
		Body: json.RawMessage(`{"ok":true,"data":{"messageId":7,"seq":8}}`)})
	ack, err := ParseAck(ackFrame)
	if err != nil || !ack.OK || ack.ID != "c-1" {
		t.Fatalf("ack: %+v err=%v", ack, err)
	}
	res, err := DecodeSendAck(ack.Data)
	if err != nil || res.MessageID != 7 || res.Seq != 8 {
		t.Fatalf("send result: %+v err=%v", res, err)
	}
}

func TestFrameLimits(t *testing.T) {
	if wire.ClampMaxFrameBytes(0) != wire.DefaultMaxFrameBytes {
		t.Fatal("default not applied")
	}
	if wire.ClampMaxFrameBytes(wire.MaxFrameBytesCap*2) != wire.MaxFrameBytesCap {
		t.Fatal("cap not applied")
	}
	if _, err := wire.Parse([]byte(`{"v":2,"t":"event"}`)); err == nil {
		t.Fatal("version mismatch must fail")
	}
	if _, err := wire.Parse([]byte(`{"t":"event"}`)); err == nil {
		t.Fatal("missing version must fail")
	}
}
