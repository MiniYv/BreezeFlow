package qq

import (
	"fmt"
	"strings"
	"sync"
)

type hookGuardState struct {
	mu         sync.Mutex
	config     HookGuardConfig
	configured bool
}

var hookGuardStateGlobal = &hookGuardState{}

// ConfigureHookGuard installs the hook trust policy for RPC paths that do not
// carry an explicit config. If called more than once, the intersection of all
// configurations is used so one permissive instance cannot weaken another.
func ConfigureHookGuard(cfg HookGuardConfig) {
	if cfg.SharedSecretPath != "" && !verifyLocalFile(cfg.SharedSecretPath, 0o600) {
		cfg.SharedSecretPath = ""
	}
	hookGuardStateGlobal.mu.Lock()
	defer hookGuardStateGlobal.mu.Unlock()
	if !hookGuardStateGlobal.configured {
		hookGuardStateGlobal.config = cfg
		hookGuardStateGlobal.configured = true
		return
	}
	current := &hookGuardStateGlobal.config
	current.AllowPredictablePipe = current.AllowPredictablePipe && cfg.AllowPredictablePipe
	current.AllowNJS = current.AllowNJS && cfg.AllowNJS
	if current.PipeNamePattern != cfg.PipeNamePattern {
		current.PipeNamePattern = ""
	}
	if current.SharedSecretPath != cfg.SharedSecretPath {
		current.SharedSecretPath = ""
	}
}

func currentHookGuard() *HookGuardConfig {
	hookGuardStateGlobal.mu.Lock()
	defer hookGuardStateGlobal.mu.Unlock()
	snapshot := hookGuardStateGlobal.config
	return &snapshot
}

// HookGuardConfig describes the local trust boundary for the injected hook.
// The DLL uses a predictable pipe name and has no client authentication, so a
// daemon must opt in before opening that channel or executing njs code.
type HookGuardConfig struct {
	// AllowPredictablePipe admits the DLL's fixed pipe-name format. The default
	// is deny: a deployment that cannot describe a trusted pipe name must fail.
	AllowPredictablePipe bool
	// PipeNamePattern is the exact pipe prefix the operator expects (normally
	// breezeflow24). An empty value means AllowPredictablePipe alone is enough.
	PipeNamePattern string
	// AllowNJS authorizes sending njs commands, including EvalQueued and
	// SendRaw. The bridge installer uses raw njs and is rejected without this.
	AllowNJS bool
	// SharedSecretPath names a file containing a 32+ byte secret. The shipped
	// DLL does not read this file yet; the guard only checks that the operator
	// supplied a protected, non-symlink file, so it cannot claim to authenticate
	// the pipe peer on its own.
	SharedSecretPath string
}

// AuthorizePipe enforces the local trust boundary for the predictable pipe
// name. The DLL does not accept a per-daemon random name, so this gate must be
// explicit rather than assumed.
func (g *HookGuardConfig) AuthorizePipe(pipeName string) error {
	if g == nil || !g.AllowPredictablePipe {
		return fmt.Errorf("qq: hook pipe access denied: set hookGuard.allowPredictablePipe=true only when the local DLL is trusted")
	}
	want := strings.TrimSpace(g.PipeNamePattern)
	if want == "" {
		return nil
	}
	prefix := strings.TrimSpace(pipeName)
	if dot := strings.LastIndex(prefix, "."); dot > 0 {
		prefix = prefix[:dot]
	}
	if prefix != want {
		return fmt.Errorf("qq: hook pipe prefix %q does not match configured %q", prefix, want)
	}
	return nil
}

// AuthorizeNJS gates arbitrary JavaScript execution inside QQ. Both the raw
// queue path and the file-backed EvalQueued path use this check.
func (g *HookGuardConfig) AuthorizeNJS() error {
	if g == nil || !g.AllowNJS {
		return fmt.Errorf("qq: njs execution denied: set hookGuard.allowNJS=true to authorize the local bridge installer")
	}
	return nil
}
