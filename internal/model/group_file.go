package model

// GroupFile is one file entry of a group file listing.
type GroupFile struct {
	GroupID        int64  `json:"group_id"`
	FileID         string `json:"file_id"`
	FileName       string `json:"file_name"`
	BusID          int32  `json:"busid"`
	FileSize       int64  `json:"file_size"`
	UploadTime     int64  `json:"upload_time"`
	DeadTime       int64  `json:"dead_time"`
	ModifyTime     int64  `json:"modify_time"`
	DownloadTimes  int32  `json:"download_times"`
	Uploader       int64  `json:"uploader"`
	UploaderName   string `json:"uploader_name"`
	ParentFolderID string `json:"parent_folder_id,omitempty"`
	URL            string `json:"url,omitempty"`
	FileModelID    string `json:"file_model_id,omitempty"`
}

// GroupFolder is one directory entry of a group file listing.
type GroupFolder struct {
	GroupID          int64  `json:"group_id"`
	FolderID         string `json:"folder_id"`
	FolderName       string `json:"folder_name"`
	CreateTime       int64  `json:"create_time"`
	Creator          int64  `json:"creator"`
	CreatorName      string `json:"create_name"`
	TotalFileCount   int32  `json:"total_file_count"`
	LastUploadTime   int64  `json:"last_upload_time"`
	LastUploader     int64  `json:"last_uploader"`
	LastUploaderName string `json:"last_uploader_name"`
}

// GroupFileListing is the files and folders a group directory reports.
type GroupFileListing struct {
	Files   []GroupFile   `json:"files"`
	Folders []GroupFolder `json:"folders"`
}

// GroupFolderInfo is the directory a create action reports back.
type GroupFolderInfo struct {
	FolderID   string `json:"folder_id"`
	FolderName string `json:"folder_name"`
	FolderPath string `json:"folder_path,omitempty"`
	CreateTime int64  `json:"create_time,omitempty"`
	ModifyTime int64  `json:"modify_time,omitempty"`
	CreateUin  int64  `json:"create_uin,omitempty"`
	ModifyUin  int64  `json:"modify_uin,omitempty"`
	// Result fields come from QQ's native create reply; not JSON-serialized.
	RetCode int    `json:"-"`
	RetMsg  string `json:"-"`
}
