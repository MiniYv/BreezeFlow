package tests

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"obrt/internal/model"
	"obrt/internal/onebot/actions"
)

// gfDeps implements actions.Deps with no live client behind it. Only the
// group-file capability carries real behaviour; the rest are no-ops.
type gfDeps struct{}

func (gfDeps) SelfID() int64                { return 10001 }
func (gfDeps) Identity() (int64, string)    { return 10001, "tester" }
func (gfDeps) Runtime() (bool, bool, int64) { return true, true, 1 }
func (gfDeps) Send(context.Context, model.SendRequest) (model.SendResult, error) {
	return model.SendResult{}, nil
}
func (gfDeps) SendForward(context.Context, model.ForwardRequest) (model.SendResult, error) {
	return model.SendResult{}, nil
}
func (gfDeps) Delete(context.Context, model.DeleteRequest) error { return nil }
func (gfDeps) Poke(context.Context, model.PokeRequest) error     { return nil }
func (gfDeps) Like(context.Context, model.LikeRequest) (model.LikeResult, error) {
	return model.LikeResult{}, nil
}
func (gfDeps) ReplyTarget(int32) (int64, bool)                     { return 0, false }
func (gfDeps) UserNick(context.Context, int64) (string, error)     { return "", nil }
func (gfDeps) Friends(context.Context) ([]model.Friend, error)     { return nil, nil }
func (gfDeps) Groups(context.Context, bool) ([]model.Group, error) { return nil, nil }
func (gfDeps) GroupMembers(context.Context, int64, bool) ([]model.GroupMember, error) {
	return nil, nil
}
func (gfDeps) GroupMember(context.Context, int64, int64, bool) (model.GroupMember, error) {
	return model.GroupMember{}, nil
}
func (gfDeps) KickMember(context.Context, int64, int64, bool) error           { return nil }
func (gfDeps) BanMember(context.Context, int64, int64, int32) error           { return nil }
func (gfDeps) WholeBan(context.Context, int64, bool) error                    { return nil }
func (gfDeps) RenameGroup(context.Context, int64, string) error               { return nil }
func (gfDeps) SetMemberCard(context.Context, int64, int64, string) error      { return nil }
func (gfDeps) SetGroupAdmin(context.Context, int64, int64, bool) error        { return nil }
func (gfDeps) LeaveGroup(context.Context, int64, bool) error                  { return nil }
func (gfDeps) HandleGroupRequest(context.Context, string, bool, string) error { return nil }
func (gfDeps) History(context.Context, int64, int) ([]map[string]any, error)  { return nil, nil }
func (gfDeps) PrivateHistory(context.Context, int64, int) ([]map[string]any, error) {
	return nil, nil
}
func (gfDeps) Lookup(int32) (model.MessageRecord, bool) { return model.MessageRecord{}, false }
func (gfDeps) FetchForward(context.Context, model.MessageRecord) ([]map[string]any, error) {
	return nil, nil
}
func (gfDeps) MediaURL(string) (string, bool) { return "", false }
func (gfDeps) MessageFormat() string          { return "array" }
func (gfDeps) AppVersion() string             { return "test" }
func (gfDeps) InjectEvent(model.Event)        {}
func (gfDeps) HasAction(string) bool          { return true }

// gfFile implements actions.GroupFileControl, recording every call and
// returning canned results so a test asserts param dispatch, not native I/O.
type gfFile struct {
	calls []gfCall
	err   error
	// canned results
	fileID  string
	listing model.GroupFileListing
	folder  model.GroupFolderInfo
}

type gfCall struct {
	op             string
	groupID        int64
	userID         int64
	file           string
	name           string
	folder         string
	folderID       string
	parentID       string
	parentDir      string
	targetFolderID string
	fileID         string
	uploadFile     bool
}

func (f *gfFile) UploadGroupFile(_ context.Context, groupID int64, file, name, folder string, uploadFile bool) (string, error) {
	f.calls = append(f.calls, gfCall{op: "upload_group", groupID: groupID, file: file, name: name, folder: folder, uploadFile: uploadFile})
	if f.err != nil {
		return "", f.err
	}
	return f.fileID, nil
}

func (f *gfFile) UploadPrivateFile(_ context.Context, userID int64, file, name string, uploadFile bool) (string, error) {
	f.calls = append(f.calls, gfCall{op: "upload_private", userID: userID, file: file, name: name, uploadFile: uploadFile})
	if f.err != nil {
		return "", f.err
	}
	return f.fileID, nil
}

func (f *gfFile) GroupRootFiles(_ context.Context, groupID int64) (model.GroupFileListing, error) {
	f.calls = append(f.calls, gfCall{op: "root_files", groupID: groupID})
	if f.err != nil {
		return model.GroupFileListing{}, f.err
	}
	return f.listing, nil
}

func (f *gfFile) GroupFilesByFolder(_ context.Context, groupID int64, folderID string) (model.GroupFileListing, error) {
	f.calls = append(f.calls, gfCall{op: "folder_files", groupID: groupID, folderID: folderID})
	if f.err != nil {
		return model.GroupFileListing{}, f.err
	}
	return f.listing, nil
}

func (f *gfFile) CreateGroupFolder(_ context.Context, groupID int64, name, parentID string) (model.GroupFolderInfo, error) {
	f.calls = append(f.calls, gfCall{op: "create_folder", groupID: groupID, name: name, parentID: parentID})
	if f.err != nil {
		return model.GroupFolderInfo{}, f.err
	}
	return f.folder, nil
}

func (f *gfFile) MoveGroupFile(_ context.Context, groupID int64, fileID, parentDirectory, targetDirectory string) error {
	f.calls = append(f.calls, gfCall{op: "move", groupID: groupID, fileID: fileID, parentDir: parentDirectory, targetFolderID: targetDirectory})
	return f.err
}

// gfCapable bundles a Deps and a GroupFileControl into one value.
type gfCapable struct {
	gfDeps
	*gfFile
}

func gfExec(t *testing.T, deps actions.Deps, action string, params map[string]any) model.ActionResult {
	t.Helper()
	raw := map[string]json.RawMessage{}
	for k, v := range params {
		b, err := json.Marshal(v)
		require.NoError(t, err)
		raw[k] = b
	}
	reg := actions.Build(deps)
	entry, ok := reg.Resolve(action)
	require.True(t, ok, "action %s must be registered", action)
	return reg.Execute(context.Background(), entry, raw)
}

func newGfCapable() (*gfCapable, *gfFile) {
	f := &gfFile{fileID: "f-1", folder: model.GroupFolderInfo{
		FolderID: "dir-1", FolderName: "docs", FolderPath: "/docs",
		CreateTime: 100, ModifyTime: 200, CreateUin: 10001, ModifyUin: 10002,
		RetCode: 0, RetMsg: "success",
	}}
	return &gfCapable{gfFile: f}, f
}

func TestGroupFileActionsRegistered(t *testing.T) {
	reg := actions.Build(nil)
	for _, name := range []string{
		"upload_group_file", "upload_private_file", "get_group_root_files",
		"get_group_files_by_folder", "create_group_file_folder", "move_group_file",
	} {
		_, ok := reg.Resolve(name)
		require.True(t, ok, "%s must be registered", name)
	}
}

func TestGroupFileBadParams(t *testing.T) {
	cases := []struct {
		action string
		params map[string]any
		why    string
	}{
		{"upload_group_file", map[string]any{"file": "a.bin"}, "missing group_id"},
		{"upload_group_file", map[string]any{"group_id": 30001}, "missing file"},
		{"upload_group_file", map[string]any{"group_id": "abc", "file": "a.bin"}, "group_id not a number"},
		{"upload_group_file", map[string]any{"group_id": 0, "file": "a.bin"}, "group_id not positive"},
		{"upload_private_file", map[string]any{"file": "a.bin"}, "missing user_id"},
		{"upload_private_file", map[string]any{"user_id": 10002}, "missing file"},
		{"upload_private_file", map[string]any{"user_id": -1, "file": "a.bin"}, "user_id not positive"},
		{"get_group_root_files", map[string]any{}, "missing group_id"},
		{"get_group_files_by_folder", map[string]any{"group_id": 30001}, "missing folder_id"},
		{"get_group_files_by_folder", map[string]any{"group_id": 30001, "folder_id": ""}, "empty folder_id"},
		{"create_group_file_folder", map[string]any{"group_id": 30001}, "missing name"},
		{"create_group_file_folder", map[string]any{"group_id": 30001, "name": ""}, "empty name"},
		{"move_group_file", map[string]any{"group_id": 30001}, "missing file_id"},
		{"move_group_file", map[string]any{"group_id": 30001, "file_id": ""}, "empty file_id"},
	}

	deps, f := newGfCapable()
	for _, c := range cases {
		res := gfExec(t, deps, c.action, c.params)
		require.Equal(t, model.RetBadRequest, res.Retcode, "%s (%s): %+v", c.action, c.why, res)
	}
	// Rejected requests must never reach the host.
	require.Empty(t, f.calls, "bad params reached the host: %+v", f.calls)
}

func TestGroupFileUnsupportedWithoutCapability(t *testing.T) {
	// gfDeps alone does not implement GroupFileControl.
	for _, name := range []string{
		"upload_group_file", "get_group_root_files", "move_group_file",
	} {
		res := gfExec(t, gfDeps{}, name, map[string]any{
			"group_id": 30001, "file": "a.bin", "file_id": "f", "folder_id": "/",
			"name": "x", "parent_directory": "/", "target_directory": "/",
		})
		require.Equal(t, model.RetFailed, res.Retcode, "%s must answer unsupported: %+v", name, res)
	}
}

func TestUploadGroupFileParams(t *testing.T) {
	deps, f := newGfCapable()

	res := gfExec(t, deps, "upload_group_file", map[string]any{
		"group_id": 30001, "file": "/tmp/a.bin", "name": "a.bin", "folder": "dir-1",
	})
	require.Equal(t, "ok", res.Status, "wording=%s", res.Wording)
	require.Equal(t, "f-1", res.Data.(map[string]any)["file_id"])
	require.Len(t, f.calls, 1)
	c := f.calls[0]
	require.Equal(t, "upload_group", c.op)
	require.Equal(t, int64(30001), c.groupID)
	require.Equal(t, "/tmp/a.bin", c.file)
	require.Equal(t, "a.bin", c.name)
	require.Equal(t, "dir-1", c.folder)
	require.True(t, c.uploadFile, "upload_file defaults to true")

	// folder defaults to root; folder_id is accepted as an alias.
	f.calls = nil
	res = gfExec(t, deps, "upload_group_file", map[string]any{"group_id": 30001, "file": "a.bin"})
	require.Equal(t, "ok", res.Status)
	require.Equal(t, "/", f.calls[0].folder)

	f.calls = nil
	gfExec(t, deps, "upload_group_file", map[string]any{"group_id": 30001, "file": "a.bin", "folder_id": "dir-2"})
	require.Equal(t, "dir-2", f.calls[0].folder)

	// upload_file=false is forwarded to the host for register-only upload.
	f.calls = nil
	res = gfExec(t, deps, "upload_group_file", map[string]any{"group_id": 30001, "file": "a.bin", "upload_file": false})
	require.Equal(t, "ok", res.Status, "wording=%s", res.Wording)
	require.Len(t, f.calls, 1)
	require.False(t, f.calls[0].uploadFile)
}

func TestUploadPrivateFileParams(t *testing.T) {
	deps, f := newGfCapable()

	res := gfExec(t, deps, "upload_private_file", map[string]any{
		"user_id": 10002, "file": "/tmp/a.bin", "name": "a.bin",
	})
	require.Equal(t, "ok", res.Status)
	require.Equal(t, "f-1", res.Data.(map[string]any)["file_id"])
	require.Len(t, f.calls, 1)
	c := f.calls[0]
	require.Equal(t, "upload_private", c.op)
	require.Equal(t, int64(10002), c.userID)
	require.Equal(t, "/tmp/a.bin", c.file)
	require.Equal(t, "a.bin", c.name)
	require.True(t, c.uploadFile, "upload_file defaults to true")

	f.calls = nil
	res = gfExec(t, deps, "upload_private_file", map[string]any{
		"user_id": 10002, "file": "/tmp/a.bin", "name": "a.bin", "upload_file": false,
	})
	require.Equal(t, "ok", res.Status, "wording=%s", res.Wording)
	require.Len(t, f.calls, 1)
	require.False(t, f.calls[0].uploadFile)
}

func TestGroupFileListingShape(t *testing.T) {
	deps, f := newGfCapable()
	f.listing = model.GroupFileListing{
		Files:   []model.GroupFile{{GroupID: 30001, FileID: "f-1", FileName: "a.bin", BusID: 102, FileSize: 42}},
		Folders: []model.GroupFolder{{GroupID: 30001, FolderID: "dir-1", FolderName: "docs"}},
	}

	res := gfExec(t, deps, "get_group_root_files", map[string]any{"group_id": 30001})
	require.Equal(t, "ok", res.Status)
	data, ok := res.Data.(model.GroupFileListing)
	require.True(t, ok, "listing data type")
	require.Len(t, data.Files, 1)
	require.Equal(t, "f-1", data.Files[0].FileID)
	require.Len(t, data.Folders, 1)

	// get_group_files_by_folder routes the folder id to the host.
	f.calls = nil
	gfExec(t, deps, "get_group_files_by_folder", map[string]any{"group_id": 30001, "folder_id": "dir-1"})
	require.Equal(t, "folder_files", f.calls[0].op)
	require.Equal(t, "dir-1", f.calls[0].folderID)
}

func TestCreateFolderParams(t *testing.T) {
	deps, f := newGfCapable()

	res := gfExec(t, deps, "create_group_file_folder", map[string]any{"group_id": 30001, "name": "docs"})
	require.Equal(t, "ok", res.Status)
	data := res.Data.(map[string]any)
	require.Equal(t, "dir-1", data["folder_id"])
	require.Equal(t, "dir-1", data["groupItem"].(map[string]any)["folderInfo"].(map[string]any)["folderId"])
	require.Equal(t, "create_folder", f.calls[0].op)
	require.Equal(t, "/", f.calls[0].parentID)

	// parent_id passes through when set.
	f.calls = nil
	gfExec(t, deps, "create_group_file_folder", map[string]any{"group_id": 30001, "name": "docs", "parent_id": "dir-1"})
	require.Equal(t, "dir-1", f.calls[0].parentID)
}

func TestMoveGroupFileParams(t *testing.T) {
	deps, f := newGfCapable()

	res := gfExec(t, deps, "move_group_file", map[string]any{
		"group_id": 30001, "file_id": "f-1", "parent_directory": "/", "target_directory": "dir-1",
	})
	require.Equal(t, "ok", res.Status)
	require.Len(t, f.calls, 1)
	c := f.calls[0]
	require.Equal(t, "move", c.op)
	require.Equal(t, "f-1", c.fileID)
	require.Equal(t, "/", c.parentDir)
	require.Equal(t, "dir-1", c.targetFolderID)

	// The old target_folder_id alone is no longer accepted.
	f.calls = nil
	res = gfExec(t, deps, "move_group_file", map[string]any{"group_id": 30001, "file_id": "f-1", "target_folder_id": "dir-1"})
	require.Equal(t, model.RetBadRequest, res.Retcode)
	require.Empty(t, f.calls)
}

func TestGroupFileHostErrorMapping(t *testing.T) {
	deps, f := newGfCapable()
	f.err = model.ErrHostTimeout

	res := gfExec(t, deps, "get_group_root_files", map[string]any{"group_id": 30001})
	require.Equal(t, model.RetInternal, res.Retcode, "timeout must map to 1200: %+v", res)
}
