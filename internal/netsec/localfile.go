package netsec

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// LocalFilePolicy configures local file sandboxing for media/file resolution.
// Hard-block rules (empty/NUL, UNC/device namespaces, remote file:// hosts,
// sensitive files/directories, symlink escape to sensitive targets) are ALWAYS
// enforced even when AllowLocalFileAccess is true.
type LocalFilePolicy struct {
	AllowLocalFileAccess bool
	AllowedDirs          []string
	MaxBytes             int64 // default DefaultMaxLocalBytes (2 GiB)
}

var (
	// ErrPathBlocked indicates a security policy rejection (distinct from os.ErrNotExist).
	ErrPathBlocked = errors.New("netsec: local file access blocked by security policy")
)

var sensitiveExactNames = map[string]struct{}{
	"config.json":      {},
	"config.json.bak":  {},
	".env":             {},
	".npmrc":           {},
	".netrc":           {},
	".git-credentials": {},
	"authorized_keys":  {},
	"known_hosts":      {},
	"shadow":           {},
	"passwd":           {},
	"master.passwd":    {},
	"gshadow":          {},
	"sudoers":          {},
	"ntds.dit":         {},
	"sam":              {},
	"web.config":       {},
}

var sensitivePrefixes = []string{
	".env.",
	"id_rsa",
	"id_ed25519",
	"id_ecdsa",
	"id_dsa",
}

var sensitiveSuffixes = []string{
	".pem",
	".key",
	".p12",
	".pfx",
	".jks",
	".keystore",
	".kdbx",
	".db-wal",
	".db-shm",
	"-secrets.json",
	"_secrets.json",
}

var sensitiveDirSegments = []string{
	"/.ssh/",
	"/.gnupg/",
	"/.aws/",
	"/.kube/",
	"/.docker/",
	"/.git/",
	"/etc/ssh/",
	"/etc/ssl/private/",
	"/proc/",
	"/windows/system32/config/",
}

var sensitiveExactPaths = []string{
	"/etc/shadow",
	"/etc/passwd",
	"/etc/sudoers",
}

func hasUNCOrDevicePrefix(raw string) bool {
	if len(raw) < 2 {
		return false
	}
	c0, c1 := raw[0], raw[1]
	return (c0 == '\\' || c0 == '/') && (c1 == '\\' || c1 == '/')
}

// hasADSColon reports whether p contains a ':' outside a valid leading Windows
// drive prefix ("X:\" or "X:/"). This blocks Windows NTFS Alternate Data
// Streams such as "config.json::$DATA" or "file.png:hidden".
func hasADSColon(p string) bool {
	s := strings.TrimSpace(p)
	if s == "" {
		return false
	}
	if len(s) >= 2 && isASCIIAlpha(s[0]) && s[1] == ':' &&
		(len(s) == 2 || s[2] == '\\' || s[2] == '/') {
		s = s[2:]
	}
	return strings.ContainsRune(s, ':')
}

// stripADSSegmentSuffixes strips NTFS Alternate Data Stream suffixes (":...")
// from every non-drive path segment of a slash-normalized path so sensitivity
// matching cannot be bypassed via "config.json::$DATA" or ".ssh:$I30/id_rsa".
func stripADSSegmentSuffixes(norm string) string {
	parts := strings.Split(norm, "/")
	for i, seg := range parts {
		if i == 0 && len(seg) == 2 && isASCIIAlpha(seg[0]) && seg[1] == ':' {
			continue
		}
		if idx := strings.IndexByte(seg, ':'); idx >= 0 {
			parts[i] = seg[:idx]
		}
	}
	return strings.Join(parts, "/")
}

// ParseFileURI decodes a file:// URI into a local path while blocking remote
// hosts (anything other than empty host or "localhost"), NUL bytes, and UNC or
// device prefixes. Linux absolute paths such as file:///tmp/a.png retain their
// leading '/', while Windows drive URIs such as file:///C:/dir/a.png strip the
// single leading '/' before the drive letter.
func ParseFileURI(raw string) (string, error) {
	if strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("%w: NUL byte in file URI", ErrPathBlocked)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: empty file URI", ErrPathBlocked)
	}
	if !strings.HasPrefix(strings.ToLower(trimmed), "file://") {
		return "", fmt.Errorf("%w: not a file URI", ErrPathBlocked)
	}
	if strings.Contains(strings.ToLower(trimmed), "%00") {
		return "", fmt.Errorf("%w: encoded NUL byte in file URI", ErrPathBlocked)
	}

	// Reject explicit UNC/device forms after file:// before url.Parse collapses slashes.
	afterScheme := trimmed[len("file://"):]
	if strings.HasPrefix(afterScheme, `\\`) || strings.HasPrefix(afterScheme, "//") {
		return "", fmt.Errorf("%w: UNC or device path in file URI", ErrPathBlocked)
	}

	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: invalid file URI: %v", ErrPathBlocked, err)
	}
	if !strings.EqualFold(u.Scheme, "file") {
		return "", fmt.Errorf("%w: unexpected scheme %q", ErrPathBlocked, u.Scheme)
	}
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return "", fmt.Errorf("%w: remote file URI host %q is forbidden", ErrPathBlocked, u.Host)
	}

	decoded, err := url.PathUnescape(u.EscapedPath())
	if err != nil {
		return "", fmt.Errorf("%w: malformed percent-encoding in file URI", ErrPathBlocked)
	}
	if decoded == "" || strings.ContainsRune(decoded, 0) {
		return "", fmt.Errorf("%w: empty or NUL path in file URI", ErrPathBlocked)
	}
	if hasUNCOrDevicePrefix(decoded) {
		return "", fmt.Errorf("%w: decoded file URI resolves to UNC or device path", ErrPathBlocked)
	}

	// Check for Windows drive path (/C:/... or /C:\...).
	if len(decoded) >= 3 && decoded[0] == '/' && isASCIIAlpha(decoded[1]) && decoded[2] == ':' &&
		(len(decoded) == 3 || decoded[3] == '/' || decoded[3] == '\\') {
		decoded = decoded[1:]
		if hasADSColon(decoded) {
			return "", fmt.Errorf("%w: NTFS ADS colon in file URI", ErrPathBlocked)
		}
		if runtime.GOOS == "windows" {
			return filepath.FromSlash(decoded), nil
		}
		return decoded, nil
	}

	// Check if stripping leading slash would reveal a UNC/device path like /\\server\share.
	if len(decoded) >= 3 && decoded[0] == '/' && hasUNCOrDevicePrefix(decoded[1:]) {
		return "", fmt.Errorf("%w: encoded UNC path in file URI", ErrPathBlocked)
	}
	if hasADSColon(decoded) {
		return "", fmt.Errorf("%w: NTFS ADS colon in file URI", ErrPathBlocked)
	}

	// Preserve leading '/' for Unix/POSIX paths (e.g. file:///tmp/a.png -> /tmp/a.png).
	return decoded, nil
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// IsSensitiveLocalPath reports whether p targets a sensitive secret, key,
// credential, database, or system authentication file or directory.
func IsSensitiveLocalPath(p string) bool {
	s := strings.TrimSpace(p)
	if s == "" {
		return false
	}
	norm := strings.ToLower(strings.ReplaceAll(s, "\\", "/"))
	// Collapse redundant slashes for segment matching.
	for strings.Contains(norm, "//") {
		norm = strings.ReplaceAll(norm, "//", "/")
	}
	// Strip NTFS ADS suffixes (e.g. "config.json::$DATA", ".env:stream") from
	// non-drive segments before matching directory segments and filenames.
	norm = stripADSSegmentSuffixes(norm)

	// Check path segments.
	padded := "/" + strings.TrimLeft(norm, "/")
	paddedWithSlash := padded
	if !strings.HasSuffix(paddedWithSlash, "/") {
		paddedWithSlash += "/"
	}
	for _, seg := range sensitiveDirSegments {
		if strings.Contains(paddedWithSlash, seg) {
			return true
		}
	}
	for _, exact := range sensitiveExactPaths {
		if padded == exact || strings.HasPrefix(padded, exact+".") || strings.HasPrefix(padded, exact+"/") {
			return true
		}
	}

	// Inspect filename (strip any remaining ':' stream suffix and trailing dots/spaces).
	base := path.Base(norm)
	if idx := strings.IndexByte(base, ':'); idx >= 0 {
		base = base[:idx]
	}
	base = strings.TrimRight(base, ". ")
	if base == "" || base == "." || base == "/" {
		return false
	}
	if _, ok := sensitiveExactNames[base]; ok {
		return true
	}
	for _, pref := range sensitivePrefixes {
		if strings.HasPrefix(base, pref) {
			return true
		}
	}
	for _, suf := range sensitiveSuffixes {
		if strings.HasSuffix(base, suf) {
			return true
		}
	}
	// .sqlite* (e.g. .sqlite, .sqlite3, .sqlite-wal, .sqlite-shm)
	if idx := strings.LastIndex(base, ".sqlite"); idx > 0 {
		return true
	}
	// -credential*.json / _credential*.json
	if strings.HasSuffix(base, ".json") &&
		(strings.Contains(base, "-credential") || strings.Contains(base, "_credential")) {
		return true
	}
	return false
}

// ResolveSafeLocalFile validates raw against policy and returns the canonical
// resolved path of an existing regular file.
//
// Security invariants enforced:
//  1. Empty paths, NUL bytes, UNC/device namespaces (\\, //), remote file://
//     hosts, and sensitive paths are ALWAYS rejected even when
//     policy.AllowLocalFileAccess is true.
//  2. When !policy.AllowLocalFileAccess, lexical directory allowlist checks run
//     BEFORE os.Stat to eliminate file-existence oracle side channels.
//  3. After os.Stat confirms a regular file within MaxBytes, EvalSymlinks is
//     resolved and re-validated against UNC, sensitive paths, regular-file
//     checks, and AllowedDirs to prevent symlink escapes.
func ResolveSafeLocalFile(raw string, policy LocalFilePolicy) (string, error) {
	if strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("%w: NUL byte in path", ErrPathBlocked)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: empty path", ErrPathBlocked)
	}
	if hasUNCOrDevicePrefix(trimmed) {
		return "", fmt.Errorf("%w: UNC or device path is forbidden", ErrPathBlocked)
	}

	candidate := trimmed
	if strings.HasPrefix(strings.ToLower(trimmed), "file://") {
		parsed, err := ParseFileURI(trimmed)
		if err != nil {
			return "", err
		}
		candidate = parsed
	}

	if strings.ContainsRune(candidate, 0) || hasUNCOrDevicePrefix(candidate) || hasADSColon(candidate) {
		return "", fmt.Errorf("%w: forbidden path format", ErrPathBlocked)
	}
	if IsSensitiveLocalPath(candidate) {
		return "", fmt.Errorf("%w: sensitive file path", ErrPathBlocked)
	}

	absPath, err := filepath.Abs(filepath.Clean(candidate))
	if err != nil {
		return "", fmt.Errorf("%w: resolve path: %v", ErrPathBlocked, err)
	}
	if hasUNCOrDevicePrefix(absPath) || hasADSColon(absPath) || IsSensitiveLocalPath(absPath) {
		return "", fmt.Errorf("%w: sensitive or UNC path", ErrPathBlocked)
	}

	// Lexical allowlist check BEFORE os.Stat to eliminate existence oracle.
	if !policy.AllowLocalFileAccess {
		allowedLex := normalizeAllowedDirs(policy.AllowedDirs, false)
		if len(allowedLex) == 0 || !isWithinAnyDir(absPath, allowedLex) {
			return "", fmt.Errorf("%w: path is outside allowed directories", ErrPathBlocked)
		}
	}

	maxBytes := policy.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxLocalBytes
	}

	fi, err := os.Stat(absPath)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%w: target is not a regular file", ErrPathBlocked)
	}
	if fi.Size() > maxBytes {
		return "", fmt.Errorf("%w: file size %d exceeds limit %d", ErrPathBlocked, fi.Size(), maxBytes)
	}

	realPath, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return "", err
	}
	if hasUNCOrDevicePrefix(realPath) || hasADSColon(realPath) || IsSensitiveLocalPath(realPath) {
		return "", fmt.Errorf("%w: resolved symlink target is forbidden", ErrPathBlocked)
	}

	realFI, err := os.Stat(realPath)
	if err != nil {
		return "", err
	}
	if !realFI.Mode().IsRegular() {
		return "", fmt.Errorf("%w: resolved target is not a regular file", ErrPathBlocked)
	}
	if realFI.Size() > maxBytes {
		return "", fmt.Errorf("%w: file size %d exceeds limit %d", ErrPathBlocked, realFI.Size(), maxBytes)
	}

	if !policy.AllowLocalFileAccess {
		allowedReal := normalizeAllowedDirs(policy.AllowedDirs, true)
		if len(allowedReal) == 0 || !isWithinAnyDir(realPath, allowedReal) {
			return "", fmt.Errorf("%w: symlink escapes allowed directories", ErrPathBlocked)
		}
	}
	return realPath, nil
}

func normalizeAllowedDirs(dirs []string, evalSymlinks bool) []string {
	out := make([]string, 0, len(dirs))
	for _, d := range dirs {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		abs, err := filepath.Abs(filepath.Clean(d))
		if err != nil {
			continue
		}
		if evalSymlinks {
			if realDir, serr := filepath.EvalSymlinks(abs); serr == nil {
				abs = realDir
			}
		}
		out = append(out, abs)
	}
	return out
}

func isWithinAnyDir(target string, dirs []string) bool {
	for _, dir := range dirs {
		if isWithinDir(target, dir) {
			return true
		}
	}
	return false
}

func isWithinDir(target, dir string) bool {
	t := filepath.Clean(target)
	d := filepath.Clean(dir)
	if runtime.GOOS == "windows" {
		t = strings.ToLower(t)
		d = strings.ToLower(d)
	}
	rel, err := filepath.Rel(d, t)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." || filepath.IsAbs(rel) {
		return false
	}
	if strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return false
	}
	return true
}
