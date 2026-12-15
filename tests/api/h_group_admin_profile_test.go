package api

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"obrt/internal/model"
	"obrt/internal/onebot"
	"obrt/internal/onebot/actions"
)

// hHost records the optional capabilities exercised by agent H's actions.
type hHost struct {
	countingHost

	clientsNoCache []bool
	clientsPlain   int

	typedCalls []hGroupRequestCall

	longNick string
}

type hGroupRequestCall struct {
	flag, reqType, subType, reason string
	approve                        bool
	typed                          bool
}

func (h *hHost) OnlineClients(context.Context) ([]map[string]any, error) {
	h.clientsPlain++
	return []map[string]any{{"app_id": 1, "device_name": "PC", "device_kind": "computer"}}, nil
}

func (h *hHost) OnlineClientsNoCache(_ context.Context, noCache bool) ([]map[string]any, error) {
	h.clientsNoCache = append(h.clientsNoCache, noCache)
	return []map[string]any{{"app_id": 1, "device_name": "PC", "device_kind": "computer"}}, nil
}

func (h *hHost) HandleGroupRequest(_ context.Context, flag string, approve bool, reason string) error {
	h.typedCalls = append(h.typedCalls, hGroupRequestCall{flag: flag, approve: approve, reason: reason})
	return nil
}

func (h *hHost) HandleGroupRequestTyped(_ context.Context, flag, reqType, subType string, approve bool, reason string) error {
	h.typedCalls = append(h.typedCalls, hGroupRequestCall{
		flag: flag, reqType: reqType, subType: subType, approve: approve, reason: reason, typed: true,
	})
	return nil
}

func (h *hHost) SetSelfLongNick(_ context.Context, longNick string) error {
	h.longNick = longNick
	return nil
}

func hRun(t *testing.T, host onebot.Host, action string, params map[string]any) model.ActionResult {
	t.Helper()
	e := newEngine(t, host)
	return hExec(t, e, action, params)
}

func hExec(t *testing.T, e *onebot.Engine, action string, params map[string]any) model.ActionResult {
	t.Helper()
	raw := map[string]any{"action": action, "params": params}
	b, err := json.Marshal(raw)
	require.NoError(t, err)
	return e.ExecuteJSON(context.Background(), b)
}

func hDocParams(t *testing.T, action string) []string {
	t.Helper()
	r := actions.Build(nil)
	entry, ok := r.Resolve(action)
	require.True(t, ok, "action %s must be registered", action)
	out := make([]string, 0, len(entry.Doc.Params))
	for _, p := range entry.Doc.Params {
		out = append(out, p.Name)
	}
	return out
}

func TestHParamCompleteness(t *testing.T) {
	t.Parallel()
	assert.ElementsMatch(t, []string{"flag", "approve", "reason", "type", "sub_type"},
		hDocParams(t, "set_group_add_request"))
	assert.ElementsMatch(t, []string{"no_cache"}, hDocParams(t, "get_online_clients"))
	// The legacy spelling stays readable but must never appear in the docs.
	assert.ElementsMatch(t, []string{"longNick"}, hDocParams(t, "set_self_longnick"))
}

func TestHSetGroupAddRequestForwardsTypeAndSubType(t *testing.T) {
	t.Parallel()
	host := &hHost{}
	res := hRun(t, host, "set_group_add_request", map[string]any{
		"flag": "10003|147|7", "type": "add", "sub_type": "add",
		"approve": true, "reason": "welcome",
	})
	require.Equal(t, "ok", res.Status, res.Wording)
	require.Len(t, host.typedCalls, 1)
	got := host.typedCalls[0]
	assert.True(t, got.typed)
	assert.Equal(t, "10003|147|7", got.flag)
	assert.Equal(t, "add", got.reqType)
	assert.Equal(t, "add", got.subType)
	assert.True(t, got.approve)
	assert.Equal(t, "welcome", got.reason)
}

func TestHSetGroupAddRequestInvite(t *testing.T) {
	t.Parallel()
	host := &hHost{}
	res := hRun(t, host, "set_group_add_request", map[string]any{
		"flag": "10003|147|1", "type": "invite", "sub_type": "invite",
		"approve": true, "reason": "thanks",
	})
	require.Equal(t, "ok", res.Status, res.Wording)
	require.Len(t, host.typedCalls, 1)
	got := host.typedCalls[0]
	assert.True(t, got.typed)
	assert.Equal(t, "10003|147|1", got.flag)
	assert.Equal(t, "invite", got.reqType)
	assert.Equal(t, "invite", got.subType)
	assert.True(t, got.approve)
}

// hFlagOnlyHost knows only the flag-based request method.
type hFlagOnlyHost struct {
	countingHost
	flagCalls []string
}

func (h *hFlagOnlyHost) HandleGroupRequest(_ context.Context, flag string, _ bool, _ string) error {
	h.flagCalls = append(h.flagCalls, flag)
	return nil
}

func TestHSetGroupAddRequestFlagOnlyHostStillWorks(t *testing.T) {
	t.Parallel()
	host := &hFlagOnlyHost{}
	res := hRun(t, host, "set_group_add_request", map[string]any{
		"flag": "10003|147|1", "type": "invite", "sub_type": "invite", "approve": true,
	})
	require.Equal(t, "ok", res.Status, res.Wording)
	assert.Equal(t, []string{"10003|147|1"}, host.flagCalls)
}

// hPlainHost has no device-cache capability at all.
type hPlainHost struct {
	countingHost
	plain int
}

func (h *hPlainHost) OnlineClients(context.Context) ([]map[string]any, error) {
	h.plain++
	return []map[string]any{{"app_id": 1, "device_name": "PC", "device_kind": "computer"}}, nil
}

func TestHGetOnlineClientsNoCacheWorksOnPlainHost(t *testing.T) {
	t.Parallel()
	host := &hPlainHost{}
	res := hRun(t, host, "get_online_clients", map[string]any{"no_cache": true})
	require.Equal(t, "ok", res.Status, res.Wording)
	assert.Equal(t, 1, host.plain)
	body, ok := res.Data.(map[string]any)
	require.True(t, ok)
	assert.Contains(t, body, "clients")
}

func TestHSetGroupAddRequestLegacyWithoutType(t *testing.T) {
	t.Parallel()
	host := &hHost{}
	res := hRun(t, host, "set_group_add_request", map[string]any{
		"flag": "10003|147|7", "approve": false, "reason": "no",
	})
	require.Equal(t, "ok", res.Status, res.Wording)
	require.Len(t, host.typedCalls, 1)
	got := host.typedCalls[0]
	assert.Empty(t, got.reqType)
	assert.Empty(t, got.subType)
	assert.False(t, got.approve)
}

func TestHSetGroupAddRequestMalformedType(t *testing.T) {
	t.Parallel()
	host := &hHost{}
	res := hRun(t, host, "set_group_add_request", map[string]any{
		"flag": "10003|147|7", "type": 7, "approve": true,
	})
	assert.Equal(t, model.RetBadRequest, res.Retcode)
	assert.Empty(t, host.typedCalls, "bad params must not reach the host")
}

func TestHGetOnlineClientsNoCachePassThrough(t *testing.T) {
	t.Parallel()
	host := &hHost{}
	res := hRun(t, host, "get_online_clients", nil)
	require.Equal(t, "ok", res.Status, res.Wording)
	body, ok := res.Data.(map[string]any)
	require.True(t, ok)
	assert.Contains(t, body, "clients", "response shape must stay unchanged")
	assert.Equal(t, 1, host.clientsPlain)
	assert.Empty(t, host.clientsNoCache)

	res = hRun(t, host, "get_online_clients", map[string]any{"no_cache": true})
	require.Equal(t, "ok", res.Status, res.Wording)
	assert.Equal(t, []bool{true}, host.clientsNoCache)
	body, ok = res.Data.(map[string]any)
	require.True(t, ok)
	assert.Contains(t, body, "clients")
}

func TestHGetOnlineClientsBadNoCache(t *testing.T) {
	t.Parallel()
	host := &hHost{}
	res := hRun(t, host, "get_online_clients", map[string]any{"no_cache": "maybe"})
	assert.Equal(t, model.RetBadRequest, res.Retcode)
	assert.Empty(t, host.clientsNoCache)
	assert.Zero(t, host.clientsPlain)
}

func TestHSetSelfLongNickCanonicalAndCompat(t *testing.T) {
	t.Parallel()
	host := &hHost{}
	res := hRun(t, host, "set_self_longnick", map[string]any{"longNick": "canonical"})
	require.Equal(t, "ok", res.Status, res.Wording)
	assert.Equal(t, "canonical", host.longNick)

	// Hidden legacy spelling remains accepted.
	res = hRun(t, host, "set_self_longnick", map[string]any{"longnick": "legacy"})
	require.Equal(t, "ok", res.Status, res.Wording)
	assert.Equal(t, "legacy", host.longNick)

	// Canonical wins when both are sent.
	res = hRun(t, host, "set_self_longnick", map[string]any{"longNick": "new", "longnick": "old"})
	require.Equal(t, "ok", res.Status, res.Wording)
	assert.Equal(t, "new", host.longNick)

	res = hRun(t, host, "set_self_longnick", map[string]any{})
	assert.Equal(t, model.RetBadRequest, res.Retcode)
}
