package manager

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"obrt/internal/bridge/qqsrc"
	"obrt/internal/host/qq"
	"obrt/internal/model"
	"obrt/internal/msf/driver"
	"obrt/internal/obs"
	"obrt/internal/onebot"
	"obrt/internal/protocol"
	"obrt/internal/protocol/wire"
	"obrt/internal/qzone"
	"obrt/internal/runtimeinfo"
	"obrt/internal/session"
	"obrt/internal/store"
	"obrt/internal/transport"
	"obrt/internal/ui"
)

// MSFSourceConfig configures the native MSF direct-connect source
// (Kind == "msf"). Optional and omitted from obrt.json for non-msf instances.
type MSFSourceConfig struct {
	CompatPath          string
	WrapperPath         string
	WrapperSHA256       string
	InjectorPath        string
	BridgeLibPath       string
	RuntimeDir          string
	PipePrefix          string
	QQVersion           string
	AllowUnverified     bool
	AllowExpSend        bool
	HotAttach           *bool
	DetachOnStop        *bool
	ReconnectTimeoutMs  int
	HeartbeatMs         int
	StableOnlineResetMs int
	CtrlEndpoint        string
	RecvEndpoint        string
	AuthTokenHex        string
	GenHex              string

	// Hooks overrides driver side-effect hooks (for deterministic tests).
	// Never serialized to configuration.
	Hooks *driver.HostHooks
}

type SourceConfig struct {
	Kind          string // tcp | unix | stdio | fake | qq | msf
	Addr          string
	MaxFrameBytes int
	// QQ host bridge options (Kind=qq). Windows path: process inject; Linux
	// path: the LD_PRELOAD bridge dials SessionAddr.
	ProcessName string
	DLLPath     string
	PipeName    string
	QQPath      string
	// AutoInject enables automatic QQ discovery/launch/injection on startup.
	// False leaves the source dormant for explicit panel actions.
	AutoInject bool
	// InjectMode is auto (reuse/attach/spawn), explicit spawn/attach, or
	// external (Linux LD_PRELOAD bridge).
	InjectMode  string
	SessionAddr string
	PID         uint32
	MSF         *MSFSourceConfig
}

type HTTPConfig struct {
	Enabled     bool
	Host        string
	Port        int
	Path        string
	AccessToken string
	MaxBody     int64
}

type WSConfig struct {
	Enabled     bool
	Host        string
	Port        int
	Path        string
	AccessToken string
	Role        string
	MaxPayload  int64
}

type QzoneConfig struct {
	Enabled        bool
	RequestTimeout time.Duration
	CredentialTTL  time.Duration
	PollEnabled    bool
	PollInterval   time.Duration
}

type Config struct {
	// QRPage serves the loopback login page for this run; it closes after login.
	QRPage              bool
	Qzone               QzoneConfig
	ID                  string
	Enabled             bool
	Source              SourceConfig
	UIN                 int64
	Nickname            string
	HTTP                HTTPConfig
	WS                  WSConfig
	MessageFormat       string
	ReportSelf          bool
	RouteStatusCommands bool
	CommandTimeout      time.Duration
	StorePath           string
	AppVersion          string
	MCPEnabled          bool
	UISendScript        string // qq-kind: UIA sender script path
	// Servers lists the extra adapters a user added; HTTP and WS above stay as
	// the two primary slots created from configuration.
	Servers []ui.ServerSpec
	// DataDir roots the on-disk state this instance owns, media cache included.
	DataDir    string
	ConfigPath string
}

type instance struct {
	cfg Config
	log *obs.Logger

	mu  sync.RWMutex
	st  store.Store
	eng *onebot.Engine
	lnk *link
	// qqlnk is the capture-pipe bridge. For a qq-kind source it is also the send
	// path, because the message service is reachable over that same pipe.
	qqlnk *qqLink
	// msflnk is the native MSF direct-connect driver bridge (Kind == "msf").
	msflnk *msfLink
	http   *transport.HTTPServer
	ws     *transport.WSServer
	// servers is the adapter collection; http and ws above are the two entries
	// created from configuration, kept for compatibility.
	servers []*serverEntry
	ep      session.Endpoint
	sup     *session.Supervisor

	cancel        context.CancelFunc
	runtimeCtx    context.Context
	captureCancel context.CancelFunc
	wg            sync.WaitGroup
	captureWG     sync.WaitGroup
	startedAt     time.Time
	errs          []string
	running       bool
}

func newInstance(cfg Config, log *obs.Logger) (*instance, error) {
	if cfg.ID == "" {
		return nil, fmt.Errorf("manager: instance id is required")
	}
	if cfg.MessageFormat == "" {
		cfg.MessageFormat = "array"
	}
	if cfg.Source.Kind == "" {
		cfg.Source.Kind = "tcp"
	}
	inst := &instance{cfg: cfg, log: log.Scope("instance").With("id", cfg.ID)}
	lnk := newLink(inst.log)
	inst.lnk = lnk

	st, err := store.Open(cfg.StorePath)
	if err != nil {
		return nil, err
	}
	inst.st = st
	// A qq-kind source is served by the capture bridge, so the bridge is also its
	// send path: session.getMsgService().sendMsg over the same pipe. The wire link
	// cannot serve it -- there is no wire connection, so every send would fail
	// with ErrOffline -- and the UIA sender is only a fallback for installs that
	// explicitly configure one.
	var host onebot.Host = lnk
	if cfg.Source.Kind == "qq" {
		q := newQQLink(nil, inst.log, inst.cfg.DataDir)
		inst.qqlnk = q
		host = q
		if uis := cfg.UISendScript; uis != "" {
			host = newUISender(uis)
		}
	} else if cfg.Source.Kind == "msf" {
		m := newMSFLink(cfg.Source, inst.log, inst.cfg.DataDir)
		inst.msflnk = m
		host = m
	}
	inst.eng = onebot.New(onebot.Config{
		InstanceID:          cfg.ID,
		MessageFormat:       cfg.MessageFormat,
		ReportSelfMessage:   cfg.ReportSelf,
		RouteStatusCommands: cfg.RouteStatusCommands,
		CommandTimeout:      cfg.CommandTimeout,
		AppVersion:          cfg.AppVersion,
		RuntimeInfo:         runtimeinfo.Provider{Version: cfg.AppVersion, Started: time.Now(), MCP: cfg.MCPEnabled}.Info,
	}, host, st, inst.log)
	// File segments reach a consumer over http, and the file-url actions answer
	// from the same cache, so the engine needs the resolver before Start.
	// Share the very cache the media HTTP server reads. A second instance would
	// archive an injected file into one index while the server looked in another,
	// which produced 404s for freshly materialised media.
	sharedCache := newMediaCache(cfg.DataDir)
	if inst.qqlnk != nil && inst.qqlnk.cache != nil {
		sharedCache = inst.qqlnk.cache
	} else if inst.msflnk != nil && inst.msflnk.cache != nil {
		sharedCache = inst.msflnk.cache
	}
	inst.eng.SetMediaURL(newMediaURLResolver(sharedCache))
	if inst.msflnk != nil {
		inst.eng.SetMediaInfo(inst.msflnk.MediaInfo)
		inst.eng.SetCacheCleaner(inst.msflnk.CleanCache)
	} else {
		inst.eng.SetMediaInfo(newMediaInfoResolver(sharedCache))
		inst.eng.SetCacheCleaner(newCacheCleaner(sharedCache, qq.TempDir))
	}
	if cfg.Qzone.Enabled && inst.qqlnk != nil {
		inst.eng.SetQzoneProvider(qzone.NewDynamic(&qzoneQQSource{link: inst.qqlnk, uin: cfg.UIN}, nil, "", cfg.Qzone.CredentialTTL))
	}

	if cfg.HTTP.Enabled {
		inst.http = transport.NewHTTP(transport.HTTPConfig{
			Host: cfg.HTTP.Host, Port: cfg.HTTP.Port, Path: cfg.HTTP.Path,
			AccessToken: cfg.HTTP.AccessToken, MaxBody: cfg.HTTP.MaxBody,
		}, inst.eng, inst.log)
		inst.servers = append(inst.servers, &serverEntry{
			spec: ui.ServerSpec{
				ID: "http", Kind: "http", Enabled: true,
				Host: cfg.HTTP.Host, Port: cfg.HTTP.Port, Path: cfg.HTTP.Path,
				Token: cfg.HTTP.AccessToken, MaxBody: cfg.HTTP.MaxBody, Name: "onebot-http",
				MessageFormat: cfg.MessageFormat,
			},
			status: "stopped", http: inst.http,
		})
	}
	if cfg.WS.Enabled {
		inst.ws = transport.NewWS(transport.WSConfig{
			Host: cfg.WS.Host, Port: cfg.WS.Port, Path: cfg.WS.Path,
			AccessToken: cfg.WS.AccessToken, Role: cfg.WS.Role, MaxPayload: cfg.WS.MaxPayload,
		}, inst.eng, inst.log)
		inst.servers = append(inst.servers, &serverEntry{
			spec: ui.ServerSpec{
				ID: "ws", Kind: "ws-server", Enabled: true, Role: cfg.WS.Role,
				Host: cfg.WS.Host, Port: cfg.WS.Port, Path: cfg.WS.Path,
				Token: cfg.WS.AccessToken, MaxPayload: cfg.WS.MaxPayload, Name: "onebot-ws",
				MessageFormat: cfg.MessageFormat,
			},
			status: "stopped", ws: inst.ws,
		})
	}
	for _, extra := range cfg.Servers {
		// The two primary slots were built above from onebot.http/onebot.ws and
		// carry the well-known ids "http" and "ws"; loading them again here would
		// register a duplicate listener. Every other entry -- including further
		// http/ws listeners -- is its own adapter and must be loaded, which is
		// what makes several consumers possible at once.
		if extra.ID == "http" || extra.ID == "ws" {
			continue
		}
		inst.servers = append(inst.servers, &serverEntry{
			spec: ui.ServerSpec{
				ID: extra.ID, Kind: extra.Kind, Role: extra.Role, Name: extra.Name,
				Host: extra.Host, Port: extra.Port, Path: extra.Path, Token: extra.Token,
				Suffix: extra.Suffix, Enabled: extra.Enabled, Target: extra.Target,
				RetrySecond: extra.RetrySecond, MessageFormat: extra.MessageFormat,
				Report: extra.Report, ReportURL: extra.ReportURL,
				MaxPayload: extra.MaxPayload, MaxBody: extra.MaxBody,
			},
			status: "stopped",
		})
	}
	return inst, nil
}

func (i *instance) Start(parent context.Context) error {
	i.mu.Lock()
	if i.running {
		i.mu.Unlock()
		return fmt.Errorf("manager: instance %q already running", i.cfg.ID)
	}
	i.running = true
	i.startedAt = time.Now()
	i.mu.Unlock()

	if i.http != nil {
		if err := i.http.Start(); err != nil {
			i.recordError(err)
			i.log.Warnf("http adapter down: %v", err)
		}
	}
	if i.ws != nil {
		if err := i.ws.Start(); err != nil {
			i.recordError(err)
			i.log.Warnf("ws adapter down: %v", err)
		}
	}
	// Keep the primary entries' status in step with their live servers: the
	// dedicated Start calls above own the lifecycle, the entries only mirror it.
	i.mu.Lock()
	for _, entry := range i.servers {
		if entry.http != nil {
			s := entry.http.Status()
			entry.status, entry.detail = s.Status, s.Detail
		} else if entry.ws != nil {
			s := entry.ws.Status()
			entry.status, entry.detail = s.Status, s.Detail
		}
	}
	i.mu.Unlock()
	// Extra user adapters from the config start here; AddServer/UpdateServer
	// handle their own start for runtime changes. Primary http/ws entries carry
	// their live server in the entry itself and are started above — skip them.
	i.mu.RLock()
	extraServers := append([]*serverEntry(nil), i.servers...)
	i.mu.RUnlock()
	for _, entry := range extraServers {
		i.mu.RLock()
		shouldStart := entry.spec.Enabled && entry.status == "stopped" &&
			entry.http == nil && entry.ws == nil && entry.wsClient == nil && entry.webhook == nil
		i.mu.RUnlock()
		if shouldStart {
			if err := startServer(i, entry); err != nil {
				i.recordError(err)
				i.log.Warnf("adapter %s down: %v", entry.spec.ID, err)
			}
		}
	}

	if i.cfg.UIN > 0 {
		i.eng.SetLogin(i.cfg.UIN, i.cfg.Nickname)
	}
	i.eng.Start()

	// autoInject=false keeps the control plane available without touching QQ.
	// The panel inject action temporarily enables the capture path for this run.
	if i.cfg.Source.Kind == "qq" && !i.cfg.Source.AutoInject && i.cfg.Source.InjectMode != "external" {
		i.mu.Lock()
		ctx, cancel := context.WithCancel(context.Background())
		i.cancel = cancel
		i.runtimeCtx = ctx
		i.mu.Unlock()
		i.wg.Add(1)
		go func() {
			defer i.wg.Done()
			i.healthLoop(ctx)
		}()
		i.log.Infof("instance started source=qq autoInject=false; capture dormant")
		return nil
	}

	if i.cfg.Source.Kind == "msf" {
		_ = parent
		i.mu.Lock()
		ctx, cancel := context.WithCancel(context.Background())
		i.cancel = cancel
		i.runtimeCtx = ctx
		i.mu.Unlock()
		directEndpoint := i.cfg.Source.MSF != nil &&
			i.cfg.Source.MSF.CtrlEndpoint != "" && i.cfg.Source.MSF.RecvEndpoint != ""
		if !i.cfg.Source.AutoInject && i.cfg.Source.InjectMode != "external" && !directEndpoint {
			i.wg.Add(1)
			go func() {
				defer i.wg.Done()
				i.healthLoop(ctx)
			}()
			i.log.Infof("instance started source=msf autoInject=false; capture dormant")
			return nil
		}
		if err := i.startMSFCapture(ctx); err != nil {
			i.recordError(err)
			return err
		}
		i.wg.Add(1)
		go func() {
			defer i.wg.Done()
			i.healthLoop(ctx)
		}()
		i.log.Infof("instance started source=msf mode=%s http=%v ws=%v",
			i.cfg.Source.InjectMode, i.http != nil, i.ws != nil)
		return nil
	}

	ep, err := openEndpoint(i.cfg.Source, i.log)
	if err != nil {
		i.recordError(err)
		return err
	}
	i.ep = ep
	i.sup = session.NewSupervisor(ep, i.log)
	// The runtime must outlive whoever asked for it: an inject-style caller hands
	// over a short-lived ctx and cancels it on return, which would kill the event
	// watch one tick after the injection succeeded. Only Stop ends this instance.
	_ = parent
	ctx, cancel := context.WithCancel(context.Background())
	i.cancel = cancel
	i.runtimeCtx = ctx
	if i.cfg.Source.Kind == "qq" {
		if err := i.startQQCapture(ctx); err != nil {
			return err
		}
	} else {
		i.wg.Add(1)
		go func() {
			defer i.wg.Done()
			if rerr := i.sup.Run(ctx, i.handleConn); rerr != nil {
				i.recordError(rerr)
			}
		}()
	}
	i.wg.Add(1)
	go func() {
		defer i.wg.Done()
		i.healthLoop(ctx)
	}()
	i.log.Infof("instance started source=%s:%s http=%v ws=%v",
		i.cfg.Source.Kind, i.cfg.Source.Addr, i.http != nil, i.ws != nil)
	return nil
}

// startQQCapture creates the source once and starts its attach loop under ctx.
// It is called at startup only when autoInject is enabled and by the panel's
// explicit inject action for dormant QQ instances.
func (i *instance) startQQCapture(ctx context.Context) error {
	i.mu.Lock()
	if i.captureCancel != nil {
		i.mu.Unlock()
		return nil
	}
	if i.runtimeCtx != nil && i.runtimeCtx.Err() != nil {
		i.mu.Unlock()
		return fmt.Errorf("manager: QQ capture runtime is stopping")
	}
	if i.runtimeCtx != nil {
		ctx = i.runtimeCtx
	}
	if i.ep == nil {
		ep, err := openEndpoint(i.cfg.Source, i.log)
		if err != nil {
			i.mu.Unlock()
			return err
		}
		i.ep = ep
	}
	lnk := i.qqlnk
	if lnk == nil {
		lnk = newQQLink(i.ep, i.log, i.cfg.DataDir)
		i.qqlnk = lnk
	}
	lnk.SetSource(i.ep)
	lnk.SetQRPage(i.cfg.QRPage)
	lnk.SetSelfUIN(i.cfg.UIN)
	lnk.SetSelfIdentity(i.cfg.UIN, i.cfg.Nickname)
	lnk.SetIdentitySink(func(id qqsrc.Identity) {
		if id.UIN <= 0 {
			return
		}
		nick := id.Nickname
		if nick == "" {
			if cur, curNick := i.eng.Identity(); cur == id.UIN {
				nick = curNick
			}
		}
		if cur, curNick := i.eng.Identity(); cur == id.UIN && curNick == nick {
			return
		}
		i.eng.SetLogin(id.UIN, nick)
		if err := persistAccountAt(i.cfg.ConfigPath, i.cfg.ID, id.UIN, nick); err != nil && i.log != nil {
			i.log.Warnf("persist identity: %v", err)
		}
		if i.log != nil {
			i.log.Infof("capture identity uin=%d nick=%q", id.UIN, nick)
		}
	})
	captureCtx, cancel := context.WithCancel(ctx)
	i.captureCancel = cancel
	i.mu.Unlock()

	i.captureWG.Add(1)
	go func() {
		defer i.captureWG.Done()
		defer func() {
			if i.ep != nil {
				_ = i.ep.Close()
			}
			i.mu.Lock()
			i.captureCancel = nil
			i.ep = nil
			i.cfg.Source.PID = 0
			i.mu.Unlock()
			lnk.SetAttachedPID(0)
			i.eng.SetOnline(false)
		}()
		i.eng.SetOnline(true)
		emit := func(ev model.Event) {
			if line := lnk.FeedLine(ev); line != "" {
				i.log.Raw(line)
			}
			i.eng.Event(ev)
		}
		if rerr := lnk.Run(captureCtx, emit); rerr != nil && captureCtx.Err() == nil {
			i.recordError(rerr)
			i.log.Warnf("capture bridge stopped: %v; scan and inject from the panel to reconnect", rerr)
		}
	}()
	return nil
}

// StopQQCapture stops only the client link. API/UI servers and the OneBot engine
// remain alive, so the panel can rescan after QQ exits and attach a new PID.
func (i *instance) StopQQCapture(ctx context.Context) error {
	i.mu.Lock()
	cancel := i.captureCancel
	ep := i.ep
	i.captureCancel = nil
	i.ep = nil
	i.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if ep != nil {
		_ = ep.Close()
	}
	if i.qqlnk != nil {
		i.qqlnk.SetAttachedPID(0)
	}
	if cancel != nil {
		wait := make(chan struct{})
		go func() { i.captureWG.Wait(); close(wait) }()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wait:
		}
	}
	return nil
}

// startMSFCapture wires event/state/identity sinks onto the MSF link and starts
// its native direct-connect driver FSM under ctx.
func (i *instance) startMSFCapture(ctx context.Context) error {
	i.mu.Lock()
	if i.runtimeCtx != nil && i.runtimeCtx.Err() != nil {
		i.mu.Unlock()
		return fmt.Errorf("manager: MSF capture runtime is stopping")
	}
	if i.runtimeCtx != nil {
		ctx = i.runtimeCtx
	}
	lnk := i.msflnk
	if lnk == nil {
		lnk = newMSFLink(i.cfg.Source, i.log, i.cfg.DataDir)
		i.msflnk = lnk
	} else {
		lnk.SetSource(i.cfg.Source)
	}
	lnk.SetEventSink(func(ev model.Event) {
		i.eng.Event(ev)
	})
	lnk.SetIdentitySink(func(id qqsrc.Identity) {
		if id.UIN <= 0 {
			return
		}
		nick := id.Nickname
		if nick == "" {
			if cur, curNick := i.eng.Identity(); cur == id.UIN {
				nick = curNick
			}
		}
		if cur, curNick := i.eng.Identity(); cur == id.UIN && curNick == nick {
			return
		}
		i.eng.SetLogin(id.UIN, nick)
		if i.cfg.ConfigPath != "" {
			if _, statErr := os.Stat(i.cfg.ConfigPath); statErr == nil {
				if err := persistAccountAt(i.cfg.ConfigPath, i.cfg.ID, id.UIN, nick); err != nil && i.log != nil {
					i.log.Warnf("persist identity: %v", err)
				}
			}
		}
		if i.log != nil {
			i.log.Infof("msf identity uin=%d nick=%q", id.UIN, nick)
		}
	})
	lnk.SetStateSink(func(online bool, uin int64, nick string) {
		if uin > 0 {
			curUIN, curNick := i.eng.Identity()
			resolvedNick := nick
			if resolvedNick == "" && curUIN == uin {
				resolvedNick = curNick
			}
			if curUIN != uin || resolvedNick != curNick {
				i.eng.SetLogin(uin, resolvedNick)
			}
		}
		i.eng.SetOnline(online)
	})
	i.mu.Unlock()

	return lnk.Start(ctx)
}

// StopMSFCapture stops only the native MSF driver link while keeping OneBot
// HTTP/WS servers and engine alive for panel re-attach.
func (i *instance) StopMSFCapture(ctx context.Context) error {
	i.mu.Lock()
	lnk := i.msflnk
	i.cfg.Source.PID = 0
	i.mu.Unlock()
	if lnk == nil {
		return nil
	}
	err := lnk.Stop(ctx)
	i.eng.SetOnline(false)
	return err
}

func (i *instance) Stop(ctx context.Context) error {
	i.mu.Lock()
	if !i.running {
		st := i.st
		i.st = nil
		i.mu.Unlock()
		if st != nil {
			return st.Close()
		}
		return nil
	}
	i.running = false
	cancel := i.cancel
	captureCancel := i.captureCancel
	i.captureCancel = nil
	servers := append([]*serverEntry(nil), i.servers...)
	i.mu.Unlock()

	if captureCancel != nil {
		captureCancel()
	}
	if cancel != nil {
		cancel()
	}
	if i.msflnk != nil {
		if err := i.msflnk.Stop(ctx); err != nil && i.log != nil {
			i.log.Warnf("msf driver stop: %v", err)
		}
	}
	i.eng.Stop()
	var stoppedPrimaryHTTP, stoppedPrimaryWS bool
	for _, entry := range servers {
		i.mu.RLock()
		if i.http != nil && entry.http == i.http {
			stoppedPrimaryHTTP = true
		}
		if i.ws != nil && entry.ws == i.ws {
			stoppedPrimaryWS = true
		}
		i.mu.RUnlock()
		stopServer(i, entry)
	}
	if i.http != nil && !stoppedPrimaryHTTP {
		_ = i.http.Stop(ctx)
	}
	if i.ws != nil && !stoppedPrimaryWS {
		_ = i.ws.Stop(ctx)
	}
	if i.ep != nil {
		_ = i.ep.Close()
	}
	i.lnk.detach()
	i.wg.Wait()
	if i.st != nil {
		_ = i.st.Close()
	}
	i.log.Infof("instance stopped")
	return nil
}

func (i *instance) handleConn(ctx context.Context, conn session.Conn) error {
	i.lnk.attach(conn)
	defer func() {
		i.lnk.detach()
		i.eng.SetOnline(false)
	}()

	dec := protocol.NewDecoder(conn.ReadFrame, i.log)
	dec.SetAckHandler(i.lnk.deliver)
	dec.SetHelloHandler(func(h wire.Hello) {
		if i.cfg.UIN > 0 && h.UIN > 0 && h.UIN != i.cfg.UIN {
			i.log.Warnf("hello uin %d does not match bound %d", h.UIN, i.cfg.UIN)
			return
		}
		// The hook's hello is a liveness signal, not an identity source: the Linux
		// module reports uin 0 and a placeholder nickname because it never reads
		// the account. Applying those verbatim wiped the configured account and
		// left the panel showing "not injected" until a self-sent message happened
		// to teach it the real name. Only a real value may overwrite.
		if h.UIN > 0 {
			curUIN, curNick := i.eng.Identity()
			nick := curNick
			if h.Nickname != "" && h.Nickname != "breeze-linux" {
				nick = h.Nickname
			}
			if curUIN != h.UIN || nick != curNick {
				i.eng.SetLogin(h.UIN, nick)
			}
		}
		i.eng.SetOnline(true)
		// The hello frame carries the pid of the process holding the module, which
		// is what lets the panel report a real injected process on a platform
		// whose transport cannot be probed for one.
		if h.PID > 0 {
			i.qqlnk.SetAttachedPID(h.PID)
		}
		// A hello carrying an account means the client is already logged in, so
		// the login page has nothing left to do. A non-qq source has no link.
		if h.UIN > 0 && i.qqlnk != nil {
			i.qqlnk.MarkLoginSucceeded()
		}
	})

	for {
		if ctx.Err() != nil {
			return nil
		}
		ev, _, err := dec.NextEvent()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		i.lnk.touch()
		i.eng.Event(ev)
	}
}

func (i *instance) healthLoop(ctx context.Context) {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if i.cfg.Source.Kind != "qq" && i.cfg.Source.Kind != "msf" && !i.lnk.healthyNow() && i.eng.Status().Online {
				i.log.Warnf("session unhealthy, marking offline")
				i.eng.SetOnline(false)
			}
		}
	}
}

func (i *instance) recordError(err error) {
	if err == nil {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	i.errs = append(i.errs, err.Error())
	if len(i.errs) > 3 {
		i.errs = i.errs[len(i.errs)-3:]
	}
}

// avatarVersion reports the cache file's modification time, which changes when a
// new picture is downloaded; the panel uses it as the image URL version.
func (i *instance) avatarVersion(uin int64) int64 {
	if uin <= 0 || i.cfg.DataDir == "" {
		return 0
	}
	path := filepath.Join(i.cfg.DataDir, "avatar", strconv.FormatInt(uin, 10)+".png")
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return st.ModTime().Unix()
}

func (i *instance) view() ui.InstanceView {
	st := i.eng.Status()
	stats := i.eng.Stats()
	login := i.eng.Login()
	adapters := make([]ui.AdapterView, 0, 2)
	// The configured HTTP/WS slots also live in servers, so the same adapter
	// would otherwise be listed twice; collapse on kind+name.
	seenAdapter := make(map[string]bool, 4)
	addAdapter := func(v ui.AdapterView) {
		// One adapter can be reported under two kinds (ws vs ws-server, the
		// primary slot versus the same server in the list), so the display name
		// is the identity that matters here.
		key := v.Name
		if key == "" {
			key = v.Kind
		}
		if seenAdapter[key] {
			return
		}
		seenAdapter[key] = true
		adapters = append(adapters, v)
	}
	addStatus := func(s transport.AdapterStatus) {
		addAdapter(ui.AdapterView{Kind: s.Kind, Name: s.Name, Status: s.Status, Detail: s.Detail})
	}
	if i.http != nil {
		addStatus(i.http.Status())
	}
	if i.ws != nil {
		addStatus(i.ws.Status())
	}
	i.mu.RLock()
	for _, entry := range i.servers {
		status, detail := entryLiveStatus(entry)
		addAdapter(ui.AdapterView{Kind: entry.spec.Kind, Name: entry.spec.Name, Status: status, Detail: detail})
	}
	errs := append([]string(nil), i.errs...)
	running := i.running
	i.mu.RUnlock()
	uin := login.UIN
	if uin == 0 {
		uin = i.cfg.UIN
	}
	sourceDesc := i.cfg.Source.Kind + ":" + i.cfg.Source.Addr
	if i.cfg.Source.Kind == "msf" {
		if i.msflnk != nil {
			sourceDesc = "msf:" + i.msflnk.Status().Phase.String()
		} else {
			sourceDesc = "msf"
		}
	}
	return ui.InstanceView{
		ID: i.cfg.ID, Enabled: running, UIN: uin, Nickname: login.Nickname,
		AvatarVersion: i.avatarVersion(uin),
		Online:        st.Online, Good: st.Good, UptimeSec: st.Time,
		Source:   sourceDesc,
		HTTPPort: i.portOf(i.http), WSPort: i.portOfWS(),
		MessageFormat: i.cfg.MessageFormat,
		Adapters:      adapters,
		EventsIn:      stats.EventsIn, EventsOut: stats.EventsOut,
		Actions: stats.Actions, Failed: stats.ActionFailed, Subscribers: stats.Subscribers,
		RecentErrors: errs,
	}
}

func (i *instance) portOf(h *transport.HTTPServer) int {
	if h == nil {
		return 0
	}
	return i.cfg.HTTP.Port
}

func (i *instance) portOfWS() int {
	if i.ws != nil {
		return i.cfg.WS.Port
	}
	// The top-level ws slot may be disabled when a ws entry lives in servers
	// instead; the panel still needs a port to show, so fall back to the first
	// enabled websocket entry.
	for _, s := range i.cfg.Servers {
		if !s.Enabled || s.Port <= 0 {
			continue
		}
		if strings.Contains(strings.ToLower(s.Kind), "ws") {
			return s.Port
		}
	}
	return 0
}

func (i *instance) actionRaw(ctx context.Context, raw []byte) map[string]any {
	res := i.eng.ExecuteJSON(ctx, raw)
	out := map[string]any{"status": res.Status, "retcode": res.Retcode, "data": res.Data}
	if res.Wording != "" {
		out["wording"] = res.Wording
	}
	return out
}

func (i *instance) msgID(ev model.Event) int32 { return ev.MessageID() }

// failuresOf converts the engine breakdown into the panel's shape.
func failuresOf(src []onebot.ActionFailure) []ui.ActionFailureView {
	if len(src) == 0 {
		return nil
	}
	out := make([]ui.ActionFailureView, 0, len(src))
	for _, r := range src {
		out = append(out, ui.ActionFailureView{Action: r.Action, Count: r.Count,
			Retcode: r.Retcode, Wording: r.Wording})
	}
	return out
}
