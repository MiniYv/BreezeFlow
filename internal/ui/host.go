package ui

import "obrt/internal/model"

// ActionParam describes one action parameter for the panel's debugger.
type ActionParam struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Required bool   `json:"required"`
	Desc     string `json:"desc"`
}

// ActionDoc is the panel-facing description of one action. The UI layer owns its
// own shape so it never imports the protocol package.
type ActionDoc struct {
	Name     string        `json:"name"`
	Category string        `json:"category"`
	Summary  string        `json:"summary"`
	Aliases  []string      `json:"aliases,omitempty"`
	Type     string        `json:"type"`
	Params   []ActionParam `json:"params,omitempty"`
}

type AdapterView struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

type InstanceView struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
	// AutoInject mirrors the persisted auto-injection flag; the panel uses it
	// to tell a disabled account from a running but dormant one.
	AutoInject bool   `json:"autoInject"`
	AutoLogin  bool   `json:"autoLogin"`
	UIN        int64  `json:"uin"`
	Nickname   string `json:"nickname"`
	// AvatarVersion changes whenever the cached picture file changes, so the
	// panel can request a new URL instead of showing its stale copy first.
	AvatarVersion int64 `json:"avatarVersion"`
	Online        bool  `json:"online"`
	Good          bool  `json:"good"`
	// Injected is the hook/capture state; Online stays the connection/QQ
	// liveness used by the runtime, so the panel can name both correctly.
	Injected         bool          `json:"injected"`
	QQProcessRunning bool          `json:"qqProcessRunning"`
	UptimeSec        int64         `json:"uptimeSec"`
	Source           string        `json:"source"`
	ProfileDir       string        `json:"profileDir,omitempty"`
	QQVersion        string        `json:"qqVersion,omitempty"`
	HTTPPort         int           `json:"httpPort"`
	WSPort           int           `json:"wsPort"`
	Adapters         []AdapterView `json:"adapters"`
	// MessageFormat is what this instance renders message payloads as: array or
	// the CQ-code string form. The panel needs it to show the current choice.
	MessageFormat string   `json:"messageFormat"`
	EventsIn      int64    `json:"eventsIn"`
	EventsOut     int64    `json:"eventsOut"`
	Actions       int64    `json:"actions"`
	Failed        int64    `json:"actionsFailed"`
	Subscribers   int      `json:"subscribers"`
	RecentErrors  []string `json:"recentErrors,omitempty"`
	// FailedBy explains the failure counter: which action, how often, last wording.
	FailedBy []ActionFailureView `json:"failedBy,omitempty"`
	// InstanceConcurrency is the total external concurrency cap of this QQ instance.
	InstanceConcurrency model.ConcurrencyLimit `json:"instanceConcurrency"`
}

// ActionFailureView is one row of the panel's failure breakdown.
type ActionFailureView struct {
	Action  string `json:"action"`
	Count   int64  `json:"count"`
	Retcode int    `json:"retcode"`
	Wording string `json:"wording"`
}

type StateView struct {
	Version   string         `json:"version"`
	UptimeSec int64          `json:"uptimeSec"`
	Instances []InstanceView `json:"instances"`
	LogLevel  string         `json:"logLevel"`
}

type LogEntry struct {
	ID     int64             `json:"id"`
	Time   int64             `json:"time"`
	Level  string            `json:"level"`
	Scope  string            `json:"scope,omitempty"`
	Msg    string            `json:"msg"`
	Line   string            `json:"line,omitempty"`
	Fields map[string]string `json:"fields,omitempty"`
}

// QQAccountRequest adds a QQ account by uin without relying on discovery.
type QQAccountRequest struct {
	UIN        int64  `json:"uin"`
	Nickname   string `json:"nickname,omitempty"`
	ProfileDir string `json:"profileDir,omitempty"`
}

type InstanceSpec struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
	Source  string `json:"source"`
	UIN     int64  `json:"uin"`
	// Nickname is the manual display name supplied when the account is added.
	Nickname      string `json:"nickname,omitempty"`
	HTTPPort      int    `json:"httpPort"`
	WSPort        int    `json:"wsPort"`
	MessageFormat string `json:"messageFormat"`
	ReportSelf    bool   `json:"reportSelfMessage"`
	// Permission groups are reusable and per-account: each account's onebot
	// endpoints may bind a different group, defaulting to the built-in default.
	HTTPPermissionGroupID string `json:"httpPermissionGroupId,omitempty"`
	WSPermissionGroupID   string `json:"wsPermissionGroupId,omitempty"`
}

// ServerSpec describes one adapter endpoint a user may add more of.
//
// A runtime can listen on several HTTP or WS ports and dial outward to another
// OneBot host at the same time, so these are a collection, not two fixed fields.
type ServerSpec struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"` // http | ws-server | ws-client | http-client
	Role    string `json:"role"` // Api | Event | Universal, ws only
	Name    string `json:"name"`
	Host    string `json:"host"`
	Port    int    `json:"port"`
	Path    string `json:"path"`
	Token   string `json:"token"`
	Suffix  string `json:"suffix"`
	Enabled bool   `json:"enabled"`
	// Target is the dial address of a client-kind entry, e.g. ws://host:port/.
	Target string `json:"target"`
	// Report is set when this entry also forwards events as HTTP POSTs.
	Report    bool   `json:"report"`
	ReportURL string `json:"reportUrl"`
	// RetrySecond is the first reconnect delay for a client-kind entry, in
	// seconds. Zero means the built-in default.
	RetrySecond int `json:"retrySecond"`
	// MessageFormat is this adapter's render style: array or the CQ-string
	// form. Two consumers on one runtime may want different ones.
	MessageFormat string `json:"messageFormat"`
	MaxPayload    int64  `json:"maxPayload"`
	MaxBody       int64  `json:"maxBody"`
	// PermissionGroupID binds the endpoint; empty means the built-in default group.
	PermissionGroupID string `json:"permissionGroupId,omitempty"`
	// InstanceID optionally names the QQ account this adapter belongs to.
	InstanceID string `json:"instanceId,omitempty"`
	// RateLimit overrides the group rate default; nil inherits, disabled is unlimited.
	RateLimit *model.RateLimitOverride `json:"rateLimit,omitempty"`
	// Concurrency overrides the group endpoint cap; nil inherits, disabled is unlimited.
	Concurrency *model.ConcurrencyLimit `json:"concurrency,omitempty"`
}

// ServerView is a ServerSpec plus the state the runtime reports for it.
type ServerView struct {
	ServerSpec
	Status string `json:"status"`
	Detail string `json:"detail"`
}

type InstancePatch struct {
	Enabled             *bool                   `json:"enabled,omitempty"`
	Source              *string                 `json:"source,omitempty"`
	HTTPPort            *int                    `json:"httpPort,omitempty"`
	WSPort              *int                    `json:"wsPort,omitempty"`
	MessageFormat       *string                 `json:"messageFormat,omitempty"`
	ReportSelf          *bool                   `json:"reportSelfMessage,omitempty"`
	InstanceConcurrency *model.ConcurrencyLimit `json:"instanceConcurrency,omitempty"`
	// Per-account onebot permission group bindings.
	HTTPPermissionGroupID *string `json:"httpPermissionGroupId,omitempty"`
	WSPermissionGroupID   *string `json:"wsPermissionGroupId,omitempty"`
	// AutoInject toggles persistent auto-injection for this instance.
	AutoInject *bool `json:"autoInject,omitempty"`
	// AutoLogin toggles QQ's persisted auto-login switch.
	AutoLogin *bool `json:"autoLogin,omitempty"`
	// Nickname is an operator-set display name. It is persisted and always wins
	// over a fetched nickname (empty clears the override).
	Nickname *string `json:"nickname,omitempty"`
}

type Host interface {
	State() StateView
	Instances() []InstanceView
	CreateInstance(spec InstanceSpec) error
	UpdateInstance(id string, patch InstancePatch) error
	DeleteInstance(id string) error
	RestartInstance(id string) error

	// Servers lists every adapter endpoint of one instance.
	Servers(instanceID string) ([]ServerView, error)
	CreateServer(instanceID string, spec ServerSpec) error
	UpdateServer(instanceID, serverID string, spec ServerSpec) error
	DeleteServer(instanceID, serverID string) error

	Logs(instanceID, level string, after int64, limit int) ([]LogEntry, error)
	SubscribeLogs(instanceID, level string) (<-chan LogEntry, func(), error)

	Action(instanceID string, raw []byte) (map[string]any, error)
	ActionNames(instanceID string) ([]string, error)
	ActionDocs(instanceID string) ([]ActionDoc, error)

	// Scan lists clients on this machine; Inject hooks one (starting it when
	// asked and absent); Detach drops the runtime's attachment without killing QQ.
	Scan() (QQScan, error)
	Inject(req InjectRequest) (InjectResult, error)
	Detach() error
	// CreateQQAccount registers a QQ account and writes registry/instance config.
	CreateQQAccount(req QQAccountRequest) error

	Version() string
	UptimeSec() int64
	SetLogLevel(level string) error

	// Permission management, backed by the hot-swapped runtime snapshot.
	PermissionActions() ([]model.PermissionActionInfo, error)
	PermissionGroups() []model.PermissionGroup
	PermissionGroup(id string) (model.PermissionGroup, bool)
	CreatePermissionGroup(name, desc string) (model.PermissionGroup, error)
	CreatePermissionGroupFor(protocol, name, desc string) (model.PermissionGroup, error)
	UpdatePermissionGroup(id string, g model.PermissionGroup) (model.PermissionGroup, error)
	DeletePermissionGroup(id string, force bool) error
	PermissionBindings() model.PermissionBindings
	SetMCPPermissionGroup(groupID string) error

	// Message-event drop policy: friends/groups listed here never reach any
	// downstream bot. The policy is hot-swapped and persisted in config/.
	EventFilter() model.EventFilter
	SaveEventFilter(policy model.EventFilter) error
	AddEventFilterEntries(kind string, uins []uint64, account uint64) (added, skipped []uint64, err error)
	RemoveEventFilterEntry(kind string, uin uint64, account uint64) error
	RenameEventFilterEntry(kind string, uin uint64, name string, account uint64) error
	RefreshEventFilter(kind string, uin uint64) (refreshed, failed int, err error)
}
