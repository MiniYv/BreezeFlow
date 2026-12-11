package model

type ElementType string

const (
	ElemText     ElementType = "text"
	ElemAt       ElementType = "at"
	ElemFace     ElementType = "face"
	ElemReply    ElementType = "reply"
	ElemImage    ElementType = "image"
	ElemRecord   ElementType = "record"
	ElemVideo    ElementType = "video"
	ElemFile     ElementType = "file"
	ElemForward  ElementType = "forward"
	ElemJSON     ElementType = "json"
	ElemXML      ElementType = "xml"
	ElemMarkdown ElementType = "markdown"
	ElemMface    ElementType = "mface"
	ElemPoke     ElementType = "poke"
)

type Element struct {
	Type ElementType

	Text string

	UIN int64
	// UID keeps the uid form when a record carries no numeric id.
	UID    string
	AtName string

	FaceID int64

	FileID string
	Name   string
	URL    string
	Size   int64
	Width  int64
	Height int64

	Duration int64
	SubType  int64
	Summary  string
	Thumb    string

	// Voice transcription metadata carried on record elements.
	MD5       string
	Format    int64
	UUID      string
	PttFileID int64

	EmojiID string

	ReplySeq      int64
	ReplyMsgID    int32
	ReplyServerID string
	ReplySender   int64
}

func ElementTypeOf(raw string) (ElementType, bool) {
	switch ElementType(raw) {
	case ElemText, ElemAt, ElemFace, ElemReply, ElemImage, ElemRecord, ElemVideo,
		ElemFile, ElemForward, ElemJSON, ElemXML, ElemMarkdown, ElemMface, ElemPoke:
		return ElementType(raw), true
	}
	return "", false
}
