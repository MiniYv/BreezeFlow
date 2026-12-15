package store

import (
	"errors"
	"testing"

	"obrt/internal/model"
)

// TestEvictionKeepsRecentWindow verifies the cap drops the oldest records and
// keeps the newest, so get_msg / recall / forward for recent messages survive.
func TestEvictionKeepsRecentWindow(t *testing.T) {
	old := maxStoredMessages
	maxStoredMessages = 10
	defer func() { maxStoredMessages = old }()

	db, err := Open(tempDB(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()

	for i := 0; i < 15; i++ {
		rec := model.MessageRecord{
			MessageID: int32(i + 1),
			Namespace: model.NSGroup,
			GroupID:   1,
			Seq:       int64(i + 1),
		}
		if err := db.PutMessage(rec); err != nil {
			t.Fatalf("put %d: %v", i, err)
		}
	}
	n, err := db.MessageCount()
	if err != nil || n != 10 {
		t.Fatalf("count=%d err=%v, want 10", n, err)
	}
	// Oldest ids 1..5 evicted, newest 6..15 retained.
	if _, err := db.GetMessage(1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("oldest should be evicted, got err=%v", err)
	}
	if _, err := db.GetMessage(15); err != nil {
		t.Fatalf("newest missing: %v", err)
	}
}

// TestUpdateDoesNotGrowOrder verifies that rewriting an existing record does not
// add a second insertion-order entry.
func TestUpdateDoesNotGrowOrder(t *testing.T) {
	old := maxStoredMessages
	maxStoredMessages = 3
	defer func() { maxStoredMessages = old }()

	db, err := Open(tempDB(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()

	base := model.MessageRecord{MessageID: 1, Namespace: model.NSGroup, GroupID: 1, Seq: 1}
	if err := db.PutMessage(base); err != nil {
		t.Fatalf("put: %v", err)
	}
	// Rewrite the same id many times; order must not grow.
	for i := 0; i < 5; i++ {
		base.Seq = int64(100 + i)
		if err := db.PutMessage(base); err != nil {
			t.Fatalf("rewrite %d: %v", i, err)
		}
	}
	if n, _ := db.MessageCount(); n != 1 {
		t.Fatalf("count=%d, want 1", n)
	}
	// Fill two more records: order index must evict by the original entry, not
	// the rewrites, so the oldest (id 1) is the one evicted at cap 3.
	for i := 2; i <= 4; i++ {
		if err := db.PutMessage(model.MessageRecord{MessageID: int32(i), Namespace: model.NSGroup, GroupID: 1, Seq: int64(i)}); err != nil {
			t.Fatalf("put %d: %v", i, err)
		}
	}
	if _, err := db.GetMessage(1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("id 1 should be evicted, got err=%v", err)
	}
}
