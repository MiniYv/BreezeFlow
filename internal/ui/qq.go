package ui

// qq.go — the client actions the dashboard drives: scan, inject, detach.
// The panel never decides how a hook enters a process; it only asks.

// QQProcess is one running client as the panel lists it.
type QQProcess struct {
	PID        uint32 `json:"pid"`
	ParentPID  uint32 `json:"parentPid,omitempty"`
	ImagePath  string `json:"imagePath,omitempty"`
	Main       bool   `json:"main"`
	Injected   bool   `json:"injected"`
	UIN        int64  `json:"uin"`
	Nickname   string `json:"nickname"`
	AvatarURL  string `json:"avatarUrl"`
	ProfileDir string `json:"profileDir,omitempty"`
	InstanceID string `json:"instanceId,omitempty"`
}

// QQScan reports what is running on this machine.
type QQScan struct {
	Processes  []QQProcess `json:"processes"`
	ClientPath string      `json:"clientPath"`
	Error      string      `json:"error,omitempty"`
}

// InjectRequest names the client to hook. Instance selects the target account;
// when omitted a PID may identify it by profile. PID 0 with an instance lets the
// source attach to that account's process or launch it when none is running.
type InjectRequest struct {
	Instance string `json:"instance,omitempty"`
	PID      uint32 `json:"pid"`
	Launch   bool   `json:"launch"`
}

// InjectResult reports what the inject did and the identity it discovered.
type InjectResult struct {
	PID       uint32 `json:"pid"`
	Launched  bool   `json:"launched"`
	UIN       int64  `json:"uin"`
	Nickname  string `json:"nickname"`
	AvatarURL string `json:"avatarUrl"`
	HTTPPort  int    `json:"httpPort"`
	WSPort    int    `json:"wsPort"`
	Instance  string `json:"instance"`
}
