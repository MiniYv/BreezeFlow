package store

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	bolt "go.etcd.io/bbolt"

	"obrt/internal/model"
)

func forwardRecord(id int32, resid string, when int64, cq bool) model.MessageRecord {
	var message any = []any{map[string]any{"type": "forward", "data": map[string]any{"id": resid}}}
	if cq {
		message = "[CQ:forward,id=" + resid + "]"
	}
	payload, _ := json.Marshal(map[string]any{"message": message})
	return model.MessageRecord{MessageID: id, Namespace: model.NSGroup, GroupID: 30001,
		ServerMsgID: "7710000000000000001", Time: when, Payload: payload}
}

func TestForwardIndexTracksUpdatesDeletesAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "forwards.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	older := forwardRecord(5, "resid/opaque+id=", 100, false)
	newer := forwardRecord(-6, "resid/opaque+id=", 200, false)
	for _, rec := range []model.MessageRecord{newer, older} {
		if err := db.PutMessage(rec); err != nil {
			t.Fatal(err)
		}
	}
	got, err := db.GetForward("resid/opaque+id=")
	if err != nil || got.MessageID != newer.MessageID {
		t.Fatalf("expected newest source: %+v %v", got, err)
	}
	if err := db.DeleteMessage(newer.MessageID); err != nil {
		t.Fatal(err)
	}
	got, err = db.GetForward("resid/opaque+id=")
	if err != nil || got.MessageID != older.MessageID {
		t.Fatalf("deleting newest lost remaining source: %+v %v", got, err)
	}
	changed := forwardRecord(older.MessageID, "replacement", 300, true)
	if err := db.PutMessage(changed); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetForward("resid/opaque+id="); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old reference survived replacement: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err = db.GetForward("replacement")
	if err != nil || got.MessageID != changed.MessageID || got.ServerMsgID != changed.ServerMsgID {
		t.Fatalf("reference did not survive reopen: %+v %v", got, err)
	}
	changed.Payload = json.RawMessage(`{"message":[{"type":"text","data":{"text":"not a forward"}}]}`)
	if err := db.PutMessage(changed); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetForward("replacement"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("non-forward overwrite left stale index: %v", err)
	}
}

func TestForwardIndexMigratesLegacyRecordsOnlyOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range []model.MessageRecord{forwardRecord(7, "array-resid", 1, false), forwardRecord(8, "cq-resid", 2, true)} {
		if err := db.PutMessage(rec); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.db.Update(func(tx *bolt.Tx) error { return tx.DeleteBucket(bucketForwards) }); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"array-resid", "cq-resid"} {
		if _, err := db.GetForward(ref); err != nil {
			t.Fatalf("legacy %s was not indexed: %v", ref, err)
		}
	}
	// Bypass normal writes to detect an accidental full rescan on later opens.
	unindexed := forwardRecord(9, "not-migrated-again", 3, false)
	if err := db.db.Update(func(tx *bolt.Tx) error {
		raw, err := json.Marshal(unindexed)
		if err != nil {
			return err
		}
		return tx.Bucket(bucketMessages).Put(keyOf(unindexed.MessageID), raw)
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.GetForward("not-migrated-again"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("existing index was unexpectedly rebuilt: %v", err)
	}
	if _, err := db.GetForward("cq-resid"); err != nil {
		t.Fatal(err)
	}
}
