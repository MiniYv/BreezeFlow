package protocol

import "obrt/internal/protocol/wire"

type account struct {
	UIN  wire.Num `json:"uin"`
	Nick string   `json:"nick"`
	UID  string   `json:"uid"`
	Card string   `json:"card"`
	Role string   `json:"role"`
}

type groupRef struct {
	ID   wire.Num `json:"id"`
	Name string   `json:"name"`
}

type fileRef struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Size  wire.Num `json:"size"`
	BusID wire.Num `json:"busId"`
}

type eventBody struct {
	Kind  string       `json:"kind"`
	Time  wire.Num     `json:"time"`
	Self  *account     `json:"self,omitempty"`
	Group *groupRef    `json:"group,omitempty"`
	User  *account     `json:"user,omitempty"`
	Peer  *account     `json:"peer,omitempty"`
	From  *account     `json:"from,omitempty"`
	Target *account    `json:"target,omitempty"`
	Invited *account   `json:"invited,omitempty"`
	Invitor *account   `json:"invitor,omitempty"`
	Sender  *account   `json:"sender,omitempty"`
	Operator *account  `json:"operator,omitempty"`

	Seq           *wire.Num  `json:"seq,omitempty"`
	NTSeq         *wire.Num  `json:"ntSeq,omitempty"`
	ClientSeq     *wire.Num  `json:"clientSeq,omitempty"`
	Authoritative *wire.Bool `json:"authoritative,omitempty"`

	Elements []rawElement `json:"elements,omitempty"`

	Text    string `json:"comment,omitempty"`
	Message string `json:"message,omitempty"`
	Tag     string `json:"tag,omitempty"`
	Flag    string `json:"flag,omitempty"`
	Name    string `json:"name,omitempty"`

	SubType   string `json:"subType,omitempty"`
	JoinType  string `json:"joinType,omitempty"`
	LeaveType string `json:"leaveType,omitempty"`

	Set  *wire.Bool `json:"set,omitempty"`
	Add  *wire.Bool `json:"add,omitempty"`
	BySelf *wire.Bool `json:"bySelf,omitempty"`

	Duration  wire.Num  `json:"duration,omitempty"`
	Count     wire.Num  `json:"count,omitempty"`
	Random    wire.Num  `json:"random,omitempty"`
	EmojiID   string    `json:"emojiId,omitempty"`
	Action    string    `json:"action,omitempty"`
	Suffix    string    `json:"suffix,omitempty"`
	ActionImg string    `json:"actionImg,omitempty"`
	CardNew   string    `json:"cardNew,omitempty"`
	CardOld   string    `json:"cardOld,omitempty"`
	Title     string    `json:"title,omitempty"`

	EventType wire.Num `json:"eventType,omitempty"`
	Times     wire.Num `json:"times,omitempty"`

	File *fileRef `json:"file,omitempty"`

	Phase      string   `json:"phase,omitempty"`
	IntervalMs wire.Num `json:"intervalMs,omitempty"`
}

type rawElement struct {
	Type string `json:"type"`

	Text     string   `json:"text,omitempty"`
	UIN      wire.Num `json:"uin,omitempty"`
	AtName   string   `json:"name,omitempty"`
	FaceID   wire.Num `json:"id,omitempty"`
	Seq      wire.Num `json:"seq,omitempty"`
	MessageID wire.Num `json:"messageId,omitempty"`
	Sender   wire.Num `json:"sender,omitempty"`

	URL      string   `json:"url,omitempty"`
	FileID   string   `json:"fileId,omitempty"`
	FileName string   `json:"fileName,omitempty"`
	Size     wire.Num `json:"size,omitempty"`
	Width    wire.Num `json:"width,omitempty"`
	Height   wire.Num `json:"height,omitempty"`
	SubType  wire.Num `json:"subType,omitempty"`
	Summary  string   `json:"summary,omitempty"`
	Duration wire.Num `json:"duration,omitempty"`
	ThumbURL string   `json:"thumbUrl,omitempty"`
	EmojiID  string   `json:"emojiId,omitempty"`
	Title    string   `json:"title,omitempty"`
	Prompt   string   `json:"prompt,omitempty"`
}
