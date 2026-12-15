package qq

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestRecentRawChecksNativeResult(t *testing.T) {
	for _, tc := range []struct {
		name    string
		reply   string
		want    string
		wantErr string
	}{
		{"rows", `{"result":0,"msgList":[{"msgId":"new"}]}`, `[{"msgId":"new"}]`, ""},
		{"empty", `{"result":0}`, `[]`, ""},
		{"legacy-success", `{"msgList":[]}`, `[]`, ""},
		{"native-failure", `{"result":2,"errMsg":"server return failed"}`, "", "result=2 server return failed"},
		{"failure-with-stale-rows", `{"result":3,"errMsg":"history unavailable","msgList":[{"msgId":"stale"}]}`, "", "result=3 history unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reply any
			if err := json.Unmarshal([]byte(tc.reply), &reply); err != nil {
				t.Fatalf("reply decode: %v", err)
			}
			svc, h := startPipeService(t, func(action string, _ []json.RawMessage) (any, error) {
				if action != "recentMsgs" {
					return nil, fmt.Errorf("unexpected action %s", action)
				}
				return reply, nil
			})
			got, err := svc.RecentRaw(context.Background(), ChatPrivate, "u_peer", 0)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || got != nil {
					t.Fatalf("native failure not preserved: raw=%s err=%v", got, err)
				}
			} else if err != nil || string(got) != tc.want {
				t.Fatalf("raw=%s err=%v want=%s", got, err, tc.want)
			}
			calls := h.paramsFor("recentMsgs")
			if len(calls) != 1 {
				t.Fatalf("unexpected retries: %d", len(calls))
			}
			if len(calls[0]) != 3 || string(calls[0][1]) != `"u_peer"` || string(calls[0][2]) != "20" {
				t.Fatalf("unexpected history call: %s", rawJSON(calls[0]))
			}
		})
	}
}
