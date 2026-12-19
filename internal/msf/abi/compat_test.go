package abi

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEmbeddedCompatManifestAndSchema(t *testing.T) {
	t.Parallel()

	// Embedded schema must be valid JSON without legacy brand identifiers.
	schemaRaw := EmbeddedCompatSchemaJSON()
	if len(schemaRaw) == 0 {
		t.Fatal("embedded qq.schema.json is empty")
	}
	var schemaObj map[string]any
	if err := json.Unmarshal(schemaRaw, &schemaObj); err != nil {
		t.Fatalf("embedded qq.schema.json is invalid JSON: %v", err)
	}
	if strings.Contains(strings.ToLower(string(schemaRaw)), "aero") {
		t.Fatalf("embedded qq.schema.json must not retain Aero branding")
	}

	m, err := LoadDefaultCompatManifest()
	if err != nil {
		t.Fatalf("LoadDefaultCompatManifest failed: %v", err)
	}
	if m.SchemaVersion != 1 {
		t.Fatalf("expected schema_version=1, got %d", m.SchemaVersion)
	}
	if len(m.Entries) != 4 {
		t.Fatalf("expected 4 entries in embedded compat/qq.json, got %d", len(m.Entries))
	}

	type wantRow struct {
		platform Platform
		verRange string
		ver      string
		sha      string
		rttiLeg  string
		rttiCore string
		apiOff   int
		uinOff   int
	}
	expected := []wantRow{
		{
			platform: PlatformLinuxX64,
			verRange: "=3.2.35-54395",
			ver:      "3.2.35-54395",
			sha:      "DC5209E20002735E31A20C9CDED0A807D1DB4779277DEC66C9221EA28A870328",
			rttiLeg:  "N2nt10MSFServiceE",
			rttiCore: "N2nt14MSFCoreServiceE",
			apiOff:   0,
			uinOff:   552,
		},
		{
			platform: PlatformLinuxX64,
			verRange: "=3.2.36-55173",
			ver:      "3.2.36-55173",
			sha:      "81E4FC55328996902706DEDECDDB145114A74BF805702632AC6685027BD23C77",
			rttiLeg:  "N2nt10MSFServiceE",
			rttiCore: "N2nt14MSFCoreServiceE",
			apiOff:   0,
			uinOff:   552,
		},
		{
			platform: PlatformWinX64,
			verRange: "=9.9.37-54395",
			ver:      "9.9.37-54395",
			sha:      "FED532AD58D2404DCEDF2858554E8FA52A5F4E65B271C008D2FACA4011D7D4A2",
			rttiLeg:  ".?AVMSFService@nt@@",
			rttiCore: ".?AVMSFCoreService@nt@@",
			apiOff:   16,
			uinOff:   520,
		},
		{
			platform: PlatformWinX64,
			verRange: "=9.9.38-55723",
			ver:      "9.9.38-55723",
			sha:      "58677B337612F16905B8467E0E810976A0E4E82CFB58EBABE40F9B5B93ABE30F",
			rttiLeg:  ".?AVMSFService@nt@@",
			rttiCore: ".?AVMSFCoreService@nt@@",
			apiOff:   16,
			uinOff:   520,
		},
	}

	for _, w := range expected {
		var found *CompatEntry
		for i := range m.Entries {
			if m.Entries[i].Platform == w.platform && m.Entries[i].QQVersionRange == w.verRange {
				found = &m.Entries[i]
				break
			}
		}
		if found == nil {
			t.Fatalf("missing entry %s %s", w.platform, w.verRange)
		}
		if found.Tier != TierExperimental {
			t.Errorf("%s %s: expected tier experimental, got %s", w.platform, w.verRange, found.Tier)
		}
		if len(found.MSFModes) != 2 || found.MSFModes[0] != ModeLegacy || found.MSFModes[1] != ModeCore {
			t.Errorf("%s %s: unexpected msf_modes %v", w.platform, w.verRange, found.MSFModes)
		}
		if len(found.WrapperSHA256) != 1 || found.WrapperSHA256[0] != w.sha {
			t.Errorf("%s %s: unexpected wrapper_sha256 %v", w.platform, w.verRange, found.WrapperSHA256)
		}
		if found.Anchors.RTTILegacy != w.rttiLeg || found.Anchors.RTTICore != w.rttiCore {
			t.Errorf("%s %s: unexpected RTTI anchors %+v", w.platform, w.verRange, found.Anchors)
		}
		if found.ABI == nil || found.ABI.APIOffsetHint == nil || *found.ABI.APIOffsetHint != w.apiOff {
			t.Errorf("%s %s: unexpected api_offset_hint", w.platform, w.verRange)
		}
		if found.ABI.UINOffset == nil || *found.ABI.UINOffset != w.uinOff {
			t.Errorf("%s %s: unexpected uin_offset", w.platform, w.verRange)
		}

		deny := ResolveCompatEntry(m, CompatQuery{Platform: w.platform, QQVersion: w.ver, WrapperSHA256: w.sha})
		if deny.Allowed || deny.Reason != ReasonExperimentalRequiresOptIn {
			t.Errorf("%s %s: expected experimental deny, got %+v", w.platform, w.verRange, deny)
		}
		allow := ResolveCompatEntry(m, CompatQuery{Platform: w.platform, QQVersion: w.ver, WrapperSHA256: w.sha, AllowUnverified: true})
		if !allow.Allowed || allow.Reason != ReasonExperimentalAllowed {
			t.Errorf("%s %s: expected experimental opt-in allow, got %+v", w.platform, w.verRange, allow)
		}
	}
}

func TestParseCompatManifestRejectsInvalidAndRawRVAKeys(t *testing.T) {
	t.Parallel()

	sampleHash := strings.Repeat("A", 64)
	validEntry := func(extra string) string {
		if extra != "" {
			extra = "," + extra
		}
		return fmt.Sprintf(`{"schema_version":1,"entries":[{"platform":"win-x64","qq_version_range":">=9.9.17 <9.10.0","tier":"verified","msf_modes":["legacy","core"],"anchors":{"core_send_log":"SendSSORequest cmd={} req_size={}"}%s}]}`, extra)
	}

	badPayloads := []struct {
		name string
		raw  []byte
	}{
		{"null", []byte("null")},
		{"array", []byte("[]")},
		{"bom", append([]byte{0xEF, 0xBB, 0xBF}, []byte(`{"schema_version":1,"entries":[]}`)...)},
		{"trailing_garbage", []byte(`{"schema_version":1,"entries":[]} {}`)},
		{"duplicate_root_key", []byte(`{"schema_version":1,"schema_version":1,"entries":[]}`)},
		{"wrong_schema_version", []byte(`{"schema_version":2,"entries":[]}`)},
		{"string_schema_version", []byte(`{"schema_version":"1","entries":[]}`)},
		{"float_schema_version", []byte(`{"schema_version":1.5,"entries":[]}`)},
		{"unknown_root_key", []byte(`{"schema_version":1,"entries":[],"extra":1}`)},
		{"case_mismatch_root_key", []byte(`{"Schema_Version":1,"entries":[]}`)},
		{"entry_raw_rva", []byte(validEntry(`"rva":"0x1234"`))},
		{"entry_raw_send_rva", []byte(validEntry(`"send_rva":"0x1234"`))},
		{"entry_raw_recv_rva", []byte(validEntry(`"recv_rva":"0x5678"`))},
		{"entry_raw_offset", []byte(validEntry(`"offset":16`))},
		{"entry_raw_address", []byte(validEntry(`"address":"0x140001000"`))},
		{"bad_platform", []byte(`{"schema_version":1,"entries":[{"platform":"darwin-arm64","qq_version_range":">=9.9.17","tier":"verified","msf_modes":["core"],"anchors":{"core_send_log":"a"}}]}`)},
		{"bad_tier", []byte(`{"schema_version":1,"entries":[{"platform":"win-x64","qq_version_range":">=9.9.17","tier":"unknown","msf_modes":["core"],"anchors":{"core_send_log":"a"}}]}`)},
		{"empty_modes", []byte(`{"schema_version":1,"entries":[{"platform":"win-x64","qq_version_range":">=9.9.17","tier":"verified","msf_modes":[],"anchors":{"core_send_log":"a"}}]}`)},
		{"dup_modes", []byte(`{"schema_version":1,"entries":[{"platform":"win-x64","qq_version_range":">=9.9.17","tier":"verified","msf_modes":["legacy","legacy"],"anchors":{"core_send_log":"a"}}]}`)},
		{"empty_range", []byte(`{"schema_version":1,"entries":[{"platform":"win-x64","qq_version_range":"","tier":"verified","msf_modes":["core"],"anchors":{"core_send_log":"a"}}]}`)},
		{"tilde_range", []byte(`{"schema_version":1,"entries":[{"platform":"win-x64","qq_version_range":"~9.9.17","tier":"verified","msf_modes":["core"],"anchors":{"core_send_log":"a"}}]}`)},
		{"empty_anchors", []byte(`{"schema_version":1,"entries":[{"platform":"win-x64","qq_version_range":">=9.9.17","tier":"verified","msf_modes":["core"],"anchors":{}}]}`)},
		{"anchor_raw_send_rva", []byte(`{"schema_version":1,"entries":[{"platform":"win-x64","qq_version_range":">=9.9.17","tier":"verified","msf_modes":["core"],"anchors":{"send_rva":"0x10"}}]}`)},
		{"empty_abi", []byte(validEntry(`"abi":{}`))},
		{"abi_raw_send_rva", []byte(validEntry(`"abi":{"send_rva":1}`))},
		{"abi_raw_recv_rva", []byte(validEntry(`"abi":{"recv_rva":1}`))},
		{"abi_raw_offset", []byte(validEntry(`"abi":{"offset":1}`))},
		{"abi_send_abi_oob", []byte(validEntry(`"abi":{"send_abi":9}`))},
		{"abi_stl_abi_neg", []byte(validEntry(`"abi":{"stl_abi":-1}`))},
		{"abi_sign_cb_oob", []byte(validEntry(`"abi":{"sign_cb_offset":99999}`))},
		{"abi_sign_cb_bool_bad", []byte(validEntry(`"abi":{"sign_cb_is_std_function":1}`))},
		{"abi_uin_neg", []byte(validEntry(`"abi":{"uin_offset":-1}`))},
		{"abi_uin_oob", []byte(validEntry(`"abi":{"uin_offset":99999}`))},
		{"abi_legacy_send_oob", []byte(validEntry(`"abi":{"legacy_send_abi":9}`))},
		{"abi_legacy_api_oob", []byte(validEntry(`"abi":{"legacy_api_offset_hint":99999}`))},
		{"abi_recv_layout_neg2", []byte(validEntry(`"abi":{"recv_layout_hint":-2}`))},
		{"abi_recv_layout_17", []byte(validEntry(`"abi":{"recv_layout_hint":17}`))},
		{"abi_float_int", []byte(validEntry(`"abi":{"uin_offset":520.5}`))},
		{"bad_sha256", []byte(validEntry(`"wrapper_sha256":["not-hex"]`))},
		{"dup_sha256_case", []byte(validEntry(fmt.Sprintf(`"wrapper_sha256":[%q,%q]`, sampleHash, strings.ToLower(sampleHash))))},
		{"empty_sha256", []byte(validEntry(`"wrapper_sha256":[]`))},
	}

	for _, tc := range badPayloads {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseCompatManifest(tc.raw)
			if err == nil {
				t.Fatalf("expected validation error for %s, got nil", tc.name)
			}
			var ve *CompatValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("expected *CompatValidationError for %s, got %T (%v)", tc.name, err, err)
			}
		})
	}
}

func TestVersionComparisonAndRangeProperty(t *testing.T) {
	t.Parallel()

	cmp, err := CompareQQVersion("9.9.37-54395", "9.9.37.54395")
	if err != nil || cmp != 0 {
		t.Fatalf("expected 9.9.37-54395 == 9.9.37.54395, got cmp=%d err=%v", cmp, err)
	}
	cmp, err = CompareQQVersion("9.9.17", "9.9.17.1")
	if err != nil || cmp >= 0 {
		t.Fatalf("expected 9.9.17 < 9.9.17.1, got cmp=%d err=%v", cmp, err)
	}
	ok, err := MatchesVersionRange("9.9.37-54395", ">=9.9.17 <9.10.0")
	if err != nil || !ok {
		t.Fatalf("expected match for 9.9.37-54395 in >=9.9.17 <9.10.0, got ok=%v err=%v", ok, err)
	}
	ok, err = MatchesVersionRange("9.10.0.0", ">=9.9.17 <9.10.0")
	if err != nil || ok {
		t.Fatalf("expected non-match for 9.10.0.0, got ok=%v err=%v", ok, err)
	}
	ok, err = MatchesVersionRange("9.9.37.54395", "=9.9.37-54395")
	if err != nil || !ok {
		t.Fatalf("expected exact match across dot/hyphen separator, got ok=%v err=%v", ok, err)
	}
	ok, err = MatchesVersionRange("9.9.37-54395", "9.9.37.54395")
	if err != nil || !ok {
		t.Fatalf("expected implicit = match, got ok=%v err=%v", ok, err)
	}

	// Deterministic LCG property test: 50+ random version range comparisons and order invariants.
	var seed uint32 = 0x12345678
	next := func() uint32 {
		seed = seed*1664525 + 1013904223
		return seed
	}
	for i := 0; i < 60; i++ {
		minor := int(next() % 20)
		patch := int(next() % 60)
		build := int(next() % 60000)
		sep := "-"
		if i%2 == 1 {
			sep = "."
		}
		v := fmt.Sprintf("9.%d.%d%s%d", minor, patch, sep, build)
		want := (minor > 9 || (minor == 9 && patch >= 17)) && minor < 10
		got, err := MatchesVersionRange(v, ">=9.9.17 <9.10.0")
		if err != nil {
			t.Fatalf("iteration %d (%s): unexpected error %v", i, v, err)
		}
		if got != want {
			t.Fatalf("iteration %d (%s): got=%v want=%v", i, v, got, want)
		}
		// Symmetry check: hyphen vs dot equivalence.
		vDot := fmt.Sprintf("9.%d.%d.%d", minor, patch, build)
		vDash := fmt.Sprintf("9.%d.%d-%d", minor, patch, build)
		if c, err := CompareQQVersion(vDot, vDash); err != nil || c != 0 {
			t.Fatalf("expected %s == %s, got %d (%v)", vDot, vDash, c, err)
		}
		// Upper-bound inclusive/exclusive consistency.
		wantLE := minor < 9 || (minor == 9 && patch <= 37 && (patch < 37 || build <= 54395))
		gotLE, err := MatchesVersionRange(v, "<=9.9.37-54395")
		if err != nil || gotLE != wantLE {
			t.Fatalf("iteration %d (%s <= 9.9.37-54395): got=%v want=%v err=%v", i, v, gotLE, wantLE, err)
		}
	}
}

func TestResolveCompatEntryPrecedenceAndExternalOverride(t *testing.T) {
	t.Parallel()

	sampleHash := strings.Repeat("A", 64)
	otherHash := strings.Repeat("B", 64)
	thirdHash := strings.Repeat("C", 64)

	// Empty manifest: unknown version denied by default, allowed with AllowUnverified.
	empty := &CompatManifest{SchemaVersion: 1}
	unk := ResolveCompatEntry(empty, CompatQuery{Platform: PlatformWinX64, QQVersion: "9.9.38", WrapperSHA256: sampleHash})
	if unk.Allowed || unk.Tier != TierUnknown || unk.Reason != ReasonUnknownVersion {
		t.Fatalf("unexpected unknown decision: %+v", unk)
	}
	if !strings.Contains(unk.Diagnostic, "9.9.38") || !strings.Contains(unk.Diagnostic, sampleHash) {
		t.Fatalf("diagnostic missing version/hash: %s", unk.Diagnostic)
	}
	unv := ResolveCompatEntry(empty, CompatQuery{Platform: PlatformWinX64, QQVersion: "9.9.38", AllowUnverified: true})
	if !unv.Allowed || unv.Tier != TierUnverified || unv.Reason != ReasonUnverifiedAllowed {
		t.Fatalf("unexpected unverified opt-in decision: %+v", unv)
	}

	// Precedence: blocked > wrapper_sha256 exact pin > verified > experimental.
	raw := fmt.Sprintf(`{
  "schema_version": 1,
  "entries": [
    {
      "platform": "win-x64",
      "qq_version_range": ">=9.9.17 <9.10.0",
      "tier": "experimental",
      "msf_modes": ["legacy", "core"],
      "anchors": {"core_send_log": "SendSSORequest cmd={} req_size={}"},
      "notes": "range-exp"
    },
    {
      "platform": "win-x64",
      "qq_version_range": ">=9.9.30 <9.10.0",
      "tier": "verified",
      "msf_modes": ["core"],
      "anchors": {"core_send_log": "SendSSORequest cmd={} req_size={}"},
      "notes": "range-verified"
    },
    {
      "platform": "win-x64",
      "qq_version_range": ">=9.9.17 <9.10.0",
      "tier": "experimental",
      "msf_modes": ["core"],
      "wrapper_sha256": [%q],
      "anchors": {"core_send_log": "SendSSORequest cmd={} req_size={}"},
      "notes": "pinned-exp"
    },
    {
      "platform": "win-x64",
      "qq_version_range": ">=9.9.17 <9.10.0",
      "tier": "verified",
      "msf_modes": ["legacy", "core"],
      "wrapper_sha256": [%q],
      "anchors": {"core_send_log": "SendSSORequest cmd={} req_size={}"},
      "notes": "pinned-verified"
    },
    {
      "platform": "win-x64",
      "qq_version_range": ">=9.9.17 <9.10.0",
      "tier": "blocked",
      "msf_modes": ["core"],
      "wrapper_sha256": [%q],
      "anchors": {"core_send_log": "SendSSORequest cmd={} req_size={}"},
      "notes": "pinned-blocked"
    }
  ]
}`, strings.ToLower(thirdHash), strings.ToLower(sampleHash), otherHash)

	dir := t.TempDir()
	extPath := filepath.Join(dir, "custom-qq.json")
	if err := os.WriteFile(extPath, []byte(raw), 0o600); err != nil {
		t.Fatalf("write temp compat file: %v", err)
	}
	m, err := LoadCompatManifest(extPath)
	if err != nil {
		t.Fatalf("LoadCompatManifest external override failed: %v", err)
	}

	// 1. Blocked overrides everything, even with verified range match + AllowUnverified=true.
	blk := ResolveCompatEntry(m, CompatQuery{
		Platform:        PlatformWinX64,
		QQVersion:       "9.9.37",
		WrapperSHA256:   otherHash,
		AllowUnverified: true,
	})
	if blk.Allowed || blk.Tier != TierBlocked || blk.Reason != ReasonBlocked || blk.Entry == nil || blk.Entry.Notes != "pinned-blocked" {
		t.Fatalf("expected blocked highest precedence, got %+v", blk)
	}

	// 2. Pinned wrapper_sha256 beats unpinned verified (even when pinned entry is experimental).
	pinExp := ResolveCompatEntry(m, CompatQuery{
		Platform:      PlatformWinX64,
		QQVersion:     "9.9.37",
		WrapperSHA256: thirdHash,
	})
	if pinExp.Allowed || pinExp.Tier != TierExperimental || pinExp.Reason != ReasonExperimentalRequiresOptIn || pinExp.Entry == nil || pinExp.Entry.Notes != "pinned-exp" {
		t.Fatalf("expected pinned experimental to beat unpinned verified, got %+v", pinExp)
	}

	// 3. Pinned verified wins over unpinned verified and experimental.
	pinVer := ResolveCompatEntry(m, CompatQuery{
		Platform:      PlatformWinX64,
		QQVersion:     "9.9.37",
		WrapperSHA256: sampleHash,
	})
	if !pinVer.Allowed || pinVer.Tier != TierVerified || pinVer.Entry == nil || pinVer.Entry.Notes != "pinned-verified" {
		t.Fatalf("expected pinned verified, got %+v", pinVer)
	}

	// 4. Without hash: unpinned verified beats unpinned experimental for 9.9.37.
	unpinVer := ResolveCompatEntry(m, CompatQuery{
		Platform:  PlatformWinX64,
		QQVersion: "9.9.37",
	})
	if !unpinVer.Allowed || unpinVer.Tier != TierVerified || unpinVer.Entry == nil || unpinVer.Entry.Notes != "range-verified" {
		t.Fatalf("expected unpinned verified over experimental, got %+v", unpinVer)
	}

	// 5. For 9.9.20 (only experimental matches): denied unless AllowUnverified.
	expDeny := ResolveCompatEntry(m, CompatQuery{Platform: PlatformWinX64, QQVersion: "9.9.20"})
	if expDeny.Allowed || expDeny.Reason != ReasonExperimentalRequiresOptIn || expDeny.Entry == nil || expDeny.Entry.Notes != "range-exp" {
		t.Fatalf("expected experimental deny for 9.9.20, got %+v", expDeny)
	}
	expOk := ResolveCompatEntry(m, CompatQuery{Platform: PlatformWinX64, QQVersion: "9.9.20", AllowUnverified: true})
	if !expOk.Allowed || expOk.Reason != ReasonExperimentalAllowed || expOk.Entry == nil || expOk.Entry.Notes != "range-exp" {
		t.Fatalf("expected experimental opt-in allow for 9.9.20, got %+v", expOk)
	}

	// 6. Hash-only lookup when QQVersion is empty.
	hashOnly := ResolveCompatEntry(m, CompatQuery{Platform: PlatformWinX64, WrapperSHA256: sampleHash})
	if !hashOnly.Allowed || hashOnly.Tier != TierVerified || hashOnly.Entry == nil || hashOnly.Entry.Notes != "pinned-verified" {
		t.Fatalf("expected hash-only match for pinned-verified, got %+v", hashOnly)
	}

	// 7. Defensive copy invariant: mutating returned Entry does not mutate manifest.
	pinVer.Entry.Notes = "mutated"
	again := ResolveCompatEntry(m, CompatQuery{Platform: PlatformWinX64, QQVersion: "9.9.37", WrapperSHA256: sampleHash})
	if again.Entry == nil || again.Entry.Notes != "pinned-verified" {
		t.Fatalf("manifest entry was mutated through returned decision")
	}
}

func TestFormatQUA(t *testing.T) {
	t.Parallel()

	cases := []struct {
		plat Platform
		ver  string
		want string
	}{
		{PlatformWinX64, "9.9.37-54395", "V1_WIN_NQ_9.9.37_54395_GW_B"},
		{PlatformWinARM64, "9.9.37.54395", "V1_WIN_NQ_9.9.37_54395_GW_B"},
		{PlatformWinX64, "9.9.37", "V1_WIN_NQ_9.9.37_GW_B"},
		{PlatformLinuxX64, "3.2.36-55173", "V1_LNX_NQ_3.2.36_55173_GW_B"},
		{PlatformLinuxARM64, "3.2.36.55173", "V1_LNX_NQ_3.2.36_55173_GW_B"},
		{PlatformLinuxX64, "3.2.36", "V1_LNX_NQ_3.2.36_GW_B"},
		{PlatformWinX64, "", ""},
	}
	for _, tc := range cases {
		if got := FormatQUA(tc.plat, tc.ver); got != tc.want {
			t.Errorf("FormatQUA(%s, %q) = %q, want %q", tc.plat, tc.ver, got, tc.want)
		}
	}
}

func TestExactCompatVersionAndUniqueSHA256Resolution(t *testing.T) {
	t.Parallel()

	if v, ok := ExactCompatVersion("=9.9.38-55723"); !ok || v != "9.9.38-55723" {
		t.Fatalf("ExactCompatVersion(=9.9.38-55723) = (%q, %v)", v, ok)
	}
	if v, ok := ExactCompatVersion("9.9.37-54395"); !ok || v != "9.9.37-54395" {
		t.Fatalf("ExactCompatVersion(9.9.37-54395) = (%q, %v)", v, ok)
	}
	for _, expr := range []string{">=9.9.17 <9.10.0", ">=9.9.37", "<=9.9.38-55723", ""} {
		if v, ok := ExactCompatVersion(expr); ok || v != "" {
			t.Fatalf("ExactCompatVersion(%q) unexpectedly succeeded: %q", expr, v)
		}
	}

	m, err := LoadDefaultCompatManifest()
	if err != nil {
		t.Fatalf("LoadDefaultCompatManifest: %v", err)
	}
	if got := ResolveUniqueVersionBySHA256(m, PlatformWinX64, "fed532ad58d2404dcedf2858554e8fa52a5f4e65b271c008d2faca4011d7d4a2"); got != "9.9.37-54395" {
		t.Fatalf("expected 9.9.37-54395, got %q", got)
	}
	if got := ResolveUniqueVersionBySHA256(m, PlatformWinX64, "58677B337612F16905B8467E0E810976A0E4E82CFB58EBABE40F9B5B93ABE30F"); got != "9.9.38-55723" {
		t.Fatalf("expected 9.9.38-55723, got %q", got)
	}
	if got := ResolveUniqueVersionBySHA256(m, PlatformLinuxX64, "58677B337612F16905B8467E0E810976A0E4E82CFB58EBABE40F9B5B93ABE30F"); got != "" {
		t.Fatalf("wrong platform must not resolve version, got %q", got)
	}

	// Duplicate SHA-256 across two entries must be rejected as ambiguous.
	dupHash := strings.Repeat("D", 64)
	dupManifest := &CompatManifest{
		SchemaVersion: 1,
		Entries: []CompatEntry{
			{Platform: PlatformWinX64, QQVersionRange: "=9.9.37-54395", WrapperSHA256: []string{dupHash}},
			{Platform: PlatformWinX64, QQVersionRange: "=9.9.38-55723", WrapperSHA256: []string{dupHash}},
		},
	}
	if got := ResolveUniqueVersionBySHA256(dupManifest, PlatformWinX64, dupHash); got != "" {
		t.Fatalf("ambiguous SHA-256 must return empty version, got %q", got)
	}
}
