package onebot

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"obrt/internal/model"
	"obrt/internal/store"
)

type historyHost struct {
	fakeHost
	rows []model.Event
}

func (h *historyHost) History(context.Context, int64, int) ([]model.Event, error) {
	return h.rows, nil
}

func (h *historyHost) HistoryPrivate(context.Context, int64, int) ([]model.Event, error) {
	return h.rows, nil
}

func TestHistoryIncludesSelfWithoutEnablingLiveReporting(t *testing.T) {
	for _, kind := range []model.Kind{model.KindFriendMessage, model.KindGroupMessage} {
		for _, format := range []string{"array", "string"} {
			t.Run(string(kind)+"/"+format, func(t *testing.T) {
				self := model.Event{Kind: kind, SelfUIN: 10001, UserID: 10001, PeerID: 10002,
					Seq: 11, Time: time.Unix(1700000000, 0),
					Elements: []model.Element{{Type: model.ElemText, Text: "outgoing"}}}
				incoming := self
				incoming.UserID, incoming.Seq = 10002, 12
				incoming.Elements = []model.Element{{Type: model.ElemText, Text: "incoming"}}
				if kind == model.KindGroupMessage {
					self.GroupID, incoming.GroupID = 30001, 30001
				}
				skipped := self
				skipped.Kind, skipped.Seq = model.KindUnknown, 13
				host := &historyHost{rows: []model.Event{self, incoming, skipped}}
				e := newTestEngine(host)
				e.cfg.MessageFormat = format
				e.SetOnline(true)
				st, err := store.Open(filepath.Join(t.TempDir(), "history.db"))
				if err != nil {
					t.Fatal(err)
				}
				defer st.Close()
				e.st = st
				original := json.RawMessage(`{"raw_message":"keep existing body"}`)
				if err := st.PutMessage(model.MessageRecord{MessageID: skipped.MessageID(),
					Namespace: skipped.MessageNamespace(), Payload: original}); err != nil {
					t.Fatal(err)
				}
				if payload, err := e.project(self); err != nil || payload != nil {
					t.Fatalf("live self-message should remain suppressed: %v %v", payload, err)
				}
				var rows []map[string]any
				if kind == model.KindGroupMessage {
					rows, err = e.History(context.Background(), 30001, 20)
				} else {
					rows, err = e.PrivateHistory(context.Background(), 10002, 20)
				}
				if err != nil || len(rows) != 2 {
					t.Fatalf("history must retain both directions and omit nil rows: %v %v", rows, err)
				}
				for i, ev := range []model.Event{self, incoming} {
					if rows[i] == nil || rows[i]["raw_message"] != ev.Elements[0].Text {
						t.Fatalf("history lost body: %#v", rows[i])
					}
					rec, ok := e.Lookup(ev.MessageID())
					if !ok || len(rec.Payload) == 0 || string(rec.Payload) == "null" {
						t.Fatalf("history body not stored: %+v", rec)
					}
					id, _ := json.Marshal(ev.MessageID())
					res := e.Execute(context.Background(), model.ActionRequest{Action: "get_msg",
						Params: map[string]json.RawMessage{"message_id": id}})
					if res.Failed() || res.Data.(map[string]any)["raw_message"] != ev.Elements[0].Text {
						t.Fatalf("history get_msg body mismatch: %+v", res)
					}
				}
				preserved, ok := e.Lookup(skipped.MessageID())
				if !ok || string(preserved.Payload) != string(original) {
					t.Fatalf("nil projection overwrote existing body: %+v", preserved)
				}
				if payload, err := e.project(self); err != nil || payload != nil || e.cfg.ReportSelfMessage {
					t.Fatalf("history changed live reporting policy: %v %v", payload, err)
				}
			})
		}
	}
}
