package qq

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type videoTestTransport func(*http.Request) (*http.Response, error)

func (f videoTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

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
	var sends atomic.Int32
	svc := &Service{http: &http.Client{Transport: videoTestTransport(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		value := `{"result":0,"msgList":[]}`
		if req.Name == "sendMsg" {
			sends.Add(1)
			value = `{"result":0}`
		}
		raw, _ := json.Marshal(map[string]any{"ok": true, "json": value})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(raw))), Header: make(http.Header)}, nil
	})}}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := svc.sendMediaConfirmed(ctx, ChatPrivate, "u_peer", []map[string]any{{"videoElement": map[string]any{"videoMd5": "abc"}}}); err == nil {
		t.Fatal("native acceptance without a completed message was reported as success")
	}
	if sends.Load() != 1 {
		t.Fatalf("sent %d times", sends.Load())
	}
}

func TestVideoConfirmationSettlesHangingNativeSend(t *testing.T) {
	var sends atomic.Int32
	svc := &Service{http: &http.Client{Transport: videoTestTransport(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		if req.Name == "sendMsg" {
			sends.Add(1)
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		rows := `{"msgList":[{"msgId":"old","sendType":1,"sendStatus":2,"elements":[{"videoElement":{"videoMd5":"abc"}}]}]}`
		if sends.Load() > 0 {
			rows = `{"msgList":[{"msgId":"new","sendType":1,"sendStatus":2,"elements":[{"videoElement":{"videoMd5":"abc"}}]}]}`
		}
		raw, _ := json.Marshal(map[string]any{"ok": true, "json": rows})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(raw))), Header: make(http.Header)}, nil
	})}}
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
