package qq

import (
	"context"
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
	require.NoError(t, f.hello(100001))
	waitReady(t, g, 100001)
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
		goqUIN:   100001,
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
		return map[string]any{"fileId": "uploaded-fid", "fileModelId": "m1", "uuid": "u-fid"}, nil
	})
	path := filepath.Join(t.TempDir(), "a.bin")
	require.NoError(t, os.WriteFile(path, []byte("x"), 0o644))

	fileID, err := svc.UploadGroupFile(context.Background(), 30001, path, "a.bin", "/docs", false)
	require.NoError(t, err)
	require.Equal(t, "uploaded-fid", fileID)
	call := <-calls
	require.Equal(t, "uploadFileViaSend", call.action)
	args := decodeUploadArgs(t, call.args)
	require.Len(t, args, 3)
	require.Equal(t, path, args[0])
	require.EqualValues(t, 2, args[1])
	require.Equal(t, "30001", args[2])
}

func TestHostUploadGroupFileRegisterOnlyRejected(t *testing.T) {
	svc, _ := newUploadTestService(t, func(string, []json.RawMessage) (any, error) {
		return map[string]any{}, nil
	})
	path := filepath.Join(t.TempDir(), "a.bin")
	require.NoError(t, os.WriteFile(path, []byte("x"), 0o644))

	_, err := svc.UploadGroupFile(context.Background(), 30001, path, "a.bin", "/", false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "no file id")
}

func TestHostUploadPrivateFileRegisterOnly(t *testing.T) {
	svc, calls := newUploadTestService(t, func(action string, _ []json.RawMessage) (any, error) {
		return map[string]any{"fileId": "uploaded-uuid"}, nil
	})
	path := filepath.Join(t.TempDir(), "b.bin")
	require.NoError(t, os.WriteFile(path, []byte("x"), 0o644))

	fileID, err := svc.UploadPrivateFile(context.Background(), 10002, path, "b.bin", false)
	require.NoError(t, err)
	require.Equal(t, "uploaded-uuid", fileID)
	call := <-calls
	require.Equal(t, "uploadFileViaSend", call.action)
	args := decodeUploadArgs(t, call.args)
	require.Len(t, args, 3)
	require.Equal(t, path, args[0])
	require.EqualValues(t, 1, args[1])
	require.Equal(t, "u_10002", args[2])
}
