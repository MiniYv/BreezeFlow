package tests

import (
	"context"
	"encoding/json"
	"testing"

	"obrt/internal/model"
	"obrt/internal/onebot/actions"
)

// profileStatusDeps satisfies actions.Deps through an embedded nil interface and
// overrides only the five profile/status capabilities. Every resolved argument
// is recorded so a test can assert the action converted its params correctly.
type profileStatusDeps struct {
	actions.Deps

	clients    []map[string]any
	clientsErr error

	onlineStatus       [3]int
	onlineStatusCalled bool

	inputChatType, inputPeer, inputEventType int64

	longnick string

	nickname, note, birthday string
	sex                      int
	profileCalled            bool
}

func (s *profileStatusDeps) OnlineClients(context.Context) ([]map[string]any, error) {
	return s.clients, s.clientsErr
}

func (s *profileStatusDeps) SetOnlineStatus(_ context.Context, status, ext, battery int) error {
	s.onlineStatus = [3]int{status, ext, battery}
	s.onlineStatusCalled = true
	return nil
}

func (s *profileStatusDeps) SetInputStatus(_ context.Context, chatType int, peer int64, eventType int) error {
	s.inputChatType, s.inputPeer, s.inputEventType = int64(chatType), peer, int64(eventType)
	return nil
}

func (s *profileStatusDeps) SetSelfLongNick(_ context.Context, longnick string) error {
	s.longnick = longnick
	return nil
}

func (s *profileStatusDeps) SetQQProfile(_ context.Context, nickname, note string, sex int, birthday string) error {
	s.nickname, s.note, s.sex, s.birthday = nickname, note, sex, birthday
	s.profileCalled = true
	return nil
}

// psRun marshals params, resolves the action and executes it against deps.
func psRun(t *testing.T, deps actions.Deps, action string, params map[string]any) model.ActionResult {
	t.Helper()
	raw := map[string]json.RawMessage{}
	for k, v := range params {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal %s: %v", k, err)
		}
		raw[k] = b
	}
	reg := actions.Build(deps)
	entry, ok := reg.Resolve(action)
	if !ok {
		t.Fatalf("action %s not registered", action)
	}
	return reg.Execute(context.Background(), entry, raw)
}

func TestProfileStatusActionsRegistered(t *testing.T) {
	r := actions.Build(nil)
	for _, name := range []string{
		"get_online_clients", "set_online_status", "set_input_status",
		"set_self_longnick", "set_qq_profile",
	} {
		if _, ok := r.Resolve(name); !ok {
			t.Fatalf("action %s must be registered", name)
		}
	}
}

func TestProfileStatusUnsupportedWithoutCapability(t *testing.T) {
	for _, tc := range []struct {
		action string
		params map[string]any
	}{
		{"get_online_clients", nil},
		{"set_online_status", map[string]any{"status": 10}},
		{"set_input_status", map[string]any{"user_id": 10002}},
		{"set_self_longnick", map[string]any{"longnick": "hello"}},
		{"set_qq_profile", map[string]any{"nickname": "x"}},
	} {
		if res := psRun(t, nil, tc.action, tc.params); res.Retcode != model.RetFailed {
			t.Fatalf("%s without capability: want retcode 100, got %+v", tc.action, res)
		}
	}
}

func TestGetOnlineClients(t *testing.T) {
	deps := &profileStatusDeps{clients: []map[string]any{
		{"app_id": 537391511, "device_name": "PC", "device_kind": "computer"},
	}}
	res := psRun(t, deps, "get_online_clients", nil)
	if res.Status != "ok" {
		t.Fatalf("get_online_clients: %+v", res)
	}
	body := res.Data.(map[string]any)
	if _, ok := body["clients"].([]map[string]any); !ok {
		t.Fatalf("clients field: %+v", body)
	}
}

func TestSetOnlineStatusValidation(t *testing.T) {
	deps := &profileStatusDeps{}
	if res := psRun(t, deps, "set_online_status", nil); res.Retcode != model.RetBadRequest {
		t.Fatalf("missing status must be 1400: %+v", res)
	}
	if res := psRun(t, deps, "set_online_status", map[string]any{"status": 0}); res.Retcode != model.RetBadRequest {
		t.Fatalf("zero status must be 1400: %+v", res)
	}
	if res := psRun(t, deps, "set_online_status", map[string]any{"status": "x"}); res.Retcode != model.RetBadRequest {
		t.Fatalf("non-integer status must be 1400: %+v", res)
	}
	if res := psRun(t, deps, "set_online_status", map[string]any{"status": 10, "battery_status": 120}); res.Retcode != model.RetBadRequest {
		t.Fatalf("battery_status over 100 must be 1400: %+v", res)
	}

	res := psRun(t, deps, "set_online_status", map[string]any{"status": 10})
	if res.Status != "ok" || !deps.onlineStatusCalled {
		t.Fatalf("set_online_status: %+v", res)
	}
	if deps.onlineStatus != [3]int{10, 0, 100} {
		t.Fatalf("resolved args: %+v", deps.onlineStatus)
	}
}

func TestSetInputStatusRouting(t *testing.T) {
	deps := &profileStatusDeps{}
	if res := psRun(t, deps, "set_input_status", nil); res.Retcode != model.RetBadRequest {
		t.Fatalf("missing target must be 1400: %+v", res)
	}
	if res := psRun(t, deps, "set_input_status", map[string]any{"user_id": 1, "group_id": 2}); res.Retcode != model.RetBadRequest {
		t.Fatalf("both targets must be 1400: %+v", res)
	}

	res := psRun(t, deps, "set_input_status", map[string]any{"user_id": 10002})
	if res.Status != "ok" || deps.inputChatType != 1 || deps.inputPeer != 10002 || deps.inputEventType != 1 {
		t.Fatalf("private input status: res=%+v got=%+v", res, deps)
	}

	res = psRun(t, deps, "set_input_status", map[string]any{"group_id": 30001, "event_type": 2})
	if res.Status != "ok" || deps.inputChatType != 2 || deps.inputPeer != 30001 || deps.inputEventType != 2 {
		t.Fatalf("group input status: res=%+v got=%+v", res, deps)
	}
}

func TestSetSelfLongNick(t *testing.T) {
	deps := &profileStatusDeps{}
	if res := psRun(t, deps, "set_self_longnick", nil); res.Retcode != model.RetBadRequest {
		t.Fatalf("missing longnick must be 1400: %+v", res)
	}
	if res := psRun(t, deps, "set_self_longnick", map[string]any{"longnick": "hello"}); res.Status != "ok" || deps.longnick != "hello" {
		t.Fatalf("set_self_longnick: %+v longnick=%q", res, deps.longnick)
	}
	// An empty string clears the signature and is accepted.
	if res := psRun(t, deps, "set_self_longnick", map[string]any{"longnick": ""}); res.Status != "ok" || deps.longnick != "" {
		t.Fatalf("empty longnick: %+v", res)
	}
}

func TestSetQQProfile(t *testing.T) {
	deps := &profileStatusDeps{}
	if res := psRun(t, deps, "set_qq_profile", nil); res.Retcode != model.RetBadRequest {
		t.Fatalf("no fields must be 1400: %+v", res)
	}
	if res := psRun(t, deps, "set_qq_profile", map[string]any{"sex": 3}); res.Retcode != model.RetBadRequest {
		t.Fatalf("sex out of range must be 1400: %+v", res)
	}
	if res := psRun(t, deps, "set_qq_profile", map[string]any{"sex": "male"}); res.Retcode != model.RetBadRequest {
		t.Fatalf("non-integer sex must be 1400: %+v", res)
	}

	res := psRun(t, deps, "set_qq_profile", map[string]any{
		"nickname": "neo", "personal_note": "hi", "sex": 1, "birthday": "2000-01-02",
	})
	if res.Status != "ok" || !deps.profileCalled {
		t.Fatalf("set_qq_profile: %+v", res)
	}
	if deps.nickname != "neo" || deps.note != "hi" || deps.sex != 1 || deps.birthday != "2000-01-02" {
		t.Fatalf("profile args: %+v", deps)
	}
}
