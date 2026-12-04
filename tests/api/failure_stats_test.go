package api

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"obrt/internal/model"
	"obrt/internal/onebot"
)

// countingHost fails every send so the engine records a failure breakdown.
type countingHost struct{}

func (countingHost) Send(context.Context, model.SendRequest) (model.SendResult, error) {
	return model.SendResult{}, assert.AnError
}
func (countingHost) Delete(context.Context, model.DeleteRequest) error { return nil }
func (countingHost) Poke(context.Context, model.PokeRequest) error     { return nil }
func (countingHost) Like(context.Context, model.LikeRequest) (model.LikeResult, error) {
	return model.LikeResult{}, nil
}
func (countingHost) Healthy() bool                                       { return true }
func (countingHost) Describe() string                                    { return "test" }
func (countingHost) ReplyTarget(int32) (int64, bool)                     { return 0, false }
func (countingHost) UserNick(context.Context, int64) (string, error)     { return "", nil }
func (countingHost) Friends(context.Context) ([]model.Friend, error)     { return nil, nil }
func (countingHost) Groups(context.Context, bool) ([]model.Group, error) { return nil, nil }
func (countingHost) GroupMembers(context.Context, int64, bool) ([]model.GroupMember, error) {
	return nil, nil
}
func (countingHost) GroupMember(context.Context, int64, int64, bool) (model.GroupMember, error) {
	return model.GroupMember{}, nil
}
func (countingHost) KickMember(context.Context, int64, int64, bool) error      { return nil }
func (countingHost) BanMember(context.Context, int64, int64, int32) error      { return nil }
func (countingHost) WholeBan(context.Context, int64, bool) error               { return nil }
func (countingHost) RenameGroup(context.Context, int64, string) error          { return nil }
func (countingHost) SetMemberCard(context.Context, int64, int64, string) error { return nil }
func (countingHost) SetGroupAdmin(context.Context, int64, int64, bool) error   { return nil }
func (countingHost) LeaveGroup(context.Context, int64, bool) error             { return nil }
func (countingHost) HandleGroupRequest(context.Context, string, bool, string) error {
	return nil
}
func (countingHost) History(context.Context, int64, int) ([]model.Event, error) { return nil, nil }
func (countingHost) HistoryPrivate(context.Context, int64, int) ([]model.Event, error) {
	return nil, nil
}

func TestFailureBreakdownExplainsCounter(t *testing.T) {
	t.Parallel()
	e := onebot.New(onebot.Config{MessageFormat: "array"}, countingHost{}, nil, nil)

	run := func(action string) {
		raw, err := json.Marshal(map[string]any{
			"action": action,
			"params": map[string]any{"user_id": 10001, "message": "hi"},
		})
		require.NoError(t, err)
		_ = e.ExecuteJSON(context.Background(), raw)
	}
	run("send_private_msg")
	run("send_private_msg")
	run("bogus_action_xyz")

	stats := e.Stats()
	require.NotZero(t, stats.ActionFailed, "failures must be counted")
	require.NotEmpty(t, stats.FailedBy, "the counter must carry a per-action breakdown")

	total := int64(0)
	for _, row := range stats.FailedBy {
		total += row.Count
		assert.NotEmpty(t, row.Action, "each row names the action")
		assert.NotEmpty(t, row.Wording, "each row keeps the last wording")
	}
	assert.Equal(t, stats.ActionFailed, total,
		"the breakdown must add up to the counter it explains")
}

func TestFailureBreakdownEmptyWhenHealthy(t *testing.T) {
	t.Parallel()
	e := onebot.New(onebot.Config{MessageFormat: "array"}, nil, nil, nil)
	stats := e.Stats()
	assert.Zero(t, stats.ActionFailed)
	assert.Empty(t, stats.FailedBy, "a healthy runtime has nothing to explain")
}
