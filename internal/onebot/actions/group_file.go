package actions

// group_file.go — OneBot group/private file actions: upload, list, create
// folder, move. The native upload/list/create/move calls live behind the
// GroupFileControl capability, which a host implements only when it can drive
// QQ's group-file services.

import (
	"context"
	"encoding/json"

	"obrt/internal/model"
	"obrt/internal/onebot/actionkit"
)

// GroupFileControl is the optional host capability behind the group-file
// actions. A host that cannot manage group files simply does not implement it;
// the actions stay registered but answer "unsupported" until it does.
type GroupFileControl interface {
	// UploadGroupFile uploads one file into a group directory and returns its id.
	UploadGroupFile(ctx context.Context, groupID int64, file, name, folder string) (string, error)
	// UploadPrivateFile uploads one file to a private contact and returns its id.
	UploadPrivateFile(ctx context.Context, userID int64, file, name string) (string, error)
	// GroupRootFiles lists the group's root directory.
	GroupRootFiles(ctx context.Context, groupID int64) (model.GroupFileListing, error)
	// GroupFilesByFolder lists one directory of a group.
	GroupFilesByFolder(ctx context.Context, groupID int64, folderID string) (model.GroupFileListing, error)
	// CreateGroupFolder creates a directory and returns its info.
	CreateGroupFolder(ctx context.Context, groupID int64, name, parentID string) (model.GroupFolderInfo, error)
	// MoveGroupFile moves one file into targetFolderID; an empty target means root.
	MoveGroupFile(ctx context.Context, groupID int64, fileID, targetFolderID string) error
}

// fileControl returns the group-file capability, or nil when the host lacks it.
func fileControl(deps Deps) GroupFileControl {
	gf, _ := deps.(GroupFileControl)
	return gf
}

func groupFileActions(deps Deps) []def {
	return []def{
		{
			doc: Doc{
				Name: "upload_group_file", Category: "群文件", Summary: "上传群文件",
				Params: []ParamDoc{
					{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
					{Name: "file", Type: "string", Required: true, Desc: "本地路径、URL、Base64 或二进制流"},
					{Name: "name", Type: "string", Desc: "文件名，默认取路径文件名"},
					{Name: "folder", Type: "string", Desc: "目标目录 ID，默认根目录 /"},
				},
				Returns: "{ file_id }",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				groupID, _ := b.Int("group_id", actionkit.Positive())
				if !b.Has("group_id") {
					b.Required("group_id")
				}
				file, _ := b.Str("file")
				if !b.Has("file") {
					b.Required("file")
				}
				name, _ := b.Str("name")
				folder, _ := b.Str("folder")
				if !b.Has("folder") {
					folder, _ = b.Str("folder_id")
				}
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				if file == "" {
					return model.Fail(model.RetBadRequest, "file is required")
				}
				if folder == "" {
					folder = "/"
				}
				gf := fileControl(deps)
				if gf == nil {
					return model.Fail(model.RetFailed, "当前消息源不支持群文件操作")
				}
				fileID, err := gf.UploadGroupFile(ctx, groupID, file, name, folder)
				if err != nil {
					return hostFailure(err)
				}
				return model.OK(map[string]any{"file_id": fileID})
			},
		},
		{
			doc: Doc{
				Name: "upload_private_file", Category: "群文件", Summary: "上传私聊文件",
				Params: []ParamDoc{
					{Name: "user_id", Type: "integer", Required: true, Desc: "接收者 QQ 号"},
					{Name: "file", Type: "string", Required: true, Desc: "本地路径、URL、Base64 或二进制流"},
					{Name: "name", Type: "string", Desc: "文件名，默认取路径文件名"},
				},
				Returns: "{ file_id }",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				userID, _ := b.Int("user_id", actionkit.Positive())
				if !b.Has("user_id") {
					b.Required("user_id")
				}
				file, _ := b.Str("file")
				if !b.Has("file") {
					b.Required("file")
				}
				name, _ := b.Str("name")
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				if file == "" {
					return model.Fail(model.RetBadRequest, "file is required")
				}
				gf := fileControl(deps)
				if gf == nil {
					return model.Fail(model.RetFailed, "当前消息源不支持群文件操作")
				}
				fileID, err := gf.UploadPrivateFile(ctx, userID, file, name)
				if err != nil {
					return hostFailure(err)
				}
				return model.OK(map[string]any{"file_id": fileID})
			},
		},
		{
			doc: Doc{
				Name: "get_group_root_files", Category: "群文件", Summary: "获取群根目录文件列表",
				Params:  []ParamDoc{{Name: "group_id", Type: "integer", Required: true, Desc: "群号"}},
				Returns: "{ files: [...], folders: [...] }",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				groupID, _ := b.Int("group_id", actionkit.Positive())
				if !b.Has("group_id") {
					b.Required("group_id")
				}
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				gf := fileControl(deps)
				if gf == nil {
					return model.Fail(model.RetFailed, "当前消息源不支持群文件操作")
				}
				listing, err := gf.GroupRootFiles(ctx, groupID)
				if err != nil {
					return hostFailure(err)
				}
				return model.OK(listing)
			},
		},
		{
			doc: Doc{
				Name: "get_group_files_by_folder", Category: "群文件", Summary: "获取指定目录文件列表",
				Params: []ParamDoc{
					{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
					{Name: "folder_id", Type: "string", Required: true, Desc: "目录 ID"},
				},
				Returns: "{ files: [...], folders: [...] }",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				groupID, _ := b.Int("group_id", actionkit.Positive())
				if !b.Has("group_id") {
					b.Required("group_id")
				}
				folderID, _ := b.Str("folder_id")
				if !b.Has("folder_id") {
					b.Required("folder_id")
				}
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				if folderID == "" {
					return model.Fail(model.RetBadRequest, "folder_id is required")
				}
				gf := fileControl(deps)
				if gf == nil {
					return model.Fail(model.RetFailed, "当前消息源不支持群文件操作")
				}
				listing, err := gf.GroupFilesByFolder(ctx, groupID, folderID)
				if err != nil {
					return hostFailure(err)
				}
				return model.OK(listing)
			},
		},
		{
			doc: Doc{
				Name: "create_group_file_folder", Category: "群文件", Summary: "新建群文件目录",
				Params: []ParamDoc{
					{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
					{Name: "name", Type: "string", Required: true, Desc: "目录名"},
					{Name: "parent_id", Type: "string", Desc: "父目录 ID，默认根目录 /"},
				},
				Returns: "{ folder_id, folder_name }",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				groupID, _ := b.Int("group_id", actionkit.Positive())
				if !b.Has("group_id") {
					b.Required("group_id")
				}
				name, _ := b.Str("name")
				if !b.Has("name") {
					b.Required("name")
				}
				parentID, _ := b.Str("parent_id")
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				if name == "" {
					return model.Fail(model.RetBadRequest, "name is required")
				}
				if parentID == "" {
					parentID = "/"
				}
				gf := fileControl(deps)
				if gf == nil {
					return model.Fail(model.RetFailed, "当前消息源不支持群文件操作")
				}
				info, err := gf.CreateGroupFolder(ctx, groupID, name, parentID)
				if err != nil {
					return hostFailure(err)
				}
				return model.OK(info)
			},
		},
		{
			doc: Doc{
				Name: "move_group_file", Category: "群文件", Summary: "移动群文件",
				Params: []ParamDoc{
					{Name: "group_id", Type: "integer", Required: true, Desc: "群号"},
					{Name: "file_id", Type: "string", Required: true, Desc: "文件 ID"},
					{Name: "target_folder_id", Type: "string", Desc: "目标目录 ID，默认根目录 /"},
				},
				Returns: "null",
			},
			run: func(ctx context.Context, p map[string]json.RawMessage) model.ActionResult {
				b := actionkit.New(p)
				groupID, _ := b.Int("group_id", actionkit.Positive())
				if !b.Has("group_id") {
					b.Required("group_id")
				}
				fileID, _ := b.Str("file_id")
				if !b.Has("file_id") {
					b.Required("file_id")
				}
				target, _ := b.Str("target_folder_id")
				if b.Failed() {
					return model.Fail(model.RetBadRequest, "%s", b.Error())
				}
				if fileID == "" {
					return model.Fail(model.RetBadRequest, "file_id is required")
				}
				if target == "" {
					target = "/"
				}
				gf := fileControl(deps)
				if gf == nil {
					return model.Fail(model.RetFailed, "当前消息源不支持群文件操作")
				}
				if err := gf.MoveGroupFile(ctx, groupID, fileID, target); err != nil {
					return hostFailure(err)
				}
				return model.OK(nil)
			},
		},
	}
}
