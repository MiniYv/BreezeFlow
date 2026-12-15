package qq

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type uploadGoqCall struct {
	action string
	args   []json.RawMessage
}

// newUploadTestService wires a Service to an in-memory goq pipe responder.
func newUploadTestService(t *testing.T, respond func(action string, args []json.RawMessage) (any, error)) (*Service, <-chan uploadGoqCall) {
	t.Helper()
	g := newGoqClient()
	t.Cleanup(func() { _ = g.Close() })
	f := newFakeGoq(g, t)
	require.NoError(t, f.hello())
	waitReady(t, g)
	calls := make(chan uploadGoqCall, 16)
	go func() {
		for {
			raw, err := f.fc.ReadFrame()
			if err != nil {
				return
			}
			var frm goqFrame
			if json.Unmarshal(raw, &frm) != nil {
				continue
			}
			var cmd struct {
				Action string          `json:"action"`
				Params json.RawMessage `json:"params"`
			}
			_ = json.Unmarshal(frm.Body, &cmd)
			var args []json.RawMessage
			_ = json.Unmarshal(cmd.Params, &args)
			calls <- uploadGoqCall{action: cmd.Action, args: args}
			data, herr := respond(cmd.Action, args)
			ack := goqAck{OK: herr == nil}
			if herr != nil {
				ack.Err = herr.Error()
			}
			if data != nil {
				b, _ := json.Marshal(data)
				ack.Data = b
			}
			body, _ := json.Marshal(ack)
			reply, _ := json.Marshal(goqFrame{V: 1, T: goqTAck, ID: frm.ID, Body: body})
			if err := f.fc.WriteFrame(reply); err != nil {
				return
			}
		}
	}()
	svc := &Service{
		http:     &http.Client{Timeout: 30 * time.Second},
		goq:      g,
		uidCache: map[string]string{"10001": "u_10001", "10002": "u_10002"},
		uidMiss:  map[string]int64{},
	}
	return svc, calls
}

func decodeUploadArgs(t *testing.T, args []json.RawMessage) []any {
	t.Helper()
	out := make([]any, 0, len(args))
	for _, a := range args {
		var v any
		require.NoError(t, json.Unmarshal(a, &v))
		out = append(out, v)
	}
	return out
}

func TestHostUploadGroupFileRegisterOnly(t *testing.T) {
	svc, calls := newUploadTestService(t, func(action string, _ []json.RawMessage) (any, error) {
		return map[string]any{
			"retCode": 0, "retMsg": "success", "fileId": "preflight-fid",
			"busId": 102, "boolFileExist": false,
		}, nil
	})
	path := filepath.Join(t.TempDir(), "a.bin")
	data := []byte("breeze register only group file")
	require.NoError(t, os.WriteFile(path, data, 0o644))

	fileID, err := svc.UploadGroupFile(context.Background(), 30001, path, "a.bin", "/docs", false)
	require.NoError(t, err)
	require.Equal(t, "preflight-fid", fileID)
	call := <-calls
	require.Equal(t, "groupFileUploadInit", call.action)
	args := decodeUploadArgs(t, call.args)
	require.Len(t, args, 7)
	sumMD5 := md5.Sum(data)
	sumSHA1 := sha1.Sum(data)
	require.Equal(t, "30001", args[0])
	require.Equal(t, "/docs", args[1])
	require.Equal(t, "a.bin", args[2])
	require.EqualValues(t, len(data), args[3])
	require.Equal(t, hex.EncodeToString(sumSHA1[:]), args[4])
	require.Equal(t, hex.EncodeToString(sumMD5[:]), args[5])
	require.EqualValues(t, 102, args[6])
}

func TestHostUploadGroupFileRegisterOnlyRejected(t *testing.T) {
	svc, _ := newUploadTestService(t, func(string, []json.RawMessage) (any, error) {
		return map[string]any{"retCode": 1, "retMsg": "rejected"}, nil
	})
	path := filepath.Join(t.TempDir(), "a.bin")
	require.NoError(t, os.WriteFile(path, []byte("x"), 0o644))

	_, err := svc.UploadGroupFile(context.Background(), 30001, path, "a.bin", "/", false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "rejected")
}

func TestHostUploadPrivateFileRegisterOnly(t *testing.T) {
	svc, calls := newUploadTestService(t, func(action string, args []json.RawMessage) (any, error) {
		switch action {
		case "getSelfUin":
			return map[string]any{"ok": true, "uin": "10001"}, nil
		case "privateFileUploadInit":
			return map[string]any{
				"retCode": 0, "retMsg": "success", "uuid": "preflight-uuid",
				"fileId": "preflight-uuid", "boolFileExist": false,
			}, nil
		}
		return nil, nil
	})
	path := filepath.Join(t.TempDir(), "b.bin")
	data := []byte("breeze register only private file")
	require.NoError(t, os.WriteFile(path, data, 0o644))

	fileID, err := svc.UploadPrivateFile(context.Background(), 10002, path, "b.bin", false)
	require.NoError(t, err)
	require.Equal(t, "preflight-uuid", fileID)
	selfCall := <-calls
	require.Equal(t, "getSelfUin", selfCall.action)
	call := <-calls
	require.Equal(t, "privateFileUploadInit", call.action)
	args := decodeUploadArgs(t, call.args)
	require.Len(t, args, 7)
	sumMD5 := md5.Sum(data)
	sumSHA1 := sha1.Sum(data)
	require.Equal(t, "u_10001", args[0])
	require.Equal(t, "u_10002", args[1])
	require.Equal(t, "b.bin", args[2])
	require.EqualValues(t, len(data), args[3])
	require.Equal(t, hex.EncodeToString(sumMD5[:]), args[4])
	require.Equal(t, hex.EncodeToString(sumSHA1[:]), args[5])
	require.Equal(t, hex.EncodeToString(sumMD5[:]), args[6])
}
