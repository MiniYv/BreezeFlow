package boot

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"obrt/internal/boot/config"
	"obrt/internal/host/qq"
	"obrt/internal/manager"
	"obrt/internal/obs"
	"obrt/internal/ui"
	"obrt/internal/uiapi"
)

type Options struct {
	ConfigPath string
	OpenUI     bool
	LogLevel   string
	Version    string
	// UIN binds an account from the command line and persists it, so a fresh
	// deployment never needs the config edited by hand.
	UIN int64
	// QRPage opens the loopback login page for this run only.
	QRPage bool
}

type App struct {
	// QRPage serves the loopback login page for this run.
	QRPage  bool
	Cfg     *FileConfig
	Log     *obs.Logger
	Manager *manager.Manager
	Web     *uiapi.Server

	cfgPath string
	version string
}

func Assemble(opts Options) (*App, error) {
	// Config files live under config/: ensure defaults and migrate a legacy
	// root obrt.json before any component reads the config path.
	paths, err := config.Resolve(opts.ConfigPath)
	if err != nil {
		return nil, err
	}
	ensureResult, err := config.Ensure(paths)
	if err != nil {
		return nil, err
	}
	permCfg, err := config.LoadPermissions(paths.Permissions)
	if err != nil {
		return nil, err
	}
	if _, err := config.LoadCache(paths.Cache); err != nil {
		return nil, err
	}
	cfgPath := paths.Obrt
	cfg, err := config.LoadView(paths)
	if err != nil {
		return nil, err
	}
	cfg.NormalizePermissionBindings(permCfg.Groups)
	if opts.LogLevel != "" {
		cfg.Log.Level = opts.LogLevel
	}
	// The configuration names the release it belongs to; the binary version is
	// only a fallback, so a deployed config can be bumped without a rebuild.
	version := opts.Version
	if cfg.Version != "" {
		version = cfg.Version
	}
	dataDir := cfg.DataDir
	if dataDir == "" {
		dataDir = "data"
	}
	level, _ := obs.ParseLevel(cfg.Log.Level)
	// The file sink is opened after the data dir is known: the default log path
	// lives inside it. Console and panel keep working if the file cannot be opened.
	logPath := cfg.Log.File
	if logPath == "" {
		logPath = filepath.Join(dataDir, "obrtd.log")
	}
	log := obs.NewWithFile(level, cfg.Log.RingSize, os.Stdout, logPath)
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("boot: create data dir: %w", err)
	}
	// A migrated account keeps its cookies and friend caches: relocate the bolt
	// files an id change orphaned under the old name (qq -> qq-<uin>).
	for _, mv := range ensureResult.StoreMoves {
		from, to := mv.From, mv.To
		if from == to {
			continue
		}
		if _, statErr := os.Stat(from); statErr != nil {
			continue // no old file, e.g. first boot or already moved
		}
		if _, statErr := os.Stat(to); statErr == nil {
			continue // already moved, e.g. an idempotent re-run
		}
		if rerr := os.Rename(from, to); rerr != nil {
			return nil, fmt.Errorf("boot: move store %s -> %s: %w", from, to, rerr)
		}
	}
	// Keep the hook module's log inside our own data dir: its default is next to
	// the client executable, and writing there would modify the client install.
	// The spawned client inherits this environment.
	v8Dir, absErr := filepath.Abs(filepath.Join(dataDir, "v8"))
	if absErr == nil {
		if err := os.MkdirAll(v8Dir, 0o755); err == nil {
			_ = os.Setenv("BF_V8_DIR", v8Dir)
		}
	}
	// The QQ host keeps its runtime files under the same data directory; a failure
	// here is fatal because the goq bridge cannot attach without it.
	if err := qq.InitPaths(dataDir); err != nil {
		return nil, err
	}

	mgr := manager.New(log, dataDir, version)
	mgr.SetConfigPath(cfgPath)
	// Discovery registers what it finds and loads it live, so the panel shows a
	// new account immediately. Deleting an unwanted one is a panel action.
	mgr.SetAccountRegistrar(func(uin int64, nickname, profileDir string) error {
		acc, created, err := config.UpsertAccount(paths, uin, nickname, profileDir)
		if err != nil {
			return err
		}
		if created {
			if inst, lerr := config.LoadInstanceFile(paths.InstanceFile(acc.InstanceID)); lerr == nil {
				mcfg := managerConfigFor(*inst, profileDir, version, cfgPath, opts.QRPage, cfg.WebUI.MCPEnabled)
				if aerr := mgr.AddInstanceFromConfig(context.Background(), mcfg); aerr != nil {
					log.Warnf("load discovered instance %s: %v", acc.InstanceID, aerr)
				}
			}
		}
		return nil
	})
	// Explicit add (panel / CLI) may create a brand new instance file.
	mgr.SetExplicitAccountRegistrar(func(uin int64, nickname, profileDir string) error {
		acc, created, err := config.UpsertAccount(paths, uin, nickname, profileDir)
		if err != nil {
			return err
		}
		if created {
			// Newly discovered account: load it into the running manager so the
			// panel sees it immediately, without restarting the daemon.
			if inst, lerr := config.LoadInstanceFile(paths.InstanceFile(acc.InstanceID)); lerr == nil {
				mcfg := managerConfigFor(*inst, profileDir, version, cfgPath, opts.QRPage, cfg.WebUI.MCPEnabled)
				if aerr := mgr.AddInstanceFromConfig(context.Background(), mcfg); aerr != nil {
					log.Warnf("load discovered instance %s: %v", acc.InstanceID, aerr)
				}
			}
		}
		return nil
	})
	setAccountRemover := func(uin int64) error {
		reg, err := config.LoadRegistry(paths.Registry)
		if err != nil {
			return err
		}
		if reg.Remove(uin) {
			return config.SaveRegistry(paths.Registry, reg)
		}
		return nil
	}
	mgr.SetAccountRemover(setAccountRemover)

	// config/obrt.json owns the MCP group binding; sync it into the runtime store.
	if err := mgr.SetMCPPermissionGroup(cfg.WebUI.MCPPermissionGroupID); err != nil {
		log.Warnf("mcp permission group %q rejected: %v", cfg.WebUI.MCPPermissionGroupID, err)
	}
	// A command-line account has to reach its own instance before the manager
	// builds it. Never stamp other accounts, and create the account when a fresh
	// install has no instance to bind yet (start.sh -uin on first boot).
	if opts.UIN > 0 {
		found := false
		legacyIdx := -1
		for i := range cfg.Instances {
			if cfg.Instances[i].Source.Kind != "qq" {
				continue
			}
			if cfg.Instances[i].Identity.UIN == opts.UIN {
				found = true
				break
			}
			if legacyIdx < 0 && (cfg.Instances[i].Identity.UIN == 0 || cfg.Instances[i].ID == "qq") {
				legacyIdx = i
			}
		}
		if !found && legacyIdx >= 0 {
			cfg.Instances[legacyIdx].Identity.UIN = opts.UIN
			found = true
		}
		if !found {
			if acc, created, uerr := config.UpsertAccount(paths, opts.UIN, "", ""); uerr != nil {
				log.Warnf("create account %d: %v", opts.UIN, uerr)
			} else {
				if created {
					// Explicit CLI bind: this account is meant to start/inject
					// (QR login flow), unlike auto-discovered accounts.
					if inst, lerr := config.LoadInstanceFile(paths.InstanceFile(acc.InstanceID)); lerr == nil {
						inst.Source.AutoInject = true
						_ = config.SaveInstanceFile(paths.InstanceFile(acc.InstanceID), inst)
					}
				}
				if reloaded, lerr := config.LoadView(paths); lerr == nil {
					cfg.Instances = reloaded.Instances
				}
			}
		}
	}
	app := &App{Cfg: cfg, Log: log, Manager: mgr, cfgPath: cfgPath, version: version, QRPage: opts.QRPage}

	// Resolve the shared secret up front: the Web UI and API guard themselves
	// with it.
	token, custom, err := ensureToken(dataDir, cfg.WebUI.Token, cfgPath)
	if err != nil {
		return nil, err
	}
	cfg.WebUI.Token = token
	cfg.WebUI.TokenCustom = custom
	// Temporary credentials rotate every boot; log only that they were minted.
	// Permanent credentials stay encrypted in configuration and are never echoed.
	if !custom {
		app.Log.Infof("temporary token generated")
	}

	// The UI is optional: without it this is a pure OneBot endpoint, which is the
	// default because the protocol layer is what is being built.
	if cfg.WebUI.Enabled {
		mcpToken := cfg.WebUI.MCPToken
		if mcpToken != "" && isHexBlock(mcpToken) {
			mcpToken, err = decryptTokenAny(mcpToken, dataDir)
			if err != nil {
				return nil, fmt.Errorf("boot: decrypt MCP token: %w", err)
			}
		}
		app.Web = uiapi.New(uiapi.Config{
			Host: cfg.WebUI.Host, Port: cfg.WebUI.Port, Token: token, Version: version,
			DataDir:    dataDir,
			ConfigPath: cfgPath,
			MCPEnabled: cfg.WebUI.MCPEnabled,
			MCPToken:   mcpToken,
			Portal: uiapi.PortalConfig{
				Enabled:          cfg.Portal.Enabled,
				Endpoint:         cfg.Portal.Endpoint,
				APIKey:           cfg.Portal.APIKey,
				TimeoutSec:       cfg.Portal.TimeoutSec,
				TicketsEnabled:   cfg.Portal.TicketsEnabled,
				CommunityEnabled: cfg.Portal.CommunityEnabled,
			},
			SetMCPToken: func(next string) error {
				if len(next) > 0 && tokenPolicy(next) != nil {
					return tokenPolicy(next)
				}
				if err := storeConfigMCPToken(cfgPath, dataDir, next); err != nil {
					return err
				}
				return nil
			},
			SetMCPEnabled: func(enabled bool) error {
				if err := storeConfigMCPEnabled(cfgPath, enabled); err != nil {
					return err
				}
				cfg.WebUI.MCPEnabled = enabled
				return nil
			},
			// The settings page may swap the panel secret at runtime. An empty value
			// clears the stored one so the next start mints a temporary token again.
			SetToken: func(next string) error {
				if next == "" {
					return storeConfigToken(cfgPath, dataDir, "")
				}
				if err := tokenPolicy(next); err != nil {
					return err
				}
				if err := saveToken(dataDir, next); err != nil {
					return err
				}
				if err := storeConfigToken(cfgPath, dataDir, next); err != nil {
					return err
				}
				app.Web.AdoptToken(next)
				return nil
			},
		}, mgr, log)
	}
	return app, nil
}

func (a *App) Start(ctx context.Context) error {
	// Accounts added by hand (uin only) carry no profileDir; fill it from the
	// registry so multi-account injection still pins the right QQ process.
	var reg *config.Registry
	if paths, perr := config.Resolve(a.cfgPath); perr == nil {
		reg, _ = config.LoadRegistry(paths.Registry)
	}
	cfgs := make([]manager.Config, 0, len(a.Cfg.Instances))
	for _, inst := range a.Cfg.Instances {
		profileDir := inst.Source.ProfileDir
		if profileDir == "" && inst.Source.Kind == "qq" && inst.Identity.UIN > 0 && reg != nil {
			if acc, ok := reg.FindByUIN(inst.Identity.UIN); ok {
				profileDir = acc.ProfileDir
			}
		}
		cfgs = append(cfgs, managerConfigFor(inst, profileDir, a.version, a.cfgPath, a.QRPage, a.Cfg.WebUI.MCPEnabled))
	}
	for _, err := range a.Manager.Load(ctx, cfgs) {
		a.Log.Warnf("instance load failed: %v", err)
	}
	// The UI is optional; when it is disabled nothing listens on its port.
	if a.Web != nil {
		if err := a.Web.Start(); err != nil {
			a.Log.Warnf("webui failed to start: %v", err)
			return err
		}
		// A headless host has no desktop to show this on, so print every address it
		// can be reached at rather than only the configured one.
		logPanelAddrs(a.Log, a.Web.BindHost(), a.Web.BindPort())
	}
	return nil
}

// managerConfigFor converts one loaded instance config into the manager's
// runtime config (also used when a newly discovered account is loaded live).
func managerConfigFor(inst config.InstanceConfig, profileDir, version, cfgPath string, qrPage, mcpEnabled bool) manager.Config {
	instanceConcurrency := inst.InstanceConcurrency
	return manager.Config{
		ID:      inst.ID,
		Enabled: inst.Enabled,
		Source: manager.SourceConfig{
			Kind: inst.Source.Kind, Addr: inst.Source.Addr, MaxFrameBytes: inst.Source.MaxFrameBytes,
			ProcessName: inst.Source.ProcessName, DLLPath: inst.Source.DLLPath,
			PipeName: inst.Source.PipeName, QQPath: inst.Source.QQPath, PID: inst.Source.PID,
			AutoInject: inst.Source.AutoInject, InjectMode: inst.Source.InjectMode, SessionAddr: inst.Source.SessionAddr,
			ProfileDir: profileDir, LoginMode: inst.Source.LoginMode, AutoLogin: inst.Source.AutoLogin,
		},
		UIN:      inst.Identity.UIN,
		QRPage:   qrPage,
		Nickname: inst.Identity.Nickname,
		Qzone: manager.QzoneConfig{
			Enabled:        inst.Qzone.Enabled,
			RequestTimeout: time.Duration(inst.Qzone.RequestTimeoutMs) * time.Millisecond,
			CredentialTTL:  time.Duration(inst.Qzone.CredentialTtlSec) * time.Second,
			PollEnabled:    inst.Qzone.PollEnabled,
			PollInterval:   time.Duration(inst.Qzone.PollIntervalSec) * time.Second,
		},
		HTTP: manager.HTTPConfig{
			Enabled: inst.OneBot.HTTP.Enabled, Host: inst.OneBot.HTTP.Host,
			Port: inst.OneBot.HTTP.Port, Path: inst.OneBot.HTTP.Path,
			AccessToken: inst.OneBot.HTTP.AccessToken, MaxBody: inst.OneBot.HTTP.MaxBody,
			PermissionGroupID: inst.OneBot.HTTP.PermissionGroupID,
			RateLimit:         inst.OneBot.HTTP.RateLimit,
			Concurrency:       inst.OneBot.HTTP.Concurrency,
		},
		WS: manager.WSConfig{
			Enabled: inst.OneBot.WS.Enabled, Host: inst.OneBot.WS.Host,
			Port: inst.OneBot.WS.Port, Path: inst.OneBot.WS.Path,
			AccessToken: inst.OneBot.WS.AccessToken, Role: inst.OneBot.WS.Role,
			MaxPayload:        inst.OneBot.WS.MaxPayload,
			PermissionGroupID: inst.OneBot.WS.PermissionGroupID,
			RateLimit:         inst.OneBot.WS.RateLimit,
			Concurrency:       inst.OneBot.WS.Concurrency,
		},
		Servers:             serversFromBoot(inst.OneBot.Servers),
		MessageFormat:       inst.OneBot.MessageFormat,
		ReportSelf:          inst.OneBot.ReportSelfMessage,
		RouteStatusCommands: inst.OneBot.RouteStatusCommands,
		CommandTimeout:      time.Duration(inst.OneBot.CommandTimeoutMs) * time.Millisecond,
		StorePath:           inst.Store.Path,
		AppVersion:          version,
		ConfigPath:          cfgPath,
		MCPEnabled:          mcpEnabled,
		UISendScript:        inst.Source.UISendScript,
		InstanceConcurrency: &instanceConcurrency,
	}
}

func (a *App) managerVersion() string {
	return a.version
}

func Run(ctx context.Context, opts Options) error {
	// Fail fast before touching the bolt store when another instance is alive.
	if err := acquireSingleInstance(); err != nil {
		return err
	}
	app, err := Assemble(opts)
	if err != nil {
		return err
	}
	// The banner goes to stdout before the logger takes over, and the first log
	// line confirms the logger itself came up.
	if opts.OpenUI {
		app.Cfg.WebUI.OpenBrowser = true
	}
	app.Log.Infof("日志管理初始化成功")
	if opts.UIN > 0 {
		app.Log.Infof("binding account %d from the command line", opts.UIN)
		if err := app.Manager.BindAccount(opts.UIN); err != nil {
			app.Log.Warnf("bind account: %v", err)
		}
	}
	if err := app.Start(ctx); err != nil {
		return err
	}
	startMemDiag(ctx, app.Log)
	if app.Web == nil {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		app.Manager.StopAll(shutdownCtx)
		app.Log.Infof("shutdown complete")
		return nil
	}
	if app.Cfg.WebUI.OpenBrowser {
		go func() {
			time.Sleep(300 * time.Millisecond)
			target := app.Web.URL()
			if tok := app.Web.Token(); tok != "" {
				target += "?token=" + url.QueryEscape(tok)
			}
			if err := openBrowser(target); err != nil {
				app.Log.Warnf("open browser failed: %v", err)
			}
		}()
	}
	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	app.Manager.StopAll(shutdownCtx)
	if err := app.Web.Stop(shutdownCtx); err != nil {
		app.Log.Warnf("webui stop: %v", err)
	}
	app.Log.Infof("shutdown complete")
	return nil
}

// tokenPolicy checks an operator-chosen token: at least 8 characters mixing
// upper, lower and a symbol, so a guessable word never guards the panel.
func tokenPolicy(token string) error {
	if len(token) < 8 {
		return fmt.Errorf("boot: webui.token must be at least 8 characters")
	}
	var hasUpper, hasLower, hasSpecial bool
	for _, r := range token {
		switch {
		case r >= 'A' && r <= 'Z':
			hasUpper = true
		case r >= 'a' && r <= 'z':
			hasLower = true
		case (r >= '0' && r <= '9') || r == ' ':
			// neutral: neither required nor forbidden
		default:
			hasSpecial = true
		}
	}
	if !hasUpper || !hasLower || !hasSpecial {
		return fmt.Errorf("boot: webui.token must mix upper case, lower case and a symbol")
	}
	return nil
}

// ensureToken resolves the panel secret. Configured tokens are permanent and
// encrypted; an empty setting creates a new temporary plaintext token each boot.
func ensureToken(dataDir, configured, cfgPath string) (string, bool, error) {
	if configured != "" {
		// A hex block is ciphertext: decrypt first and skip the plaintext
		// strength policy, which a cipher string cannot satisfy.
		if isHexBlock(configured) {
			if t, err := decryptTokenAny(configured, dataDir); err == nil && t != "" {
				// Re-seal under the stable scope so this migration happens once.
				if err := saveToken(dataDir, t); err != nil {
					return "", false, fmt.Errorf("boot: migrate token: %w", err)
				}
				return t, true, nil
			}
			return "", false, fmt.Errorf("boot: webui.token hex block undecryptable on this machine")
		}
		if err := tokenPolicy(configured); err != nil {
			return "", false, err
		}
		if err := saveToken(dataDir, configured); err != nil {
			return "", false, err
		}
		// The plaintext leaves the config: the same field is rewritten with the
		// hex ciphertext, so the file stays self-describing without leaking.
		if err := storeConfigToken(cfgPath, dataDir, configured); err != nil {
			return "", false, fmt.Errorf("boot: store webui.token in %s: %w", cfgPath, err)
		}
		return configured, true, nil
	}
	// An empty configuration means an ephemeral token. Never reuse the previous
	// token: a restart must invalidate every old panel session.
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", false, fmt.Errorf("boot: generate token: %w", err)
	}
	token := hex.EncodeToString(buf)
	if err := saveTemporaryToken(dataDir, token); err != nil {
		return "", false, fmt.Errorf("boot: write temporary token: %w", err)
	}
	return token, false, nil
}

func storeConfigMCPToken(path, dataDir, token string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return err
	}
	var webui map[string]json.RawMessage
	if err := json.Unmarshal(top["webui"], &webui); err != nil {
		return err
	}
	if token == "" {
		webui["mcpToken"] = json.RawMessage(`""`)
	} else {
		sealed, err := encryptToken(token, dataDir)
		if err != nil {
			return err
		}
		encoded, err := json.Marshal(sealed)
		if err != nil {
			return err
		}
		webui["mcpToken"] = encoded
	}
	merged, err := json.Marshal(webui)
	if err != nil {
		return err
	}
	top["webui"] = merged
	out, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func storeConfigMCPEnabled(path string, enabled bool) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return err
	}
	var webui map[string]json.RawMessage
	if err := json.Unmarshal(top["webui"], &webui); err != nil {
		return err
	}
	value, _ := json.Marshal(enabled)
	webui["mcpEnabled"] = value
	merged, err := json.Marshal(webui)
	if err != nil {
		return err
	}
	top["webui"] = merged
	out, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// clearConfigToken rewrites the config with webui.token emptied; all other
// fields survive via raw JSON re-encoding, and the write replaces atomically.
func storeConfigToken(path, dataDir, token string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return err
	}
	webuiRaw, ok := top["webui"]
	if !ok {
		return nil
	}
	var webui map[string]json.RawMessage
	if err := json.Unmarshal(webuiRaw, &webui); err != nil {
		return err
	}
	if token == "" {
		webui["token"] = json.RawMessage(`""`)
	} else {
		cipher, cerr := encryptToken(token, dataDir)
		if cerr != nil {
			return cerr
		}
		quoted, merr := json.Marshal(cipher)
		if merr != nil {
			return merr
		}
		webui["token"] = json.RawMessage(quoted)
	}
	merged, err := json.Marshal(webui)
	if err != nil {
		return err
	}
	top["webui"] = merged
	out, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// isHexBlock reports whether a stored token looks like hex ciphertext (even
// length, hex charset, at least 32 chars — a real token is never that shape).
func isHexBlock(s string) bool {
	if len(s) < 32 || len(s)%2 != 0 {
		return false
	}
	for _, ch := range s {
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return false
		}
	}
	return true
}

// serversFromBoot maps the configured extra adapters onto the manager spec.
func serversFromBoot(in []ServerConfig) []ui.ServerSpec {
	out := make([]ui.ServerSpec, 0, len(in))
	for _, s := range in {
		out = append(out, ui.ServerSpec{
			ID: s.ID, Kind: s.Kind, Role: s.Role, Name: s.Name,
			Host: s.Host, Port: s.Port, Path: s.Path, Token: s.Token,
			Suffix: s.Suffix, Enabled: s.Enabled, Target: s.Target,
			RetrySecond: s.RetrySecond, MessageFormat: s.MessageFormat,
			Report: s.Report, ReportURL: s.ReportURL,
			MaxPayload: s.MaxPayload, MaxBody: s.MaxBody,
			PermissionGroupID: s.PermissionGroupID, RateLimit: s.RateLimit, Concurrency: s.Concurrency,
			InstanceID: s.InstanceID,
		})
	}
	return out
}
