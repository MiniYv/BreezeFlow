package qq

// member_fast_test.go — proves no_cache=false resolves one member through the
// single-member goq action and never reaches the groupMembers full-list lane.

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestMemberOfFastPathUsesSingleMemberAction(t *testing.T) {
	g := newGoqClient()
	f := newFakeGoq(g, t)
	if err := f.hello(100001); err != nil {
		t.Fatalf("hello: %v", err)
	}
	waitReady(t, g, 100001)
	svc := &Service{goq: g, goqUIN: 100001, uidCache: map[string]string{"10002": "u_test"}}

	actions := make(chan string, 4)
	go func() {
		for {
			raw, err := f.fc.ReadFrame()
			if err != nil {
				return
			}
			var frm goqFrame
			if json.Unmarshal(raw, &frm) != nil {
				return
			}
			var cmd struct {
				Action string `json:"action"`
			}
			if json.Unmarshal(frm.Body, &cmd) != nil {
				return
			}
			actions <- cmd.Action
			var data any
			switch cmd.Action {
			case "groupMemberFast":
				data = map[string]any{"errCode": 0, "errMsg": "", "members": []any{map[string]any{
					"uid": "u_test", "uin": "10002", "nick": "miniyv",
					"cardName": "card", "sex": "female", "age": 20, "memberLevel": 5,
					"joinTime": 100, "lastSpeakTime": 200, "role": 3,
					"specialTitle": "boss", "specialTitleExpireTime": 300,
					"isSpecialShielded": false, "country": "CN", "province": "Zhejiang", "city": "Hangzhou",
				}}}
			case "profileDetails":
				// memberWithProfile enriches the single member from the native
				// profile store; answer it so the enrichment wait ends at once.
				data = []map[string]any{{"key": "u_test", "value": map[string]any{
					"uid": "u_test", "uin": "10002",
					"coreInfo":  map[string]any{"uid": "u_test", "uin": "10002", "nick": "miniyv"},
					"baseInfo":  map[string]any{"nick": "miniyv"},
					"commonExt": map[string]any{"regTime": 1600000000},
					"qqLevel":   map[string]any{"crownNum": 1},
				}}}
			default:
				t.Errorf("unexpected action %q on the fast path", cmd.Action)
				data = map[string]any{}
			}
			db, _ := json.Marshal(data)
			body, _ := json.Marshal(goqAck{OK: true, Data: db})
			reply, _ := json.Marshal(goqFrame{V: 1, T: goqTAck, ID: frm.ID, Body: body})
			if err := f.fc.WriteFrame(reply); err != nil {
				return
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	m, err := svc.MemberOf(ctx, 30001, 10002, false)
	if err != nil {
		t.Fatalf("MemberOf: %v", err)
	}
	if m.UID != "u_test" || m.Uin != "10002" || m.Nick != "miniyv" ||
		m.CardName != "card" || m.Role != 3 || m.Title != "boss" || m.Level != 5 {
		t.Fatalf("unexpected member: %+v", m)
	}
	select {
	case act := <-actions:
		if act != "groupMemberFast" {
			t.Fatalf("first action=%q want groupMemberFast", act)
		}
	default:
		t.Fatal("no goq action recorded")
	}
}
