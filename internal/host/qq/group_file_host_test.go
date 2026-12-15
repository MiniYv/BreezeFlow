package qq

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHostGroupRootFilesPipe(t *testing.T) {
	svc, calls := newUploadTestService(t, func(action string, args []json.RawMessage) (any, error) {
		var start float64
		if len(args) > 2 {
			_ = json.Unmarshal(args[2], &start)
		}
		if int(start) == 0 {
			return map[string]any{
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
			}, nil
		}
		return map[string]any{
			"files":   []map[string]any{{"file_id": "f-2", "file_name": "b.bin", "busid": 102, "file_size": 7}},
			"folders": []map[string]any{},
			"isEnd":   true, "nextIndex": 0,
		}, nil
	})

	listing, err := svc.GroupRootFiles(context.Background(), 30001)
	require.NoError(t, err)

	first := <-calls
	require.Equal(t, "groupFileList", first.action)
	firstArgs := decodeUploadArgs(t, first.args)
	require.Equal(t, []any{"30001", "", float64(0)}, firstArgs)
	second := <-calls
	require.Equal(t, "groupFileList", second.action)
	secondArgs := decodeUploadArgs(t, second.args)
	require.Equal(t, []any{"30001", "", float64(1)}, secondArgs)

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

func TestHostGroupFilesByFolderPipe(t *testing.T) {
	svc, calls := newUploadTestService(t, func(action string, args []json.RawMessage) (any, error) {
		return map[string]any{"files": []any{}, "folders": []any{}, "isEnd": true, "nextIndex": 0}, nil
	})

	_, err := svc.GroupFilesByFolder(context.Background(), 30001, "d-1")
	require.NoError(t, err)
	call := <-calls
	require.Equal(t, "groupFileList", call.action)
	require.Equal(t, []any{"30001", "d-1", float64(0)}, decodeUploadArgs(t, call.args))
}

func TestHostCreateGroupFolderPipe(t *testing.T) {
	svc, calls := newUploadTestService(t, func(action string, args []json.RawMessage) (any, error) {
		return map[string]any{
			"retCode": 0, "retMsg": "success", "folderId": "d-new", "folderName": "docs",
			"folderPath": "/docs", "createTime": 123, "modifyTime": 456,
			"createUin": 10001, "modifyUin": 10002,
		}, nil
	})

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
	call := <-calls
	require.Equal(t, "groupFileCreateFolder", call.action)
	require.Equal(t, []any{"30001", "docs"}, decodeUploadArgs(t, call.args))
	invalidate := <-calls
	require.Equal(t, "groupFileInvalidate", invalidate.action)

	// A non-root parent is rejected before reaching the bridge.
	_, err = svc.CreateGroupFolder(context.Background(), 30001, "docs", "d-1")
	require.Error(t, err)
	select {
	case extra := <-calls:
		t.Fatalf("sub-folder create must not reach the bridge: %v", extra)
	default:
	}
}

func TestHostMoveGroupFilePipe(t *testing.T) {
	svc, calls := newUploadTestService(t, func(action string, args []json.RawMessage) (any, error) {
		return map[string]any{"retCode": 0, "retMsg": "success"}, nil
	})
	svc.fileMeta.Store(fileMetaKey(30001, "f-1"), groupFileMeta{BusID: 102, ParentID: "/"})

	err := svc.MoveGroupFile(context.Background(), 30001, "f-1", "/", "d-1")
	require.NoError(t, err)
	call := <-calls
	require.Equal(t, "groupFileMove", call.action)
	args := decodeUploadArgs(t, call.args)
	require.Len(t, args, 5)
	require.Equal(t, "30001", args[0])
	require.Equal(t, []any{float64(102)}, args[1])
	require.Equal(t, []any{"f-1"}, args[2])
	require.Equal(t, "/", args[3])
	require.Equal(t, "d-1", args[4])
}

func TestHostUploadMissingFileFailsBeforePipe(t *testing.T) {
	svc, calls := newUploadTestService(t, func(string, []json.RawMessage) (any, error) {
		return map[string]any{}, nil
	})
	if _, err := svc.UploadGroupFile(context.Background(), 30001, "/no/such/a.bin", "a.bin", "/", true); err == nil {
		t.Fatal("group upload must fail on a missing file")
	}
	if _, err := svc.UploadPrivateFile(context.Background(), 10002, "/no/such/a.bin", "a.bin", true); err == nil {
		t.Fatal("private upload must fail on a missing file")
	}
	if _, err := svc.UploadGroupFile(context.Background(), 30001, "/no/such/a.bin", "a.bin", "/", false); err == nil {
		t.Fatal("register-only group upload must fail on a missing file")
	}
	if _, err := svc.UploadPrivateFile(context.Background(), 10002, "/no/such/a.bin", "a.bin", false); err == nil {
		t.Fatal("register-only private upload must fail on a missing file")
	}
	select {
	case extra := <-calls:
		t.Fatalf("missing files must not reach the pipe: %v", extra)
	default:
	}
}
