package driver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"obrt/internal/msf/abi"
	"obrt/internal/msf/ams"
	"obrt/internal/msf/fsm"
	"obrt/internal/msf/state"
	"obrt/internal/netsec"
	"obrt/internal/obs"
	"obrt/internal/protocol/msf/highway"
)

// LaunchMode controls how the driver discovers or launches the QQNT native host.
type LaunchMode string

const (
	// ModeAuto reuses an existing valid session first, hot-attaches to a running QQ
	// process when HotAttach is enabled, and falls back to spawning QQ otherwise.
	ModeAuto LaunchMode = "auto"
	// ModeAttach reuses an existing session or hot-attaches to a running QQ process;
	// it never spawns a new QQ instance.
	ModeAttach LaunchMode = "attach"
	// ModeSpawn reuses an existing session if found, otherwise always spawns a new QQ process.
	ModeSpawn LaunchMode = "spawn"
)

// ErrWindowsAttachCustomRuntimeDir is returned when Windows hot-attach targets an
// external running QQ process with an explicit custom RuntimeDir that differs from
// the default runtime directory read by the injected native bridge DLL.
var ErrWindowsAttachCustomRuntimeDir = errors.New("msf/driver: windows attach does not support custom RuntimeDir")

// Config configures the native MSF direct-connect driver.
type Config struct {
	// Lifecycle & discovery
	Mode            LaunchMode
	HotAttach       bool
	DetachOnStop    bool // true: send DETACH on Stop; false: zero-drop keep native bridge alive
	TargetPID       int
	RuntimeDir      string
	PipePrefix      string
	Platform        abi.Platform
	CompatPath      string
	WrapperPath     string
	WrapperSHA256   string
	QQVersion       string
	QQPath          string
	InjectorPath    string
	LibPath         string
	AllowUnverified bool
	AllowExpSend    bool

	// Direct endpoint override (useful for external bridges or deterministic tests)
	CtrlEndpoint string
	RecvEndpoint string
	AuthTokenHex string
	GenHex       string
	PID          int

	// FSM & transport timings
	FSMOptions          fsm.Options
	StableOnlineReset   time.Duration
	AuthTimeout         time.Duration
	AckTimeout          time.Duration
	ReplyTimeout        time.Duration
	HeartbeatInterval   time.Duration
	PingTimeout         time.Duration
	MaxMissedPongs      int
	DisableHeartbeat    bool
	DetachDrainTimeout  time.Duration
	DetachTimeout       time.Duration
	HandoffTTL          time.Duration
	SessionWaitTimeout  time.Duration
	SessionPollInterval time.Duration
	MaxPendingRPC       int

	// State store & gate tuning
	UidMapCapacity     int
	MessageStoreCap    int
	RequestStoreCap    int
	SeenDeduperCap     int
	MediaTokenCap      int
	CacheMaxEntries    int
	CacheDefaultTTL    time.Duration
	HistoryGateOptions state.HistoryGateOptions

	// Media & network security policies
	HighwayPolicy      highway.EndpointPolicy
	MediaURLPolicy     netsec.URLPolicy
	LocalFilePolicy    netsec.LocalFilePolicy
	HighwayChunkSize   int
	HighwayChunkTimout time.Duration
	HighwaySessionTTL  time.Duration

	// Logging
	Logger *obs.Logger
}

// DefaultConfig returns a production-safe default Config.
func DefaultConfig() Config {
	return Config{
		Mode:                ModeAuto,
		HotAttach:           true,
		DetachOnStop:        true,
		PipePrefix:          ams.DefaultPipePrefix,
		FSMOptions:          fsm.DefaultOptions(),
		StableOnlineReset:   fsm.DefaultStableOnlineReset,
		AuthTimeout:         ams.DefaultAuthTimeout,
		AckTimeout:          ams.DefaultAckTimeout,
		ReplyTimeout:        ams.DefaultReplyTimeout,
		HeartbeatInterval:   ams.DefaultHeartbeatInterval,
		PingTimeout:         ams.DefaultPingTimeout,
		MaxMissedPongs:      ams.DefaultMaxMissedPongs,
		DetachDrainTimeout:  5 * time.Second,
		HandoffTTL:          ams.DefaultHandoffTTL,
		SessionWaitTimeout:  15 * time.Second,
		SessionPollInterval: 150 * time.Millisecond,
		MaxPendingRPC:       ams.MaxPendingRPC,
		UidMapCapacity:      state.DefaultUidMapCapacity,
		MessageStoreCap:     state.DefaultMessageStoreCapacity,
		RequestStoreCap:     state.DefaultRequestStoreCapacity,
		SeenDeduperCap:      state.DefaultSeenDeduperCapacity,
		MediaTokenCap:       state.DefaultMediaTokenCapacity,
		CacheMaxEntries:     state.DefaultCacheMaxEntries,
		CacheDefaultTTL:     state.DefaultCacheTTL,
		HistoryGateOptions:  state.DefaultHistoryGateOptions(),
		HighwayChunkSize:    highway.DefaultChunkSize,
		HighwayChunkTimout:  highway.DefaultChunkTimeout,
		HighwaySessionTTL:   highway.DefaultSessionTTL,
	}
}

func normalizeConfig(cfg Config) Config {
	def := DefaultConfig()
	if cfg.Mode == "" {
		cfg.Mode = def.Mode
	}
	if cfg.PipePrefix == "" {
		cfg.PipePrefix = def.PipePrefix
	}
	if cfg.FSMOptions.InitialBackoff <= 0 {
		cfg.FSMOptions.InitialBackoff = def.FSMOptions.InitialBackoff
	}
	if cfg.FSMOptions.MaxBackoff <= 0 {
		cfg.FSMOptions.MaxBackoff = def.FSMOptions.MaxBackoff
	}
	if cfg.FSMOptions.MaxReconnectAttempts <= 0 {
		cfg.FSMOptions.MaxReconnectAttempts = def.FSMOptions.MaxReconnectAttempts
	}
	if cfg.StableOnlineReset <= 0 {
		cfg.StableOnlineReset = def.StableOnlineReset
	}
	if cfg.AuthTimeout <= 0 {
		cfg.AuthTimeout = def.AuthTimeout
	}
	if cfg.AckTimeout <= 0 {
		cfg.AckTimeout = def.AckTimeout
	}
	if cfg.ReplyTimeout <= 0 {
		cfg.ReplyTimeout = def.ReplyTimeout
	}
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = def.HeartbeatInterval
	}
	if cfg.PingTimeout <= 0 {
		cfg.PingTimeout = def.PingTimeout
	}
	if cfg.MaxMissedPongs <= 0 {
		cfg.MaxMissedPongs = def.MaxMissedPongs
	}
	if cfg.DetachDrainTimeout <= 0 {
		cfg.DetachDrainTimeout = def.DetachDrainTimeout
	}
	if cfg.HandoffTTL <= 0 {
		cfg.HandoffTTL = def.HandoffTTL
	}
	if cfg.SessionWaitTimeout <= 0 {
		cfg.SessionWaitTimeout = def.SessionWaitTimeout
	}
	if cfg.SessionPollInterval <= 0 {
		cfg.SessionPollInterval = def.SessionPollInterval
	}
	if cfg.MaxPendingRPC <= 0 {
		cfg.MaxPendingRPC = def.MaxPendingRPC
	}
	if cfg.UidMapCapacity <= 0 {
		cfg.UidMapCapacity = def.UidMapCapacity
	}
	if cfg.MessageStoreCap <= 0 {
		cfg.MessageStoreCap = def.MessageStoreCap
	}
	if cfg.RequestStoreCap <= 0 {
		cfg.RequestStoreCap = def.RequestStoreCap
	}
	if cfg.SeenDeduperCap <= 0 {
		cfg.SeenDeduperCap = def.SeenDeduperCap
	}
	if cfg.MediaTokenCap <= 0 {
		cfg.MediaTokenCap = def.MediaTokenCap
	}
	if cfg.CacheMaxEntries <= 0 {
		cfg.CacheMaxEntries = def.CacheMaxEntries
	}
	if cfg.CacheDefaultTTL <= 0 {
		cfg.CacheDefaultTTL = def.CacheDefaultTTL
	}
	if cfg.HighwayChunkSize <= 0 {
		cfg.HighwayChunkSize = def.HighwayChunkSize
	}
	if cfg.HighwayChunkTimout <= 0 {
		cfg.HighwayChunkTimout = def.HighwayChunkTimout
	}
	if cfg.HighwaySessionTTL <= 0 {
		cfg.HighwaySessionTTL = def.HighwaySessionTTL
	}
	return cfg
}

// PreflightResult captures validated compatibility matrix and optional binary probe outputs.
type PreflightResult struct {
	Platform abi.Platform
	Compat   abi.CompatDecision
	Probe    *abi.ProbeResult
	Handoff  *ams.HandoffCompatConfig
}

// DiscoverKind identifies the outcome of RUN_DISCOVER.
type DiscoverKind int

const (
	DiscoverNeedSpawn DiscoverKind = iota
	DiscoverSessionFound
	DiscoverProcessFound
)

// DiscoverResult is returned by HostHooks.Discover.
type DiscoverResult struct {
	Kind    DiscoverKind
	Session *ams.SessionRecord
	PID     int
}

// SpawnResult is returned by HostHooks.Spawn. If the spawn injector already
// bootstrapped the native bridge and produced a SessionRecord, Session may be
// populated so RUN_ATTACH can immediately emit HANDOFF_OK.
type SpawnResult struct {
	PID     int
	Session *ams.SessionRecord
}

// HandoffResult is returned by HostHooks.Attach when handoff completes.
type HandoffResult struct {
	PID     int
	Gen     string
	Session *ams.SessionRecord
}

// HostHooks exposes pluggable side-effect hooks covering all 13 FSM effects and
// Highway media transport. Any nil field falls back to the built-in real implementation.
type HostHooks struct {
	// Preflight executes RUN_PREFLIGHT (default: abi.LoadCompatManifest + ResolveCompatEntry + ProbeFile).
	Preflight func(ctx context.Context, cfg Config) (*PreflightResult, error)
	// Discover executes RUN_DISCOVER (default: ScanValidSessions -> FindRunningQQ -> NEED_SPAWN).
	Discover func(ctx context.Context, cfg Config) (*DiscoverResult, error)
	// FindRunningQQ optionally locates an existing QQNT main process PID for hot-attach.
	FindRunningQQ func(ctx context.Context, cfg Config) (pid int, found bool, err error)
	// VerifyAlive verifies whether a persisted SessionRecord PID/startTime is still alive.
	VerifyAlive ams.VerifyAliveFunc
	// Spawn executes RUN_SPAWN via stdin-delivered ams.HandoffPayload.
	Spawn func(ctx context.Context, cfg Config, handoff *ams.HandoffPayload) (*SpawnResult, error)
	// Attach executes RUN_ATTACH for target pid via stdin-delivered ams.HandoffPayload.
	Attach func(ctx context.Context, cfg Config, pid int, handoff *ams.HandoffPayload) (*HandoffResult, error)
	// Dialer overrides the AMS1 channel dialer (defaults to ams.DefaultDialer(); tests inject ams.MemoryNetwork).
	Dialer ams.Dialer
	// ConnectChannels optionally overrides Transport construction & connection for CONNECT_CHANNELS.
	ConnectChannels func(ctx context.Context, session *ams.SessionRecord, opts ams.TransportOptions) (*ams.Transport, *ams.AuthResult, error)
	// StartAuth optionally overrides START_AUTH evaluation after channels connect.
	StartAuth func(ctx context.Context, tr *ams.Transport, pending *ams.AuthResult) (*ams.AuthResult, error)
	// StartHeartbeat is invoked on START_HEARTBEAT.
	StartHeartbeat func(tr *ams.Transport)
	// StopHeartbeat is invoked on STOP_HEARTBEAT.
	StopHeartbeat func(tr *ams.Transport)
	// SendDetach executes SEND_DETACH (default: tr.Detach(ctx, drainTimeout)).
	SendDetach func(ctx context.Context, tr *ams.Transport, drainTimeout time.Duration) (*ams.DetachResult, error)
	// CloseChannels executes CLOSE_CHANNELS (default: tr.Close()).
	CloseChannels func(tr *ams.Transport)
	// HighwayTransport overrides the HTTP upload transport used by highway.Client.
	HighwayTransport highway.TransportFunc
	// Now overrides the wall clock used by caches and highway sessions.
	Now func() time.Time
}

// CurrentPlatform returns the abi.Platform corresponding to runtime.GOOS/GOARCH.
func CurrentPlatform() (abi.Platform, error) {
	switch runtime.GOOS {
	case "windows":
		switch runtime.GOARCH {
		case "amd64":
			return abi.PlatformWinX64, nil
		case "arm64":
			return abi.PlatformWinARM64, nil
		}
	case "linux":
		switch runtime.GOARCH {
		case "amd64":
			return abi.PlatformLinuxX64, nil
		case "arm64":
			return abi.PlatformLinuxARM64, nil
		}
	}
	return "", fmt.Errorf("msf/driver: unsupported host platform %s/%s", runtime.GOOS, runtime.GOARCH)
}

func defaultPreflight(_ context.Context, cfg Config) (*PreflightResult, error) {
	plat := cfg.Platform
	if plat == "" {
		var err error
		plat, err = CurrentPlatform()
		if err != nil {
			return nil, err
		}
	}

	manifest, err := abi.LoadCompatManifest(cfg.CompatPath)
	if err != nil {
		return nil, fmt.Errorf("preflight load compat manifest: %w", err)
	}

	var probe *abi.ProbeResult
	wrapperSHA := strings.TrimSpace(cfg.WrapperSHA256)
	if strings.TrimSpace(cfg.WrapperPath) != "" {
		probe, err = abi.ProbeFile(cfg.WrapperPath, &abi.ProbeOptions{
			QQVersion: cfg.QQVersion,
		})
		if err != nil {
			return nil, fmt.Errorf("preflight probe wrapper binary: %w", err)
		}
		if probe.Platform != plat {
			return nil, fmt.Errorf("preflight platform mismatch: binary=%s host=%s", probe.Platform, plat)
		}
		wrapperSHA = probe.SHA256
	}

	if strings.TrimSpace(cfg.QQVersion) != "" || wrapperSHA != "" {
		decision := abi.ResolveCompatEntry(manifest, abi.CompatQuery{
			Platform:        plat,
			QQVersion:       cfg.QQVersion,
			WrapperSHA256:   wrapperSHA,
			AllowUnverified: cfg.AllowUnverified,
		})
		if !decision.Allowed {
			return nil, fmt.Errorf("preflight compat rejected (%s): %s", decision.Reason, decision.Diagnostic)
		}
		if probe != nil && probe.QUA == "" && strings.TrimSpace(cfg.QQVersion) == "" {
			if ver := abi.ResolveUniqueVersionBySHA256(manifest, plat, wrapperSHA); ver != "" {
				probe.QUA = abi.FormatQUA(plat, ver)
			}
		}
		return &PreflightResult{
			Platform: plat,
			Compat:   decision,
			Probe:    probe,
			Handoff:  buildHandoffCompat(decision, cfg.AllowExpSend),
		}, nil
	}

	// Direct endpoint configuration or explicit unverified opt-in passes preflight
	// after validating platform and compatibility manifest integrity.
	if cfg.AllowUnverified || (cfg.CtrlEndpoint != "" && cfg.RecvEndpoint != "") {
		return &PreflightResult{
			Platform: plat,
			Compat: abi.CompatDecision{
				Allowed:    true,
				Tier:       abi.TierUnverified,
				Reason:     abi.ReasonUnverifiedAllowed,
				Diagnostic: "preflight allowed via direct endpoint or unverified opt-in",
			},
		}, nil
	}
	return nil, errors.New("preflight requires WrapperPath, QQVersion/WrapperSHA256, direct endpoints, or AllowUnverified")
}

func buildHandoffCompat(dec abi.CompatDecision, allowExpSend bool) *ams.HandoffCompatConfig {
	if dec.Entry == nil {
		return nil
	}
	e := dec.Entry
	verifiedSend := dec.Tier == abi.TierVerified || (dec.Tier == abi.TierExperimental && allowExpSend)
	out := &ams.HandoffCompatConfig{
		ABIVerifiedForSend: &verifiedSend,
	}
	a := e.Anchors
	coreRecv := a.CoreRecvLog
	if coreRecv == "" {
		coreRecv = a.RecvLog
	}
	if a.CoreSendLog != "" || a.LegacySendLog != "" || coreRecv != "" ||
		a.LegacyRecvLog != "" || a.RTTILegacy != "" || a.RTTICore != "" {
		out.Anchors = &ams.HandoffCompatAnchors{
			CoreSendLog:   a.CoreSendLog,
			CoreRecvLog:   coreRecv,
			LegacySendLog: a.LegacySendLog,
			LegacyRecvLog: a.LegacyRecvLog,
			RTTILegacy:    a.RTTILegacy,
			RTTICore:      a.RTTICore,
		}
	}
	if e.ABI != nil {
		h := e.ABI
		out.APIOffsetHint = h.APIOffsetHint
		out.LegacyAPIOffsetHint = h.LegacyAPIOffsetHint
		out.SignCBOffset = h.SignCBOffset
		out.SignCBIsStdFunction = h.SignCBIsStdFunction
		out.MessengerOffset = h.MessengerOffset
		out.UINOffset = h.UINOffset
		out.LegacyUINOffset = h.LegacyUINOffset
		out.STLABI = h.STLABI
		out.SendABI = h.SendABI
		out.LegacySendABI = h.LegacySendABI
		out.RecvPrefixMode = h.RecvPrefixMode
		out.LegacyRecvPrefixMode = h.LegacyRecvPrefixMode
		out.RecvLayoutHint = h.RecvLayoutHint
		out.LegacyRecvLayoutHint = h.LegacyRecvLayoutHint
	}
	return out
}

func (d *Driver) defaultDiscover(ctx context.Context, cfg Config) (*DiscoverResult, error) {
	// 0. Explicit static session override (direct endpoint mode).
	if cfg.CtrlEndpoint != "" && cfg.RecvEndpoint != "" && cfg.AuthTokenHex != "" && cfg.GenHex != "" && cfg.PID > 0 {
		rec := &ams.SessionRecord{
			SchemaVersion:    ams.SessionSchemaVersion,
			PID:              uint32(cfg.PID),
			Gen:              cfg.GenHex,
			Arch:             archFromPlatform(cfg.Platform),
			ProcessStartTime: "1",
			CtrlEndpoint:     cfg.CtrlEndpoint,
			RecvEndpoint:     cfg.RecvEndpoint,
			AuthTokenHex:     strings.ToLower(cfg.AuthTokenHex),
		}
		if err := rec.Validate(); err != nil {
			return nil, err
		}
		return &DiscoverResult{
			Kind:    DiscoverSessionFound,
			Session: rec,
			PID:     int(rec.PID),
		}, nil
	}

	// 1. Scan persisted valid SessionRecord files first (zero-drop reconnect).
	runtimeDir := strings.TrimSpace(cfg.RuntimeDir)
	if runtimeDir == "" {
		if dir, err := ams.EnsureSafeRuntimeDir(""); err == nil {
			runtimeDir = dir
		}
	}
	if runtimeDir != "" {
		var verify ams.VerifyAliveFunc
		if d.hooks != nil {
			verify = d.hooks.VerifyAlive
		}
		recs, err := ams.ScanValidSessions(ctx, runtimeDir, verify, uint32(max(cfg.TargetPID, 0)))
		if err != nil {
			return nil, fmt.Errorf("discover scan sessions: %w", err)
		}
		if len(recs) > 0 {
			chosen := recs[len(recs)-1]
			return &DiscoverResult{
				Kind:    DiscoverSessionFound,
				Session: chosen,
				PID:     int(chosen.PID),
			}, nil
		}
	}

	// 2. Hot-attach to a running QQ host process when enabled.
	if cfg.HotAttach && cfg.Mode != ModeSpawn {
		if cfg.TargetPID > 0 {
			return &DiscoverResult{
				Kind: DiscoverProcessFound,
				PID:  cfg.TargetPID,
			}, nil
		}
		if d.hooks != nil && d.hooks.FindRunningQQ != nil {
			pid, found, err := d.hooks.FindRunningQQ(ctx, cfg)
			if err != nil {
				return nil, fmt.Errorf("discover running QQ: %w", err)
			}
			if found && pid > 0 {
				return &DiscoverResult{
					Kind: DiscoverProcessFound,
					PID:  pid,
				}, nil
			}
		}
	}

	if cfg.Mode == ModeAttach {
		return nil, errors.New("discover: mode=attach but no valid session or running QQ process found")
	}

	// 3. Fallback to spawning a new QQ host.
	return &DiscoverResult{Kind: DiscoverNeedSpawn}, nil
}

// DeliverHandoffStdin launches an external native injector binary, delivers the
// marshaled HandoffPayload strictly via stdin (never argv or environment variables),
// scrubs all sensitive bytes immediately after writing, and returns stdout output.
func DeliverHandoffStdin(ctx context.Context, injectorPath string, args []string, payload *ams.HandoffPayload, runtimeDir string) ([]byte, error) {
	if strings.TrimSpace(injectorPath) == "" {
		return nil, errors.New("msf/driver: injector path is empty")
	}
	if payload == nil {
		return nil, errors.New("msf/driver: nil handoff payload")
	}
	raw, err := payload.MarshalZeroable()
	if err != nil {
		return nil, fmt.Errorf("msf/driver: marshal handoff: %w", err)
	}
	defer func() {
		ams.ZeroBytes(raw)
		payload.Zero()
	}()

	cmd := exec.CommandContext(ctx, injectorPath, args...)
	cmd.Env = sanitizeInjectorEnv(os.Environ(), runtimeDir)
	cmd.Stdin = bytes.NewReader(raw)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &limitedBuffer{buf: &stdout, max: 64 * 1024}
	cmd.Stderr = &limitedBuffer{buf: &stderr, max: 64 * 1024}
	if err := cmd.Run(); err != nil {
		errText := strings.TrimSpace(stderr.String())
		if errText == "" {
			errText = strings.TrimSpace(stdout.String())
		}
		if errText != "" {
			return nil, fmt.Errorf("msf/driver: injector failed: %w (%s)", err, errText)
		}
		return nil, fmt.Errorf("msf/driver: injector failed: %w", err)
	}
	return stdout.Bytes(), nil
}

func sanitizeInjectorEnv(env []string, runtimeDir string) []string {
	cleanDir := strings.TrimSpace(runtimeDir)
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		key := kv
		if idx := strings.IndexByte(kv, '='); idx >= 0 {
			key = kv[:idx]
		}
		upper := strings.ToUpper(key)
		if strings.HasPrefix(upper, "BF_MSF_") {
			if upper == "BF_MSF_RUNTIME_DIR" && cleanDir == "" {
				out = append(out, kv)
			}
			continue
		}
		out = append(out, kv)
	}
	if cleanDir != "" {
		out = append(out, "BF_MSF_RUNTIME_DIR="+cleanDir)
	}
	return out
}

type limitedBuffer struct {
	buf *bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.buf.Len() < l.max {
		rem := l.max - l.buf.Len()
		if len(p) > rem {
			_, _ = l.buf.Write(p[:rem])
		} else {
			_, _ = l.buf.Write(p)
		}
	}
	return len(p), nil
}

func parseInjectorPID(out []byte) (int, error) {
	trimmed := strings.TrimSpace(string(out))
	if trimmed == "" {
		return 0, errors.New("injector produced empty stdout")
	}
	var obj struct {
		OK  *bool  `json:"ok"`
		PID int    `json:"pid"`
		Err string `json:"err"`
	}
	if err := json.Unmarshal([]byte(trimmed), &obj); err == nil {
		if obj.OK != nil && !*obj.OK {
			if obj.Err != "" {
				return 0, fmt.Errorf("injector reported error: %s", obj.Err)
			}
			return 0, errors.New("injector reported ok=false")
		}
		if obj.PID > 0 {
			return obj.PID, nil
		}
	}
	if pid, err := strconv.Atoi(trimmed); err == nil && pid > 0 {
		return pid, nil
	}
	return 0, fmt.Errorf("unable to parse spawned pid from injector output %q", trimmed)
}

func resolveHandoffRuntimeDir(cfg Config, handoff *ams.HandoffPayload) (string, error) {
	if dir := strings.TrimSpace(cfg.RuntimeDir); dir != "" {
		return dir, nil
	}
	if handoff != nil {
		if sp := strings.TrimSpace(handoff.SessionPath); sp != "" {
			// Handle both Windows and POSIX path separators cleanly across platforms.
			dir := filepath.Dir(sp)
			if dir == "." || dir == "" {
				if idx := strings.LastIndexAny(sp, `/\`); idx > 0 {
					dir = sp[:idx]
				}
			}
			if dir != "" && dir != "." {
				return dir, nil
			}
		}
	}
	return ams.EnsureSafeRuntimeDir("")
}

func buildSpawnInjectorArgs(cfg Config, handoff *ams.HandoffPayload, runtimeDir string) ([]string, error) {
	if handoff == nil || strings.TrimSpace(handoff.Nonce) == "" {
		return nil, errors.New("msf/driver: spawn handoff missing nonce")
	}
	rdir := strings.TrimSpace(runtimeDir)
	if rdir == "" {
		return nil, errors.New("msf/driver: spawn requires runtimeDir")
	}
	libPath := strings.TrimSpace(cfg.LibPath)
	if libPath == "" {
		return nil, errors.New("msf/driver: spawn requires LibPath")
	}
	exePath := strings.TrimSpace(cfg.QQPath)
	if exePath == "" {
		return nil, errors.New("msf/driver: spawn requires QQPath (--exe)")
	}
	return []string{
		"--mode", "spawn",
		"--stdin-handoff",
		"--exe", exePath,
		"--lib", libPath,
		"--runtime-dir", rdir,
		"--nonce", handoff.Nonce,
	}, nil
}

func buildAttachInjectorArgs(cfg Config, pid int, handoff *ams.HandoffPayload, runtimeDir string) ([]string, error) {
	if pid <= 0 {
		return nil, fmt.Errorf("msf/driver: attach requires positive pid, got %d", pid)
	}
	if handoff == nil || strings.TrimSpace(handoff.Nonce) == "" {
		return nil, errors.New("msf/driver: attach handoff missing nonce")
	}
	rdir := strings.TrimSpace(runtimeDir)
	if rdir == "" {
		return nil, errors.New("msf/driver: attach requires runtimeDir")
	}
	libPath := strings.TrimSpace(cfg.LibPath)
	if libPath == "" {
		return nil, errors.New("msf/driver: attach requires LibPath")
	}
	return []string{
		"--mode", "attach",
		"--pid", strconv.Itoa(pid),
		"--stdin-handoff",
		"--lib", libPath,
		"--runtime-dir", rdir,
		"--nonce", handoff.Nonce,
	}, nil
}

func (d *Driver) defaultSpawn(ctx context.Context, cfg Config, handoff *ams.HandoffPayload) (*SpawnResult, error) {
	if strings.TrimSpace(cfg.InjectorPath) == "" {
		return nil, errors.New("msf/driver: spawn requires InjectorPath or custom HostHooks.Spawn")
	}
	runtimeDir, err := resolveHandoffRuntimeDir(cfg, handoff)
	if err != nil {
		return nil, fmt.Errorf("msf/driver: resolve spawn runtimeDir: %w", err)
	}
	args, err := buildSpawnInjectorArgs(cfg, handoff, runtimeDir)
	if err != nil {
		return nil, err
	}
	gen := handoff.Gen
	out, err := DeliverHandoffStdin(ctx, cfg.InjectorPath, args, handoff, runtimeDir)
	if err != nil {
		return nil, err
	}
	pid, err := parseInjectorPID(out)
	if err != nil {
		return nil, err
	}
	res := &SpawnResult{PID: pid}
	if runtimeDir != "" && ams.IsValidGenHex(gen) {
		waitCtx, cancel := context.WithTimeout(ctx, cfg.SessionWaitTimeout)
		defer cancel()
		var verify ams.VerifyAliveFunc
		if d.hooks != nil {
			verify = d.hooks.VerifyAlive
		}
		if rec, werr := ams.WaitForSessionByGen(waitCtx, runtimeDir, gen, verify, cfg.SessionPollInterval); werr == nil && rec != nil {
			res.Session = rec
		}
	}
	return res, nil
}

func normalizeWindowsPathForCompare(p string) string {
	s := strings.TrimSpace(p)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, `\`, "/")
	s = path.Clean(s)
	if len(s) > 1 && !(len(s) == 3 && s[1] == ':' && s[2] == '/') {
		s = strings.TrimRight(s, "/")
	}
	return s
}

func sameWindowsPath(a, b string) bool {
	na := normalizeWindowsPathForCompare(a)
	nb := normalizeWindowsPathForCompare(b)
	return na != "" && nb != "" && strings.EqualFold(na, nb)
}

func validateWindowsAttachRuntimeDir(goos, explicitRuntimeDir, defaultRuntimeDir string) error {
	if goos != "windows" {
		return nil
	}
	explicit := strings.TrimSpace(explicitRuntimeDir)
	if explicit == "" {
		return nil
	}
	def := strings.TrimSpace(defaultRuntimeDir)
	if def != "" && sameWindowsPath(explicit, def) {
		return nil
	}
	return fmt.Errorf(
		"%w: custom=%q default=%q; on Windows the injected bridge DLL in an already-running external QQ process reads %%LOCALAPPDATA%%\\BreezeFlow\\msf (or the target process's own BF_MSF_RUNTIME_DIR), so writing handoff to a different directory will time out; leave RuntimeDir empty (use default %q) or use mode=\"spawn\" so BreezeFlow propagates BF_MSF_RUNTIME_DIR",
		ErrWindowsAttachCustomRuntimeDir, explicit, def, def,
	)
}

func (d *Driver) defaultAttach(ctx context.Context, cfg Config, pid int, handoff *ams.HandoffPayload) (*HandoffResult, error) {
	if strings.TrimSpace(cfg.InjectorPath) == "" {
		return nil, errors.New("msf/driver: attach requires InjectorPath or custom HostHooks.Attach")
	}
	if pid > 0 && int64(pid) != d.lastSpawnedPID.Load() {
		if err := validateWindowsAttachRuntimeDir(runtime.GOOS, cfg.RuntimeDir, ams.DefaultRuntimeDir()); err != nil {
			return nil, err
		}
	}
	runtimeDir, err := resolveHandoffRuntimeDir(cfg, handoff)
	if err != nil {
		return nil, fmt.Errorf("msf/driver: resolve attach runtimeDir: %w", err)
	}
	args, err := buildAttachInjectorArgs(cfg, pid, handoff, runtimeDir)
	if err != nil {
		return nil, err
	}
	gen := handoff.Gen
	if _, err := DeliverHandoffStdin(ctx, cfg.InjectorPath, args, handoff, runtimeDir); err != nil {
		return nil, err
	}
	waitCtx, cancel := context.WithTimeout(ctx, cfg.SessionWaitTimeout)
	defer cancel()
	var verify ams.VerifyAliveFunc
	if d.hooks != nil {
		verify = d.hooks.VerifyAlive
	}
	rec, err := ams.WaitForSessionByGen(waitCtx, runtimeDir, gen, verify, cfg.SessionPollInterval)
	if err != nil {
		return nil, fmt.Errorf("msf/driver: wait for session gen=%s: %w", gen, err)
	}
	return &HandoffResult{
		PID:     int(rec.PID),
		Gen:     rec.Gen,
		Session: rec,
	}, nil
}

func archFromPlatform(p abi.Platform) string {
	switch p {
	case abi.PlatformWinARM64, abi.PlatformLinuxARM64:
		return "arm64"
	case abi.PlatformWinX64, abi.PlatformLinuxX64:
		return "x64"
	}
	if runtime.GOARCH == "arm64" {
		return "arm64"
	}
	return "x64"
}
