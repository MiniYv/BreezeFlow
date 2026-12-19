package qq

// group_file_host.go — the group-file capability on *Service. List pages over
// the rich-media service through goq; upload rides QQ's own file message path,
// which creates the file entry (and posts the card) natively.

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"time"

	"obrt/internal/model"
)

// uploadRMFileReply is the RichMedia upload result returned by the goq atom.
type uploadRMFileReply struct {
	FileID      string `json:"fileId"`
	FileModelID string `json:"fileModelId"`
	UUID        string `json:"uuid"`
	RetMsg      string `json:"retMsg"`
}

// registerGroupFile uploads the file to QQ storage (no chat card) and returns
// the issued file id; used when upload_file is false. This build's native
// upload-without-message methods are no-ops, so the file rides the send path
// and is recalled right after its echo is read.
func (s *Service) registerGroupFile(ctx context.Context, groupID int64, path, name, folder string) (string, error) {
	var reply uploadRMFileReply
	if err := s.Call("uploadFileViaSend", path, 2, strconv.FormatInt(groupID, 10)).Do(ctx, &reply); err != nil {
		return "", fmt.Errorf("group file upload: %w", err)
	}
	fileID := reply.FileID
	if fileID == "" {
		fileID = reply.UUID
	}
	if fileID == "" {
		return "", fmt.Errorf("group file upload returned no file id")
	}
	if folder == "" {
		folder = "/"
	}
	s.fileMeta.Store(fileMetaKey(groupID, fileID), groupFileMeta{ParentID: folder})
	return fileID, nil
}

// registerPrivateFile uploads the file to QQ storage (no chat message) and
// returns the issued file id; used when upload_file is false.
func (s *Service) registerPrivateFile(ctx context.Context, userID int64, path, name string) (string, error) {
	if userID <= 0 {
		return "", fmt.Errorf("private file upload: user_id must be positive")
	}
	receiverUID, err := s.ResolveUID(strconv.FormatInt(userID, 10))
	if err != nil {
		return "", fmt.Errorf("private file upload: resolve peer uid: %w", err)
	}
	var reply uploadRMFileReply
	if err := s.Call("uploadFileViaSend", path, 1, receiverUID).Do(ctx, &reply); err != nil {
		return "", fmt.Errorf("private file upload: %w", err)
	}
	fileID := reply.FileID
	if fileID == "" {
		fileID = reply.UUID
	}
	if fileID == "" {
		return "", fmt.Errorf("private file upload returned no file id")
	}
	return fileID, nil
}

// groupFilePage is one page of a group file listing as the bridge reports it.
type groupFilePage struct {
	Files     []model.GroupFile   `json:"files"`
	Folders   []model.GroupFolder `json:"folders"`
	IsEnd     bool                `json:"isEnd"`
	NextIndex int64               `json:"nextIndex"`
	Err       string              `json:"err"`
}

// groupFileOpResult is the common result of create/move.
type groupFileOpResult struct {
	RetCode    int    `json:"retCode"`
	RetMsg     string `json:"retMsg"`
	FolderID   string `json:"folderId"`
	FolderName string `json:"folderName"`
	FolderPath string `json:"folderPath"`
	CreateTime int64  `json:"createTime"`
	ModifyTime int64  `json:"modifyTime"`
	CreateUin  int64  `json:"createUin"`
	ModifyUin  int64  `json:"modifyUin"`
}

// groupFileMeta remembers the bus id and parent folder of a listed file.
type groupFileMeta struct {
	BusID    int32
	ParentID string
	UploadAt int64
}

func fileMetaKey(groupID int64, fileID string) string {
	return strconv.FormatInt(groupID, 10) + ":" + fileID
}

func (s *Service) rememberFileMeta(groupID int64, f model.GroupFile) {
	if f.FileID == "" {
		return
	}
	s.fileMeta.Store(fileMetaKey(groupID, f.FileID), groupFileMeta{BusID: f.BusID, ParentID: f.ParentFolderID, UploadAt: f.UploadTime})
}

func (s *Service) lookupFileMeta(groupID int64, fileID string) (groupFileMeta, bool) {
	v, ok := s.fileMeta.Load(fileMetaKey(groupID, fileID))
	if !ok {
		return groupFileMeta{}, false
	}
	m, _ := v.(groupFileMeta)
	return m, true
}

// invalidateGroupFileCache drops the atom-side listing cache for one group.
func (s *Service) invalidateGroupFileCache(ctx context.Context, groupID int64) error {
	var out map[string]any
	return s.Call("groupFileInvalidate", strconv.FormatInt(groupID, 10)).Do(ctx, &out)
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
			if p.Files[i].ParentFolderID == "" && folderID != "" && folderID != "/" {
				p.Files[i].ParentFolderID = folderID
			}
			s.rememberFileMeta(groupID, p.Files[i])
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

// findGroupFile resolves one file id to its listing entry, scanning folders
// breadth-first when the id was not seen by an earlier listing.
func (s *Service) findGroupFile(ctx context.Context, groupID int64, fileID string) (model.GroupFile, bool, error) {
	if m, ok := s.lookupFileMeta(groupID, fileID); ok && m.BusID > 0 {
		return model.GroupFile{GroupID: groupID, FileID: fileID, BusID: m.BusID, ParentFolderID: m.ParentID, UploadTime: m.UploadAt}, true, nil
	}
	visited := map[string]bool{}
	var walk func(folder string, depth int) (model.GroupFile, bool, error)
	walk = func(folder string, depth int) (model.GroupFile, bool, error) {
		if depth > 4 || visited[folder] {
			return model.GroupFile{}, false, nil
		}
		visited[folder] = true
		listing, err := s.groupFileListing(ctx, groupID, folder)
		if err != nil {
			return model.GroupFile{}, false, err
		}
		for _, f := range listing.Files {
			if f.FileID == fileID {
				return f, true, nil
			}
		}
		for _, d := range listing.Folders {
			if f, ok, _ := walk(d.FolderID, depth+1); ok {
				return f, true, nil
			}
		}
		return model.GroupFile{}, false, nil
	}
	return walk("", 0)
}

// UploadGroupFile uploads through a file element with the target folder id;
// QQ uploads the bytes and creates the group-file entry, then we read the new
// file id back from the folder listing.
func (s *Service) UploadGroupFile(ctx context.Context, groupID int64, file, name, folder string, uploadFile bool) (string, error) {
	path, err := s.resolveFile(file)
	if err != nil {
		return "", fmt.Errorf("group file upload: %w", err)
	}
	if name == "" {
		name = filepath.Base(path)
	}
	if folder == "" {
		folder = "/"
	}
	if !uploadFile {
		return s.registerGroupFile(ctx, groupID, path, name, folder)
	}
	_ = s.invalidateGroupFileCache(ctx, groupID)
	el, err := s.fileElementInFolder(path, name, folder)
	if err != nil {
		return "", fmt.Errorf("group file upload: %w", err)
	}
	sent, err := s.SendElements(ctx, ChatGroup, strconv.FormatInt(groupID, 10), []map[string]any{el})
	if err != nil {
		return "", fmt.Errorf("group file upload: %w", err)
	}
	// QQ's own file message echo carries the real fileUuid/fileId; read it
	// directly instead of waiting for the folder listing (which can lag or
	// time out while the upload itself already succeeded).
	if id := s.latestSentFileID(ctx, ChatGroup, sent.PeerUID, sent.ServerMsgID, name); id != "" {
		return id, nil
	}
	deadline := time.Now().Add(8 * time.Second)
	var lastErr error
	for {
		if ctx.Err() != nil {
			return "", fmt.Errorf("group file upload: %w", ctx.Err())
		}
		_ = s.invalidateGroupFileCache(ctx, groupID)
		listing, lerr := s.groupFileListing(ctx, groupID, folder)
		if lerr != nil {
			lastErr = lerr
		} else {
			for _, f := range listing.Files {
				if f.FileName != name {
					continue
				}
				s.rememberFileMeta(groupID, f)
				return f.FileID, nil
			}
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if lastErr != nil {
		return "", fmt.Errorf("group file upload: message echo had no file id and listing failed: %w", lastErr)
	}
	return "", fmt.Errorf("group file upload: message echo had no file id and file did not appear in group folder %s", folder)
}

// UploadPrivateFile sends the file as a private file message and reads the
// resulting file uuid back from the confirmed message record.
func (s *Service) UploadPrivateFile(ctx context.Context, userID int64, file, name string, uploadFile bool) (string, error) {
	path, err := s.resolveFile(file)
	if err != nil {
		return "", fmt.Errorf("private file upload: %w", err)
	}
	if name == "" {
		name = filepath.Base(path)
	}
	if !uploadFile {
		return s.registerPrivateFile(ctx, userID, path, name)
	}
	el, err := s.fileElement(path, name)
	if err != nil {
		return "", fmt.Errorf("private file upload: %w", err)
	}
	sent, err := s.SendElements(ctx, ChatPrivate, strconv.FormatInt(userID, 10), []map[string]any{el})
	if err != nil {
		return "", fmt.Errorf("private file upload: %w", err)
	}
	if id := s.latestSentFileID(ctx, ChatPrivate, sent.PeerUID, sent.ServerMsgID, name); id != "" {
		return id, nil
	}
	if sent.ServerMsgID != "" {
		return sent.ServerMsgID, nil
	}
	return strconv.FormatInt(sent.MessageID, 10), nil
}

// latestSentFileID scans recent messages for the confirmed file element and
// returns its file uuid (or file id / model id when uuid is absent).
func (s *Service) latestSentFileID(ctx context.Context, chat int, peerUID, msgID, name string) string {
	deadline := time.Now().Add(8 * time.Second)
	for {
		raw, err := s.RecentRaw(ctx, chat, peerUID, 20)
		if err == nil {
			var rows []struct {
				MsgID    string           `json:"msgId"`
				Elements []map[string]any `json:"elements"`
			}
			if json.Unmarshal(raw, &rows) == nil {
				find := func(strict bool) string {
					for i := len(rows) - 1; i >= 0; i-- {
						if strict && msgID != "" && rows[i].MsgID != msgID {
							continue
						}
						for _, el := range rows[i].Elements {
							fe, ok := el["fileElement"].(map[string]any)
							if !ok {
								continue
							}
							if name != "" {
								if fn, _ := fe["fileName"].(string); fn != name {
									continue
								}
							}
							for _, k := range []string{"fileUuid", "fileId", "fileModelId", "elementId"} {
								if v, ok := fe[k].(string); ok && v != "" {
									return v
								}
							}
						}
					}
					return ""
				}
				if id := find(true); id != "" {
					return id
				}
				if id := find(false); id != "" {
					return id
				}
			}
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return ""
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// GroupRootFiles lists the group's root directory.
func (s *Service) GroupRootFiles(ctx context.Context, groupID int64) (model.GroupFileListing, error) {
	return s.groupFileListing(ctx, groupID, "")
}

// GroupFilesByFolder lists one directory of a group.
func (s *Service) GroupFilesByFolder(ctx context.Context, groupID int64, folderID string) (model.GroupFileListing, error) {
	return s.groupFileListing(ctx, groupID, folderID)
}

// GroupFileURL resolves one group file id to a downloadable URL.
func (s *Service) GroupFileURL(ctx context.Context, groupID int64, fileID string) (string, error) {
	if fileID == "" {
		return "", fmt.Errorf("file_id is required")
	}
	busID := int32(102)
	if m, ok := s.lookupFileMeta(groupID, fileID); ok && m.BusID > 0 {
		busID = m.BusID
	} else if f, ok, err := s.findGroupFile(ctx, groupID, fileID); err == nil && ok && f.BusID > 0 {
		busID = f.BusID
	}
	url, err := s.groupFileURLWithBus(ctx, groupID, fileID, busID)
	if err == nil {
		return url, nil
	}
	// Temporary group files (bus 104) are not always listed; retry that bus.
	if busID == 102 {
		if u2, e2 := s.groupFileURLWithBus(ctx, groupID, fileID, 104); e2 == nil {
			return u2, nil
		}
	}
	return "", err
}

// GroupFileURLBus resolves a group file URL pinned to the caller's bus id; a
// non-positive bus id keeps the automatic detection path.
func (s *Service) GroupFileURLBus(ctx context.Context, groupID int64, fileID string, busID int32) (string, error) {
	if fileID == "" {
		return "", fmt.Errorf("file_id is required")
	}
	if busID <= 0 {
		return s.GroupFileURL(ctx, groupID, fileID)
	}
	return s.groupFileURLWithBus(ctx, groupID, fileID, busID)
}

// PrivateFileURL resolves a private file's download URL via OIDB 0xE37_1200.
func (s *Service) PrivateFileURL(ctx context.Context, selfUIN, userID int64, fileID, fileHash string) (string, error) {
	if fileID == "" {
		return "", fmt.Errorf("file_id is required")
	}
	if fileHash == "" {
		return "", fmt.Errorf("file_hash is required")
	}
	selfUID := s.SelfUIDCached(selfUIN)
	if selfUID == "" && selfUIN > 0 {
		uid, err := s.ResolveUID(strconv.FormatInt(selfUIN, 10))
		if err != nil {
			return "", err
		}
		selfUID = uid
	}
	if selfUID == "" {
		return "", fmt.Errorf("private file url: self uid unavailable")
	}
	var reply struct {
		URL string `json:"url"`
		Err string `json:"err"`
	}
	if err := s.Call("privateFileUrl", selfUID, fileID, fileHash).Do(ctx, &reply); err != nil {
		return "", err
	}
	if reply.URL == "" {
		if reply.Err != "" {
			return "", fmt.Errorf("private file url: %s", reply.Err)
		}
		return "", fmt.Errorf("private file url: empty url")
	}
	return reply.URL, nil
}

func (s *Service) groupFileURLWithBus(ctx context.Context, groupID int64, fileID string, busID int32) (string, error) {
	var reply struct {
		URL string `json:"url"`
		Err string `json:"err"`
	}
	if err := s.Call("groupFileUrl", strconv.FormatInt(groupID, 10), fileID, int(busID)).Do(ctx, &reply); err != nil {
		return "", err
	}
	if reply.URL == "" {
		if reply.Err != "" {
			return "", fmt.Errorf("group file url: %s", reply.Err)
		}
		return "", fmt.Errorf("group file url: empty url")
	}
	return reply.URL, nil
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
	if r.FolderID == "" {
		return model.GroupFolderInfo{}, fmt.Errorf("QQ folder creation returned no folder id")
	}
	_ = s.invalidateGroupFileCache(ctx, groupID)
	if r.FolderName == "" {
		r.FolderName = name
	}
	return model.GroupFolderInfo{
		FolderID:   r.FolderID,
		FolderName: r.FolderName,
		FolderPath: r.FolderPath,
		CreateTime: r.CreateTime,
		ModifyTime: r.ModifyTime,
		CreateUin:  r.CreateUin,
		ModifyUin:  r.ModifyUin,
		RetCode:    r.RetCode,
		RetMsg:     r.RetMsg,
	}, nil
}

// MoveGroupFile moves one file from parentDirectory into targetDirectory;
// an empty directory means root.
func (s *Service) MoveGroupFile(ctx context.Context, groupID int64, fileID, parentDirectory, targetDirectory string) error {
	currentDir := parentDirectory
	if currentDir == "" {
		currentDir = "/"
	}
	targetFolderID := targetDirectory
	if targetFolderID == "" {
		targetFolderID = "/"
	}
	busID := int32(102)
	if m, ok := s.lookupFileMeta(groupID, fileID); ok {
		if m.BusID > 0 {
			busID = m.BusID
		}
	} else if f, ok, err := s.findGroupFile(ctx, groupID, fileID); err == nil && ok {
		if f.BusID > 0 {
			busID = f.BusID
		}
	}
	var r groupFileOpResult
	if err := s.Call("groupFileMove", strconv.FormatInt(groupID, 10), []int{int(busID)}, []string{fileID}, currentDir, targetFolderID).Do(ctx, &r); err != nil {
		return err
	}
	if r.RetCode != 0 {
		return fmt.Errorf("QQ rejected file move: code=%d %s", r.RetCode, r.RetMsg)
	}
	s.fileMeta.Store(fileMetaKey(groupID, fileID), groupFileMeta{BusID: busID, ParentID: targetFolderID})
	_ = s.invalidateGroupFileCache(ctx, groupID)
	return nil
}
