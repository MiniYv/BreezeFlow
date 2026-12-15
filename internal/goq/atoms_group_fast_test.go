package main

// atoms_group_fast_test.go — proves the single-member cache path returns the
// host's member shape without touching the slow full-list lane.

import (
	"encoding/json"
	"testing"
)

func TestGroupMemberFastCacheHit(t *testing.T) {
	a := &groupAtom{}
	a.gcache.Store("mi:304563880:u_test", map[string]any{
		"uid": "u_test", "uin": "1000000003", "nick": "miniyv",
		"cardName": "card", "remark": "rm", "sex": "female", "age": float64(20),
		"memberLevel": float64(5), "joinTime": float64(100), "lastSpeakTime": float64(200),
		"role": "3", "shutUpTime": float64(0), "specialTitle": "boss",
		"specialTitleExpireTime": float64(300), "isSpecialShielded": false,
		"country": "CN", "province": "Zhejiang", "city": "Hangzhou",
	})

	res, err := a.groupMemberFast(json.RawMessage(`["304563880","u_test"]`))
	if err != nil {
		t.Fatalf("groupMemberFast: %v", err)
	}
	m, _ := res.(map[string]any)
	members, _ := m["members"].([]any)
	if len(members) != 1 {
		t.Fatalf("members len=%d want 1", len(members))
	}
	mi, _ := members[0].(map[string]any)
	if mi["nick"] != "miniyv" || mi["cardName"] != "card" || mi["uin"] != "1000000003" {
		t.Fatalf("member fields lost: %#v", mi)
	}
	if mi["role"] != int64(3) {
		t.Fatalf("role must be numeric for the host decode, got %#v", mi["role"])
	}
}

func TestGroupMemberFastMissWithoutEngineReturnsEmpty(t *testing.T) {
	a := &groupAtom{}
	res, err := a.groupMemberFast(json.RawMessage(`["304563880","u_missing"]`))
	if err != nil {
		t.Fatalf("groupMemberFast: %v", err)
	}
	m, _ := res.(map[string]any)
	members, _ := m["members"].([]any)
	if len(members) != 0 {
		t.Fatalf("members len=%d want 0 for a cache miss", len(members))
	}
}

func TestGroupMemberFastEmptyArgs(t *testing.T) {
	a := &groupAtom{}
	res, err := a.groupMemberFast(json.RawMessage(`["",""]`))
	if err != nil {
		t.Fatalf("groupMemberFast: %v", err)
	}
	m, _ := res.(map[string]any)
	members, _ := m["members"].([]any)
	if len(members) != 0 {
		t.Fatalf("members len=%d want 0 for empty args", len(members))
	}
}
