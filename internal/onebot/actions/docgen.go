package actions

import (
	"context"

	"obrt/internal/model"
)

// DescribeAll returns every registered action doc, sorted by name, without
// touching the host. Handlers are never invoked here, so the deps behind them
// only need to satisfy the capability type assertions that gate registration.
func DescribeAll() []Doc {
	return Build(docDeps{}).Docs()
}

// docDeps satisfies Deps and every optional capability interface. The zero
// values are safe because DescribeAll only reads the doc tables, never runs a
// handler.
type docDeps struct{}

func (docDeps) SelfID() int64                  { return 0 }
func (docDeps) Identity() (int64, string)      { return 0, "" }
func (docDeps) Runtime() (bool, bool, int64)   { return false, false, 0 }
func (docDeps) MediaURL(string) (string, bool) { return "", false }
func (docDeps) MessageFormat() string          { return "array" }
func (docDeps) AppVersion() string             { return "" }
func (docDeps) InjectEvent(model.Event)        {}
func (docDeps) HasAction(string) bool          { return false }

func (docDeps) Send(context.Context, model.SendRequest) (model.SendResult, error) {
	return model.SendResult{}, nil
}
func (docDeps) SendForward(context.Context, model.ForwardRequest) (model.SendResult, error) {
	return model.SendResult{}, nil
}
func (docDeps) Delete(context.Context, model.DeleteRequest) error { return nil }
func (docDeps) Poke(context.Context, model.PokeRequest) error     { return nil }
func (docDeps) Like(context.Context, model.LikeRequest) (model.LikeResult, error) {
	return model.LikeResult{}, nil
}
func (docDeps) ReplyTarget(int32) (int64, bool) { return 0, false }
func (docDeps) UserNick(context.Context, int64) (string, error) {
	return "", nil
}
func (docDeps) Friends(context.Context) ([]model.Friend, error) { return nil, nil }
func (docDeps) Groups(context.Context, bool) ([]model.Group, error) {
	return nil, nil
}
func (docDeps) GroupMembers(context.Context, int64, bool) ([]model.GroupMember, error) {
	return nil, nil
}
func (docDeps) GroupMember(context.Context, int64, int64, bool) (model.GroupMember, error) {
	return model.GroupMember{}, nil
}
func (docDeps) KickMember(context.Context, int64, int64, bool) error { return nil }
func (docDeps) BanMember(context.Context, int64, int64, int32) error { return nil }
func (docDeps) WholeBan(context.Context, int64, bool) error          { return nil }
func (docDeps) RenameGroup(context.Context, int64, string) error     { return nil }
func (docDeps) SetGroupAdmin(context.Context, int64, int64, bool) error {
	return nil
}
func (docDeps) SetMemberCard(context.Context, int64, int64, string) error {
	return nil
}
func (docDeps) LeaveGroup(context.Context, int64, bool) error { return nil }
func (docDeps) HandleGroupRequest(context.Context, string, bool, string) error {
	return nil
}
func (docDeps) History(context.Context, int64, int) ([]map[string]any, error) {
	return nil, nil
}
func (docDeps) PrivateHistory(context.Context, int64, int) ([]map[string]any, error) {
	return nil, nil
}
func (docDeps) Lookup(int32) (model.MessageRecord, bool) {
	return model.MessageRecord{}, false
}
func (docDeps) FetchForward(context.Context, model.MessageRecord) ([]map[string]any, error) {
	return nil, nil
}

// CallControl
func (docDeps) CallStart(context.Context, int64, model.CallOptions) (model.CallState, error) {
	return model.CallState{}, nil
}
func (docDeps) CallHangup(context.Context, string) (model.CallState, error) {
	return model.CallState{}, nil
}
func (docDeps) CallState(context.Context, string) (model.CallState, error) {
	return model.CallState{}, nil
}

// CustomFaceControl
func (docDeps) FetchCustomFaces(context.Context, int) ([]model.CustomFace, error) {
	return nil, nil
}
func (docDeps) AddCustomFace(context.Context, string, string) (string, error) {
	return "", nil
}
func (docDeps) DeleteCustomFace(context.Context, string) error { return nil }
func (docDeps) ModifyCustomFace(context.Context, string, string) error {
	return nil
}
func (docDeps) MoveCustomFaceToFront(context.Context, string) error { return nil }

// GroupFileControl
func (docDeps) UploadGroupFile(context.Context, int64, string, string, string, bool) (string, error) {
	return "", nil
}
func (docDeps) UploadPrivateFile(context.Context, int64, string, string, bool) (string, error) {
	return "", nil
}
func (docDeps) GroupRootFiles(context.Context, int64) (model.GroupFileListing, error) {
	return model.GroupFileListing{}, nil
}
func (docDeps) GroupFilesByFolder(context.Context, int64, string) (model.GroupFileListing, error) {
	return model.GroupFileListing{}, nil
}
func (docDeps) CreateGroupFolder(context.Context, int64, string, string) (model.GroupFolderInfo, error) {
	return model.GroupFolderInfo{}, nil
}
func (docDeps) MoveGroupFile(context.Context, int64, string, string, string) error { return nil }

// groupHonorDeps
func (docDeps) GroupHonor(context.Context, int64, string) (model.GroupHonorInfo, error) {
	return model.GroupHonorInfo{}, nil
}

// groupNoticeDeps
func (docDeps) GroupShutList(context.Context, int64) ([]map[string]any, error) {
	return nil, nil
}
func (docDeps) GroupNotice(context.Context, int64, int32) ([]map[string]any, error) {
	return nil, nil
}
func (docDeps) SendGroupNotice(context.Context, int64, model.GroupNoticeOptions) (string, error) {
	return "", nil
}

// pttTextDeps
func (docDeps) PttText(context.Context, int64) (string, error) { return "", nil }
