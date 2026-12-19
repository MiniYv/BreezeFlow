package obs

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	// MaxLogLength is the hard rune ceiling for a single sanitized log message.
	MaxLogLength = 16384

	redactedSentinel       = "***REDACTED***"
	redactedPrivKey        = "***REDACTED_PRIVATE_KEY***"
	redactedScryptSentinel = "scrypt$***REDACTED***"
)

var (
	reANSIOSC = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	reANSICSI = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	reCRLF    = regexp.MustCompile(`[\r\n]+`)
	reCtrl    = regexp.MustCompile(`[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]`)

	rePEMPrivateKey = regexp.MustCompile(`(?i)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	reURLCreds      = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^/\s:@]+:)([^/\s@]+)(@)`)
	reQueryParam    = regexp.MustCompile(`([?&])([A-Za-z0-9_.-]+)=([^&#\s"'<>]+)`)

	reAuthScheme       = regexp.MustCompile(`(?i)\b(Bearer|Basic)([ \t]+)([^\s"',;\]\}]+)`)
	reBareAuthQuoted   = regexp.MustCompile(`(?i)("?authorization"?\s*[:=]\s*["'])([^"']+)(["'])`)
	reBareAuthUnquoted = regexp.MustCompile(`(?i)\b(authorization\s*[:=]\s*)([^\s"',;\]\}&]+)`)

	reScryptHash = regexp.MustCompile(`\bscrypt\$[0-9a-fA-F]{16,64}\$[0-9a-fA-F]{32,128}\b`)

	reKVQuoted   = regexp.MustCompile(`(["']?)([A-Za-z_][A-Za-z0-9_.-]{1,63})(["']?\s*[:=]\s*)(["'])([^"']*)(["'])`)
	reKVUnquoted = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_.-]{1,63})(\s*[:=]\s*)([^\s"',;\]\}&]+)`)

	reCLIFlag = regexp.MustCompile(`(?i)(--(?:access-token|token|secret|password|password-md5|api-key)(=|[ \t]+))("[^"]*"|'[^']*'|[^\s"']+)`)

	reShortRedacted = regexp.MustCompile(`^[^\s*]{1,2}\*\*\*[^\s*]{1,2}$`)
)

// isAlreadyRedactedValue strictly checks exact sentinel values or the exact
// 1-2 char prefix/suffix mask shape. It deliberately never uses strings.Contains(raw, "***")
// so a secret containing "***" cannot bypass redaction.
func isAlreadyRedactedValue(raw string) bool {
	v := strings.TrimSpace(raw)
	switch v {
	case "***", "****", redactedSentinel, redactedPrivKey, redactedScryptSentinel:
		return true
	}
	return reShortRedacted.MatchString(v)
}

func redactSecretToken(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	if isAlreadyRedactedValue(v) {
		return v
	}
	runes := []rune(v)
	if len(runes) <= 10 {
		return redactedSentinel
	}
	prefix := string(runes[:2])
	suffix := string(runes[len(runes)-2:])
	// Ensure output always satisfies reShortRedacted for mathematical idempotency.
	if strings.ContainsAny(prefix, "* \t") || strings.ContainsAny(suffix, "* \t") {
		return redactedSentinel
	}
	return prefix + "***" + suffix
}

func isSensitiveKey(key string, includeQueryExtras bool) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	if k == "" {
		return false
	}
	// Exact sensitive keys.
	switch k {
	case "pwd", "ticket", "p_skey", "skey", "superkey", "stoken",
		"x-hub-signature", "x-hub-signature-256":
		return true
	}
	if includeQueryExtras {
		switch k {
		case "auth", "sig", "key":
			return true
		}
	}
	// Generalized roots.
	for _, root := range []string{
		"token", "secret", "password", "passwd",
		"privatekey", "private_key", "private-key",
		"clientkey", "client_key", "client-key",
		"apikey", "api_key", "api-key",
	} {
		if strings.Contains(k, root) {
			return true
		}
	}
	// Signature suffixes.
	for _, suf := range []string{"watersig", "qrcodesig", "loginsig", "checksig"} {
		if strings.HasSuffix(k, suf) {
			return true
		}
	}
	return false
}

// MaskSensitiveText neutralizes terminal/log injection sequences, redacts
// credentials/tokens/keys/hashes, prevents "***" substring bypasses, and
// enforces the MaxLogLength cap. It is idempotent: Mask(Mask(x)) == Mask(x).
func MaskSensitiveText(s string) string {
	if s == "" {
		return ""
	}

	// 1. Strip ANSI OSC/CSI, normalize CRLF to space, drop other control chars.
	out := s
	if strings.Contains(out, "\x1b") {
		out = reANSIOSC.ReplaceAllString(out, "")
		out = reANSICSI.ReplaceAllString(out, "")
	}
	out = reCRLF.ReplaceAllString(out, " ")
	out = reCtrl.ReplaceAllString(out, "")

	// 2. PEM private key blocks.
	if strings.Contains(strings.ToUpper(out), "PRIVATE KEY-----") {
		out = rePEMPrivateKey.ReplaceAllString(out, redactedPrivKey)
	}

	// 3. Embedded URL credentials (scheme://user:PASS@).
	if strings.Contains(out, "://") && strings.Contains(out, "@") {
		out = replaceSubmatches(reURLCreds, out, func(m []string) string {
			return m[1] + redactSecretToken(m[2]) + m[3]
		})
	}

	// 4. URL query sensitive parameters.
	if strings.ContainsAny(out, "?&") && strings.Contains(out, "=") {
		out = replaceSubmatches(reQueryParam, out, func(m []string) string {
			if !isSensitiveKey(m[2], true) {
				return m[0]
			}
			return m[1] + m[2] + "=" + redactSecretToken(m[3])
		})
	}

	// 5. Authorization headers (Bearer/Basic with len>=4 and bare authorization).
	out = replaceSubmatches(reAuthScheme, out, func(m []string) string {
		if len(m[3]) < 4 {
			return m[0]
		}
		return m[1] + m[2] + redactSecretToken(m[3])
	})
	if strings.Contains(strings.ToLower(out), "authorization") {
		out = replaceSubmatches(reBareAuthQuoted, out, func(m []string) string {
			val := strings.TrimSpace(m[2])
			low := strings.ToLower(val)
			if strings.HasPrefix(low, "bearer ") || strings.HasPrefix(low, "basic ") ||
				strings.HasPrefix(low, "bearer\t") || strings.HasPrefix(low, "basic\t") {
				return m[0]
			}
			return m[1] + redactSecretToken(m[2]) + m[3]
		})
		out = replaceSubmatches(reBareAuthUnquoted, out, func(m []string) string {
			if strings.EqualFold(m[2], "bearer") || strings.EqualFold(m[2], "basic") {
				return m[0]
			}
			return m[1] + redactSecretToken(m[2])
		})
	}

	// 6a. scrypt$ hash redaction before generic KV so password=scrypt$... keeps scrypt$ sentinel.
	if strings.Contains(out, "scrypt$") {
		out = reScryptHash.ReplaceAllString(out, redactedScryptSentinel)
	}

	// 6b. JSON / Header / Cookie / Log key-value pairs (quoted & unquoted).
	if strings.ContainsAny(out, ":=") {
		out = replaceSubmatches(reKVQuoted, out, func(m []string) string {
			key := m[2]
			if strings.EqualFold(key, "authorization") || !isSensitiveKey(key, false) {
				return m[0]
			}
			val := m[5]
			low := strings.ToLower(strings.TrimSpace(val))
			if strings.HasPrefix(low, "bearer ") || strings.HasPrefix(low, "basic ") ||
				strings.HasPrefix(low, "bearer\t") || strings.HasPrefix(low, "basic\t") {
				return m[0]
			}
			return m[1] + key + m[3] + m[4] + redactSecretToken(val) + m[6]
		})
		out = replaceSubmatches(reKVUnquoted, out, func(m []string) string {
			key := m[1]
			val := m[3]
			if strings.EqualFold(key, "authorization") || !isSensitiveKey(key, false) {
				return m[0]
			}
			if strings.EqualFold(val, "bearer") || strings.EqualFold(val, "basic") {
				return m[0]
			}
			if strings.HasPrefix(val, "//") {
				return m[0]
			}
			return key + m[2] + redactSecretToken(val)
		})
	}

	// 7. CLI sensitive flags (--token, --access-token, --secret, --password, --password-md5, --api-key).
	if strings.Contains(out, "--") {
		out = replaceSubmatches(reCLIFlag, out, func(m []string) string {
			rawVal := m[3]
			if len(rawVal) >= 2 && ((rawVal[0] == '"' && rawVal[len(rawVal)-1] == '"') ||
				(rawVal[0] == '\'' && rawVal[len(rawVal)-1] == '\'')) {
				q := rawVal[:1]
				return m[1] + q + redactSecretToken(rawVal[1:len(rawVal)-1]) + q
			}
			return m[1] + redactSecretToken(rawVal)
		})
	}

	// 8. Final scrypt$ sweep in case earlier transforms exposed a standalone hash.
	if strings.Contains(out, "scrypt$") {
		out = reScryptHash.ReplaceAllString(out, redactedScryptSentinel)
	}

	return truncateLogText(out)
}

func replaceSubmatches(re *regexp.Regexp, src string, fn func(m []string) string) string {
	idxs := re.FindAllStringSubmatchIndex(src, -1)
	if len(idxs) == 0 {
		return src
	}
	var b strings.Builder
	b.Grow(len(src))
	last := 0
	for _, loc := range idxs {
		b.WriteString(src[last:loc[0]])
		groups := make([]string, len(loc)/2)
		for i := 0; i < len(groups); i++ {
			s, e := loc[2*i], loc[2*i+1]
			if s >= 0 && e >= 0 {
				groups[i] = src[s:e]
			}
		}
		b.WriteString(fn(groups))
		last = loc[1]
	}
	b.WriteString(src[last:])
	return b.String()
}

func truncateLogText(s string) string {
	total := utf8.RuneCountInString(s)
	if total <= MaxLogLength {
		return s
	}
	runes := []rune(s)
	suffix := fmt.Sprintf("... [truncated %d chars]", total-MaxLogLength)
	keep := MaxLogLength - utf8.RuneCountInString(suffix)
	if keep < 0 {
		keep = 0
	}

	// Avoid splitting a token or leaving a dangling "key:" / "key=" right before "..."
	// so re-running MaskSensitiveText on the truncated output stays strictly idempotent.
	if keep > 0 && keep < len(runes) && runes[keep] != ' ' && runes[keep-1] != ' ' {
		minBack := keep - 64
		if minBack < 0 {
			minBack = 0
		}
		for i := keep - 1; i > minBack; i-- {
			if runes[i] == ' ' {
				keep = i + 1
				break
			}
		}
	}
	for trim := 0; trim < 2 && keep > 0; trim++ {
		trimmed := strings.TrimRight(string(runes[:keep]), " ")
		if strings.HasSuffix(trimmed, ":") || strings.HasSuffix(trimmed, "=") {
			idx := strings.LastIndexByte(trimmed, ' ')
			if idx >= 0 {
				keep = utf8.RuneCountInString(trimmed[:idx+1])
			} else {
				keep = 0
			}
		} else {
			break
		}
	}

	dropped := total - keep
	suffix = fmt.Sprintf("... [truncated %d chars]", dropped)
	if keep+utf8.RuneCountInString(suffix) > MaxLogLength {
		keep = MaxLogLength - utf8.RuneCountInString(suffix)
		if keep < 0 {
			keep = 0
		}
		dropped = total - keep
		suffix = fmt.Sprintf("... [truncated %d chars]", dropped)
	}
	return string(runes[:keep]) + suffix
}
