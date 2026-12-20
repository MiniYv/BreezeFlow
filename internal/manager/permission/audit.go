package permission

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"obrt/internal/model"
	"obrt/internal/obs"
)

type auditInfo struct {
	protocol   string
	instanceID string
	endpointID string
	groupID    string
	action     string
	params     map[string]json.RawMessage
}

// auditLog writes one structured record per action call. Tokens never enter the
// record and message bodies are truncated to a short summary. Allowed calls are
// debug-only and silent at the normal level; denials, rate limits and
// concurrency rejections are visible with a plain-language line.
type auditLog struct {
	log *obs.Logger
	now func() time.Time
}

func newAuditLog(log *obs.Logger, now func() time.Time) *auditLog {
	return &auditLog{log: log, now: now}
}

func (a *auditLog) record(info auditInfo, result string, retcode int) {
	if a == nil || a.log == nil {
		return
	}
	entry := a.log.Scope("audit").With(
		"protocol", info.protocol,
		"instance", info.instanceID,
		"endpoint", info.endpointID,
		"group", info.groupID,
		"action", info.action,
		"result", result,
		"retcode", strconv.Itoa(retcode),
		"params", summarizeParams(info.params),
	)
	text := auditText(info, result, retcode)
	if result == OutcomeAllowed {
		// Successful calls already show up as MSG lines; keep this out of the
		// normal console so the log stays readable and the send adds no delay.
		entry.Debugf("%s", text)
		return
	}
	if retcode == model.RetUnknownAction {
		// Unregistered names are scanners or typos, not policy violations; they
		// would flood the console on any internet-exposed endpoint. Keep them
		// debug-only, the structured audit row stays for the panel.
		entry.Debugf("%s", text)
		return
	}
	entry.Warnf("%s", text)
}

// auditText renders one audit outcome as a short plain sentence, with no
// key=value noise.
func auditText(info auditInfo, result string, retcode int) string {
	who := protocolLabel(info.protocol)
	where := info.endpointID
	if where == "" {
		where = info.instanceID
	} else if info.instanceID != "" {
		where = where + "（实例 " + info.instanceID + "）"
	}
	group := info.groupID
	if group == "" {
		group = "default"
	}
	switch {
	case result == OutcomeAllowed:
		return "已放行 " + who + " 请求 " + info.action + "（" + where + "，权限组 " + group + "）"
	case result == OutcomeDenied && retcode == model.RetUnknownAction:
		// An unregistered name never reaches the permission group, so it must
		// read as "unknown action", never as "action not enabled in this group".
		return "已拒绝 " + who + " 请求 " + info.action + "：未知动作，不是已注册接口（" + where + "，" + strconv.Itoa(retcode) + "）"
	case result == OutcomeDenied:
		return "已拒绝 " + who + " 请求 " + info.action + "：权限组 " + group + " 未启用该动作（" + where + "，" + strconv.Itoa(retcode) + "）"
	case result == OutcomeRateLimited:
		return "已限制 " + who + " 请求 " + info.action + "：达到限流上限，请稍后再试（" + where + "，权限组 " + group + "）"
	case result == OutcomeConcurrencyLimited:
		return "已限制 " + who + " 请求 " + info.action + "：同时执行的请求太多，请稍后再试（" + where + "，权限组 " + group + "）"
	default:
		return "调用 " + info.action + " 被拒绝（" + where + "，权限组 " + group + "，" + strconv.Itoa(retcode) + "）"
	}
}

func protocolLabel(protocol string) string {
	switch protocol {
	case "onebot":
		return "OneBot"
	case "mcp":
		return "MCP"
	case "onebot-http":
		return "OneBot HTTP"
	case "onebot-ws":
		return "OneBot WS"
	default:
		if protocol == "" {
			return "内部"
		}
		return protocol
	}
}

const maxAuditParamsLen = 256

func summarizeParams(params map[string]json.RawMessage) string {
	if len(params) == 0 {
		return "{}"
	}
	summary := make(map[string]any, len(params))
	for key, raw := range params {
		if isSensitiveKey(key) {
			summary[key] = "<redacted>"
			continue
		}
		var value any
		if err := json.Unmarshal(raw, &value); err != nil {
			summary[key] = "<invalid>"
			continue
		}
		if s, ok := value.(string); ok && len(s) > 80 {
			value = s[:80] + "..."
		}
		summary[key] = value
	}
	// HTML escaping would turn the redaction marker into \u003c...\u003e and
	// break both readability and the audit contract, so keep it literal.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(summary); err != nil {
		return "{}"
	}
	out := strings.TrimSpace(buf.String())
	if len(out) > maxAuditParamsLen {
		out = out[:maxAuditParamsLen] + "..."
	}
	return out
}

func isSensitiveKey(key string) bool {
	k := strings.ToLower(key)
	for _, word := range []string{"token", "secret", "password", "passwd", "cookie", "auth", "credential", "session"} {
		if strings.Contains(k, word) {
			return true
		}
	}
	return false
}
