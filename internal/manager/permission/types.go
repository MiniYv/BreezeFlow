package permission

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"obrt/internal/model"
	"obrt/internal/obs"
)

// Locked local actions are always allowed, unlimited and cannot be disabled.
// model.LockedActions is the single source of truth for the list.

const (
	DefaultGroupID   = "default"
	DefaultGroupName = "默认组"

	WindowMinute = "1m"
	WindowHour   = "1h"
	WindowDay    = "1d"

	MinPerMinute = 5
	MaxPerMinute = 60
	MinPerHour   = 300
	MaxPerHour   = 3600
	MinPerDay    = 7200
	MaxPerDay    = 86400

	DefaultEndpointConcurrency = 2
	MinEndpointConcurrency     = 1
	MaxEndpointConcurrency     = 4
	DefaultInstanceConcurrency = 4
	MinInstanceConcurrency     = 1
	MaxInstanceConcurrency     = 8

	// Retcodes shared by every external protocol adapter.
	RetPermissionDenied   = 1403
	RetRateLimited        = 1429
	RetConcurrencyLimited = 1430

	OutcomeAllowed            = "allowed"
	OutcomeDenied             = "denied"
	OutcomeRateLimited        = "rate_limited"
	OutcomeConcurrencyLimited = "concurrency_limited"

	// MCPEndpointID is the endpoint id of the single MCP service. It is a
	// shared endpoint: registered once, served for whichever instance is live.
	MCPEndpointID = "mcp"

	WordingPermissionDenied       = "permission denied: action is not enabled for this endpoint"
	WordingGroupNotFound          = "permission denied: permission group not found"
	WordingRateLimited            = "rate limited: action exceeded its rate limit"
	WordingConcurrencyLimited     = "concurrency limited: too many concurrent actions"
	WordingLockedActionImmutable  = "locked action cannot be disabled or limited"
	WordingGroupNameRequired      = "permission group name is required"
	WordingDefaultGroupProtected  = "default permission group cannot be deleted"
	WordingGroupNotFoundForDelete = "permission group not found"
)

var (
	ErrGroupNotFound = errors.New("permission group not found")
	ErrDefaultGroup  = errors.New("default permission group cannot be deleted")
	ErrGroupInUse    = errors.New("permission group is bound to an endpoint")
	ErrInvalidGroup  = errors.New("invalid permission group")
	ErrLockedAction  = errors.New("locked action is immutable")
	ErrWrongProtocol = errors.New("permission group belongs to another unit")
)

var (
	DefaultEndpointRate = model.RateLimit{Count: 60, Window: WindowMinute}
	DefaultWait         = 2 * time.Second
)

const permissionsFileVersion = 1

// Binding identifies one endpoint bound to a permission group.
type Binding struct {
	Kind       string `json:"kind"`
	InstanceID string `json:"instanceId,omitempty"`
	ServerID   string `json:"serverId,omitempty"`
	EndpointID string `json:"endpointId,omitempty"`
}

// EndpointPolicy carries per-endpoint overrides registered by the manager.
type EndpointPolicy struct {
	GroupID     string
	RateLimit   *model.RateLimitOverride
	Concurrency *model.ConcurrencyLimit
}

// Options configures a permission Service.
type Options struct {
	Path    string
	Log     *obs.Logger
	Actions func() []model.PermissionActionInfo
	Now     func() time.Time
	Wait    time.Duration
	// AuditLog, when set, is a logger whose file sink is the dedicated audit
	// file. It shares the ring/console with Log but writes its own daily file,
	// so the panel can show audits separately and failures land in audit.log.
	AuditLog *obs.Logger
}

// Request is one action authorization request handed to the guard.
type Request struct {
	Principal    model.Principal
	HasPrincipal bool
	InstanceID   string
	Action       string
	Params       map[string]json.RawMessage
}

// Decision describes the outcome of a permission check.
type Decision struct {
	Allowed bool
	Outcome string
	Retcode int
	Wording string
	GroupID string
}

// CanonicalWindow maps a configured window spelling onto 1m, 1h or 1d.
func CanonicalWindow(window string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(window)) {
	case "1m", "m", "min", "minute", "minutes":
		return WindowMinute, true
	case "1h", "h", "hour", "hours":
		return WindowHour, true
	case "1d", "d", "day", "days":
		return WindowDay, true
	}
	return "", false
}

// WindowDuration returns the duration of a supported window.
func WindowDuration(window string) (time.Duration, bool) {
	switch window {
	case WindowMinute:
		return time.Minute, true
	case WindowHour:
		return time.Hour, true
	case WindowDay:
		return 24 * time.Hour, true
	}
	return 0, false
}

// NormalizeLimit canonicalizes the window and leaves invalid counts untouched.
func NormalizeLimit(limit model.RateLimit) model.RateLimit {
	if w, ok := CanonicalWindow(limit.Window); ok {
		limit.Window = w
	}
	return limit
}

// ValidateLimit checks one rate limit against the supported windows and slider
// bounds (5..60 per minute, 300..3600 per hour, 7200..86400 per day).
func ValidateLimit(limit model.RateLimit) error {
	window, ok := CanonicalWindow(limit.Window)
	if !ok {
		return fmt.Errorf("%w: unsupported rate limit window %q", ErrInvalidGroup, limit.Window)
	}
	low, high := boundsForWindow(window)
	if limit.Count < low || limit.Count > high {
		return fmt.Errorf("%w: count %d out of range %d..%d for %s", ErrInvalidGroup, limit.Count, low, high, window)
	}
	return nil
}

func boundsForWindow(window string) (int, int) {
	switch window {
	case WindowHour:
		return MinPerHour, MaxPerHour
	case WindowDay:
		return MinPerDay, MaxPerDay
	default:
		return MinPerMinute, MaxPerMinute
	}
}

// ValidateRateLimitOverride checks a server level rate override. A nil override
// inherits the group default; a non-nil disabled override means unlimited.
func ValidateRateLimitOverride(override *model.RateLimitOverride) error {
	if override == nil {
		return nil
	}
	if err := override.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidGroup, err)
	}
	return nil
}

// ValidateConcurrency checks an endpoint concurrency setting (range 1..4).
func ValidateConcurrency(c model.ConcurrencyLimit) error {
	if err := c.ValidateEndpoint(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidGroup, err)
	}
	return nil
}

// ValidateInstanceConcurrency checks the per-QQ-instance total concurrency.
func ValidateInstanceConcurrency(c model.ConcurrencyLimit) error {
	if err := c.ValidateInstance(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidGroup, err)
	}
	return nil
}

func sanitizeEndpointConcurrency(c model.ConcurrencyLimit) model.ConcurrencyLimit {
	if !c.Enabled || c.Max <= 0 {
		return model.ConcurrencyLimit{Enabled: false}
	}
	if c.Max < MinEndpointConcurrency {
		return model.ConcurrencyLimit{Enabled: true, Max: MinEndpointConcurrency}
	}
	if c.Max > MaxEndpointConcurrency {
		return model.ConcurrencyLimit{Enabled: true, Max: MaxEndpointConcurrency}
	}
	return model.ConcurrencyLimit{Enabled: true, Max: c.Max}
}

func sanitizeInstanceConcurrency(c model.ConcurrencyLimit) model.ConcurrencyLimit {
	if !c.Enabled || c.Max <= 0 {
		return model.ConcurrencyLimit{Enabled: false}
	}
	if c.Max < MinInstanceConcurrency {
		return model.ConcurrencyLimit{Enabled: true, Max: MinInstanceConcurrency}
	}
	if c.Max > MaxInstanceConcurrency {
		return model.ConcurrencyLimit{Enabled: true, Max: MaxInstanceConcurrency}
	}
	return model.ConcurrencyLimit{Enabled: true, Max: c.Max}
}

func sanitizeLimit(limit model.RateLimit) model.RateLimit {
	normalized := NormalizeLimit(limit)
	if ValidateLimit(normalized) != nil {
		return DefaultEndpointRate
	}
	return normalized
}

// DefaultActionPermission is the policy used for actions absent from a group.
func DefaultActionPermission() model.ActionPermission {
	return model.ActionPermission{
		Enabled: true, InheritLimit: true, LimitEnabled: true,
		Limit: DefaultEndpointRate,
	}
}

// LockedActionPermission is the fixed policy of locked local actions.
func LockedActionPermission() model.ActionPermission {
	return model.ActionPermission{Enabled: true, InheritLimit: false, LimitEnabled: false}
}

// DefaultGroup builds the built-in group with every catalog action enabled.
// NewDefaultGroup builds the built-in group of one protocol unit.
func NewDefaultGroup(protocol string, actions []model.PermissionActionInfo) model.PermissionGroup {
	g := DefaultGroup(actions)
	if protocol == model.GroupProtocolMCP {
		g.ID = model.MCPDefaultGroupID
		g.Name = model.MCPDefaultGroupName
	}
	g.Protocol = protocol
	return g
}

// defaultGroups returns one built-in group per protocol unit.
func defaultGroups(actions []model.PermissionActionInfo) []model.PermissionGroup {
	return []model.PermissionGroup{
		NewDefaultGroup(model.GroupProtocolOneBot, actions),
		NewDefaultGroup(model.GroupProtocolMCP, actions),
	}
}

// groupHasProtocol reports whether groups contains id with the given protocol.
func groupHasProtocol(groups []model.PermissionGroup, id, protocol string) bool {
	if strings.TrimSpace(id) == "" {
		return false
	}
	for _, g := range groups {
		if g.ID == id {
			return g.Protocol == protocol
		}
	}
	return false
}

func DefaultGroup(actions []model.PermissionActionInfo) model.PermissionGroup {
	g := model.PermissionGroup{
		ID: DefaultGroupID, Protocol: model.GroupProtocolOneBot, Name: DefaultGroupName,
		Builtin: true, Deletable: false,
		Actions:             map[string]model.ActionPermission{},
		DefaultLimitEnabled: true,
		DefaultLimit:        DefaultEndpointRate,
		DefaultConcurrency:  model.ConcurrencyLimit{Enabled: true, Max: DefaultEndpointConcurrency},
	}
	for _, a := range actions {
		if a.Name == "" {
			continue
		}
		g.Actions[a.Name] = defaultPermissionFor(a.Name)
	}
	for _, locked := range model.LockedActions() {
		g.Actions[locked] = LockedActionPermission()
	}
	return g
}

func defaultPermissionFor(action string) model.ActionPermission {
	if model.IsLockedAction(action) {
		return LockedActionPermission()
	}
	return DefaultActionPermission()
}

func cloneGroup(g model.PermissionGroup) model.PermissionGroup {
	out := g
	out.Actions = make(map[string]model.ActionPermission, len(g.Actions))
	for k, v := range g.Actions {
		out.Actions[k] = v
	}
	return out
}

func cloneActions(in map[string]model.ActionPermission) map[string]model.ActionPermission {
	out := make(map[string]model.ActionPermission, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func normalizeGroup(g model.PermissionGroup, isDefault bool, strict bool) (model.PermissionGroup, error) {
	out := cloneGroup(g)
	out.ID = strings.TrimSpace(out.ID)
	if out.ID == "" || len(out.ID) > 64 || strings.ContainsAny(out.ID, "/\\") {
		return out, fmt.Errorf("%w: invalid group id %q", ErrInvalidGroup, g.ID)
	}
	if strings.TrimSpace(out.Name) == "" {
		if strict {
			return out, fmt.Errorf("%w: %s", ErrInvalidGroup, WordingGroupNameRequired)
		}
		if isDefault {
			out.Name = DefaultGroupName
		} else {
			out.Name = out.ID
		}
	}
	if out.Protocol == "" {
		if out.ID == model.MCPDefaultGroupID {
			out.Protocol = model.GroupProtocolMCP
		} else {
			out.Protocol = model.GroupProtocolOneBot
		}
	}
	out.Builtin = isDefault
	out.Deletable = !isDefault

	if strings.TrimSpace(out.DefaultLimit.Window) == "" && out.DefaultLimit.Count == 0 {
		out.DefaultLimit = DefaultEndpointRate
		out.DefaultLimitEnabled = true
	} else {
		out.DefaultLimit = NormalizeLimit(out.DefaultLimit)
	}
	if out.DefaultLimitEnabled {
		if err := ValidateLimit(out.DefaultLimit); err != nil {
			return out, err
		}
	}

	if !out.DefaultConcurrency.Enabled && out.DefaultConcurrency.Max == 0 {
		if strict {
			out.DefaultConcurrency = model.ConcurrencyLimit{Enabled: false}
		} else {
			out.DefaultConcurrency = model.ConcurrencyLimit{Enabled: true, Max: DefaultEndpointConcurrency}
		}
	} else if err := ValidateConcurrency(out.DefaultConcurrency); err != nil {
		return out, err
	}
	if out.DefaultConcurrency.Enabled {
		out.DefaultConcurrency = sanitizeEndpointConcurrency(out.DefaultConcurrency)
	} else {
		out.DefaultConcurrency = model.ConcurrencyLimit{Enabled: false}
	}

	if out.Actions == nil {
		out.Actions = map[string]model.ActionPermission{}
	}
	for _, locked := range model.LockedActions() {
		cur, present := out.Actions[locked]
		if strict && present && (!cur.Enabled || cur.LimitEnabled) {
			return out, fmt.Errorf("%w: %s", ErrLockedAction, locked)
		}
		out.Actions[locked] = LockedActionPermission()
	}
	for name, ap := range out.Actions {
		if model.IsLockedAction(name) {
			out.Actions[name] = LockedActionPermission()
			continue
		}
		ap.Limit = NormalizeLimit(ap.Limit)
		if ap.LimitEnabled && !ap.InheritLimit {
			if err := ValidateLimit(ap.Limit); err != nil {
				return out, fmt.Errorf("%w: action %s: %v", ErrInvalidGroup, name, err)
			}
		}
		out.Actions[name] = ap
	}
	return out, nil
}

// sortInfos orders action metadata by name.
func sortInfos(infos []model.PermissionActionInfo) []model.PermissionActionInfo {
	out := append([]model.PermissionActionInfo(nil), infos...)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
