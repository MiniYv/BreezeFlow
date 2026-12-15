package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"obrt/internal/host/qq"
	"obrt/internal/onebot/actions"
)

// gfHostBridge is a fake of the loopback bridge server. It serves /call the way
// goq does and records which group-file atoms were hit, so the host
// methods are tested without a live QQ.
type gfHostBridge struct {
	mu         sync.Mutex
	listCalls  int
	folderArg  string
	createArgs []any
	moveArgs   []any
}

// gfHostRespond wraps v into the bridge's {ok, json} envelope, where json is a
// JSON string of the value (the same double-encode goq emits).
func gfHostRespond(w http.ResponseWriter, v any) {
	b, _ := json.Marshal(v)
	s, _ := json.Marshal(string(b))
	w.Header().Set("content-type", "application/json")
	_, _ = fmt.Fprintf(w, `{"ok":true,"json":%s}`, s)
}

func (b *gfHostBridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/call" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	var req struct {
		Name string            `json:"name"`
		Args []json.RawMessage `json:"args"`
	}
	body, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(body, &req)

	b.mu.Lock()
	defer b.mu.Unlock()

	switch req.Name {
	case "groupFileList":
		var start float64
		if len(req.Args) > 2 {
			_ = json.Unmarshal(req.Args[2], &start)
		}
		if len(req.Args) > 1 {
			_ = json.Unmarshal(req.Args[1], &b.folderArg)
		}
		b.listCalls++
		if int(start) == 0 {
			gfHostRespond(w, map[string]any{
				"files": []map[string]any{{
					"file_id": "f-1", "file_name": "a.bin", "busid": 102,
					"file_size": 42, "upload_time": 100, "uploader": 10002,
					"uploader_name": "alice",
				}},
				"folders": []map[string]any{{
					"folder_id": "d-1", "folder_name": "docs", "create_time": 90,
					"creator": 10002, "create_name": "alice", "total_file_count": 3,
				}},
				"isEnd": false, "nextIndex": 1,
			})
			return
		}
		gfHostRespond(w, map[string]any{
			"files":   []map[string]any{{"file_id": "f-2", "file_name": "b.bin", "busid": 102, "file_size": 7}},
			"folders": []map[string]any{},
			"isEnd":   true, "nextIndex": 0,
		})
	case "groupFileCreateFolder":
		b.createArgs = append(b.createArgs, gfRawJSONs(req.Args)...)
		gfHostRespond(w, map[string]any{
			"retCode": 0, "retMsg": "success", "folderId": "d-new", "folderName": "docs",
			"folderPath": "/docs", "createTime": 123, "modifyTime": 456,
			"createUin": 10001, "modifyUin": 10002,
		})
	case "groupFileMove":
		b.moveArgs = append(b.moveArgs, gfRawJSONs(req.Args)...)
		gfHostRespond(w, map[string]any{"retCode": 0, "retMsg": "success"})
	default:
		gfHostRespond(w, map[string]any{})
	}
}

// gfRawJSONs converts raw args into plain Go values for assertions.
func gfRawJSONs(args []json.RawMessage) []any {
	out := make([]any, 0, len(args))
	for _, a := range args {
		var v any
		if json.Unmarshal(a, &v) == nil {
			out = append(out, v)
		}
	}
	return out
}

// newGFHostService points the service at a fake bridge on a random port via the
// env override, so the test never touches the live QQ on the fixed port.
func newGFHostService(t *testing.T) (*qq.Service, *gfHostBridge) {
	t.Helper()
	br := &gfHostBridge{}
	srv := httptest.NewServer(br)
	t.Cleanup(srv.Close)
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	require.NoError(t, err)
	t.Setenv("BREEZEFLOW_BRIDGE_PORT", port)
	return qq.NewService(nil), br
}

func TestHostGroupRootFiles(t *testing.T) {
	svc, br := newGFHostService(t)

	listing, err := svc.GroupRootFiles(context.Background(), 30001)
	require.NoError(t, err)
	require.Equal(t, 2, br.listCalls, "list must page until the end")
	require.Equal(t, "", br.folderArg, "root listing must not carry a folder id")

	require.Len(t, listing.Files, 2)
	require.Equal(t, int64(30001), listing.Files[0].GroupID)
	require.Equal(t, "f-1", listing.Files[0].FileID)
	require.Equal(t, "a.bin", listing.Files[0].FileName)
	require.Equal(t, int32(102), listing.Files[0].BusID)
	require.Equal(t, int64(42), listing.Files[0].FileSize)
	require.Equal(t, "f-2", listing.Files[1].FileID)

	require.Len(t, listing.Folders, 1)
	require.Equal(t, "d-1", listing.Folders[0].FolderID)
	require.Equal(t, "docs", listing.Folders[0].FolderName)
	require.Equal(t, int64(30001), listing.Folders[0].GroupID)
}

func TestHostGroupFilesByFolder(t *testing.T) {
	svc, br := newGFHostService(t)

	_, err := svc.GroupFilesByFolder(context.Background(), 30001, "d-1")
	require.NoError(t, err)
	require.Equal(t, "d-1", br.folderArg, "folder id must be forwarded to the bridge")
}

func TestHostCreateGroupFolder(t *testing.T) {
	svc, br := newGFHostService(t)

	info, err := svc.CreateGroupFolder(context.Background(), 30001, "docs", "/")
	require.NoError(t, err)
	require.Equal(t, "d-new", info.FolderID)
	require.Equal(t, "docs", info.FolderName)
	require.Equal(t, "/docs", info.FolderPath)
	require.Equal(t, int64(123), info.CreateTime)
	require.Equal(t, int64(456), info.ModifyTime)
	require.Equal(t, int64(10001), info.CreateUin)
	require.Equal(t, int64(10002), info.ModifyUin)
	require.Equal(t, 0, info.RetCode)
	require.Equal(t, "success", info.RetMsg)
	require.Len(t, br.createArgs, 2, "create must pass group code and name")
	require.Equal(t, "30001", br.createArgs[0])
	require.Equal(t, "docs", br.createArgs[1])

	// A non-root parent is rejected before reaching the bridge.
	before := len(br.createArgs)
	_, err = svc.CreateGroupFolder(context.Background(), 30001, "docs", "d-1")
	require.Error(t, err)
	require.Equal(t, before, len(br.createArgs), "sub-folder create must not reach the bridge")
}

func TestHostMoveGroupFile(t *testing.T) {
	svc, br := newGFHostService(t)

	err := svc.MoveGroupFile(context.Background(), 30001, "f-1", "/", "d-1")
	require.NoError(t, err)
	require.Len(t, br.moveArgs, 5, "move must pass group, bus id, file list, current and target dir")
	require.Equal(t, "30001", br.moveArgs[0])
	require.Equal(t, []any{float64(102)}, br.moveArgs[1])
	require.Equal(t, []any{"f-1"}, br.moveArgs[2])
	require.Equal(t, "/", br.moveArgs[3])
	require.Equal(t, "d-1", br.moveArgs[4])
}

func TestHostUploadReturnsClearError(t *testing.T) {
	svc, _ := newGFHostService(t)

	if _, err := svc.UploadGroupFile(context.Background(), 30001, "/tmp/a.bin", "a.bin", "/", true); err == nil {
		t.Fatal("group upload must fail with a clear error")
	}
	if _, err := svc.UploadPrivateFile(context.Background(), 10002, "/tmp/a.bin", "a.bin", true); err == nil {
		t.Fatal("private upload must fail with a clear error")
	}
	if _, err := svc.UploadGroupFile(context.Background(), 30001, "/tmp/a.bin", "a.bin", "/", false); err == nil {
		t.Fatal("upload_file=false must fail explicitly instead of uploading")
	}
	if _, err := svc.UploadPrivateFile(context.Background(), 10002, "/tmp/a.bin", "a.bin", false); err == nil {
		t.Fatal("private upload_file=false must fail explicitly instead of uploading")
	}
}

// TestHostGroupFileListingType ensures the methods satisfy the capability the
// actions layer expects, so wiring ports.go/engine.go later is a pure adapter.
func TestHostSatisfiesGroupFileControl(t *testing.T) {
	var _ actions.GroupFileControl = qq.NewService(nil)
}
