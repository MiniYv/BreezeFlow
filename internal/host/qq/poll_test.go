package qq

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type recentTestTransport func(*http.Request) (*http.Response, error)

func (f recentTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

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
			calls := 0
			svc := &Service{http: &http.Client{Transport: recentTestTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				var req struct {
					Name string            `json:"name"`
					Args []json.RawMessage `json:"args"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					return nil, err
				}
				if req.Name != "recentMsgs" || len(req.Args) != 3 || string(req.Args[1]) != `"u_peer"` || string(req.Args[2]) != "20" {
					t.Fatalf("unexpected history call: %+v", req)
				}
				body, err := json.Marshal(map[string]any{"ok": true, "json": tc.reply})
				if err != nil {
					return nil, err
				}
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header),
					Body: io.NopCloser(strings.NewReader(string(body)))}, nil
			})}}
			got, err := svc.RecentRaw(context.Background(), ChatPrivate, "u_peer", 0)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || got != nil {
					t.Fatalf("native failure not preserved: raw=%s err=%v", got, err)
				}
			} else if err != nil || string(got) != tc.want {
				t.Fatalf("raw=%s err=%v want=%s", got, err, tc.want)
			}
			if calls != 1 {
				t.Fatalf("unexpected retries: %d", calls)
			}
		})
	}
}
