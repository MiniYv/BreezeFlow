package model

// ForwardRequest is a standalone merged-forward payload. It is deliberately
// separate from SendRequest because QQ uploads forward nodes as one element.
type ForwardRequest struct {
	GroupID       int64
	PeerID        int64
	SourceGroupID int64
	SourcePeerID  int64
	Nodes         []ForwardNode
}

type ForwardNode struct {
	// ID is mutually exclusive with Custom. It references an existing message.
	ID             string
	ServerMsgID    string
	SourceChatType int
	SourcePeer     string
	SenderShowName string
	SourceMeta     map[string]any
	Custom         *ForwardCustomNode
}

type ForwardCustomNode struct {
	UserID   int64
	Nickname string
	Content  []Element
}

func (r ForwardRequest) IsGroup() bool { return r.GroupID > 0 }
