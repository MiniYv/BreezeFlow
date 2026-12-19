package onebot

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"weak"

	"obrt/internal/model"
	"obrt/internal/onebot/actions"
)

const (
	maxActionNameLen    = 128
	maxAsyncConcurrency = 64
)

// Type aliases re-exported from actions so callers such as manager can wire
// optional capabilities onto Engine without importing internal/onebot/actions.
type (
	CookieData       = actions.CookieData
	MediaInfo        = actions.MediaInfo
	CleanCacheResult = actions.CleanCacheResult
)

type (
	CredentialProviderFunc func(ctx context.Context, domain string) (CookieData, error)
	MediaInfoFunc          func(ctx context.Context, ref string) (MediaInfo, bool, error)
	CacheCleanerFunc       func(ctx context.Context) (CleanCacheResult, error)
)

type hostCredentialProvider interface {
	Credentials(ctx context.Context, domain string) (CookieData, error)
}

type hostMediaInfoProvider interface {
	MediaInfo(ctx context.Context, ref string) (MediaInfo, bool, error)
}

type hostCacheCleaner interface {
	CleanCache(ctx context.Context) (CleanCacheResult, error)
}

type engineExt struct {
	mu           sync.RWMutex
	credProvider CredentialProviderFunc
	mediaInfo    MediaInfoFunc
	cacheCleaner CacheCleanerFunc
	asyncSem     chan struct{}
}

var (
	engineExtMu  sync.RWMutex
	engineExtMap = make(map[weak.Pointer[Engine]]*engineExt)
)

func getEngineExt(e *Engine, create bool) *engineExt {
	if e == nil {
		return nil
	}
	key := weak.Make(e)
	engineExtMu.RLock()
	ext := engineExtMap[key]
	engineExtMu.RUnlock()
	if ext != nil || !create {
		return ext
	}
	engineExtMu.Lock()
	defer engineExtMu.Unlock()
	if ext = engineExtMap[key]; ext != nil {
		return ext
	}
	ext = &engineExt{
		asyncSem: make(chan struct{}, maxAsyncConcurrency),
	}
	engineExtMap[key] = ext
	runtime.AddCleanup(e, func(k weak.Pointer[Engine]) {
		engineExtMu.Lock()
		delete(engineExtMap, k)
		engineExtMu.Unlock()
	}, key)
	return ext
}

// SetCredentialProvider installs an optional provider for get_cookies,
// get_csrf_token and get_credentials.
func (e *Engine) SetCredentialProvider(fn CredentialProviderFunc) {
	ext := getEngineExt(e, true)
	if ext == nil {
		return
	}
	ext.mu.Lock()
	ext.credProvider = fn
	ext.mu.Unlock()
}

// SetMediaInfo installs an optional read-only media metadata resolver for
// get_image, get_record and get_file.
func (e *Engine) SetMediaInfo(fn MediaInfoFunc) {
	ext := getEngineExt(e, true)
	if ext == nil {
		return
	}
	ext.mu.Lock()
	ext.mediaInfo = fn
	ext.mu.Unlock()
}

// SetCacheCleaner installs an optional cleaner for clean_cache.
func (e *Engine) SetCacheCleaner(fn CacheCleanerFunc) {
	ext := getEngineExt(e, true)
	if ext == nil {
		return
	}
	ext.mu.Lock()
	ext.cacheCleaner = fn
	ext.mu.Unlock()
}

// Credentials returns domain-scoped QQ cookies and keys from the active session.
func (e *Engine) Credentials(ctx context.Context, domain string) (CookieData, error) {
	if !e.online.Load() {
		return CookieData{}, fmt.Errorf("%w: no active session", model.ErrOffline)
	}
	if ext := getEngineExt(e, false); ext != nil {
		ext.mu.RLock()
		fn := ext.credProvider
		ext.mu.RUnlock()
		if fn != nil {
			return fn(ctx, domain)
		}
	}
	if h, ok := e.host.(hostCredentialProvider); ok {
		return h.Credentials(ctx, domain)
	}
	return CookieData{}, fmt.Errorf("credentials unavailable for this source")
}

// MediaInfo queries read-only metadata for a cached media reference.
func (e *Engine) MediaInfo(ctx context.Context, ref string) (MediaInfo, bool, error) {
	if ext := getEngineExt(e, false); ext != nil {
		ext.mu.RLock()
		fn := ext.mediaInfo
		ext.mu.RUnlock()
		if fn != nil {
			return fn(ctx, ref)
		}
	}
	if h, ok := e.host.(hostMediaInfoProvider); ok {
		return h.MediaInfo(ctx, ref)
	}
	return MediaInfo{}, false, fmt.Errorf("media info resolver not configured")
}

// CleanCache reclaims expired media cache entries and stale temporary files.
func (e *Engine) CleanCache(ctx context.Context) (CleanCacheResult, error) {
	if ext := getEngineExt(e, false); ext != nil {
		ext.mu.RLock()
		fn := ext.cacheCleaner
		ext.mu.RUnlock()
		if fn != nil {
			return fn(ctx)
		}
	}
	if h, ok := e.host.(hostCacheCleaner); ok {
		return h.CleanCache(ctx)
	}
	return CleanCacheResult{}, fmt.Errorf("cache cleaner not configured")
}

// resolveAction resolves exact action names, aliases, and OneBot v11
// "_async" / "_rate_limited" suffixes.
func (e *Engine) resolveAction(name string) (entry actions.Entry, baseName string, async bool, ok bool) {
	if name == "" || len(name) > maxActionNameLen {
		return actions.Entry{}, name, false, false
	}
	if ent, found := e.registry.Resolve(name); found {
		return ent, name, false, true
	}
	if strings.HasSuffix(name, "_async") {
		base := strings.TrimSuffix(name, "_async")
		if base != "" {
			if ent, found := e.registry.Resolve(base); found {
				return ent, base, true, true
			}
		}
	}
	if strings.HasSuffix(name, "_rate_limited") {
		base := strings.TrimSuffix(name, "_rate_limited")
		if base != "" {
			if ent, found := e.registry.Resolve(base); found {
				return ent, base, false, true
			}
		}
	}
	return actions.Entry{}, name, false, false
}

// dispatchAsync attempts to acquire a bounded async slot without blocking and
// runs entry in a detached background goroutine with panic isolation. It returns
// false when maxAsyncConcurrency slots are already occupied, preventing unbounded
// goroutine accumulation under slow-action floods.
func (e *Engine) dispatchAsync(ctx context.Context, actionName string, entry actions.Entry, params map[string]json.RawMessage) bool {
	ext := getEngineExt(e, true)
	if ext != nil && ext.asyncSem != nil {
		select {
		case ext.asyncSem <- struct{}{}:
		default:
			return false
		}
	}

	var cloned map[string]json.RawMessage
	if len(params) > 0 {
		cloned = make(map[string]json.RawMessage, len(params))
		for k, v := range params {
			cloned[k] = v
		}
	}
	baseCtx := context.Background()
	if ctx != nil {
		baseCtx = context.WithoutCancel(ctx)
	}

	go func() {
		if ext != nil && ext.asyncSem != nil {
			defer func() { <-ext.asyncSem }()
		}
		defer func() {
			if r := recover(); r != nil {
				e.actionsFail.Add(1)
				e.noteFailure(actionName, model.RetInternal, "internal error")
				if e.log != nil {
					e.log.Errorf("async action %s panicked: %v\n%s", actionName, r, debug.Stack())
				}
			}
		}()

		actx, cancel := context.WithTimeout(baseCtx, e.cfg.CommandTimeout)
		defer cancel()

		out := e.registry.Execute(actx, entry, cloned)
		if out.Failed() {
			e.actionsFail.Add(1)
			e.noteFailure(actionName, out.Retcode, out.Wording)
			if e.log != nil {
				e.log.Warnf("async action %s failed retcode=%d wording=%q", actionName, out.Retcode, out.Wording)
			}
		} else if e.log != nil {
			e.log.Debugf("async action %s ok", actionName)
		}
	}()
	return true
}
