package abi

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	// Binary format identifiers.
	FormatPE64  = "pe64"
	FormatELF64 = "elf64"

	// CPU architecture identifiers.
	ArchX64   = "x64"
	ArchARM64 = "arm64"

	// Default RTTI mangled class names for QQNT MSF services.
	DefaultPERTTILegacy  = ".?AVMSFService@nt@@"
	DefaultPERTTICore    = ".?AVMSFCoreService@nt@@"
	DefaultELFRTTILegacy = "N2nt10MSFServiceE"
	DefaultELFRTTICore   = "N2nt14MSFCoreServiceE"

	// Default log anchor strings for zero-hardcoding function discovery.
	DefaultCoreSendLog   = "SendSSORequest cmd={} req_size={}"
	DefaultLegacySendLog = "msf.SendSSORequest"
	DefaultCoreRecvLog   = "recv msf push, cmd={}, size={}"
	DefaultLegacyRecvLog = "recv msf push, cmd={}"

	// MaxProbeFileBytes bounds offline file reads to avoid accidental OOM on huge non-binary inputs.
	MaxProbeFileBytes = 512 << 20

	maxVTableScanSlots = 64
	maxThunkScanBytes  = 128

	qqAppIDStreamChunkSize = 256 * 1024
	qqAppIDStreamCarrySize = 32
)

var defaultAPIOffsetCandidates = []uint32{0x10, 0x08, 0x18, 0x20, 0x28, 0x30}

var defaultDiagnosticAnchors = []string{
	"107775_switch",
	"nt_mmkv_msf_united_config",
}

// FuncRange denotes a half-open function RVA/VA interval [Begin, End).
type FuncRange struct {
	Begin uint64 `json:"begin"`
	End   uint64 `json:"end"`
}

// SectionInfo describes a binary section header summary.
type SectionInfo struct {
	Name           string `json:"name"`
	VirtualAddress uint64 `json:"va"`
	Size           uint64 `json:"size"`
	Flags          uint32 `json:"flags"`
}

// RTTIEntry represents one discovered vtable associated with an RTTI type descriptor.
type RTTIEntry struct {
	VTableRVA   uint64 `json:"vtable_rva"`
	Offset      int64  `json:"offset"`
	CDOffset    uint32 `json:"cd_offset,omitempty"`
	TypeDescRVA uint64 `json:"td_rva,omitempty"`
	ColRVA      uint64 `json:"col_rva,omitempty"`
}

// AnchorRef represents one executable instruction referencing an anchor string RVA/VA.
type AnchorRef struct {
	InsnRVA      uint64 `json:"insn_rva"`
	TargetRVA    uint64 `json:"target_rva"`
	HasFuncStart bool   `json:"has_func_start"`
	FuncStartRVA uint64 `json:"func_start_rva,omitempty"`
	FuncEndRVA   uint64 `json:"func_end_rva,omitempty"`
}

// AnchorResult collects string hit RVAs and code cross-references for one anchor string.
type AnchorResult struct {
	Hits []uint64    `json:"hits"`
	Refs []AnchorRef `json:"refs"`
}

// DiscoveredSymbols summarizes high-level MSF vtables, send/recv function RVAs, and modes.
type DiscoveredSymbols struct {
	Modes                  []MSFMode `json:"modes"`
	CorePrimaryVTableRVA   uint64    `json:"core_primary_vtable_rva,omitempty"`
	CoreAPIVTableRVA       uint64    `json:"core_api_vtable_rva,omitempty"`
	CoreAPIOffset          uint32    `json:"core_api_offset,omitempty"`
	CoreSendFuncRVA        uint64    `json:"core_send_func_rva,omitempty"`
	CoreSendVTableSlot     int       `json:"core_send_vt_slot"`
	CoreRecvFuncRVA        uint64    `json:"core_recv_func_rva,omitempty"`
	LegacyPrimaryVTableRVA uint64    `json:"legacy_primary_vtable_rva,omitempty"`
	LegacyAPIVTableRVA     uint64    `json:"legacy_api_vtable_rva,omitempty"`
	LegacyAPIOffset        uint32    `json:"legacy_api_offset,omitempty"`
	LegacySendFuncRVA      uint64    `json:"legacy_send_func_rva,omitempty"`
	LegacySendVTableSlot   int       `json:"legacy_send_vt_slot"`
	LegacyRecvFuncRVA      uint64    `json:"legacy_recv_func_rva,omitempty"`
}

// ProbeOptions customizes static PE64/ELF64 binary probing.
type ProbeOptions struct {
	Anchors          *CompatAnchors
	ABIHints         *CompatABIHints
	ExtraAnchors     []string
	ExtraRTTISymbols []string
	QQVersion        string
}

// ProbeResult is the deterministic output of static PE64/ELF64 ABI probing.
type ProbeResult struct {
	File              string                  `json:"file,omitempty"`
	Size              int64                   `json:"size"`
	SHA256            string                  `json:"sha256"`
	Format            string                  `json:"format"`
	Arch              string                  `json:"arch"`
	Platform          Platform                `json:"platform"`
	ImageBase         uint64                  `json:"image_base,omitempty"`
	PDataPresent      bool                    `json:"pdata_present,omitempty"`
	PDataCount        int                     `json:"pdata_count,omitempty"`
	RELRPresent       bool                    `json:"relr_present,omitempty"`
	EHFrameHdrPresent bool                    `json:"eh_frame_hdr_present,omitempty"`
	EHFrameFDECount   int                     `json:"eh_frame_fde_count,omitempty"`
	QQAppID           string                  `json:"qq_app_id,omitempty"`
	QUA               string                  `json:"qua,omitempty"`
	Sections          []SectionInfo           `json:"sections"`
	RTTI              map[string][]RTTIEntry  `json:"rtti"`
	Anchors           map[string]AnchorResult `json:"anchors"`
	Symbols           DiscoveredSymbols       `json:"symbols"`
}

// ComputeSHA256 returns the uppercase 64-character hex SHA-256 digest of data.
func ComputeSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

// ComputeFileSHA256 streams a regular file and returns its uppercase hex SHA-256 digest.
func ComputeFileSHA256(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("not a regular file: %s", path)
	}
	if info.Size() <= 0 || info.Size() > MaxProbeFileBytes {
		return "", fmt.Errorf("file size %d out of allowed bounds (1..%d)", info.Size(), MaxProbeFileBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, MaxProbeFileBytes+1)); err != nil {
		return "", err
	}
	return strings.ToUpper(hex.EncodeToString(h.Sum(nil))), nil
}

// ExtractQQAppID scans raw binary bytes for "QQAppId/<digits>" and returns the first
// valid 6-to-12-digit numeric AppID, or an empty string if absent.
func ExtractQQAppID(data []byte) string {
	marker := []byte("QQAppId/")
	pos := 0
	for pos < len(data) {
		idx := bytes.Index(data[pos:], marker)
		if idx < 0 {
			return ""
		}
		start := pos + idx + len(marker)
		end := start
		for end < len(data) && data[end] >= '0' && data[end] <= '9' {
			end++
			if end-start > 12 {
				break
			}
		}
		digitLen := end - start
		if digitLen >= 6 && digitLen <= 12 {
			return string(data[start:end])
		}
		pos = start
	}
	return ""
}

// extractQQAppIDFromReader streams r in fixed-size chunks with boundary overlap so large
// sibling binaries (e.g. 112+ MiB major.node) can be scanned read-only with O(1) memory
// and exact equivalence to ExtractQQAppID.
func extractQQAppIDFromReader(r io.Reader, maxBytes int64, chunkSize int) (string, error) {
	if r == nil {
		return "", nil
	}
	if chunkSize < 64 {
		chunkSize = 64
	}
	if maxBytes <= 0 {
		maxBytes = MaxProbeFileBytes
	}
	marker := []byte("QQAppId/")
	buf := make([]byte, qqAppIDStreamCarrySize+chunkSize)
	carry := 0
	var totalRead int64

	for {
		rem := maxBytes - totalRead
		if rem <= 0 {
			if carry > 0 {
				return ExtractQQAppID(buf[:carry]), nil
			}
			return "", nil
		}
		readCap := chunkSize
		if int64(readCap) > rem {
			readCap = int(rem)
		}
		n, err := r.Read(buf[carry : carry+readCap])
		if n > 0 {
			totalRead += int64(n)
		}
		eof := errors.Is(err, io.EOF) || totalRead >= maxBytes
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		win := buf[:carry+n]
		if len(win) == 0 {
			if eof {
				return "", nil
			}
			continue
		}

		pos := 0
		for pos < len(win) {
			idx := bytes.Index(win[pos:], marker)
			if idx < 0 {
				break
			}
			start := pos + idx + len(marker)
			end := start
			for end < len(win) && win[end] >= '0' && win[end] <= '9' {
				end++
				if end-start > 12 {
					break
				}
			}
			if !eof && end == len(win) && end-start <= 12 {
				break
			}
			digitLen := end - start
			if digitLen >= 6 && digitLen <= 12 {
				return string(win[start:end]), nil
			}
			pos = start
		}

		if eof {
			return "", nil
		}
		if len(win) > qqAppIDStreamCarrySize {
			copy(buf[:qqAppIDStreamCarrySize], win[len(win)-qqAppIDStreamCarrySize:])
			carry = qqAppIDStreamCarrySize
		} else {
			carry = len(win)
		}
	}
}

// probeSiblingMajorQQAppID performs a read-only streaming scan of sibling major.node
// when a Windows PE64 wrapper.node does not embed "QQAppId/".
func probeSiblingMajorQQAppID(wrapperPath, format string) string {
	if format != FormatPE64 || strings.TrimSpace(wrapperPath) == "" {
		return ""
	}
	if strings.EqualFold(filepath.Base(wrapperPath), "major.node") {
		return ""
	}
	majorPath := filepath.Join(filepath.Dir(wrapperPath), "major.node")
	info, err := os.Stat(majorPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > MaxProbeFileBytes {
		return ""
	}
	f, err := os.Open(majorPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	appID, err := extractQQAppIDFromReader(f, MaxProbeFileBytes, qqAppIDStreamChunkSize)
	if err != nil {
		return ""
	}
	return appID
}

// InspectHeader performs a lightweight read-only header check to identify the binary format
// ("pe64" or "elf64"), CPU architecture ("x64" or "arm64"), and target Platform.
func InspectHeader(data []byte) (format, arch string, platform Platform, err error) {
	if len(data) < 4 {
		return "", "", "", errors.New("binary too short to identify PE64 or ELF64 header")
	}
	switch {
	case data[0] == 'M' && data[1] == 'Z':
		arch, platform, err = inspectPE64Header(data)
		if err != nil {
			return "", "", "", err
		}
		return FormatPE64, arch, platform, nil
	case data[0] == 0x7f && data[1] == 'E' && data[2] == 'L' && data[3] == 'F':
		arch, platform, err = inspectELF64Header(data)
		if err != nil {
			return "", "", "", err
		}
		return FormatELF64, arch, platform, nil
	default:
		return "", "", "", fmt.Errorf("unsupported binary magic %x (expected PE64 MZ or ELF64)", data[:4])
	}
}

// ProbeFile reads path strictly read-only and probes it as a PE64 or ELF64 binary.
func ProbeFile(path string, opts *ProbeOptions) (*ProbeResult, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file: %s", path)
	}
	if info.Size() <= 0 {
		return nil, fmt.Errorf("file is empty: %s", path)
	}
	if info.Size() > MaxProbeFileBytes {
		return nil, fmt.Errorf("file exceeds max probe size %d bytes: %s", MaxProbeFileBytes, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	res, err := ProbeBytes(data, opts)
	if err != nil {
		return nil, err
	}
	res.File = filepath.Base(path)
	if res.QQAppID == "" {
		res.QQAppID = probeSiblingMajorQQAppID(path, res.Format)
	}
	if res.QUA == "" && (opts == nil || strings.TrimSpace(opts.QQVersion) == "") {
		if m, merr := LoadDefaultCompatManifest(); merr == nil {
			if ver := ResolveUniqueVersionBySHA256(m, res.Platform, res.SHA256); ver != "" {
				res.QUA = FormatQUA(res.Platform, ver)
			}
		}
	}
	return res, nil
}

// ProbeBytes detects PE64 ("MZ") or ELF64 ("\x7fELF") format and runs read-only
// RTTI vtable discovery, unwind table parsing, instruction xref scanning, and metadata extraction.
func ProbeBytes(data []byte, opts *ProbeOptions) (*ProbeResult, error) {
	if len(data) < 4 {
		return nil, errors.New("binary too short to identify PE64 or ELF64 header")
	}
	var res *ProbeResult
	var err error
	switch {
	case data[0] == 'M' && data[1] == 'Z':
		res, err = probePE64(data, opts)
	case data[0] == 0x7f && data[1] == 'E' && data[2] == 'L' && data[3] == 'F':
		res, err = probeELF64(data, opts)
	default:
		return nil, fmt.Errorf("unsupported binary magic %x (expected PE64 MZ or ELF64)", data[:4])
	}
	if err != nil {
		return nil, err
	}
	res.Size = int64(len(data))
	res.SHA256 = ComputeSHA256(data)
	res.QQAppID = ExtractQQAppID(data)
	if opts != nil && strings.TrimSpace(opts.QQVersion) != "" {
		res.QUA = FormatQUA(res.Platform, opts.QQVersion)
	}
	return res, nil
}

// DiagnoseOptions configures combined binary probing and compatibility matrix evaluation.
type DiagnoseOptions struct {
	QQVersion        string
	AllowUnverified  bool
	ExtraAnchors     []string
	ExtraRTTISymbols []string
}

// DiagnoseReport bundles static binary probe output with the compatibility matrix decision.
type DiagnoseReport struct {
	Probe  *ProbeResult   `json:"probe"`
	Compat CompatDecision `json:"compat"`
}

// DiagnoseBytes runs header inspection, SHA-256 computation, compat resolution, and
// single-pass PE64/ELF64 symbol discovery using any matched compat entry anchors/ABI hints.
// If manifest is nil, the embedded default compat/qq.json manifest is used.
func DiagnoseBytes(data []byte, manifest *CompatManifest, opts *DiagnoseOptions) (*DiagnoseReport, error) {
	_, _, platform, err := InspectHeader(data)
	if err != nil {
		return nil, err
	}
	if manifest == nil {
		manifest, err = LoadDefaultCompatManifest()
		if err != nil {
			return nil, err
		}
	}
	var qqVer string
	var allowUnverified bool
	var extraAnchors []string
	var extraRTTI []string
	if opts != nil {
		qqVer = strings.TrimSpace(opts.QQVersion)
		allowUnverified = opts.AllowUnverified
		extraAnchors = opts.ExtraAnchors
		extraRTTI = opts.ExtraRTTISymbols
	}

	sha := ComputeSHA256(data)
	decision := ResolveCompatEntry(manifest, CompatQuery{
		Platform:        platform,
		QQVersion:       qqVer,
		WrapperSHA256:   sha,
		AllowUnverified: allowUnverified,
	})

	effectiveVer := qqVer
	if effectiveVer == "" {
		effectiveVer = ResolveUniqueVersionBySHA256(manifest, platform, sha)
	}

	probeOpts := &ProbeOptions{
		ExtraAnchors:     extraAnchors,
		ExtraRTTISymbols: extraRTTI,
		QQVersion:        effectiveVer,
	}
	if decision.Entry != nil {
		anchorsCopy := decision.Entry.Anchors
		probeOpts.Anchors = &anchorsCopy
		probeOpts.ABIHints = decision.Entry.ABI
	}

	res, err := ProbeBytes(data, probeOpts)
	if err != nil {
		return nil, err
	}
	return &DiagnoseReport{
		Probe:  res,
		Compat: decision,
	}, nil
}

// DiagnoseFile reads path strictly read-only once and runs DiagnoseBytes.
func DiagnoseFile(path string, manifest *CompatManifest, opts *DiagnoseOptions) (*DiagnoseReport, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file: %s", path)
	}
	if info.Size() <= 0 {
		return nil, fmt.Errorf("file is empty: %s", path)
	}
	if info.Size() > MaxProbeFileBytes {
		return nil, fmt.Errorf("file exceeds max probe size %d bytes: %s", MaxProbeFileBytes, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	rep, err := DiagnoseBytes(data, manifest, opts)
	if err != nil {
		return nil, err
	}
	rep.Probe.File = filepath.Base(path)
	if rep.Probe.QQAppID == "" {
		rep.Probe.QQAppID = probeSiblingMajorQQAppID(path, rep.Probe.Format)
	}
	return rep, nil
}

type probePlan struct {
	rttiLegacy  string
	rttiCore    string
	rttiList    []string
	coreSend    string
	legacySend  string
	coreRecv    string
	legacyRecv  string
	strictNames map[string]bool
	allAnchors  []string
	abiHints    *CompatABIHints
}

func buildProbePlan(isELF bool, opts *ProbeOptions) probePlan {
	p := probePlan{
		coreSend:    DefaultCoreSendLog,
		legacySend:  DefaultLegacySendLog,
		coreRecv:    DefaultCoreRecvLog,
		legacyRecv:  DefaultLegacyRecvLog,
		strictNames: make(map[string]bool),
	}
	if isELF {
		p.rttiLegacy = DefaultELFRTTILegacy
		p.rttiCore = DefaultELFRTTICore
	} else {
		p.rttiLegacy = DefaultPERTTILegacy
		p.rttiCore = DefaultPERTTICore
	}

	if opts != nil {
		p.abiHints = opts.ABIHints
		if opts.Anchors != nil {
			a := opts.Anchors
			if a.RTTILegacy != "" {
				p.rttiLegacy = a.RTTILegacy
			}
			if a.RTTICore != "" {
				p.rttiCore = a.RTTICore
			}
			if a.CoreSendLog != "" {
				p.coreSend = a.CoreSendLog
			}
			if a.LegacySendLog != "" {
				p.legacySend = a.LegacySendLog
			}
			if a.CoreRecvLog != "" {
				p.coreRecv = a.CoreRecvLog
			} else if a.RecvLog != "" {
				p.coreRecv = a.RecvLog
			}
			if a.LegacyRecvLog != "" {
				p.legacyRecv = a.LegacyRecvLog
			}
		}
	}

	seenRTTI := make(map[string]bool)
	addRTTI := func(s string) {
		if s == "" || seenRTTI[s] {
			return
		}
		seenRTTI[s] = true
		p.rttiList = append(p.rttiList, s)
	}
	addRTTI(p.rttiLegacy)
	addRTTI(p.rttiCore)
	if opts != nil {
		for _, sym := range opts.ExtraRTTISymbols {
			addRTTI(sym)
		}
	}

	seenAnchor := make(map[string]bool)
	addAnchor := func(s string, strictCString bool) {
		if s == "" {
			return
		}
		if strictCString {
			p.strictNames[s] = true
		}
		if seenAnchor[s] {
			return
		}
		seenAnchor[s] = true
		p.allAnchors = append(p.allAnchors, s)
	}
	addAnchor(p.coreSend, true)
	addAnchor(p.legacySend, true)
	addAnchor(p.coreRecv, true)
	addAnchor(p.legacyRecv, true)
	for _, diag := range defaultDiagnosticAnchors {
		addAnchor(diag, false)
	}
	if opts != nil {
		for _, extra := range opts.ExtraAnchors {
			addAnchor(extra, false)
		}
	}
	sort.Strings(p.allAnchors)
	return p
}

// findAllBytes returns every start index of needle inside data[start:end].
func findAllBytes(data, needle []byte, start, end int) []int {
	if len(needle) == 0 || start < 0 || end > len(data) || start >= end {
		return nil
	}
	var hits []int
	pos := start
	for pos+len(needle) <= end {
		idx := bytes.Index(data[pos:end], needle)
		if idx < 0 {
			break
		}
		hits = append(hits, pos+idx)
		pos += idx + 1
	}
	return hits
}

// findAllCStrings returns every start index of needle followed by a NUL byte inside data[start:end].
func findAllCStrings(data, needle []byte, start, end int) []int {
	if len(needle) == 0 {
		return nil
	}
	withNul := make([]byte, len(needle)+1)
	copy(withNul, needle)
	return findAllBytes(data, withNul, start, end)
}

type insnTargetHit struct {
	insnVA   uint64
	targetVA uint64
}

// scanX64LEA scans executable bytes for 64-bit RIP-relative LEA instructions:
// REX.W (0x48 or 0x4C) + 0x8D + ModRM (mod=00, rm=101 -> (b & 0xC7) == 0x05) + disp32.
func scanX64LEA(data []byte, start, end int, baseVA uint64, targets map[uint64]bool) []insnTargetHit {
	if len(targets) == 0 || start < 0 || end > len(data) || end-start < 7 {
		return nil
	}
	var hits []insnTargetHit
	pos := start + 1
	limit := end - 5 // need at least 0x8D, ModRM, and 4-byte disp32
	for pos < limit {
		idx := bytes.IndexByte(data[pos:limit], 0x8D)
		if idx < 0 {
			break
		}
		p := pos + idx
		pos = p + 1
		rex := data[p-1]
		if rex != 0x48 && rex != 0x4C {
			continue
		}
		if (data[p+1] & 0xC7) != 0x05 {
			continue
		}
		insnVA := baseVA + uint64(p-1-start)
		disp := int32(binary.LittleEndian.Uint32(data[p+2 : p+6]))
		tgtInt := int64(insnVA) + 7 + int64(disp)
		if tgtInt < 0 {
			continue
		}
		tgt := uint64(tgtInt)
		if targets[tgt] {
			hits = append(hits, insnTargetHit{insnVA: insnVA, targetVA: tgt})
		}
	}
	return hits
}

// arm64InsnEndsOrClobbers reports whether an AArch64 instruction terminates control flow
// or overwrites register xd (excluding non-clobbering system/NOP/HINT instructions).
func arm64InsnEndsOrClobbers(w uint32, xd uint32) bool {
	// Unconditional branch / call / indirect branch / return.
	if (w&0xFC000000) == 0x14000000 || (w&0xFC000000) == 0x94000000 {
		return true
	}
	if (w&0xFE1FFC1F) == 0xD61F0000 || (w&0xFFFFFC1F) == 0xD65F0000 {
		return true
	}
	// System / NOP / HINT do not write general-purpose registers.
	if (w & 0xFF000000) == 0xD5000000 {
		return false
	}
	rd := w & 0x1F
	// Data processing (immediate): ADR/ADRP/ADD/SUB/MOVZ/MOVN/MOVK/logical/bitfield.
	if (w&0x1C000000) == 0x10000000 && rd == xd {
		return true
	}
	// Data processing (register).
	if (w&0x0E000000) == 0x0A000000 && rd == xd {
		return true
	}
	// Loads (bit 27=1 and bit 22=1), including LDP Rt2.
	if (w&0x0A000000) == 0x08000000 && (w&0x00400000) != 0 {
		if rd == xd {
			return true
		}
		if (w&0x3A000000) == 0x28000000 && ((w>>10)&0x1F) == xd {
			return true
		}
	}
	// LDR (literal).
	if (w&0x3B000000) == 0x18000000 && rd == xd {
		return true
	}
	return false
}

// scanARM64ADRPAdd scans 4-byte-aligned AArch64 code for ADRP Xd, #page followed within
// an 8-instruction window (without clobbering Xd or branching) by ADD Xn, Xd, #imm12.
func scanARM64ADRPAdd(data []byte, start, end int, baseVA uint64, targets map[uint64]bool) []insnTargetHit {
	if len(targets) == 0 || start < 0 || end > len(data) || end-start < 8 {
		return nil
	}
	pages := make(map[uint64]bool, len(targets))
	for t := range targets {
		pages[t & ^uint64(0xFFF)] = true
	}

	n := (end - start) / 4
	var hits []insnTargetHit
	for i := 0; i < n; i++ {
		w := binary.LittleEndian.Uint32(data[start+i*4 : start+i*4+4])
		if (w & 0x9F000000) != 0x90000000 {
			continue
		}
		rd := w & 0x1F
		if rd == 31 {
			continue
		}
		imm21 := (((w >> 5) & 0x7FFFF) << 2) | ((w >> 29) & 0x3)
		imm := int64(imm21)
		if (imm & (1 << 20)) != 0 {
			imm -= 1 << 21
		}
		insnVA := baseVA + uint64(i*4)
		pageSigned := int64(insnVA & ^uint64(0xFFF)) + (imm << 12)
		if pageSigned < 0 {
			continue
		}
		page := uint64(pageSigned)
		if !pages[page] {
			continue
		}
		maxJ := i + 9
		if maxJ > n {
			maxJ = n
		}
		for j := i + 1; j < maxJ; j++ {
			w2 := binary.LittleEndian.Uint32(data[start+j*4 : start+j*4+4])
			// ADD Xn, Xd, #imm12 (64-bit, sh=0)
			if (w2&0xFFC00000) == 0x91000000 && ((w2>>5)&0x1F) == rd {
				tgt := page + uint64((w2>>10)&0xFFF)
				if targets[tgt] {
					hits = append(hits, insnTargetHit{insnVA: insnVA, targetVA: tgt})
					break
				}
				if (w2 & 0x1F) == rd {
					break
				}
			}
			if arm64InsnEndsOrClobbers(w2, rd) {
				break
			}
		}
	}
	return hits
}

func fnCallsTargetDirect(arch string, code []byte, fnRVA, targetRVA uint64) bool {
	if len(code) == 0 || targetRVA == 0 {
		return false
	}
	if len(code) > maxThunkScanBytes {
		code = code[:maxThunkScanBytes]
	}
	if arch == ArchARM64 {
		for off := 0; off+4 <= len(code); off += 4 {
			w := binary.LittleEndian.Uint32(code[off : off+4])
			if w == 0xD65F03C0 { // RET
				break
			}
			// BL imm26 or tail-call B imm26
			if (w&0xFC000000) == 0x94000000 || (w&0xFC000000) == 0x14000000 {
				imm26 := int64(int32((w&0x03FFFFFF)<<6) >> 6)
				dst := int64(fnRVA+uint64(off)) + (imm26 << 2)
				if dst >= 0 && uint64(dst) == targetRVA {
					return true
				}
			}
		}
		return false
	}
	// x64: check direct CALL rel32 (0xE8) or tail-call JMP rel32 (0xE9).
	for off := 0; off+5 <= len(code); off++ {
		op := code[off]
		if op == 0xE8 || op == 0xE9 {
			disp := int32(binary.LittleEndian.Uint32(code[off+1 : off+5]))
			dst := int64(fnRVA+uint64(off)+5) + int64(disp)
			if dst >= 0 && uint64(dst) == targetRVA {
				return true
			}
		}
	}
	return false
}

func resolveUniqueAnchorFunc(anchors map[string]AnchorResult, name string) uint64 {
	if name == "" {
		return 0
	}
	ar, ok := anchors[name]
	if !ok {
		return 0
	}
	seen := make(map[uint64]bool)
	var unique uint64
	for _, ref := range ar.Refs {
		if !ref.HasFuncStart || ref.FuncStartRVA == 0 {
			continue
		}
		if !seen[ref.FuncStartRVA] {
			seen[ref.FuncStartRVA] = true
			unique = ref.FuncStartRVA
		}
	}
	if len(seen) == 1 {
		return unique
	}
	return 0
}

func findRTTIVTableByOffset(entries []RTTIEntry, wantOffset uint32, isELF bool) uint64 {
	target := int64(wantOffset)
	if isELF {
		target = -int64(wantOffset)
	}
	for _, e := range entries {
		if e.Offset == target {
			return e.VTableRVA
		}
	}
	return 0
}

func resolveDiscoveredSymbols(
	plan probePlan,
	isELF bool,
	rtti map[string][]RTTIEntry,
	anchors map[string]AnchorResult,
	readVTableEntry func(vtableRVA uint64, slot int) (uint64, bool),
	fnCallsDirect func(fnRVA, targetRVA uint64) bool,
) DiscoveredSymbols {
	syms := DiscoveredSymbols{
		CoreSendVTableSlot:   -1,
		LegacySendVTableSlot: -1,
	}

	// 1. Vtables from RTTI.
	legacyEntries := rtti[plan.rttiLegacy]
	if vt := findRTTIVTableByOffset(legacyEntries, 0, isELF); vt != 0 {
		syms.LegacyPrimaryVTableRVA = vt
	}
	explicitLegacyHint := plan.abiHints != nil && plan.abiHints.LegacyAPIOffsetHint != nil && *plan.abiHints.LegacyAPIOffsetHint > 0
	if explicitLegacyHint {
		want := uint32(*plan.abiHints.LegacyAPIOffsetHint)
		if vt := findRTTIVTableByOffset(legacyEntries, want, isELF); vt != 0 {
			syms.LegacyAPIVTableRVA = vt
			syms.LegacyAPIOffset = want
		}
	} else {
		for _, cand := range defaultAPIOffsetCandidates {
			if vt := findRTTIVTableByOffset(legacyEntries, cand, isELF); vt != 0 {
				syms.LegacyAPIVTableRVA = vt
				syms.LegacyAPIOffset = cand
				break
			}
		}
	}

	coreEntries := rtti[plan.rttiCore]
	if vt := findRTTIVTableByOffset(coreEntries, 0, isELF); vt != 0 {
		syms.CorePrimaryVTableRVA = vt
	}
	if plan.abiHints != nil && plan.abiHints.APIOffsetHint != nil && *plan.abiHints.APIOffsetHint > 0 {
		want := uint32(*plan.abiHints.APIOffsetHint)
		if vt := findRTTIVTableByOffset(coreEntries, want, isELF); vt != 0 {
			syms.CoreAPIVTableRVA = vt
			syms.CoreAPIOffset = want
		}
	} else {
		for _, cand := range defaultAPIOffsetCandidates {
			if vt := findRTTIVTableByOffset(coreEntries, cand, isELF); vt != 0 {
				syms.CoreAPIVTableRVA = vt
				syms.CoreAPIOffset = cand
				break
			}
		}
	}

	// 2. Send/recv functions from anchor xrefs.
	syms.CoreSendFuncRVA = resolveUniqueAnchorFunc(anchors, plan.coreSend)
	syms.LegacySendFuncRVA = resolveUniqueAnchorFunc(anchors, plan.legacySend)
	syms.CoreRecvFuncRVA = resolveUniqueAnchorFunc(anchors, plan.coreRecv)
	syms.LegacyRecvFuncRVA = resolveUniqueAnchorFunc(anchors, plan.legacyRecv)

	findSlot := func(vtableRVA, targetFn uint64) int {
		if readVTableEntry == nil || vtableRVA == 0 || targetFn == 0 {
			return -1
		}
		for slot := 0; slot < maxVTableScanSlots; slot++ {
			fn, ok := readVTableEntry(vtableRVA, slot)
			if !ok {
				break
			}
			if fn == targetFn {
				return slot
			}
		}
		return -1
	}

	// 3. Cross-check send functions against vtable slots (including primary vtable fallback).
	if syms.CoreSendFuncRVA != 0 {
		if slot := findSlot(syms.CoreAPIVTableRVA, syms.CoreSendFuncRVA); slot >= 0 {
			syms.CoreSendVTableSlot = slot
		} else if syms.CorePrimaryVTableRVA != 0 && syms.CorePrimaryVTableRVA != syms.CoreAPIVTableRVA {
			if slot := findSlot(syms.CorePrimaryVTableRVA, syms.CoreSendFuncRVA); slot >= 0 {
				syms.CoreSendVTableSlot = slot
				syms.CoreAPIVTableRVA = syms.CorePrimaryVTableRVA
				syms.CoreAPIOffset = 0
			}
		}
	}

	matchLegacyVTable := func(vtableRVA uint64) (int, uint64) {
		if vtableRVA == 0 || syms.LegacySendFuncRVA == 0 {
			return -1, 0
		}
		if slot := findSlot(vtableRVA, syms.LegacySendFuncRVA); slot >= 0 {
			return slot, syms.LegacySendFuncRVA
		}
		if syms.CoreSendVTableSlot >= 0 && readVTableEntry != nil && fnCallsDirect != nil {
			if vfn, ok := readVTableEntry(vtableRVA, syms.CoreSendVTableSlot); ok && fnCallsDirect(vfn, syms.LegacySendFuncRVA) {
				return syms.CoreSendVTableSlot, vfn
			}
		}
		return -1, 0
	}

	if syms.LegacySendFuncRVA != 0 {
		matchedSlot := -1
		var resolvedFn uint64
		if explicitLegacyHint {
			matchedSlot, resolvedFn = matchLegacyVTable(syms.LegacyAPIVTableRVA)
		} else {
			if syms.LegacyAPIVTableRVA != 0 {
				matchedSlot, resolvedFn = matchLegacyVTable(syms.LegacyAPIVTableRVA)
			}
			if matchedSlot < 0 {
				for _, cand := range defaultAPIOffsetCandidates {
					if cand == syms.LegacyAPIOffset && syms.LegacyAPIVTableRVA != 0 {
						continue
					}
					if vt := findRTTIVTableByOffset(legacyEntries, cand, isELF); vt != 0 {
						if slot, fn := matchLegacyVTable(vt); slot >= 0 {
							matchedSlot = slot
							resolvedFn = fn
							syms.LegacyAPIVTableRVA = vt
							syms.LegacyAPIOffset = cand
							break
						}
					}
				}
			}
			if matchedSlot < 0 && syms.LegacyPrimaryVTableRVA != 0 {
				if slot, fn := matchLegacyVTable(syms.LegacyPrimaryVTableRVA); slot >= 0 {
					matchedSlot = slot
					resolvedFn = fn
					syms.LegacyAPIVTableRVA = syms.LegacyPrimaryVTableRVA
					syms.LegacyAPIOffset = 0
				}
			}
		}
		if matchedSlot >= 0 {
			syms.LegacySendFuncRVA = resolvedFn
			syms.LegacySendVTableSlot = matchedSlot
		}
	}

	hasLegacy := syms.LegacyPrimaryVTableRVA != 0 || syms.LegacyAPIVTableRVA != 0 ||
		syms.LegacySendFuncRVA != 0 || syms.LegacyRecvFuncRVA != 0
	hasCore := syms.CorePrimaryVTableRVA != 0 || syms.CoreAPIVTableRVA != 0 ||
		syms.CoreSendFuncRVA != 0 || syms.CoreRecvFuncRVA != 0
	if hasLegacy {
		syms.Modes = append(syms.Modes, ModeLegacy)
	}
	if hasCore {
		syms.Modes = append(syms.Modes, ModeCore)
	}
	return syms
}
