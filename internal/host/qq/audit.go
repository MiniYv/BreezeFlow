package qq

import "obrt/internal/obs"

// auditNJS writes one line to the daemon log every time JavaScript is queued
// inside QQ. The snippet itself is never logged: it can contain secrets.
func (r *RPC) auditNJS(op, id string, bytes int) {
	if r.log == nil {
		return
	}
	r.log.Warnf("njs authorized: op=%s id=%s pid=%d bytes=%d", op, id, r.pid, bytes)
}

// auditNJSDenied records a refused attempt so repeated or misconfigured callers
// are visible even when no code reached QQ.
func (r *RPC) auditNJSDenied(op string, err error) {
	if r.log == nil {
		return
	}
	r.log.Warnf("njs denied: op=%s pid=%d: %v", op, r.pid, err)
}

// SetAuditLogger attaches the daemon logger to an RPC channel.
func (r *RPC) SetAuditLogger(log *obs.Logger) {
	r.log = log
}
