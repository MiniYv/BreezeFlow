package tests

import (
	"context"
	"testing"

	"obrt/internal/model"
	"obrt/internal/onebot/actions"
)

// honorDeps satisfies Deps via an embedded nil Deps and overrides only the
// group-honor capability, so only that action can run against it.
type honorDeps struct {
	actions.Deps

	info     model.GroupHonorInfo
	err      error
	gotGroup int64
	gotType  string
	calls    int
}

func (d *honorDeps) GroupHonor(_ context.Context, groupID int64, honorType string) (model.GroupHonorInfo, error) {
	d.calls++
	d.gotGroup = groupID
	d.gotType = honorType
	return d.info, d.err
}

func TestGroupHonorInfoRegistered(t *testing.T) {
	if !actions.IsStandard("get_group_honor_info") {
		t.Fatal("get_group_honor_info must stay a OneBot v11 standard action")
	}
	reg := actions.Build(nil)
	if _, ok := reg.Resolve("get_group_honor_info"); !ok {
		t.Fatal("get_group_honor_info is not registered")
	}
}

func TestGroupHonorInfoBadParams(t *testing.T) {
	cases := []struct {
		name   string
		params map[string]any
	}{
		{"missing group_id", map[string]any{}},
		{"zero group_id", map[string]any{"group_id": 0}},
		{"negative group_id", map[string]any{"group_id": -1}},
		{"string group_id", map[string]any{"group_id": "abc"}},
		{"unknown type", map[string]any{"group_id": 30001, "type": "nope"}},
		{"numeric type", map[string]any{"group_id": 30001, "type": 12}},
	}
	deps := &honorDeps{}
	r := actions.Build(deps)
	for _, c := range cases {
		if res := run(t, r, "get_group_honor_info", c.params); res.Retcode != model.RetBadRequest {
			t.Fatalf("%s: want 1400, got %+v", c.name, res)
		}
	}
	if deps.calls != 0 {
		t.Fatalf("bad params reached the host: %d calls", deps.calls)
	}
}

func TestGroupHonorInfoDefaultsTypeToAll(t *testing.T) {
	deps := &honorDeps{}
	r := actions.Build(deps)
	res := run(t, r, "get_group_honor_info", map[string]any{"group_id": 30001})
	if res.Status != "ok" {
		t.Fatalf("get_group_honor_info: %+v", res)
	}
	if deps.gotGroup != 30001 || deps.gotType != "all" {
		t.Fatalf("host got group=%d type=%q, want 30001/all", deps.gotGroup, deps.gotType)
	}
}

func TestGroupHonorInfoRoutesType(t *testing.T) {
	deps := &honorDeps{}
	r := actions.Build(deps)
	res := run(t, r, "get_group_honor_info", map[string]any{"group_id": 30001, "type": "talkative"})
	if res.Status != "ok" {
		t.Fatalf("get_group_honor_info: %+v", res)
	}
	if deps.gotGroup != 30001 || deps.gotType != "talkative" {
		t.Fatalf("host got group=%d type=%q, want 30001/talkative", deps.gotGroup, deps.gotType)
	}
}

func TestGroupHonorInfoReturnsShape(t *testing.T) {
	talker := model.HonorItem{UserID: 10002, Nickname: "bob", Avatar: "http://a/b.png", Description: "龙王", DayCount: 3}
	deps := &honorDeps{info: model.GroupHonorInfo{
		GroupID:          30001,
		CurrentTalkative: &talker,
		TalkativeList:    []model.HonorItem{talker},
		PerformerList:    []model.HonorItem{{UserID: 10003, Nickname: "alice"}},
	}}
	r := actions.Build(deps)
	res := run(t, r, "get_group_honor_info", map[string]any{"group_id": 30001, "type": "all"})
	if res.Status != "ok" {
		t.Fatalf("get_group_honor_info: %+v", res)
	}
	got, ok := res.Data.(model.GroupHonorInfo)
	if !ok {
		t.Fatalf("data must be model.GroupHonorInfo, got %T", res.Data)
	}
	if got.GroupID != 30001 || got.CurrentTalkative == nil || got.CurrentTalkative.UserID != 10002 {
		t.Fatalf("payload mismatch: %+v", got)
	}
	if len(got.TalkativeList) != 1 || len(got.PerformerList) != 1 {
		t.Fatalf("lists mismatch: %+v", got)
	}
}

func TestGroupHonorInfoUnsupported(t *testing.T) {
	// nil deps carries no groupHonorDeps capability, so the action reports it.
	r := actions.Build(nil)
	res := run(t, r, "get_group_honor_info", map[string]any{"group_id": 30001})
	if res.Retcode != model.RetFailed {
		t.Fatalf("unsupported source must be 100, got %+v", res)
	}
}

func TestGroupHonorInfoHostError(t *testing.T) {
	deps := &honorDeps{err: model.ErrOffline}
	r := actions.Build(deps)
	res := run(t, r, "get_group_honor_info", map[string]any{"group_id": 30001})
	if res.Retcode != model.RetFailed {
		t.Fatalf("host error must be 100, got %+v", res)
	}
}
