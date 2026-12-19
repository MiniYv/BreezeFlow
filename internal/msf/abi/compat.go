package abi

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

//go:embed compat/qq.json
var embeddedCompatJSON []byte

//go:embed compat/qq.schema.json
var embeddedCompatSchemaJSON []byte

// Platform identifies a supported 64-bit QQNT target OS and CPU architecture.
type Platform string

const (
	PlatformWinX64     Platform = "win-x64"
	PlatformWinARM64   Platform = "win-arm64"
	PlatformLinuxX64   Platform = "linux-x64"
	PlatformLinuxARM64 Platform = "linux-arm64"
)

// CompatTier represents the support tier of a compatibility manifest entry or resolution decision.
type CompatTier string

const (
	TierVerified     CompatTier = "verified"
	TierExperimental CompatTier = "experimental"
	TierBlocked      CompatTier = "blocked"
	TierUnverified   CompatTier = "unverified"
	TierUnknown      CompatTier = "unknown"
)

// MSFMode identifies the QQNT MSF service generation.
type MSFMode string

const (
	ModeLegacy MSFMode = "legacy"
	ModeCore   MSFMode = "core"
)

// CompatReason explains why ResolveCompatEntry allowed or denied a target.
type CompatReason string

const (
	ReasonVerified                  CompatReason = "verified"
	ReasonExperimentalAllowed       CompatReason = "experimental_allowed"
	ReasonExperimentalRequiresOptIn CompatReason = "experimental_requires_opt_in"
	ReasonBlocked                   CompatReason = "blocked"
	ReasonUnverifiedAllowed         CompatReason = "unverified_allowed"
	ReasonUnknownVersion            CompatReason = "unknown_version"
)

// CompatAnchors holds symbolic RTTI and log anchor strings used for zero-hardcoding discovery.
type CompatAnchors struct {
	CoreSendLog   string `json:"core_send_log,omitempty"`
	LegacySendLog string `json:"legacy_send_log,omitempty"`
	CoreRecvLog   string `json:"core_recv_log,omitempty"`
	LegacyRecvLog string `json:"legacy_recv_log,omitempty"`
	RecvLog       string `json:"recv_log,omitempty"`
	RTTILegacy    string `json:"rtti_legacy,omitempty"`
	RTTICore      string `json:"rtti_core,omitempty"`
}

// CompatABIHints holds bounded structural/ABI hints (never raw code RVAs or addresses).
type CompatABIHints struct {
	APIOffsetHint        *int  `json:"api_offset_hint,omitempty"`
	LegacyAPIOffsetHint  *int  `json:"legacy_api_offset_hint,omitempty"`
	SignCBOffset         *int  `json:"sign_cb_offset,omitempty"`
	SignCBIsStdFunction  *bool `json:"sign_cb_is_std_function,omitempty"`
	MessengerOffset      *int  `json:"messenger_offset,omitempty"`
	UINOffset            *int  `json:"uin_offset,omitempty"`
	LegacyUINOffset      *int  `json:"legacy_uin_offset,omitempty"`
	STLABI               *int  `json:"stl_abi,omitempty"`
	SendABI              *int  `json:"send_abi,omitempty"`
	LegacySendABI        *int  `json:"legacy_send_abi,omitempty"`
	RecvPrefixMode       *int  `json:"recv_prefix_mode,omitempty"`
	LegacyRecvPrefixMode *int  `json:"legacy_recv_prefix_mode,omitempty"`
	RecvLayoutHint       *int  `json:"recv_layout_hint,omitempty"`
	LegacyRecvLayoutHint *int  `json:"legacy_recv_layout_hint,omitempty"`
}

// CompatEntry describes one version/hash rule inside compat/qq.json.
type CompatEntry struct {
	Platform       Platform        `json:"platform"`
	QQVersionRange string          `json:"qq_version_range"`
	Tier           CompatTier      `json:"tier"`
	MSFModes       []MSFMode       `json:"msf_modes"`
	WrapperSHA256  []string        `json:"wrapper_sha256,omitempty"`
	Anchors        CompatAnchors   `json:"anchors"`
	ABI            *CompatABIHints `json:"abi,omitempty"`
	Notes          string          `json:"notes,omitempty"`
}

// CompatManifest is the validated compatibility matrix root object.
type CompatManifest struct {
	Schema        string        `json:"$schema,omitempty"`
	SchemaVersion int           `json:"schema_version"`
	Entries       []CompatEntry `json:"entries"`
}

// CompatQuery specifies the target environment to evaluate against a CompatManifest.
type CompatQuery struct {
	Platform        Platform
	QQVersion       string
	WrapperSHA256   string
	AllowUnverified bool
}

// CompatDecision is the deterministic policy outcome from ResolveCompatEntry.
type CompatDecision struct {
	Allowed    bool         `json:"allowed"`
	Tier       CompatTier   `json:"tier"`
	Entry      *CompatEntry `json:"entry,omitempty"`
	Reason     CompatReason `json:"reason"`
	Diagnostic string       `json:"diagnostic"`
}

// VersionComparator represents one parsed comparator clause in a version range expression.
type VersionComparator struct {
	Op      string
	Version string
}

// CompatValidationError reports a schema or invariant violation in a compatibility manifest.
type CompatValidationError struct {
	Message string
}

func (e *CompatValidationError) Error() string {
	return "compat validation error: " + e.Message
}

func validationErr(format string, args ...any) error {
	return &CompatValidationError{Message: fmt.Sprintf(format, args...)}
}

var (
	validPlatforms = map[string]Platform{
		string(PlatformWinX64):     PlatformWinX64,
		string(PlatformWinARM64):   PlatformWinARM64,
		string(PlatformLinuxX64):   PlatformLinuxX64,
		string(PlatformLinuxARM64): PlatformLinuxARM64,
	}
	validTiers = map[string]CompatTier{
		string(TierVerified):     TierVerified,
		string(TierExperimental): TierExperimental,
		string(TierBlocked):      TierBlocked,
	}
	validModes = map[string]MSFMode{
		string(ModeLegacy): ModeLegacy,
		string(ModeCore):   ModeCore,
	}
	allowedRootKeys = map[string]bool{
		"$schema":        true,
		"schema_version": true,
		"entries":        true,
	}
	allowedEntryKeys = map[string]bool{
		"platform":         true,
		"qq_version_range": true,
		"tier":             true,
		"msf_modes":        true,
		"wrapper_sha256":   true,
		"anchors":          true,
		"abi":              true,
		"notes":            true,
	}
	allowedAnchorKeys = map[string]bool{
		"core_send_log":   true,
		"legacy_send_log": true,
		"core_recv_log":   true,
		"legacy_recv_log": true,
		"recv_log":        true,
		"rtti_legacy":     true,
		"rtti_core":       true,
	}
	allowedABIKeys = map[string]bool{
		"api_offset_hint":         true,
		"legacy_api_offset_hint":  true,
		"sign_cb_offset":          true,
		"sign_cb_is_std_function": true,
		"messenger_offset":        true,
		"uin_offset":              true,
		"legacy_uin_offset":       true,
		"stl_abi":                 true,
		"send_abi":                true,
		"legacy_send_abi":         true,
		"recv_prefix_mode":        true,
		"legacy_recv_prefix_mode": true,
		"recv_layout_hint":        true,
		"legacy_recv_layout_hint": true,
	}

	qqVersionRe  = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)(?:[.-](\d+))?$`)
	rangeCompRe  = regexp.MustCompile(`^(>=|<=|>|<|=)?(\d+\.\d+\.\d+(?:[.-]\d+)?)$`)
	sha256HexRe  = regexp.MustCompile(`^[0-9A-Fa-f]{64}$`)
	intLiteralRe = regexp.MustCompile(`^-?\d+$`)
)

// EmbeddedCompatJSON returns a copy of the embedded compat/qq.json bytes.
func EmbeddedCompatJSON() []byte {
	out := make([]byte, len(embeddedCompatJSON))
	copy(out, embeddedCompatJSON)
	return out
}

// EmbeddedCompatSchemaJSON returns a copy of the embedded compat/qq.schema.json bytes.
func EmbeddedCompatSchemaJSON() []byte {
	out := make([]byte, len(embeddedCompatSchemaJSON))
	copy(out, embeddedCompatSchemaJSON)
	return out
}

// LoadDefaultCompatManifest parses and validates the embedded compat/qq.json manifest.
func LoadDefaultCompatManifest() (*CompatManifest, error) {
	return ParseCompatManifest(embeddedCompatJSON)
}

// LoadCompatManifest loads and validates an external manifest file, or falls back to
// the embedded default manifest when filePath is empty.
func LoadCompatManifest(filePath string) (*CompatManifest, error) {
	if strings.TrimSpace(filePath) == "" {
		return LoadDefaultCompatManifest()
	}
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return nil, validationErr("failed to read compat manifest %q: %v", filePath, err)
	}
	return ParseCompatManifest(raw)
}

// ParseCompatManifest strictly parses and validates raw JSON bytes against the
// compatibility matrix schema (schema_version == 1, exact key allowlists, zero raw RVAs).
func ParseCompatManifest(raw []byte) (*CompatManifest, error) {
	if len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF {
		return nil, validationErr("manifest must not contain UTF-8 BOM")
	}
	val, err := decodeStrictJSON(raw)
	if err != nil {
		return nil, validationErr("failed to parse compat manifest JSON: %v", err)
	}
	return validateCompatManifestValue(val)
}

// ParseQQVersion parses a 3- or 4-part QQ version string into (major, minor, patch, build).
// Both dot and hyphen separators are accepted for the 4th segment (e.g. "9.9.37-54395" == "9.9.37.54395").
func ParseQQVersion(v string) ([4]int, error) {
	var tuple [4]int
	m := qqVersionRe.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return tuple, validationErr("invalid QQ version: %q", v)
	}
	for i := 0; i < 3; i++ {
		n, err := strconv.Atoi(m[i+1])
		if err != nil || n < 0 {
			return tuple, validationErr("invalid QQ version component in %q", v)
		}
		tuple[i] = n
	}
	if m[4] != "" {
		n, err := strconv.Atoi(m[4])
		if err != nil || n < 0 {
			return tuple, validationErr("invalid QQ version build component in %q", v)
		}
		tuple[3] = n
	}
	return tuple, nil
}

// CompareQQVersion compares two QQ version strings as 4-part numeric tuples.
// Returns -1 if a < b, 0 if a == b, or +1 if a > b.
func CompareQQVersion(a, b string) (int, error) {
	ta, err := ParseQQVersion(a)
	if err != nil {
		return 0, err
	}
	tb, err := ParseQQVersion(b)
	if err != nil {
		return 0, err
	}
	for i := 0; i < 4; i++ {
		if ta[i] != tb[i] {
			if ta[i] < tb[i] {
				return -1, nil
			}
			return 1, nil
		}
	}
	return 0, nil
}

// ParseVersionRange parses a space-separated conjunction of version comparators
// (supporting >=, <=, >, <, =, or an implicit = when the operator is omitted).
func ParseVersionRange(rangeExpr string) ([]VersionComparator, error) {
	tokens := strings.Fields(rangeExpr)
	if len(tokens) == 0 {
		return nil, validationErr("qq_version_range cannot be empty")
	}
	out := make([]VersionComparator, 0, len(tokens))
	for _, tok := range tokens {
		m := rangeCompRe.FindStringSubmatch(tok)
		if m == nil {
			return nil, validationErr("invalid version comparator: %q", tok)
		}
		op := m[1]
		if op == "" {
			op = "="
		}
		if _, err := ParseQQVersion(m[2]); err != nil {
			return nil, err
		}
		out = append(out, VersionComparator{Op: op, Version: m[2]})
	}
	return out, nil
}

// MatchesVersionRange reports whether version satisfies every comparator in rangeExpr.
func MatchesVersionRange(version, rangeExpr string) (bool, error) {
	if _, err := ParseQQVersion(version); err != nil {
		return false, err
	}
	comps, err := ParseVersionRange(rangeExpr)
	if err != nil {
		return false, err
	}
	for _, c := range comps {
		cmp, err := CompareQQVersion(version, c.Version)
		if err != nil {
			return false, err
		}
		switch c.Op {
		case "=":
			if cmp != 0 {
				return false, nil
			}
		case ">":
			if !(cmp > 0) {
				return false, nil
			}
		case ">=":
			if !(cmp >= 0) {
				return false, nil
			}
		case "<":
			if !(cmp < 0) {
				return false, nil
			}
		case "<=":
			if !(cmp <= 0) {
				return false, nil
			}
		default:
			return false, validationErr("unsupported comparator operator: %q", c.Op)
		}
	}
	return true, nil
}

// ExactCompatVersion extracts the single pinned QQ version when rangeExpr is an
// exact equality expression (e.g. "=9.9.37-54395" or "9.9.37-54395").
func ExactCompatVersion(rangeExpr string) (string, bool) {
	comps, err := ParseVersionRange(rangeExpr)
	if err != nil || len(comps) != 1 || comps[0].Op != "=" {
		return "", false
	}
	return comps[0].Version, true
}

// ResolveUniqueVersionBySHA256 returns the exact QQ version string when wrapperSHA256
// uniquely matches a single entry for platform in manifest whose qq_version_range pins
// an exact version (e.g. "=9.9.37-54395"). Returns "" on zero, ambiguous, or ranged matches.
func ResolveUniqueVersionBySHA256(manifest *CompatManifest, platform Platform, wrapperSHA256 string) string {
	if manifest == nil {
		return ""
	}
	normHash := strings.ToUpper(strings.TrimSpace(wrapperSHA256))
	if normHash == "" {
		return ""
	}
	var matched *CompatEntry
	for i := range manifest.Entries {
		e := &manifest.Entries[i]
		if e.Platform != platform || len(e.WrapperSHA256) == 0 {
			continue
		}
		if containsUpperHash(e.WrapperSHA256, normHash) {
			if matched != nil {
				return ""
			}
			matched = e
		}
	}
	if matched == nil {
		return ""
	}
	ver, ok := ExactCompatVersion(matched.QQVersionRange)
	if !ok {
		return ""
	}
	return ver
}

// IsValidSHA256Hex reports whether s is a 64-character hexadecimal SHA-256 digest.
func IsValidSHA256Hex(s string) bool {
	return sha256HexRe.MatchString(strings.TrimSpace(s))
}

// ResolveCompatEntry evaluates a query against manifest with strict precedence:
// blocked > wrapper_sha256 exact pin > verified > experimental.
//
// If query.QQVersion is empty and query.WrapperSHA256 is provided, matching falls back
// to exact platform + wrapper_sha256 lookup.
func ResolveCompatEntry(manifest *CompatManifest, query CompatQuery) CompatDecision {
	normHash := strings.ToUpper(strings.TrimSpace(query.WrapperSHA256))
	verStr := strings.TrimSpace(query.QQVersion)
	hashTag := normHash
	if hashTag == "" {
		hashTag = "unknown"
	}
	verTag := verStr
	if verTag == "" {
		verTag = "unknown"
	}
	tag := fmt.Sprintf("platform=%s qq=%s wrapper_sha256=%s", query.Platform, verTag, hashTag)

	if manifest == nil {
		return CompatDecision{
			Allowed:    false,
			Tier:       TierUnknown,
			Reason:     ReasonUnknownVersion,
			Diagnostic: "manifest is nil: " + tag,
		}
	}

	type candidate struct {
		entry  CompatEntry
		pinned bool
	}
	var matched []candidate

	if verStr != "" {
		if _, err := ParseQQVersion(verStr); err != nil {
			return CompatDecision{
				Allowed:    false,
				Tier:       TierUnknown,
				Reason:     ReasonUnknownVersion,
				Diagnostic: fmt.Sprintf("invalid qq version (%v): %s", err, tag),
			}
		}
		for _, e := range manifest.Entries {
			if e.Platform != query.Platform {
				continue
			}
			ok, err := MatchesVersionRange(verStr, e.QQVersionRange)
			if err != nil || !ok {
				continue
			}
			if len(e.WrapperSHA256) == 0 {
				matched = append(matched, candidate{entry: e, pinned: false})
				continue
			}
			if normHash != "" && containsUpperHash(e.WrapperSHA256, normHash) {
				matched = append(matched, candidate{entry: e, pinned: true})
			}
		}
	} else if normHash != "" {
		for _, e := range manifest.Entries {
			if e.Platform != query.Platform || len(e.WrapperSHA256) == 0 {
				continue
			}
			if containsUpperHash(e.WrapperSHA256, normHash) {
				matched = append(matched, candidate{entry: e, pinned: true})
			}
		}
	}

	// Highest precedence: blocked (prefer pinned blocked if multiple blocked entries match).
	var blockedCand *candidate
	for i := range matched {
		if matched[i].entry.Tier != TierBlocked {
			continue
		}
		if blockedCand == nil || (matched[i].pinned && !blockedCand.pinned) {
			c := matched[i]
			blockedCand = &c
		}
	}
	if blockedCand != nil {
		entryCopy := cloneCompatEntry(blockedCand.entry)
		return CompatDecision{
			Allowed:    false,
			Tier:       TierBlocked,
			Entry:      &entryCopy,
			Reason:     ReasonBlocked,
			Diagnostic: "blocked: " + tag,
		}
	}

	if len(matched) == 0 {
		if query.AllowUnverified {
			return CompatDecision{
				Allowed:    true,
				Tier:       TierUnverified,
				Reason:     ReasonUnverifiedAllowed,
				Diagnostic: "unverified(opt-in): " + tag,
			}
		}
		return CompatDecision{
			Allowed:    false,
			Tier:       TierUnknown,
			Reason:     ReasonUnknownVersion,
			Diagnostic: "unknown version: " + tag,
		}
	}

	// Sort remaining candidates deterministically:
	// wrapper_sha256 exact pin > verified > experimental.
	sort.SliceStable(matched, func(i, j int) bool {
		if matched[i].pinned != matched[j].pinned {
			return matched[i].pinned
		}
		vi := matched[i].entry.Tier == TierVerified
		vj := matched[j].entry.Tier == TierVerified
		if vi != vj {
			return vi
		}
		return false
	})

	best := cloneCompatEntry(matched[0].entry)
	if best.Tier == TierVerified {
		return CompatDecision{
			Allowed:    true,
			Tier:       TierVerified,
			Entry:      &best,
			Reason:     ReasonVerified,
			Diagnostic: "verified: " + tag,
		}
	}
	if query.AllowUnverified {
		return CompatDecision{
			Allowed:    true,
			Tier:       TierExperimental,
			Entry:      &best,
			Reason:     ReasonExperimentalAllowed,
			Diagnostic: "experimental(opt-in): " + tag,
		}
	}
	return CompatDecision{
		Allowed:    false,
		Tier:       TierExperimental,
		Entry:      &best,
		Reason:     ReasonExperimentalRequiresOptIn,
		Diagnostic: "experimental(blocked): " + tag,
	}
}

// FormatQUA assembles the canonical QQNT QUA identifier from platform and QQ version.
// Examples:
//   - win-x64 + "9.9.37-54395"   -> "V1_WIN_NQ_9.9.37_54395_GW_B"
//   - win-x64 + "9.9.37.54395"   -> "V1_WIN_NQ_9.9.37_54395_GW_B"
//   - linux-x64 + "3.2.36-55173" -> "V1_LNX_NQ_3.2.36_55173_GW_B"
//   - linux-x64 + "3.2.36"       -> "V1_LNX_NQ_3.2.36_GW_B"
func FormatQUA(platform Platform, qqVersion string) string {
	clean := strings.TrimSpace(qqVersion)
	if clean == "" {
		return ""
	}
	prefix := ""
	switch platform {
	case PlatformWinX64, PlatformWinARM64:
		prefix = "V1_WIN_NQ"
	case PlatformLinuxX64, PlatformLinuxARM64:
		prefix = "V1_LNX_NQ"
	default:
		return ""
	}

	baseVer := clean
	buildPart := ""
	if idx := strings.IndexByte(clean, '-'); idx >= 0 {
		baseVer = clean[:idx]
		buildPart = clean[idx+1:]
	} else if parts := strings.Split(clean, "."); len(parts) == 4 {
		baseVer = strings.Join(parts[:3], ".")
		buildPart = parts[3]
	}
	if baseVer == "" {
		return ""
	}
	if buildPart != "" {
		return fmt.Sprintf("%s_%s_%s_GW_B", prefix, baseVer, buildPart)
	}
	return fmt.Sprintf("%s_%s_GW_B", prefix, baseVer)
}

func containsUpperHash(list []string, upperTarget string) bool {
	for _, h := range list {
		if strings.ToUpper(h) == upperTarget {
			return true
		}
	}
	return false
}

func cloneCompatEntry(src CompatEntry) CompatEntry {
	dst := src
	if src.MSFModes != nil {
		dst.MSFModes = append([]MSFMode(nil), src.MSFModes...)
	}
	if src.WrapperSHA256 != nil {
		dst.WrapperSHA256 = append([]string(nil), src.WrapperSHA256...)
	}
	if src.ABI != nil {
		abiCopy := *src.ABI
		abiCopy.APIOffsetHint = cloneIntPtr(src.ABI.APIOffsetHint)
		abiCopy.LegacyAPIOffsetHint = cloneIntPtr(src.ABI.LegacyAPIOffsetHint)
		abiCopy.SignCBOffset = cloneIntPtr(src.ABI.SignCBOffset)
		abiCopy.SignCBIsStdFunction = cloneBoolPtr(src.ABI.SignCBIsStdFunction)
		abiCopy.MessengerOffset = cloneIntPtr(src.ABI.MessengerOffset)
		abiCopy.UINOffset = cloneIntPtr(src.ABI.UINOffset)
		abiCopy.LegacyUINOffset = cloneIntPtr(src.ABI.LegacyUINOffset)
		abiCopy.STLABI = cloneIntPtr(src.ABI.STLABI)
		abiCopy.SendABI = cloneIntPtr(src.ABI.SendABI)
		abiCopy.LegacySendABI = cloneIntPtr(src.ABI.LegacySendABI)
		abiCopy.RecvPrefixMode = cloneIntPtr(src.ABI.RecvPrefixMode)
		abiCopy.LegacyRecvPrefixMode = cloneIntPtr(src.ABI.LegacyRecvPrefixMode)
		abiCopy.RecvLayoutHint = cloneIntPtr(src.ABI.RecvLayoutHint)
		abiCopy.LegacyRecvLayoutHint = cloneIntPtr(src.ABI.LegacyRecvLayoutHint)
		dst.ABI = &abiCopy
	}
	return dst
}

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// decodeStrictJSON decodes a single JSON document while rejecting duplicate object keys
// and trailing tokens, preserving numbers as json.Number.
func decodeStrictJSON(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	val, err := decodeStrictValue(dec, 0)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("unexpected trailing JSON token")
		}
		return nil, err
	}
	return val, nil
}

const maxJSONNestingDepth = 32

func decodeStrictValue(dec *json.Decoder, depth int) (any, error) {
	if depth > maxJSONNestingDepth {
		return nil, fmt.Errorf("JSON nesting depth exceeds %d", maxJSONNestingDepth)
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return tok, nil
	}
	switch delim {
	case '{':
		obj := make(map[string]any)
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, ok := keyTok.(string)
			if !ok {
				return nil, fmt.Errorf("expected object key string")
			}
			if _, dup := obj[key]; dup {
				return nil, fmt.Errorf("duplicate JSON key %q", key)
			}
			val, err := decodeStrictValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			obj[key] = val
		}
		endTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if endTok != json.Delim('}') {
			return nil, fmt.Errorf("expected closing '}'")
		}
		return obj, nil
	case '[':
		arr := make([]any, 0)
		for dec.More() {
			val, err := decodeStrictValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			arr = append(arr, val)
		}
		endTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if endTok != json.Delim(']') {
			return nil, fmt.Errorf("expected closing ']'")
		}
		return arr, nil
	default:
		return nil, fmt.Errorf("unexpected JSON delimiter %q", delim)
	}
}

func assertAllowedKeys(obj map[string]any, allowed map[string]bool, ctx string) error {
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !allowed[k] {
			lower := strings.ToLower(k)
			if strings.Contains(lower, "rva") || strings.Contains(lower, "addr") || lower == "offset" || lower == "va" {
				return validationErr("%s: raw RVA/address key %q is strictly forbidden", ctx, k)
			}
			return validationErr("%s: disallowed key %q", ctx, k)
		}
	}
	return nil
}

func parseStrictInt(raw any, ctx string, minVal, maxVal int) (int, error) {
	num, ok := raw.(json.Number)
	if !ok {
		return 0, validationErr("%s must be an integer in [%d, %d]", ctx, minVal, maxVal)
	}
	s := num.String()
	if !intLiteralRe.MatchString(s) {
		return 0, validationErr("%s must be an integer in [%d, %d]", ctx, minVal, maxVal)
	}
	v, err := strconv.Atoi(s)
	if err != nil || v < minVal || v > maxVal {
		return 0, validationErr("%s must be an integer in [%d, %d]", ctx, minVal, maxVal)
	}
	return v, nil
}

func validateCompatManifestValue(raw any) (*CompatManifest, error) {
	root, ok := raw.(map[string]any)
	if !ok {
		return nil, validationErr("manifest root must be an object")
	}
	if err := assertAllowedKeys(root, allowedRootKeys, "root"); err != nil {
		return nil, err
	}

	manifest := &CompatManifest{SchemaVersion: 1}
	if schemaVal, exists := root["$schema"]; exists {
		s, ok := schemaVal.(string)
		if !ok || len(s) == 0 {
			return nil, validationErr("root.$schema must be a non-empty string")
		}
		manifest.Schema = s
	}

	svRaw, exists := root["schema_version"]
	if !exists {
		return nil, validationErr("root.schema_version is required")
	}
	sv, err := parseStrictInt(svRaw, "root.schema_version", 1, 1)
	if err != nil || sv != 1 {
		return nil, validationErr("root.schema_version must be 1")
	}

	entriesRaw, exists := root["entries"]
	if !exists {
		return nil, validationErr("root.entries is required")
	}
	entriesArr, ok := entriesRaw.([]any)
	if !ok {
		return nil, validationErr("root.entries must be an array")
	}

	entries := make([]CompatEntry, 0, len(entriesArr))
	for idx, itemRaw := range entriesArr {
		entry, err := validateCompatEntry(itemRaw, fmt.Sprintf("entries[%d]", idx))
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	manifest.Entries = entries
	return manifest, nil
}

func validateCompatEntry(raw any, ctx string) (CompatEntry, error) {
	var zero CompatEntry
	obj, ok := raw.(map[string]any)
	if !ok {
		return zero, validationErr("%s must be an object", ctx)
	}
	if err := assertAllowedKeys(obj, allowedEntryKeys, ctx); err != nil {
		return zero, err
	}

	platStr, ok := obj["platform"].(string)
	if !ok {
		return zero, validationErr("%s.platform is invalid", ctx)
	}
	plat, ok := validPlatforms[platStr]
	if !ok {
		return zero, validationErr("%s.platform is invalid: %q", ctx, platStr)
	}

	verRange, ok := obj["qq_version_range"].(string)
	if !ok {
		return zero, validationErr("%s.qq_version_range must be a string", ctx)
	}
	if len(verRange) < 5 {
		return zero, validationErr("%s.qq_version_range must have length >= 5", ctx)
	}
	if _, err := ParseVersionRange(verRange); err != nil {
		return zero, validationErr("%s.qq_version_range: %v", ctx, err)
	}

	tierStr, ok := obj["tier"].(string)
	if !ok {
		return zero, validationErr("%s.tier is invalid", ctx)
	}
	tier, ok := validTiers[tierStr]
	if !ok {
		return zero, validationErr("%s.tier is invalid: %q", ctx, tierStr)
	}

	modesArr, ok := obj["msf_modes"].([]any)
	if !ok || len(modesArr) == 0 {
		return zero, validationErr("%s.msf_modes must be a non-empty array", ctx)
	}
	seenModes := make(map[MSFMode]bool, len(modesArr))
	modes := make([]MSFMode, 0, len(modesArr))
	for _, mRaw := range modesArr {
		mStr, ok := mRaw.(string)
		if !ok {
			return zero, validationErr("%s.msf_modes contains non-string mode", ctx)
		}
		mode, ok := validModes[mStr]
		if !ok || seenModes[mode] {
			return zero, validationErr("%s.msf_modes contains invalid or duplicate mode %q", ctx, mStr)
		}
		seenModes[mode] = true
		modes = append(modes, mode)
	}

	var hashes []string
	if shaRaw, exists := obj["wrapper_sha256"]; exists {
		shaArr, ok := shaRaw.([]any)
		if !ok || len(shaArr) == 0 {
			return zero, validationErr("%s.wrapper_sha256 must be a non-empty array", ctx)
		}
		seenHash := make(map[string]bool, len(shaArr))
		hashes = make([]string, 0, len(shaArr))
		for _, hRaw := range shaArr {
			hStr, ok := hRaw.(string)
			if !ok || !sha256HexRe.MatchString(hStr) {
				return zero, validationErr("%s.wrapper_sha256 contains invalid SHA-256", ctx)
			}
			up := strings.ToUpper(hStr)
			if seenHash[up] {
				return zero, validationErr("%s.wrapper_sha256 contains duplicate %q", ctx, up)
			}
			seenHash[up] = true
			hashes = append(hashes, up)
		}
	}

	anchorsRaw, exists := obj["anchors"]
	if !exists {
		return zero, validationErr("%s.anchors is required", ctx)
	}
	anchors, err := validateCompatAnchors(anchorsRaw, ctx+".anchors")
	if err != nil {
		return zero, err
	}

	var abiHints *CompatABIHints
	if abiRaw, exists := obj["abi"]; exists {
		parsedABI, err := validateCompatABI(abiRaw, ctx+".abi")
		if err != nil {
			return zero, err
		}
		abiHints = parsedABI
	}

	var notes string
	if notesRaw, exists := obj["notes"]; exists {
		nStr, ok := notesRaw.(string)
		if !ok {
			return zero, validationErr("%s.notes must be a string", ctx)
		}
		notes = nStr
	}

	return CompatEntry{
		Platform:       plat,
		QQVersionRange: verRange,
		Tier:           tier,
		MSFModes:       modes,
		WrapperSHA256:  hashes,
		Anchors:        anchors,
		ABI:            abiHints,
		Notes:          notes,
	}, nil
}

func validateCompatAnchors(raw any, ctx string) (CompatAnchors, error) {
	var out CompatAnchors
	obj, ok := raw.(map[string]any)
	if !ok {
		return out, validationErr("%s must be an object", ctx)
	}
	if err := assertAllowedKeys(obj, allowedAnchorKeys, ctx); err != nil {
		return out, err
	}
	if len(obj) == 0 {
		return out, validationErr("%s cannot be empty", ctx)
	}
	for k, v := range obj {
		s, ok := v.(string)
		if !ok || len(s) == 0 {
			return out, validationErr("%s.%s must be a non-empty string", ctx, k)
		}
		switch k {
		case "core_send_log":
			out.CoreSendLog = s
		case "legacy_send_log":
			out.LegacySendLog = s
		case "core_recv_log":
			out.CoreRecvLog = s
		case "legacy_recv_log":
			out.LegacyRecvLog = s
		case "recv_log":
			out.RecvLog = s
		case "rtti_legacy":
			out.RTTILegacy = s
		case "rtti_core":
			out.RTTICore = s
		}
	}
	return out, nil
}

func validateCompatABI(raw any, ctx string) (*CompatABIHints, error) {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, validationErr("%s must be an object", ctx)
	}
	if err := assertAllowedKeys(obj, allowedABIKeys, ctx); err != nil {
		return nil, err
	}
	if len(obj) == 0 {
		return nil, validationErr("%s cannot be empty", ctx)
	}

	out := &CompatABIHints{}
	readInt := func(key string, minVal, maxVal int) (*int, error) {
		val, exists := obj[key]
		if !exists {
			return nil, nil
		}
		n, err := parseStrictInt(val, ctx+"."+key, minVal, maxVal)
		if err != nil {
			return nil, err
		}
		return &n, nil
	}

	var err error
	if out.APIOffsetHint, err = readInt("api_offset_hint", 0, 4096); err != nil {
		return nil, err
	}
	if out.LegacyAPIOffsetHint, err = readInt("legacy_api_offset_hint", 0, 4096); err != nil {
		return nil, err
	}
	if out.SignCBOffset, err = readInt("sign_cb_offset", 0, 4096); err != nil {
		return nil, err
	}
	if val, exists := obj["sign_cb_is_std_function"]; exists {
		b, ok := val.(bool)
		if !ok {
			return nil, validationErr("%s.sign_cb_is_std_function must be a boolean", ctx)
		}
		out.SignCBIsStdFunction = &b
	}
	if out.MessengerOffset, err = readInt("messenger_offset", 0, 4096); err != nil {
		return nil, err
	}
	if out.UINOffset, err = readInt("uin_offset", 0, 4096); err != nil {
		return nil, err
	}
	if out.LegacyUINOffset, err = readInt("legacy_uin_offset", 0, 4096); err != nil {
		return nil, err
	}
	if out.STLABI, err = readInt("stl_abi", 0, 3); err != nil {
		return nil, err
	}
	if out.SendABI, err = readInt("send_abi", 0, 4); err != nil {
		return nil, err
	}
	if out.LegacySendABI, err = readInt("legacy_send_abi", 0, 4); err != nil {
		return nil, err
	}
	if out.RecvPrefixMode, err = readInt("recv_prefix_mode", 0, 5); err != nil {
		return nil, err
	}
	if out.LegacyRecvPrefixMode, err = readInt("legacy_recv_prefix_mode", 0, 5); err != nil {
		return nil, err
	}
	if out.RecvLayoutHint, err = readInt("recv_layout_hint", -1, 16); err != nil {
		return nil, err
	}
	if out.LegacyRecvLayoutHint, err = readInt("legacy_recv_layout_hint", -1, 16); err != nil {
		return nil, err
	}
	return out, nil
}
