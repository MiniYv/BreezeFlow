package manager

import (
	"context"
	"strconv"
	"strings"
	"time"

	"obrt/internal/host/qq"
	"obrt/internal/obs"
)

// controlLogin drives QQ's native login service after the hook is up.
// It runs once per capture attach and never blocks the event pipe.
func (l *qqLink) controlLogin(ctx context.Context, svc *qq.Service, mode string, auto *bool, targetUIN int64, pid uint32) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = "default"
	}
	if svc == nil {
		return
	}
	if pid != 0 {
		svc.SetGoqTargetPID(pid)
	}
	if mode == "default" && auto == nil {
		return
	}
	if mode != "quick" && mode != "manual" && mode != "default" {
		if l.log != nil {
			l.log.Warnf("login control: unsupported mode %q", mode)
		}
		return
	}
	logf := func(format string, args ...any) {
		if l.log != nil {
			l.log.Infof("login control: "+format, args...)
		}
	}
	warnf := func(format string, args ...any) {
		if l.log != nil {
			l.log.Warnf("login control: "+format, args...)
		}
	}
	debugf := func(format string, args ...any) {
		if l.log != nil {
			l.log.Debugf("login control: "+format, args...)
		}
	}
	// waitf keeps the login-wait lines out of INFO spam: Throttled paces by key.
	waitf := func(key, format string, args ...any) {
		if l.log != nil {
			l.log.Throttled(key, obs.Info, format, args...)
		}
	}
	if mode != "default" {
		logf("started mode=%s", mode)
		deadline := time.Now().Add(90 * time.Second)
		waitStart := time.Now()
		var accounts []qq.LoginAccount
		var emptySince time.Time
		for {
			if ctx.Err() != nil {
				return
			}
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			list, err := svc.LoginList(cctx)
			cancel()
			if err == nil {
				accounts = list
				if len(list) > 0 {
					break
				}
				if emptySince.IsZero() {
					emptySince = time.Now()
				}
				if time.Since(emptySince) >= 30*time.Second {
					warnf("loginList still empty after 30s, continuing")
					break
				}
			}
			if time.Now().After(deadline) {
				if err != nil {
					warnf("login service not ready after 90s: %v", err)
				} else {
					warnf("login account list empty after 90s")
				}
				return
			}
			// Hold the first wait line for 15s, then let Throttled pace the rest.
			if loginWaitDue(waitStart, time.Now()) {
				if err != nil {
					waitf("login-wait", "waiting for login service")
				} else {
					waitf("login-wait-empty", "waiting for remembered account list")
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(250 * time.Millisecond):
			}
		}
		target := strconv.FormatInt(targetUIN, 10)
		var acct *qq.LoginAccount
		for i := range accounts {
			if targetUIN > 0 && accounts[i].UIN == target {
				acct = &accounts[i]
			}
		}
		if l.log != nil {
			l.log.Infof("login service ready (%d remembered)", len(accounts))
		}
		switch mode {
		case "quick":
			if targetUIN <= 0 {
				warnf("quick mode requires a configured instance uin")
			} else if len(accounts) == 0 {
				warnf("remembered login list is empty; quickLogin skipped")
			} else if acct == nil {
				warnf("target uin %s is not in the remembered login list; quickLogin skipped", target)
			} else if acct.IsUserLogin {
				debugf("target uin %s is already logged in", target)
			} else {
				if err := svc.AbortLogin(ctx); err != nil {
					warnf("abort current login attempt: %v", err)
				}
				res, err := svc.QuickLogin(ctx, target)
				if err != nil {
					warnf("quickLogin(%s) failed: %v", target, err)
				} else {
					debugf("quickLogin(%s) result=%v", target, res)
				}
			}
		case "manual":
			if err := svc.AbortLogin(ctx); err != nil {
				warnf("abort current login attempt: %v", err)
			} else {
				logf("manual mode: login window left to the operator")
			}
		}
	}
	if auto != nil {
		// The setting service only exists after login; retry in the background
		// so the persisted switch still lands when quick login starts a session.
		go func(on bool) {
			deadline := time.Now().Add(60 * time.Second)
			for {
				if ctx.Err() != nil || time.Now().After(deadline) {
					warnf("setAutoLoginSwitch(%v) not applied before timeout", on)
					return
				}
				if err := svc.SetAutoLoginSwitch(ctx, on); err != nil {
					select {
					case <-ctx.Done():
						return
					case <-time.After(2 * time.Second):
					}
					continue
				}
				debugf("setAutoLoginSwitch(%v) applied", on)
				if err := svc.SetAutoLogin(ctx, on); err != nil {
					warnf("setAutoLogin(%v) failed: %v", on, err)
				} else {
					debugf("setAutoLogin(%v) applied", on)
				}
				return
			}
		}(*auto)
	}
}

// loginWaitDue gates the first "waiting for login service" line until 15s in,
// so a fast login never prints it. Kept pure for the unit test.
func loginWaitDue(start, now time.Time) bool {
	return now.Sub(start) >= 15*time.Second
}
