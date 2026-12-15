package api

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"obrt/internal/model"
	"obrt/internal/onebot/actions"
)

// gfCall records what the action layer hands to the host capability.
type gfCall struct {
	op         string
	folder     string
	parentDir  string
	targetDir  string
	fileID     string
	uploadFile bool
}

type gfHost struct {
	calls  []gfCall
	folder model.GroupFolderInfo
}

func (h *gfHost) UploadGroupFile(_ context.Context, _ int64, _, _, _ string, uploadFile bool) (string, error) {
	h.calls = append(h.calls, gfCall{op: "upload_group", uploadFile: uploadFile})
	return "file-1", nil
}
func (h *gfHost) UploadPrivateFile(_ context.Context, _ int64, _, _ string, uploadFile bool) (string, error) {
	h.calls = append(h.calls, gfCall{op: "upload_private", uploadFile: uploadFile})
	return "file-1", nil
}
func (h *gfHost) GroupRootFiles(context.Context, int64) (model.GroupFileListing, error) {
	return model.GroupFileListing{}, nil
}
func (h *gfHost) GroupFilesByFolder(_ context.Context, _ int64, folderID string) (model.GroupFileListing, error) {
	h.calls = append(h.calls, gfCall{op: "folder_files", folder: folderID})
	return model.GroupFileListing{}, nil
}
func (h *gfHost) CreateGroupFolder(context.Context, int64, string, string) (model.GroupFolderInfo, error) {
	return h.folder, nil
}
func (h *gfHost) MoveGroupFile(_ context.Context, _ int64, fileID, parentDirectory, targetDirectory string) error {
	h.calls = append(h.calls, gfCall{op: "move", fileID: fileID, parentDir: parentDirectory, targetDir: targetDirectory})
	return nil
}

// gfFieldDeps satisfies actions.Deps; only the group-file capability matters.
type gfFieldDeps struct{ *gfHost }

func (gfFieldDeps) SelfID() int64                { return 10001 }
func (gfFieldDeps) Identity() (int64, string)    { return 10001, "tester" }
func (gfFieldDeps) Runtime() (bool, bool, int64) { return true, true, 1 }
func (gfFieldDeps) Send(context.Context, model.SendRequest) (model.SendResult, error) {
	return model.SendResult{}, nil
}
func (gfFieldDeps) SendForward(context.Context, model.ForwardRequest) (model.SendResult, error) {
	return model.SendResult{}, nil
}
func (gfFieldDeps) Delete(context.Context, model.DeleteRequest) error { return nil }
func (gfFieldDeps) Poke(context.Context, model.PokeRequest) error     { return nil }
func (gfFieldDeps) Like(context.Context, model.LikeRequest) (model.LikeResult, error) {
	return model.LikeResult{}, nil
}
func (gfFieldDeps) ReplyTarget(int32) (int64, bool)                 { return 0, false }
func (gfFieldDeps) UserNick(context.Context, int64) (string, error) { return "", nil }
func (gfFieldDeps) Friends(context.Context) ([]model.Friend, error) { return nil, nil }
func (gfFieldDeps) Groups(context.Context, bool) ([]model.Group, error) {
	return nil, nil
}
func (gfFieldDeps) GroupMembers(context.Context, int64, bool) ([]model.GroupMember, error) {
	return nil, nil
}
func (gfFieldDeps) GroupMember(context.Context, int64, int64, bool) (model.GroupMember, error) {
	return model.GroupMember{}, nil
}
func (gfFieldDeps) KickMember(context.Context, int64, int64, bool) error { return nil }
func (gfFieldDeps) BanMember(context.Context, int64, int64, int32) error { return nil }
func (gfFieldDeps) WholeBan(context.Context, int64, bool) error          { return nil }
func (gfFieldDeps) RenameGroup(context.Context, int64, string) error     { return nil }
func (gfFieldDeps) SetMemberCard(context.Context, int64, int64, string) error {
	return nil
}
func (gfFieldDeps) SetGroupAdmin(context.Context, int64, int64, bool) error { return nil }
func (gfFieldDeps) LeaveGroup(context.Context, int64, bool) error           { return nil }
func (gfFieldDeps) HandleGroupRequest(context.Context, string, bool, string) error {
	return nil
}
func (gfFieldDeps) History(context.Context, int64, int) ([]map[string]any, error) { return nil, nil }
func (gfFieldDeps) PrivateHistory(context.Context, int64, int) ([]map[string]any, error) {
	return nil, nil
}
func (gfFieldDeps) Lookup(int32) (model.MessageRecord, bool) { return model.MessageRecord{}, false }
func (gfFieldDeps) FetchForward(context.Context, model.MessageRecord) ([]map[string]any, error) {
	return nil, nil
}
func (gfFieldDeps) MediaURL(string) (string, bool) { return "", false }
func (gfFieldDeps) MessageFormat() string          { return "array" }
func (gfFieldDeps) AppVersion() string             { return "test" }
func (gfFieldDeps) InjectEvent(model.Event)        {}
func (gfFieldDeps) HasAction(string) bool          { return true }

func gfFieldExec(t *testing.T, host *gfHost, action string, params map[string]any) model.ActionResult {
	t.Helper()
	raw := map[string]json.RawMessage{}
	for k, v := range params {
		b, err := json.Marshal(v)
		require.NoError(t, err)
		raw[k] = b
	}
	reg := actions.Build(gfFieldDeps{gfHost: host})
	entry, ok := reg.Resolve(action)
	require.True(t, ok, "action %s must be registered", action)
	return reg.Execute(context.Background(), entry, raw)
}

func TestCreateGroupFileFolderResponseFields(t *testing.T) {
	t.Parallel()
	host := &gfHost{folder: model.GroupFolderInfo{
		FolderID: "dir-9", FolderName: "docs", FolderPath: "/docs",
		CreateTime: 111, ModifyTime: 222, CreateUin: 10001, ModifyUin: 10002,
		RetCode: 0, RetMsg: "success",
	}}
	res := gfFieldExec(t, host, "create_group_file_folder", map[string]any{"group_id": 30001, "name": "docs"})
	require.Equal(t, "ok", res.Status, "wording=%s", res.Wording)

	data, ok := res.Data.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "dir-9", data["folder_id"], "existing field must stay")
	assert.Equal(t, "docs", data["folder_name"], "existing field must stay")

	result, ok := data["result"].(map[string]any)
	require.True(t, ok, "result object is required")
	assert.Equal(t, 0, result["retCode"])
	assert.Equal(t, "success", result["retMsg"])

	item, ok := data["groupItem"].(map[string]any)
	require.True(t, ok, "groupItem object is required")
	info, ok := item["folderInfo"].(map[string]any)
	require.True(t, ok, "groupItem.folderInfo is required")
	assert.Equal(t, "dir-9", info["folderId"])
	assert.Equal(t, "docs", info["folderName"])
	assert.Equal(t, "/docs", info["folderPath"])
	assert.Equal(t, int64(111), info["createTime"])
	assert.Equal(t, int64(222), info["modifyTime"])
	assert.Equal(t, int64(10001), info["createUin"])
	assert.Equal(t, int64(10002), info["modifyUin"])
	for _, k := range []string{
		"folderId", "folderName", "folderPath", "createTime", "modifyTime", "createUin", "modifyUin",
	} {
		_, present := info[k]
		assert.True(t, present, "folderInfo.%s must be present", k)
	}
}

func TestGetGroupFilesByFolderParamAlias(t *testing.T) {
	t.Parallel()
	host := &gfHost{}
	res := gfFieldExec(t, host, "get_group_files_by_folder", map[string]any{"group_id": 30001, "folder": "dir-7"})
	require.Equal(t, "ok", res.Status, "wording=%s", res.Wording)
	require.Len(t, host.calls, 1)
	assert.Equal(t, "dir-7", host.calls[0].folder)

	host.calls = nil
	res = gfFieldExec(t, host, "get_group_files_by_folder", map[string]any{"group_id": 30001, "folder_id": "dir-8"})
	require.Equal(t, "ok", res.Status, "wording=%s", res.Wording)
	require.Len(t, host.calls, 1)
	assert.Equal(t, "dir-8", host.calls[0].folder)
}

func TestMoveGroupFileDirectoryParams(t *testing.T) {
	t.Parallel()
	host := &gfHost{}
	res := gfFieldExec(t, host, "move_group_file", map[string]any{
		"group_id": 30001, "file_id": "f-1", "parent_directory": "/a", "target_directory": "/b",
	})
	require.Equal(t, "ok", res.Status, "wording=%s", res.Wording)
	require.Len(t, host.calls, 1)
	assert.Equal(t, "f-1", host.calls[0].fileID)
	assert.Equal(t, "/a", host.calls[0].parentDir)
	assert.Equal(t, "/b", host.calls[0].targetDir)

	// The removed target_folder_id must not be accepted as a fallback.
	host.calls = nil
	res = gfFieldExec(t, host, "move_group_file", map[string]any{
		"group_id": 30001, "file_id": "f-1", "target_folder_id": "/b",
	})
	assert.Equal(t, model.RetBadRequest, res.Retcode)
	assert.Empty(t, host.calls)
}

func TestUploadFileParamPassedThrough(t *testing.T) {
	t.Parallel()
	host := &gfHost{}

	res := gfFieldExec(t, host, "upload_group_file", map[string]any{
		"group_id": 30001, "file": "a.bin", "upload_file": false,
	})
	require.Equal(t, "ok", res.Status, "wording=%s", res.Wording)
	require.Len(t, host.calls, 1)
	assert.Equal(t, "upload_group", host.calls[0].op)
	assert.False(t, host.calls[0].uploadFile)

	host.calls = nil
	gfFieldExec(t, host, "upload_group_file", map[string]any{"group_id": 30001, "file": "a.bin"})
	require.Len(t, host.calls, 1)
	assert.True(t, host.calls[0].uploadFile, "upload_file defaults to true")

	host.calls = nil
	gfFieldExec(t, host, "upload_private_file", map[string]any{
		"user_id": 10002, "file": "a.bin", "upload_file": false,
	})
	require.Len(t, host.calls, 1)
	assert.Equal(t, "upload_private", host.calls[0].op)
	assert.False(t, host.calls[0].uploadFile)

	host.calls = nil
	gfFieldExec(t, host, "upload_private_file", map[string]any{"user_id": 10002, "file": "a.bin"})
	require.Len(t, host.calls, 1)
	assert.True(t, host.calls[0].uploadFile, "upload_file defaults to true")
}

func TestGroupFileDocParamsComplete(t *testing.T) {
	t.Parallel()
	reg := actions.Build(nil)
	docs := reg.Docs()
	byName := map[string]map[string]bool{}
	for _, d := range docs {
		names := map[string]bool{}
		for _, p := range d.Params {
			names[p.Name] = true
		}
		byName[d.Name] = names
	}
	for _, name := range []string{
		"upload_group_file", "upload_private_file", "get_group_files_by_folder",
		"create_group_file_folder", "move_group_file",
	} {
		_, ok := byName[name]
		require.True(t, ok, "%s must be documented", name)
	}
	assert.True(t, byName["upload_group_file"]["upload_file"])
	assert.True(t, byName["upload_private_file"]["upload_file"])
	assert.True(t, byName["get_group_files_by_folder"]["folder"])
	assert.True(t, byName["get_group_files_by_folder"]["folder_id"])
	assert.True(t, byName["move_group_file"]["parent_directory"])
	assert.True(t, byName["move_group_file"]["target_directory"])
	assert.False(t, byName["move_group_file"]["target_folder_id"], "old move param must be gone")
}
