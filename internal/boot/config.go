package boot

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type WebUIConfig struct {
	// Enabled defaults to true when the key is absent; an explicit false in the
	// JSON still disables the panel. Load resolves the missing-key case.
	Enabled bool `json:"enabled"`
	// Token is a permanent operator-chosen secret (min 8 chars, mixed classes).
	// Empty means a generated temporary token, stored in data/webui-token.
	Token           string `json:"token"`
	TokenCustom     bool
	TokenPersistent bool   `json:"-"`
	Host            string `json:"host"`
	Port            int    `json:"port"`
	OpenBrowser     bool   `json:"openBrowser"`
	MCPEnabled      bool   `json:"mcpEnabled"`
	MCPToken        string `json:"mcpToken,omitempty"`
}

type LogConfig struct {
	Level    string `json:"level"`
	RingSize int    `json:"ringSize"`
	File     string `json:"file"`
}

type SourceConfig struct {
	Kind          string `json:"kind"`
	Addr          string `json:"addr"`
	MaxFrameBytes int    `json:"maxFrameBytes"`
	ProcessName   string `json:"processName,omitempty"`
	DLLPath       string `json:"dllPath,omitempty"`
	PipeName      string `json:"pipeName,omitempty"`
	QQPath        string `json:"qqPath,omitempty"`
	PID           uint32 `json:"pid,omitempty"`
	// AutoInject controls whether startup probes, launches, or injects QQ.
	// False leaves the QQ source dormant until the panel explicitly injects.
	AutoInject bool `json:"autoInject"`
	// InjectMode picks the hook path: auto chooses reuse/attach/spawn from the
	// process state; explicit spawn and attach remain available for diagnosis.
	InjectMode string `json:"injectMode,omitempty"`
	// SessionAddr is the TCP listener an external injector (Linux LD_PRELOAD
	// bridge) connects to; used with injectMode "external".
	SessionAddr  string `json:"sessionAddr,omitempty"`
	UISendScript string `json:"uiSendScript,omitempty"`
}

type IdentityConfig struct {
	UIN      int64  `json:"uin"`
	Nickname string `json:"nickname,omitempty"`
}

// QzoneConfig controls the optional QQ Space CGI client for one instance.
type QzoneConfig struct {
	Enabled          bool `json:"enabled"`
	RequestTimeoutMs int  `json:"requestTimeoutMs"`
	CredentialTtlSec int  `json:"credentialTtlSec"`
	PollEnabled      bool `json:"pollEnabled"`
	PollIntervalSec  int  `json:"pollIntervalSec"`
}

type OneBotHTTP struct {
	Enabled     bool   `json:"enabled"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Path        string `json:"path"`
	AccessToken string `json:"accessToken"`
	MaxBody     int64  `json:"maxBodyBytes"`
}

type OneBotWS struct {
	Enabled     bool   `json:"enabled"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Path        string `json:"path"`
	AccessToken string `json:"accessToken"`
	Role        string `json:"role"`
	MaxPayload  int64  `json:"maxPayloadBytes"`
}

// ServerConfig is one adapter endpoint. The list form lets a user add several
// listeners and outbound clients at once, which the old fixed http/ws pair could
// not express.
type ServerConfig struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"` // http | ws-server | ws-client | http-client
	Role    string `json:"role,omitempty"`
	Name    string `json:"name,omitempty"`
	Host    string `json:"host,omitempty"`
	Port    int    `json:"port,omitempty"`
	Path    string `json:"path,omitempty"`
	Token   string `json:"accessToken,omitempty"`
	Suffix  string `json:"suffix,omitempty"`
	Enabled bool   `json:"enabled"`
	Target  string `json:"target,omitempty"`
	// RetrySecond is the first reconnect delay of a client-kind entry.
	RetrySecond   int    `json:"retrySecond,omitempty"`
	MessageFormat string `json:"messageFormat,omitempty"`
	Report        bool   `json:"report,omitempty"`
	ReportURL     string `json:"reportUrl,omitempty"`
	MaxPayload    int64  `json:"maxPayloadBytes,omitempty"`
	MaxBody       int64  `json:"maxBodyBytes,omitempty"`
}

type OneBotConfig struct {
	HTTP                OneBotHTTP     `json:"http"`
	WS                  OneBotWS       `json:"ws"`
	Servers             []ServerConfig `json:"servers,omitempty"`
	MessageFormat       string         `json:"messageFormat"`
	ReportSelfMessage   bool           `json:"reportSelfMessage"`
	CommandTimeoutMs    int            `json:"commandTimeoutMs"`
	RouteStatusCommands bool           `json:"routeStatusCommands"`
}

type InstanceConfig struct {
	ID       string         `json:"id"`
	Enabled  bool           `json:"enabled"`
	Source   SourceConfig   `json:"source"`
	Identity IdentityConfig `json:"identity"`
	Qzone    QzoneConfig    `json:"qzone"`
	Store    struct {
		Path string `json:"path"`
	} `json:"store"`
	OneBot OneBotConfig `json:"onebot"`
}

type FileConfig struct {
	// Version is the release this configuration runs; the binary falls back to its
	// own build version when it is absent.
	Version   string           `json:"version"`
	WebUI     WebUIConfig      `json:"webui"`
	Log       LogConfig        `json:"log"`
	DataDir   string           `json:"dataDir"`
	Instances []InstanceConfig `json:"instances"`

	extra map[string]json.RawMessage
}

func Default() *FileConfig {
	c := &FileConfig{}
	// No raw JSON to probe here, so apply the same enabled-by-default rule.
	c.WebUI.Enabled = true
	c.WebUI.MCPEnabled = true
	c.applyDefaults()
	return c
}

func (c *FileConfig) applyDefaults() {
	if c.WebUI.Host == "" {
		// Bind wide by default so a remote deployment needs no config edit; the
		// panel is guarded by its token, and an operator who wants loopback only
		// sets 127.0.0.1 explicitly.
		c.WebUI.Host = "0.0.0.0"
	}
	if c.WebUI.Port == 0 {
		c.WebUI.Port = 9420
	}
	if c.Log.Level == "" {
		c.Log.Level = "info"
	}
	if c.Log.RingSize == 0 {
		c.Log.RingSize = 2000
	}
	if c.DataDir == "" {
		c.DataDir = "data"
	}
	if len(c.Instances) == 0 {
		c.Instances = []InstanceConfig{defaultInstance()}
	}
	for i := range c.Instances {
		normalizeInstance(&c.Instances[i], i)
	}
}

func defaultInstance() InstanceConfig {
	inst := InstanceConfig{ID: "main", Enabled: true}
	inst.Source = SourceConfig{Kind: "tcp", Addr: "127.0.0.1:6700", MaxFrameBytes: 1 << 20}
	// A protocol runtime ships no adapters: whether an HTTP or WS endpoint exists
	// is the operator's decision, so both start disabled and are added by hand.
	inst.OneBot.HTTP = OneBotHTTP{Enabled: false, Host: "127.0.0.1", Port: 3000, Path: "/", MaxBody: 4 << 20}
	inst.OneBot.WS = OneBotWS{Enabled: false, Host: "127.0.0.1", Port: 3001, Path: "/", Role: "Universal"}
	inst.OneBot.MessageFormat = "array"
	inst.OneBot.CommandTimeoutMs = 90000
	return inst
}

func normalizeInstance(inst *InstanceConfig, index int) {
	if inst.Qzone.RequestTimeoutMs == 0 {
		inst.Qzone.RequestTimeoutMs = 15000
	}
	if inst.Qzone.CredentialTtlSec == 0 {
		inst.Qzone.CredentialTtlSec = 300
	}
	if inst.Qzone.PollIntervalSec == 0 {
		inst.Qzone.PollIntervalSec = 60
	}
	if inst.ID == "" {
		inst.ID = fmt.Sprintf("instance-%d", index+1)
	}
	if inst.Source.Kind == "" {
		inst.Source.Kind = "tcp"
	}
	if inst.Source.Kind == "qq" && inst.Source.InjectMode == "" {
		inst.Source.InjectMode = "auto"
	}
	if inst.Source.Addr == "" {
		inst.Source.Addr = "127.0.0.1:6700"
	}
	if inst.Source.MaxFrameBytes == 0 {
		inst.Source.MaxFrameBytes = 1 << 20
	}
	if inst.OneBot.HTTP.Host == "" {
		inst.OneBot.HTTP.Host = "127.0.0.1"
	}
	if inst.OneBot.HTTP.Path == "" {
		inst.OneBot.HTTP.Path = "/"
	}
	if inst.OneBot.HTTP.MaxBody == 0 {
		inst.OneBot.HTTP.MaxBody = 4 << 20
	}
	if inst.OneBot.WS.Host == "" {
		inst.OneBot.WS.Host = "127.0.0.1"
	}
	if inst.OneBot.WS.Path == "" {
		inst.OneBot.WS.Path = "/"
	}
	if inst.OneBot.WS.Role == "" {
		inst.OneBot.WS.Role = "Universal"
	}
	if inst.OneBot.WS.MaxPayload == 0 {
		// Voice and image actions arrive as base64 frames, so the ceiling must
		// cover a whole track, not a chat line.
		inst.OneBot.WS.MaxPayload = 128 << 20
	}
	if inst.OneBot.MessageFormat == "" {
		inst.OneBot.MessageFormat = "array"
	}
	if inst.OneBot.CommandTimeoutMs == 0 {
		inst.OneBot.CommandTimeoutMs = 90000
	}
}

// webuiEnabled resolves webui.enabled from raw JSON: Go cannot tell a missing
// key from false on a plain bool, so the raw bytes are probed via a pointer.
func webuiMCPConfigured(raw []byte) bool {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return false
	}
	var webui map[string]json.RawMessage
	if err := json.Unmarshal(probe["webui"], &webui); err != nil {
		return false
	}
	_, ok := webui["mcpEnabled"]
	return ok
}

func webuiEnabled(raw []byte) bool {
	var probe struct {
		WebUI struct {
			Enabled *bool `json:"enabled"`
		} `json:"webui"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return true
	}
	return probe.WebUI.Enabled == nil || *probe.WebUI.Enabled
}

func Load(path string) (*FileConfig, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			c := Default()
			applyEnv(c)
			return c, nil
		}
		return nil, fmt.Errorf("boot: read %s: %w", path, err)
	}
	c := &FileConfig{}
	if err := json.Unmarshal(raw, c); err != nil {
		return nil, fmt.Errorf("boot: parse %s: %w", path, err)
	}
	c.WebUI.Enabled = webuiEnabled(raw)
	if !webuiMCPConfigured(raw) {
		c.WebUI.MCPEnabled = true
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(raw, &all); err == nil {
		for _, known := range []string{"version", "webui", "log", "dataDir", "instances"} {
			delete(all, known)
		}
		c.extra = all
	}
	c.applyDefaults()
	applyEnv(c)
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// listener is one address the runtime will bind. The primary HTTP/WS slots, the
// servers list and the panel are collected into one set so an overlap is
// reported at load time instead of as a bind error halfway through startup.
type listener struct {
	what string
	host string
	port int
}

func (c *FileConfig) Validate() error {
	if c.WebUI.Port <= 0 || c.WebUI.Port > 65535 {
		return fmt.Errorf("boot: webui.port out of range: %d", c.WebUI.Port)
	}
	// Exposure is decided by the token, not by the bind address: an empty token
	// means one will be generated before the listener starts, so binding wide is
	// fine and lets a remote deployment work out of the box. A missing secret is
	// caught later, after generation, where the real value is known.
	if c.WebUI.Token != "" && !isLoopbackHost(c.WebUI.Host) && len(c.WebUI.Token) < 8 {
		return fmt.Errorf("boot: webui.host %q is not loopback and the token is too short", c.WebUI.Host)
	}
	if err := validateLog(c.Log); err != nil {
		return err
	}

	var listeners []listener
	addListener := func(l listener) error {
		if l.port == 0 {
			// Port 0 asks the kernel for a free port, so it cannot collide.
			return nil
		}
		for _, prev := range listeners {
			if listenerOverlap(prev, l) {
				return fmt.Errorf("boot: %s and %s both bind %s",
					prev.what, l.what, net.JoinHostPort(l.host, strconv.Itoa(l.port)))
			}
		}
		listeners = append(listeners, l)
		return nil
	}
	if c.WebUI.Enabled {
		if err := addListener(listener{what: "webui", host: c.WebUI.Host, port: c.WebUI.Port}); err != nil {
			return err
		}
	}

	seenID := map[string]bool{}
	for _, inst := range c.Instances {
		if inst.ID == "" {
			return fmt.Errorf("boot: instance id is required")
		}
		if seenID[inst.ID] {
			return fmt.Errorf("boot: duplicate instance id %q", inst.ID)
		}
		seenID[inst.ID] = true
		if err := validateInstance(inst, addListener); err != nil {
			return err
		}
	}
	return nil
}

func validateLog(c LogConfig) error {
	switch strings.ToLower(strings.TrimSpace(c.Level)) {
	case "", "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("boot: log.level %q is not one of debug|info|warn|error", c.Level)
	}
	if c.RingSize < 0 || c.RingSize > 200000 {
		return fmt.Errorf("boot: log.ringSize out of range: %d", c.RingSize)
	}
	return nil
}

// validateInstance checks the fields that used to surface only when the
// instance started: an unknown source kind, a missing injector path, or a
// server entry that cannot be dialled. Finding them at load time keeps the
// error next to the config key instead of a half-started runtime.
func validateInstance(inst InstanceConfig, addListener func(listener) error) error {
	where := "instance " + inst.ID
	switch inst.Source.Kind {
	case "", "tcp", "fake":
	case "unix":
		if inst.Source.Addr == "" {
			return fmt.Errorf("boot: %s source.kind unix requires source.addr", where)
		}
	case "stdio":
		if inst.Source.Addr == "" {
			return fmt.Errorf("boot: %s source.kind stdio requires source.addr", where)
		}
	case "qq":
		if inst.Source.DLLPath == "" {
			return fmt.Errorf("boot: %s source.kind qq requires source.dllPath", where)
		}
	default:
		return fmt.Errorf("boot: %s source.kind %q is not one of tcp|unix|stdio|qq|fake", where, inst.Source.Kind)
	}
	if inst.Source.MaxFrameBytes != 0 && (inst.Source.MaxFrameBytes < 512 || inst.Source.MaxFrameBytes > 64<<20) {
		return fmt.Errorf("boot: %s source.maxFrameBytes out of range: %d", where, inst.Source.MaxFrameBytes)
	}
	if inst.OneBot.CommandTimeoutMs != 0 && (inst.OneBot.CommandTimeoutMs < 1000 || inst.OneBot.CommandTimeoutMs > 600000) {
		return fmt.Errorf("boot: %s onebot.commandTimeoutMs out of range: %d", where, inst.OneBot.CommandTimeoutMs)
	}

	httpCfg := inst.OneBot.HTTP
	if httpCfg.Port < 0 || httpCfg.Port > 65535 {
		return fmt.Errorf("boot: %s onebot.http.port out of range: %d", where, httpCfg.Port)
	}
	if httpCfg.MaxBody != 0 && (httpCfg.MaxBody < 1024 || httpCfg.MaxBody > 512<<20) {
		return fmt.Errorf("boot: %s onebot.http.maxBodyBytes out of range: %d", where, httpCfg.MaxBody)
	}
	if httpCfg.Enabled {
		if err := addListener(listener{what: where + " onebot.http", host: httpCfg.Host, port: httpCfg.Port}); err != nil {
			return err
		}
	}

	wsCfg := inst.OneBot.WS
	if wsCfg.Port < 0 || wsCfg.Port > 65535 {
		return fmt.Errorf("boot: %s onebot.ws.port out of range: %d", where, wsCfg.Port)
	}
	if wsCfg.MaxPayload != 0 && (wsCfg.MaxPayload < 1024 || wsCfg.MaxPayload > 512<<20) {
		return fmt.Errorf("boot: %s onebot.ws.maxPayloadBytes out of range: %d", where, wsCfg.MaxPayload)
	}
	if wsCfg.Enabled {
		if err := addListener(listener{what: where + " onebot.ws", host: wsCfg.Host, port: wsCfg.Port}); err != nil {
			return err
		}
	}

	seenServer := map[string]bool{}
	for _, srv := range inst.OneBot.Servers {
		label := fmt.Sprintf("%s servers[%s]", where, srv.ID)
		if srv.ID == "" {
			return fmt.Errorf("boot: %s servers entry has no id", where)
		}
		if seenServer[srv.ID] {
			return fmt.Errorf("boot: %s duplicate server id %q", where, srv.ID)
		}
		seenServer[srv.ID] = true
		switch srv.Kind {
		case "http", "ws-server", "ws-client", "http-client":
		default:
			return fmt.Errorf("boot: %s kind %q is not one of http|ws-server|ws-client|http-client", label, srv.Kind)
		}
		switch srv.Role {
		case "", "Api", "Event", "Universal":
		default:
			return fmt.Errorf("boot: %s role %q is not one of Api|Event|Universal", label, srv.Role)
		}
		if srv.Kind == "ws-client" && strings.TrimSpace(srv.Target) == "" {
			return fmt.Errorf("boot: %s ws-client requires target", label)
		}
		if srv.Port < 0 || srv.Port > 65535 {
			return fmt.Errorf("boot: %s port out of range: %d", label, srv.Port)
		}
		if srv.MaxPayload != 0 && (srv.MaxPayload < 1024 || srv.MaxPayload > 512<<20) {
			return fmt.Errorf("boot: %s maxPayloadBytes out of range: %d", label, srv.MaxPayload)
		}
		if srv.MaxBody != 0 && (srv.MaxBody < 1024 || srv.MaxBody > 512<<20) {
			return fmt.Errorf("boot: %s maxBodyBytes out of range: %d", label, srv.MaxBody)
		}
		// Entries with id http/ws mirror a primary slot: the loader builds those
		// from onebot.http/ws and skips the copy, so counting it here would flag
		// every config the panel ever saved as a self-conflict.
		if srv.ID == "http" || srv.ID == "ws" {
			continue
		}
		if srv.Enabled && (srv.Kind == "http" || srv.Kind == "ws-server") {
			if err := addListener(listener{what: label, host: srv.Host, port: srv.Port}); err != nil {
				return err
			}
		}
	}
	return nil
}

// listenerOverlap reports whether two bind addresses can never be held at the
// same time. An empty or 0.0.0.0 host is every interface, so it overlaps
// everything on that port; otherwise the hosts must match exactly, which keeps
// 127.0.0.1:3000 and 192.168.1.5:3000 legal.
func listenerOverlap(a, b listener) bool {
	if a.port != b.port {
		return false
	}
	ha, hb := normalizeBindHost(a.host), normalizeBindHost(b.host)
	if ha == "*" || hb == "*" {
		return true
	}
	return ha == hb
}

func normalizeBindHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	switch h {
	case "", "0.0.0.0", "::", "[::]":
		return "*"
	case "localhost":
		return "127.0.0.1"
	}
	return h
}

func (c *FileConfig) Save(path string) error {
	merged := map[string]json.RawMessage{}
	for k, v := range c.extra {
		merged[k] = v
	}
	for key, val := range map[string]any{
		"version": c.Version, "webui": c.WebUI, "log": c.Log,
		"dataDir": c.DataDir, "instances": c.Instances,
	} {
		raw, err := json.Marshal(val)
		if err != nil {
			return fmt.Errorf("boot: marshal %s: %w", key, err)
		}
		merged[key] = raw
	}
	raw, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return fmt.Errorf("boot: marshal config: %w", err)
	}
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("boot: create config dir: %w", err)
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf("boot: write temp config: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("boot: replace config: %w", err)
	}
	return nil
}

func applyEnv(c *FileConfig) {
	if v := os.Getenv("OBRT_WEBUI_PORT"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 65535 {
			c.WebUI.Port = n
		}
	}
	if v := os.Getenv("OBRT_LOG_LEVEL"); v != "" {
		c.Log.Level = strings.ToLower(strings.TrimSpace(v))
	}
	if v := os.Getenv("OBRT_DATA_DIR"); v != "" {
		c.DataDir = v
	}
	if len(c.Instances) > 0 {
		if v := os.Getenv("OBRT_HTTP_PORT"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 65535 {
				c.Instances[0].OneBot.HTTP.Port = n
			}
		}
		if v := os.Getenv("OBRT_WS_PORT"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 65535 {
				c.Instances[0].OneBot.WS.Port = n
			}
		}
	}
}

func isLoopbackHost(host string) bool {
	switch host {
	case "", "127.0.0.1", "localhost", "::1":
		return true
	}
	return strings.HasPrefix(host, "127.")
}
