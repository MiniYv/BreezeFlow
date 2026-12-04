package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"obrt/internal/model"
)

func tempDB(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	base := filepath.Join(filepath.Dir(file), "..", "..", ".build", "test")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	dir, err := os.MkdirTemp(base, "store-")
	if err != nil {
		t.Fatalf("tempdir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "case.db")
}

func TestMessageCRUD(t *testing.T) {
	db, err := Open(tempDB(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()

	payload, _ := json.Marshal(map[string]any{"message_id": 5})
	rec := model.MessageRecord{MessageID: 5, Namespace: model.NSGroup, GroupID: 1, Seq: 9, Payload: payload}
	if err := db.PutMessage(rec); err != nil {
		t.Fatalf("put: %v", err)
	}
	got, err := db.GetMessage(5)
	if err != nil || got.Seq != 9 || got.GroupID != 1 {
		t.Fatalf("get: %+v err=%v", got, err)
	}
	if n, err := db.MessageCount(); err != nil || n != 1 {
		t.Fatalf("count: %d err=%v", n, err)
	}
	if err := db.DeleteMessage(5); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := db.GetMessage(5); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing record: %v", err)
	}
	if err := db.DeleteMessage(5); !errors.Is(err, ErrNotFound) {
		t.Fatalf("double delete: %v", err)
	}
}

func TestRejectsInvalidRecord(t *testing.T) {
	db, err := Open(tempDB(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()
	if err := db.PutMessage(model.MessageRecord{Namespace: model.NSGroup}); err == nil {
		t.Fatal("zero message id must be rejected")
	}
	if err := db.PutMessage(model.MessageRecord{MessageID: 1}); err == nil {
		t.Fatal("empty namespace must be rejected")
	}
}

func TestIdentityPersistence(t *testing.T) {
	path := tempDB(t)
	db, err := Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := db.Identity(); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty identity: %v", err)
	}
	want := Identity{UIN: 10001, Nickname: "n", Protocol: "wire/1", BoundAt: 123}
	if err := db.SetIdentity(want); err != nil {
		t.Fatalf("set: %v", err)
	}
	got, err := db.Identity()
	if err != nil || got.UIN != 10001 || got.Nickname != "n" {
		t.Fatalf("get: %+v err=%v", got, err)
	}
	_ = db.Close()

	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	got, err = reopened.Identity()
	if err != nil || got.UIN != 10001 {
		t.Fatalf("persisted identity: %+v err=%v", got, err)
	}
}

func TestOpenRejectsEmptyPath(t *testing.T) {
	if _, err := Open(""); err == nil {
		t.Fatal("empty path must fail")
	}
}
