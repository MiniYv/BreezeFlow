package qq

// groupinfo.go — group profile and @all budget queries.

import (
	"context"
	"fmt"
	"strconv"
	"sync"
)

// groupDetailCache remembers the last native detail per group so group_list
// can expose detail-only fields without a per-group fetch on every call.
var groupDetailCache sync.Map

// GroupDetail returns one group's raw detail record. The bridge collects it
// from a listener because getGroupDetailInfo only answers with a result code.
func (s *Service) GroupDetail(ctx context.Context, groupCode int64) (map[string]any, error) {
	var reply struct {
		Detail map[string]any `json:"detail"`
		Err    string         `json:"err"`
	}
	// Ask for a fresh detail so a rename is visible to the next query.
	if err := s.Call("groupDetailInfo", strconv.FormatInt(groupCode, 10), true).Do(ctx, &reply); err != nil {
		return nil, err
	}
	if reply.Detail == nil {
		if reply.Err != "" {
			return nil, fmt.Errorf("group detail: %s", reply.Err)
		}
		return nil, fmt.Errorf("group detail: empty")
	}
	groupDetailCache.Store(groupCode, reply.Detail)
	return reply.Detail, nil
}

// AtAllRemain is one group's @all budget.
type AtAllRemain struct {
	CanAtAll    bool
	RemainGroup int64
	RemainUin   int64
}

// GroupAtAllRemain returns the @all budget the group service reports.
func (s *Service) GroupAtAllRemain(ctx context.Context, groupCode int64) (AtAllRemain, error) {
	var reply struct {
		ErrCode        int   `json:"errCode"`
		CanAtAll       bool  `json:"canAtAll"`
		RemainForUin   int64 `json:"remainForUin"`
		RemainForGroup int64 `json:"remainForGroup"`
	}
	if err := s.Call("groupRemainAtTimes", strconv.FormatInt(groupCode, 10)).Do(ctx, &reply); err != nil {
		return AtAllRemain{}, err
	}
	if reply.ErrCode != 0 {
		return AtAllRemain{}, fmt.Errorf("QQ rejected @all query: code=%d", reply.ErrCode)
	}
	return AtAllRemain{
		CanAtAll:    reply.CanAtAll,
		RemainGroup: reply.RemainForGroup,
		RemainUin:   reply.RemainForUin,
	}, nil
}
