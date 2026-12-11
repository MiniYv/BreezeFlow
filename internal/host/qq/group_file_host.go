package qq

// group_file_host.go — the group-file capability on *Service. List pages over
// the rich-media service; create/move ride the same service; upload is not wired
// to a native path yet, so it fails with a clear error.

import (
	"context"
	"fmt"
	"strconv"

	"obrt/internal/model"
)

// groupFilePage is one page of a group file listing as the bridge reports it.
type groupFilePage struct {
	Files     []model.GroupFile   `json:"files"`
	Folders   []model.GroupFolder `json:"folders"`
	IsEnd     bool                  `json:"isEnd"`
	NextIndex int64                 `json:"nextIndex"`
	Err       string                `json:"err"`
}

// groupFileOpResult is the common result of create/move.
type groupFileOpResult struct {
	RetCode    int    `json:"retCode"`
	RetMsg     string `json:"retMsg"`
	FolderID   string `json:"folderId"`
	FolderName string `json:"folderName"`
}

// UploadGroupFile returns a clear error: the OIDB+highway upload path cannot be
// verified offline and has no native rich-media equivalent.
func (s *Service) UploadGroupFile(ctx context.Context, groupID int64, file, name, folder string) (string, error) {
	return "", fmt.Errorf("group file upload not supported yet")
}

// UploadPrivateFile returns a clear error for the same reason as the group one.
func (s *Service) UploadPrivateFile(ctx context.Context, userID int64, file, name string) (string, error) {
	return "", fmt.Errorf("private file upload not supported yet")
}

// GroupRootFiles lists the group's root directory.
func (s *Service) GroupRootFiles(ctx context.Context, groupID int64) (model.GroupFileListing, error) {
	return s.groupFileListing(ctx, groupID, "")
}

// GroupFilesByFolder lists one directory of a group.
func (s *Service) GroupFilesByFolder(ctx context.Context, groupID int64, folderID string) (model.GroupFileListing, error) {
	return s.groupFileListing(ctx, groupID, folderID)
}

// groupFileListing pages through getGroupFileList until the listing ends.
func (s *Service) groupFileListing(ctx context.Context, groupID int64, folderID string) (model.GroupFileListing, error) {
	out := model.GroupFileListing{Files: []model.GroupFile{}, Folders: []model.GroupFolder{}}
	var start int64
	for page := 0; page < 50; page++ {
		var p groupFilePage
		if err := s.Call("groupFileList", strconv.FormatInt(groupID, 10), folderID, start).Do(ctx, &p); err != nil {
			return out, err
		}
		if p.Err != "" {
			return out, fmt.Errorf("group file list: %s", p.Err)
		}
		for i := range p.Files {
			p.Files[i].GroupID = groupID
			out.Files = append(out.Files, p.Files[i])
		}
		for i := range p.Folders {
			p.Folders[i].GroupID = groupID
			out.Folders = append(out.Folders, p.Folders[i])
		}
		if p.IsEnd || p.NextIndex == 0 {
			break
		}
		start = p.NextIndex
	}
	return out, nil
}

// CreateGroupFolder creates a directory; the native call only supports the root.
func (s *Service) CreateGroupFolder(ctx context.Context, groupID int64, name, parentID string) (model.GroupFolderInfo, error) {
	if parentID != "" && parentID != "/" {
		return model.GroupFolderInfo{}, fmt.Errorf("sub-folder creation not supported yet")
	}
	var r groupFileOpResult
	if err := s.Call("groupFileCreateFolder", strconv.FormatInt(groupID, 10), name).Do(ctx, &r); err != nil {
		return model.GroupFolderInfo{}, err
	}
	if r.RetCode != 0 {
		return model.GroupFolderInfo{}, fmt.Errorf("QQ rejected folder creation: code=%d %s", r.RetCode, r.RetMsg)
	}
	return model.GroupFolderInfo{FolderID: r.FolderID, FolderName: r.FolderName}, nil
}

// MoveGroupFile moves one file. The OneBot contract only carries the target, so
// the permanent bus id and the root directory are assumed for the source.
func (s *Service) MoveGroupFile(ctx context.Context, groupID int64, fileID, targetFolderID string) error {
	if targetFolderID == "" {
		targetFolderID = "/"
	}
	var r groupFileOpResult
	if err := s.Call("groupFileMove", strconv.FormatInt(groupID, 10), []int{102}, []string{fileID}, "/", targetFolderID).Do(ctx, &r); err != nil {
		return err
	}
	if r.RetCode != 0 {
		return fmt.Errorf("QQ rejected file move: code=%d %s", r.RetCode, r.RetMsg)
	}
	return nil
}
