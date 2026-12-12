package main

// atoms_notify_test.go — proves the pure helper logic (arg parsing, notify-list
// unwrapping, group-code extraction) without cgo or a live QQ.

import (
	"encoding/json"
	"testing"
)

func TestNotifyArgParsing(t *testing.T) {
	a := &notifyAtom{napi: NewEngine(0, nil), login: &loginState{}}
	args, err := a.parseArgs(json.RawMessage(`[false,"0",20]`))
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if a.argBool(args, 0) {
		t.Fatal("argBool(0) want false")
	}
	if got := a.argString(args, 1); got != "0" {
		t.Fatalf("argString(1) = %q, want 0", got)
	}
	if got := a.argInt(args, 2); got != 20 {
		t.Fatalf("argInt(2) = %d, want 20", got)
	}
}

func TestNotifyListJSONBareArray(t *testing.T) {
	a := &notifyAtom{}
	list, err := a.notifyListJSON(json.RawMessage(`[{"seq":"1"},{"seq":"2"}]`))
	if err != nil {
		t.Fatalf("notifyListJSON: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("want 2 rows, got %d", len(list))
	}
	if list[0]["seq"] != "1" {
		t.Fatalf("row0 seq = %v, want 1", list[0]["seq"])
	}
}

func TestNotifyListJSONWrapped(t *testing.T) {
	a := &notifyAtom{}
	list, err := a.notifyListJSON(json.RawMessage(`{"result":0,"notifies":[{"seq":"7"}]}`))
	if err != nil {
		t.Fatalf("notifyListJSON: %v", err)
	}
	if len(list) != 1 || list[0]["seq"] != "7" {
		t.Fatalf("wrapped list = %+v", list)
	}
}

func TestGroupCodeOf(t *testing.T) {
	a := &notifyAtom{}
	nested := map[string]any{"group": map[string]any{"groupCode": "42"}}
	if got := a.groupCodeOf(nested); got != "42" {
		t.Fatalf("groupCodeOf nested = %q, want 42", got)
	}
	flat := map[string]any{"groupCode": "43"}
	if got := a.groupCodeOf(flat); got != "43" {
		t.Fatalf("groupCodeOf flat = %q, want 43", got)
	}
}
