package onebot

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"testing"

	"obrt/internal/model"
	"obrt/internal/store"
)

type forwardRefHost struct {
	fakeHost
	forwarded []model.ForwardRequest
}

func (h *forwardRefHost) SendForward(_ context.Context, req model.ForwardRequest) (model.SendResult, error) {
	h.forwarded = append(h.forwarded, req)
	return model.SendResult{MessageID: 991}, nil
}

func TestForwardSegmentResolvesPersistedSourceConversation(t *testing.T) {
	for _, sourceGroup := range []bool{false, true} {
		for _, targetGroup := range []bool{false, true} {
			for _, runtimeRef := range []bool{false, true} {
				name := "sourceGroup=" + strconv.FormatBool(sourceGroup) + "/targetGroup=" + strconv.FormatBool(targetGroup) + "/runtimeRef=" + strconv.FormatBool(runtimeRef)
				t.Run(name, func(t *testing.T) {
					st, err := store.Open(filepath.Join(t.TempDir(), "forward.db"))
					if err != nil {
						t.Fatal(err)
					}
					defer st.Close()
					host := &forwardRefHost{}
					e := newTestEngine(host)
					e.st = st
					e.SetOnline(true)
					const resid = "opaque/resid+not-a-message-id="
					payload, _ := json.Marshal(map[string]any{
						"message": "[CQ:forward,id=" + resid + "]",
						"sender":  map[string]any{"nickname": "original sender"},
					})
					rec := model.MessageRecord{MessageID: -77, Namespace: model.NSPrivate,
						PeerID: 10002, UserID: 10002, Seq: 123, ServerMsgID: "7717251274075718694", Payload: payload}
					wantSourceType, wantSourcePeer := 1, "10002"
					if sourceGroup {
						rec.GroupID, rec.PeerID, rec.Namespace = 30001, 0, model.NSGroup
						wantSourceType, wantSourcePeer = 2, "30001"
					}
					if err := st.PutMessage(rec); err != nil {
						t.Fatal(err)
					}
					reference := resid
					if runtimeRef {
						reference = "-77"
					}
					resolved, ok := e.LookupForward(reference)
					if !ok || resolved.ServerMsgID != rec.ServerMsgID {
						t.Fatalf("reference not resolved to original message: %+v", resolved)
					}
					var normalized struct {
						Message []map[string]any `json:"message"`
					}
					if err := json.Unmarshal(resolved.Payload, &normalized); err != nil || len(normalized.Message) != 1 {
						t.Fatalf("legacy CQ payload not normalized: %s %v", resolved.Payload, err)
					}
					req := model.SendRequest{PeerID: 10003, Elements: []model.Element{{Type: model.ElemForward, FileID: reference}}}
					if targetGroup {
						req.GroupID, req.PeerID = 30002, 0
					}
					res, err := e.Send(context.Background(), req)
					if err != nil || res.MessageID != 991 || len(host.forwarded) != 1 || len(host.sent) != 0 {
						t.Fatalf("forward reached wrong host path: res=%+v err=%v sends=%+v forwards=%+v", res, err, host.sent, host.forwarded)
					}
					got := host.forwarded[0]
					node := got.Nodes[0]
					if got.GroupID != req.GroupID || got.PeerID != req.PeerID || node.ServerMsgID != rec.ServerMsgID || node.SourceChatType != wantSourceType || node.SourcePeer != wantSourcePeer {
						t.Fatalf("source and target conversations confused: %+v", got)
					}
					if node.ServerMsgID == resid || node.SenderShowName != "original sender" {
						t.Fatalf("resid was misused as native msgId: %+v", node)
					}
				})
			}
		}
	}
}

func TestForwardSegmentRejectsUnknownOrMixedReferences(t *testing.T) {
	host := &forwardRefHost{}
	e := newTestEngine(host)
	e.SetOnline(true)
	for _, elements := range [][]model.Element{
		{{Type: model.ElemForward, FileID: "unknown-resid"}},
		{{Type: model.ElemForward, FileID: "4294967301"}},
		{{Type: model.ElemForward, FileID: "unknown-resid"}, {Type: model.ElemText, Text: "mixed"}},
	} {
		if _, err := e.Send(context.Background(), model.SendRequest{PeerID: 10002, Elements: elements}); err == nil {
			t.Fatalf("unsafe forward reference accepted: %+v", elements)
		}
	}
	if len(host.sent) != 0 || len(host.forwarded) != 0 {
		t.Fatalf("invalid forward reached host: %+v %+v", host.sent, host.forwarded)
	}
}
