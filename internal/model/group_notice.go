package model

// GroupNoticeOptions carries the optional publish switches for a group notice.
// Pointers keep "not provided" distinct from an explicit zero value.
type GroupNoticeOptions struct {
	Content          string
	Image            string
	Pinned           *int
	Type             *int
	SendToNewMembers *bool
	IsShowEditCard   *int
	TipWindowType    *int
	ConfirmRequired  *int
}
