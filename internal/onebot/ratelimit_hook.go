package onebot

import (
	"context"
	"fmt"
	"sync/atomic"

	"obrt/internal/model"
	"obrt/internal/onebot/actions"
	"obrt/internal/ratelimit"
)

// SetSendLimiter installs an optional per-peer rate limiter for outgoing
// messages sent through Engine.Send. A nil limiter disables throttling
// (the default so unit tests run at full speed).
func (e *Engine) SetSendLimiter(l *ratelimit.Limiter) {
	if e == nil {
		return
	}
	e.sendLimiter.Store(l)
}

// SendLimiter returns the currently installed send rate limiter, or nil.
func (e *Engine) SendLimiter() *ratelimit.Limiter {
	if e == nil {
		return nil
	}
	return e.sendLimiter.Load()
}

// SendPeerKey derives a stable rate-limit bucket key for an outgoing message.
func SendPeerKey(req model.SendRequest) string {
	switch {
	case req.GroupID > 0:
		return fmt.Sprintf("group:%d", req.GroupID)
	case req.TempGroupID > 0 && req.PeerID > 0:
		return fmt.Sprintf("temp:%d:%d", req.TempGroupID, req.PeerID)
	case req.PeerID > 0:
		return fmt.Sprintf("private:%d", req.PeerID)
	default:
		return "global"
	}
}

type sendLimitHost struct {
	Host
	limiter *atomic.Pointer[ratelimit.Limiter]
}

func (h *sendLimitHost) Send(ctx context.Context, req model.SendRequest) (model.SendResult, error) {
	if l := h.limiter.Load(); l != nil {
		if err := l.Acquire(ctx, SendPeerKey(req)); err != nil {
			return model.SendResult{}, fmt.Errorf("onebot: send rate limited: %w", err)
		}
	}
	return h.Host.Send(ctx, req)
}

// Unwrap returns the underlying Host for callers inspecting optional interfaces.
func (h *sendLimitHost) Unwrap() Host {
	return h.Host
}

// Forward optional host capabilities so wrapping e.host stays transparent to
// type assertions in engine_ext.go and other extensions.
func (h *sendLimitHost) Credentials(ctx context.Context, domain string) (actions.CookieData, error) {
	if p, ok := h.Host.(interface {
		Credentials(context.Context, string) (actions.CookieData, error)
	}); ok {
		return p.Credentials(ctx, domain)
	}
	return actions.CookieData{}, fmt.Errorf("credentials unavailable for this source")
}

func (h *sendLimitHost) MediaInfo(ctx context.Context, ref string) (actions.MediaInfo, bool, error) {
	if p, ok := h.Host.(interface {
		MediaInfo(context.Context, string) (actions.MediaInfo, bool, error)
	}); ok {
		return p.MediaInfo(ctx, ref)
	}
	return actions.MediaInfo{}, false, fmt.Errorf("media info resolver not configured")
}

func (h *sendLimitHost) CleanCache(ctx context.Context) (actions.CleanCacheResult, error) {
	if p, ok := h.Host.(interface {
		CleanCache(context.Context) (actions.CleanCacheResult, error)
	}); ok {
		return p.CleanCache(ctx)
	}
	return actions.CleanCacheResult{}, fmt.Errorf("cache cleaner not configured")
}
