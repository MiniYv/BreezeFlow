package store

import (
	"errors"
	"fmt"

	"obrt/internal/model"
)

var ErrNotFound = errors.New("store: not found")

type Identity struct {
	UIN      int64  `json:"uin"`
	Nickname string `json:"nickname"`
	Protocol string `json:"protocol"`
	BoundAt  int64  `json:"bound_at"`
	FrameSeq int64  `json:"frame_seq"`
}

type Store interface {
	PutMessage(rec model.MessageRecord) error
	GetMessage(id int32) (model.MessageRecord, error)
	DeleteMessage(id int32) error
	MessageCount() (int, error)

	SetIdentity(id Identity) error
	Identity() (Identity, error)

	Close() error
}

func checkRecord(rec model.MessageRecord) error {
	if rec.MessageID == 0 {
		return fmt.Errorf("store: message_id must not be zero")
	}
	if rec.Namespace == "" {
		return fmt.Errorf("store: namespace must not be empty")
	}
	return nil
}
