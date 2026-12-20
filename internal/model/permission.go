package model

import (
	"context"
	"fmt"
	"strings"
)

// Permission constants shared by config, runtime and protocol adapters.
const (
	DefaultGroupID           = "default"
	DefaultPermissionGroupID = DefaultGroupID

	// Protocol-scoped permission units: MCP and OneBot keep separate group
	// lists and separate built-in default groups.
	GroupProtocolOneBot = "onebot"
	GroupProtocolMCP    = "mcp"
	MCPDefaultGroupID   = "mcp-default"
	MCPDefaultGroupName = "MCP 默认组"


	WindowMinute = "1m"
	WindowHour   = "1h"
	WindowDay    = "1d"

	MinPerMinute = 5
	MaxPerMinute = 60

	DefaultEndpointConcurrency = 2
	MinEndpointConcurrency     = 1
	MaxEndpointConcurrency     = 4

	DefaultInstanceConcurrency = 4
	MinInstanceConcurrency     = 1
	MaxInstanceConcurrency     = 8

	// DefaultConcurrencyWaitMs is how long an over-limit request waits for a
	// slot before the runtime rejects it.
	DefaultConcurrencyWaitMs = 2000

	DefaultRateCount  = 60
	DefaultRateWindow = WindowMinute

	// Permission result codes. OneBot adapters reuse these in failed results.
	RetPermissionDenied   = 1403
	RetRateLimited        = 1429
	RetConcurrencyLimited = 1430
)

// Protocol names stored in Principal.Protocol.
const (
	ProtocolOneBotHTTP = "onebot-http"
	ProtocolOneBotWS   = "onebot-ws"
	ProtocolMCP        = "mcp"
	ProtocolPanel      = "panel"
	ProtocolInternal   = "internal"
)

// Locked local read-only actions stay available regardless of group config.
var lockedActionNames = []string{
	"get_login_info",
	"get_status",
	"get_version_info",
	"can_send_image",
	"can_send_record",
	"bf_list_actions",
	"bf_api_type",
}

var lockedActionSet = func() map[string]bool {
	m := make(map[string]bool, len(lockedActionNames))
	for _, name := range lockedActionNames {
		m[name] = true
	}
	return m
}()

// LockedActions returns a copy of the locked local action names.
func LockedActions() []string {
	out := make([]string, len(lockedActionNames))
	copy(out, lockedActionNames)
	return out
}

// IsLockedAction reports whether name is always allowed and unlimited.
func IsLockedAction(name string) bool { return lockedActionSet[name] }

// LockedAction is an alias kept for callers that use the noun form.
func LockedAction(name string) bool { return IsLockedAction(name) }

// Principal is the authenticated caller identity stamped on the request context.
type Principal struct {
	Protocol          string `json:"protocol,omitempty"`
	InstanceID        string `json:"instanceId,omitempty"`
	EndpointID        string `json:"endpointId,omitempty"`
	PermissionGroupID string `json:"permissionGroupId,omitempty"`
	// Internal marks trusted runtime work; JSON decoding can never set it.
	Internal bool `json:"-"`
}

type principalContextKey struct{}

// WithPrincipal returns a child context carrying p.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, principalContextKey{}, p)
}

// PrincipalFrom extracts the caller identity placed by WithPrincipal.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	if ctx == nil {
		return Principal{}, false
	}
	p, ok := ctx.Value(principalContextKey{}).(Principal)
	return p, ok
}

// EffectiveGroupID resolves an empty binding to the built-in default group.
func (p Principal) EffectiveGroupID() string {
	if strings.TrimSpace(p.PermissionGroupID) == "" {
		return DefaultGroupID
	}
	return p.PermissionGroupID
}

// BucketKey identifies one rate limit bucket for an endpoint and action.
func (p Principal) BucketKey(action string) string {
	endpoint := p.EndpointID
	if endpoint == "" {
		endpoint = p.InstanceID
	}
	return endpoint + "|" + action
}

// PermissionActionInfo is action catalog metadata exposed to adapters and UI.
type PermissionActionInfo struct {
	Name     string `json:"name"`
	Category string `json:"category"`
	Summary  string `json:"summary"`
	Locked   bool   `json:"locked"`
}

// PermissionBindings summarizes which permission groups are bound.
type PermissionBindings struct {
	MCPPermissionGroupID string         `json:"mcpPermissionGroupId"`
	ServerCounts         map[string]int `json:"serverCounts"`
}

// RateLimit is a request count within one supported time window.
type RateLimit struct {
	Count  int    `json:"count"`
	Window string `json:"window"`
}

// RateLimitOverride is an optional endpoint-level replacement for the group
// default limit. Enabled=false means the endpoint is explicitly unlimited.
type RateLimitOverride struct {
	Enabled bool   `json:"enabled"`
	Count   int    `json:"count"`
	Window  string `json:"window"`
}

type rateWindowRange struct {
	min  int
	max  int
	step int
}

var rateWindowRanges = map[string]rateWindowRange{
	WindowMinute: {min: MinPerMinute, max: MaxPerMinute, step: 1},
	WindowHour:   {min: MinPerMinute * 60, max: MaxPerMinute * 60, step: 60},
	WindowDay:    {min: MinPerMinute * 60 * 24, max: MaxPerMinute * 60 * 24, step: 1440},
}

// RateLimitBounds returns the accepted count range and slider step for a window.
func RateLimitBounds(window string) (min, max, step int, ok bool) {
	r, ok := rateWindowRanges[window]
	if !ok {
		return 0, 0, 0, false
	}
	return r.min, r.max, r.step, true
}

// WindowSeconds converts a supported window to seconds, or zero if invalid.
func (r RateLimit) WindowSeconds() int {
	switch r.Window {
	case WindowMinute:
		return 60
	case WindowHour:
		return 3600
	case WindowDay:
		return 86400
	default:
		return 0
	}
}

// IsZero reports whether the limit carries neither count nor window.
func (r RateLimit) IsZero() bool { return r.Count == 0 && r.Window == "" }

// Validate rejects unsupported windows and out-of-range counts.
func (r RateLimit) Validate() error {
	rng, ok := rateWindowRanges[r.Window]
	if !ok {
		return fmt.Errorf("permission: rate window %q must be one of %s, %s, %s", r.Window, WindowMinute, WindowHour, WindowDay)
	}
	if r.Count < rng.min || r.Count > rng.max {
		return fmt.Errorf("permission: rate limit %d/%s out of range [%d,%d]", r.Count, r.Window, rng.min, rng.max)
	}
	return nil
}

// Normalize fills an empty limit with the built-in default.
func (r RateLimit) Normalize() RateLimit {
	if r.IsZero() {
		return RateLimit{Count: DefaultRateCount, Window: DefaultRateWindow}
	}
	return r
}

// RateLimit returns the plain limit carried by the override.
func (o RateLimitOverride) RateLimit() RateLimit {
	return RateLimit{Count: o.Count, Window: o.Window}
}

// Effective resolves the override; enabled=false means unlimited.
func (o RateLimitOverride) Effective() (RateLimit, bool) {
	if !o.Enabled {
		return RateLimit{}, false
	}
	return o.RateLimit(), true
}

// Validate checks enabled overrides and any non-empty disabled payload.
func (o RateLimitOverride) Validate() error {
	if o.Count < 0 {
		return fmt.Errorf("permission: rate limit count must not be negative")
	}
	if o.Enabled || o.Count != 0 || o.Window != "" {
		if err := o.RateLimit().Validate(); err != nil {
			return err
		}
	}
	return nil
}

// ConcurrencyLimit caps in-flight requests; Enabled=false means unlimited.
type ConcurrencyLimit struct {
	Enabled bool `json:"enabled"`
	Max     int  `json:"max"`
}

func (c ConcurrencyLimit) validateRange(min, max int, scope string) error {
	if c.Max < 0 {
		return fmt.Errorf("permission: %s concurrency max must not be negative", scope)
	}
	if c.Enabled && (c.Max < min || c.Max > max) {
		return fmt.Errorf("permission: %s concurrency max %d out of range [%d,%d]", scope, c.Max, min, max)
	}
	if !c.Enabled && c.Max > max {
		return fmt.Errorf("permission: %s concurrency max %d out of range [%d,%d]", scope, c.Max, min, max)
	}
	return nil
}

// ValidateEndpoint checks the 1-4 range for one server or MCP endpoint.
func (c ConcurrencyLimit) ValidateEndpoint() error {
	return c.validateRange(MinEndpointConcurrency, MaxEndpointConcurrency, "endpoint")
}

// ValidateInstance checks the 1-8 range for a QQ instance total.
func (c ConcurrencyLimit) ValidateInstance() error {
	return c.validateRange(MinInstanceConcurrency, MaxInstanceConcurrency, "instance")
}

// Unlimited reports whether the cap is disabled.
func (c ConcurrencyLimit) Unlimited() bool { return !c.Enabled }

// ActionPermission is one group's policy for one action.
type ActionPermission struct {
	Enabled      bool      `json:"enabled"`
	InheritLimit bool      `json:"inheritLimit"`
	LimitEnabled bool      `json:"limitEnabled"`
	Limit        RateLimit `json:"limit"`
}

// EffectiveLimit resolves the rate limit precedence:
// action limit disabled means unlimited; else custom limit; else endpoint
// override; else group default when enabled.
func (a ActionPermission) EffectiveLimit(groupLimitEnabled bool, groupLimit RateLimit, override *RateLimitOverride) (RateLimit, bool) {
	if !a.LimitEnabled {
		return RateLimit{}, false
	}
	if !a.InheritLimit {
		return a.Limit, true
	}
	if override != nil {
		return override.Effective()
	}
	if !groupLimitEnabled {
		return RateLimit{}, false
	}
	return groupLimit, true
}

// Validate checks the action's stored custom limit shape.
func (a ActionPermission) Validate() error {
	if a.Limit.Count < 0 {
		return fmt.Errorf("permission: rate limit count must not be negative")
	}
	if !a.Limit.IsZero() {
		if err := a.Limit.Validate(); err != nil {
			return err
		}
	}
	if a.LimitEnabled && !a.InheritLimit && a.Limit.Count == 0 {
		return fmt.Errorf("permission: custom rate limit is required when inheritLimit is false")
	}
	return nil
}

// PermissionGroup is a reusable bundle of action switches and limits.
type PermissionGroup struct {
	ID          string `json:"id"`
	Protocol    string `json:"protocol,omitempty"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Builtin             bool                        `json:"builtin"`
	Deletable           bool                        `json:"deletable"`
	Actions             map[string]ActionPermission `json:"actions"`
	DefaultLimitEnabled bool                        `json:"defaultLimitEnabled"`
	DefaultLimit        RateLimit                   `json:"defaultLimit"`
	DefaultConcurrency  ConcurrencyLimit            `json:"defaultConcurrency"`
}

// Action returns the stored policy for one action.
func (g PermissionGroup) Action(name string) (ActionPermission, bool) {
	ap, ok := g.Actions[name]
	return ap, ok
}

// ActionEnabled reports whether the action is allowed; locked actions always are.
func (g PermissionGroup) ActionEnabled(name string) bool {
	if IsLockedAction(name) {
		return true
	}
	ap, ok := g.Actions[name]
	return ok && ap.Enabled
}

// EffectiveLimit resolves one action's limit including an endpoint override.
// A disabled action exposes no limit: it is denied before limits apply, so
// returning one would invite enforcing a limit on an already rejected call.
func (g PermissionGroup) EffectiveLimit(name string, override *RateLimitOverride) (RateLimit, bool) {
	if IsLockedAction(name) {
		return RateLimit{}, false
	}
	ap, ok := g.Actions[name]
	if !ok || !ap.Enabled {
		return RateLimit{}, false
	}
	return ap.EffectiveLimit(g.DefaultLimitEnabled, g.DefaultLimit, override)
}

// EffectiveConcurrency resolves the endpoint cap override or group default.
func (g PermissionGroup) EffectiveConcurrency(override *ConcurrencyLimit) ConcurrencyLimit {
	if override != nil {
		return *override
	}
	return g.DefaultConcurrency
}

// Normalize applies safe defaults and re-enforces locked action invariants.
func (g *PermissionGroup) Normalize() {
	if g == nil {
		return
	}
	if g.Protocol == "" {
		if g.ID == MCPDefaultGroupID {
			g.Protocol = GroupProtocolMCP
		} else {
			g.Protocol = GroupProtocolOneBot
		}
	}
	if g.ID == DefaultGroupID || g.ID == MCPDefaultGroupID {
		g.Builtin = true
		g.Deletable = false
		// Repair a placeholder name written by an older build.
		if strings.TrimSpace(g.Name) == "" || g.Name == "???" {
			if g.ID == MCPDefaultGroupID {
				g.Name = MCPDefaultGroupName
			} else {
				g.Name = DefaultGroupName
			}
		}
	}
	if g.Actions == nil {
		g.Actions = map[string]ActionPermission{}
	}
	for _, name := range lockedActionNames {
		ap, ok := g.Actions[name]
		if !ok {
			continue
		}
		ap.Enabled = true
		ap.InheritLimit = false
		ap.LimitEnabled = false
		g.Actions[name] = ap
	}
	if g.DefaultLimit.IsZero() {
		g.DefaultLimit = RateLimit{Count: DefaultRateCount, Window: DefaultRateWindow}
	}
	if g.DefaultConcurrency.Max == 0 && !g.DefaultConcurrency.Enabled {
		g.DefaultConcurrency = ConcurrencyLimit{Enabled: true, Max: DefaultEndpointConcurrency}
	}
}

// NewDefaultPermissionGroup builds the built-in group with every selectable
// action enabled and locked actions fixed unlimited.
func NewDefaultPermissionGroup(actionNames []string) PermissionGroup {
	return NewDefaultPermissionGroupFor(GroupProtocolOneBot, actionNames)
}

// NewDefaultPermissionGroupFor builds the built-in group of one protocol.
func NewDefaultPermissionGroupFor(protocol string, actionNames []string) PermissionGroup {
	groupID := DefaultGroupID
	groupName := DefaultGroupName
	if protocol == GroupProtocolMCP {
		groupID = MCPDefaultGroupID
		groupName = MCPDefaultGroupName
	} else {
		protocol = GroupProtocolOneBot
	}
	g := PermissionGroup{
		ID:                  groupID,
		Protocol:            protocol,
		Name:                groupName,
		Builtin:             true,
		Deletable:           false,
		Actions:             make(map[string]ActionPermission, len(actionNames)),
		DefaultLimitEnabled: true,
		DefaultLimit:        RateLimit{Count: DefaultRateCount, Window: DefaultRateWindow},
		DefaultConcurrency:  ConcurrencyLimit{Enabled: true, Max: DefaultEndpointConcurrency},
	}
	seen := make(map[string]bool, len(actionNames))
	for _, name := range actionNames {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		if IsLockedAction(name) {
			g.Actions[name] = ActionPermission{Enabled: true, InheritLimit: false, LimitEnabled: false, Limit: g.DefaultLimit}
			continue
		}
		g.Actions[name] = ActionPermission{Enabled: true, InheritLimit: true, LimitEnabled: true, Limit: g.DefaultLimit}
	}
	return g
}

// DefaultGroupName is the display name of the generated default group.
const DefaultGroupName = "默认组"

// Validate checks limits, concurrency and locked action invariants.
func (g PermissionGroup) Validate() error {
	if strings.TrimSpace(g.ID) == "" {
		return fmt.Errorf("permission: group id is required")
	}
	if g.ID != strings.TrimSpace(g.ID) {
		return fmt.Errorf("permission: group id %q must not contain surrounding spaces", g.ID)
	}
	if g.Protocol != GroupProtocolOneBot && g.Protocol != GroupProtocolMCP {
		return fmt.Errorf("permission: group %q has invalid protocol %q", g.ID, g.Protocol)
	}
	if g.ID == MCPDefaultGroupID && g.Protocol != GroupProtocolMCP {
		return fmt.Errorf("permission: group %q must use protocol %q", g.ID, GroupProtocolMCP)
	}
	if g.ID == DefaultGroupID && g.Protocol != GroupProtocolOneBot {
		return fmt.Errorf("permission: group %q must use protocol %q", g.ID, GroupProtocolOneBot)
	}
	if g.ID == DefaultGroupID || g.ID == MCPDefaultGroupID {
		if !g.Builtin {
			return fmt.Errorf("permission: default group must be builtin")
		}
		if g.Deletable {
			return fmt.Errorf("permission: default group must not be deletable")
		}
	}
	if g.DefaultLimitEnabled || !g.DefaultLimit.IsZero() {
		if err := g.DefaultLimit.Validate(); err != nil {
			return fmt.Errorf("permission: group %q defaultLimit: %w", g.ID, err)
		}
	}
	if err := g.DefaultConcurrency.ValidateEndpoint(); err != nil {
		return fmt.Errorf("permission: group %q defaultConcurrency: %w", g.ID, err)
	}
	for name, ap := range g.Actions {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("permission: group %q has an empty action name", g.ID)
		}
		if IsLockedAction(name) {
			if !ap.Enabled || ap.LimitEnabled {
				return fmt.Errorf("permission: locked action %q must stay enabled and unlimited", name)
			}
			continue
		}
		if err := ap.Validate(); err != nil {
			return fmt.Errorf("permission: group %q action %q: %w", g.ID, name, err)
		}
	}
	return nil
}

// PermissionOutcome classifies a pure policy evaluation result.
type PermissionOutcome string

const (
	PermissionAllowed         PermissionOutcome = "allowed"
	PermissionLocked          PermissionOutcome = "locked"
	PermissionInternal        PermissionOutcome = "internal"
	PermissionDenied          PermissionOutcome = "denied"
	PermissionNotConfigured   PermissionOutcome = "not_configured"
	PermissionGroupNotFound   PermissionOutcome = "group_not_found"
)

// PermissionDecision is the pure policy result before concurrency and buckets.
type PermissionDecision struct {
	Allowed      bool              `json:"allowed"`
	Outcome      PermissionOutcome `json:"outcome"`
	Locked       bool              `json:"locked,omitempty"`
	LimitEnabled bool              `json:"limitEnabled"`
	Limit        RateLimit         `json:"limit"`
}

// EvaluatePermission applies group policy for one action. Locked actions and
// internal/panel callers bypass group switches and limits.
func EvaluatePermission(p Principal, group *PermissionGroup, action string) PermissionDecision {
	if IsLockedAction(action) {
		return PermissionDecision{Allowed: true, Outcome: PermissionLocked, Locked: true}
	}
	if p.Internal || p.Protocol == ProtocolPanel {
		return PermissionDecision{Allowed: true, Outcome: PermissionInternal}
	}
	if group == nil {
		return PermissionDecision{Outcome: PermissionGroupNotFound}
	}
	ap, ok := group.Actions[action]
	if !ok {
		return PermissionDecision{Outcome: PermissionNotConfigured}
	}
	if !ap.Enabled {
		return PermissionDecision{Outcome: PermissionDenied}
	}
	limit, enabled := group.EffectiveLimit(action, nil)
	return PermissionDecision{Allowed: true, Outcome: PermissionAllowed, LimitEnabled: enabled, Limit: limit}
}
