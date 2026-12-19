// Command msfprobe is a strictly read-only offline PE64/ELF64 ABI probe and
// QQNT MSF compatibility matrix diagnostic tool.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"obrt/internal/msf/abi"
)

type multiFlag []string

func (m *multiFlag) String() string {
	return strings.Join(*m, ",")
}

func (m *multiFlag) Set(v string) error {
	if s := strings.TrimSpace(v); s != "" {
		*m = append(*m, s)
	}
	return nil
}

type jsonSection struct {
	Name  string `json:"name"`
	VA    string `json:"va"`
	Size  uint64 `json:"size"`
	Flags string `json:"flags"`
}

type jsonRTTIEntry struct {
	VTable      string `json:"vtable"`
	Offset      int64  `json:"offset"`
	CDOffset    uint32 `json:"cd_offset,omitempty"`
	TD          string `json:"td,omitempty"`
	COL         string `json:"col,omitempty"`
	OffsetToTop *int64 `json:"offset_to_top,omitempty"`
}

type jsonAnchorRef struct {
	Insn      string `json:"insn"`
	Target    string `json:"target"`
	FuncStart string `json:"func_start,omitempty"`
	FuncEnd   string `json:"func_end,omitempty"`
}

type jsonAnchorResult struct {
	Hits []string        `json:"hits"`
	Refs []jsonAnchorRef `json:"refs"`
}

type jsonSymbols struct {
	Modes                []abi.MSFMode `json:"modes"`
	CorePrimaryVTable    string        `json:"core_primary_vtable,omitempty"`
	CoreAPIVTable        string        `json:"core_api_vtable,omitempty"`
	CoreAPIOffset        uint32        `json:"core_api_offset,omitempty"`
	CoreSendFunc         string        `json:"core_send_func,omitempty"`
	CoreSendVTableSlot   int           `json:"core_send_vt_slot"`
	CoreRecvFunc         string        `json:"core_recv_func,omitempty"`
	LegacyPrimaryVTable  string        `json:"legacy_primary_vtable,omitempty"`
	LegacyAPIVTable      string        `json:"legacy_api_vtable,omitempty"`
	LegacyAPIOffset      uint32        `json:"legacy_api_offset,omitempty"`
	LegacySendFunc       string        `json:"legacy_send_func,omitempty"`
	LegacySendVTableSlot int           `json:"legacy_send_vt_slot"`
	LegacyRecvFunc       string        `json:"legacy_recv_func,omitempty"`
}

type jsonCompat struct {
	Allowed        bool                `json:"allowed"`
	Tier           abi.CompatTier      `json:"tier"`
	Reason         abi.CompatReason    `json:"reason"`
	Diagnostic     string              `json:"diagnostic"`
	QQVersionRange string              `json:"qq_version_range,omitempty"`
	MSFModes       []abi.MSFMode       `json:"msf_modes,omitempty"`
	ABI            *abi.CompatABIHints `json:"abi,omitempty"`
	Notes          string              `json:"notes,omitempty"`
}

type jsonReport struct {
	File              string                      `json:"file"`
	Size              int64                       `json:"size"`
	SHA256            string                      `json:"sha256"`
	Format            string                      `json:"format"`
	Arch              string                      `json:"arch"`
	Platform          abi.Platform                `json:"platform"`
	ImageBase         string                      `json:"image_base,omitempty"`
	PDataPresent      *bool                       `json:"pdata_present,omitempty"`
	PDataCount        *int                        `json:"pdata_count,omitempty"`
	RELRPresent       *bool                       `json:"relr_present,omitempty"`
	EHFrameHdrPresent *bool                       `json:"eh_frame_hdr_present,omitempty"`
	EHFrameFDECount   *int                        `json:"eh_frame_fde_count,omitempty"`
	QQVersion         string                      `json:"qq_version,omitempty"`
	QQAppID           string                      `json:"qq_app_id,omitempty"`
	QUA               string                      `json:"qua,omitempty"`
	Compat            jsonCompat                  `json:"compat"`
	Symbols           jsonSymbols                 `json:"symbols"`
	Sections          []jsonSection               `json:"sections"`
	RTTI              map[string][]jsonRTTIEntry  `json:"rtti"`
	Anchors           map[string]jsonAnchorResult `json:"anchors"`
}

func hexU64(v uint64) string {
	return fmt.Sprintf("0x%x", v)
}

func hexOpt(v uint64) string {
	if v == 0 {
		return ""
	}
	return hexU64(v)
}

func buildJSONReport(rep *abi.DiagnoseReport, qqVersion string) jsonReport {
	p := rep.Probe
	out := jsonReport{
		File:      p.File,
		Size:      p.Size,
		SHA256:    p.SHA256,
		Format:    p.Format,
		Arch:      p.Arch,
		Platform:  p.Platform,
		QQVersion: strings.TrimSpace(qqVersion),
		QQAppID:   p.QQAppID,
		QUA:       p.QUA,
		Compat: jsonCompat{
			Allowed:    rep.Compat.Allowed,
			Tier:       rep.Compat.Tier,
			Reason:     rep.Compat.Reason,
			Diagnostic: rep.Compat.Diagnostic,
		},
		Symbols: jsonSymbols{
			Modes:                p.Symbols.Modes,
			CorePrimaryVTable:    hexOpt(p.Symbols.CorePrimaryVTableRVA),
			CoreAPIVTable:        hexOpt(p.Symbols.CoreAPIVTableRVA),
			CoreAPIOffset:        p.Symbols.CoreAPIOffset,
			CoreSendFunc:         hexOpt(p.Symbols.CoreSendFuncRVA),
			CoreSendVTableSlot:   p.Symbols.CoreSendVTableSlot,
			CoreRecvFunc:         hexOpt(p.Symbols.CoreRecvFuncRVA),
			LegacyPrimaryVTable:  hexOpt(p.Symbols.LegacyPrimaryVTableRVA),
			LegacyAPIVTable:      hexOpt(p.Symbols.LegacyAPIVTableRVA),
			LegacyAPIOffset:      p.Symbols.LegacyAPIOffset,
			LegacySendFunc:       hexOpt(p.Symbols.LegacySendFuncRVA),
			LegacySendVTableSlot: p.Symbols.LegacySendVTableSlot,
			LegacyRecvFunc:       hexOpt(p.Symbols.LegacyRecvFuncRVA),
		},
		Sections: make([]jsonSection, 0, len(p.Sections)),
		RTTI:     make(map[string][]jsonRTTIEntry, len(p.RTTI)),
		Anchors:  make(map[string]jsonAnchorResult, len(p.Anchors)),
	}
	if out.Symbols.Modes == nil {
		out.Symbols.Modes = []abi.MSFMode{}
	}
	if rep.Compat.Entry != nil {
		out.Compat.QQVersionRange = rep.Compat.Entry.QQVersionRange
		out.Compat.MSFModes = rep.Compat.Entry.MSFModes
		out.Compat.ABI = rep.Compat.Entry.ABI
		out.Compat.Notes = rep.Compat.Entry.Notes
	}

	if p.Format == abi.FormatPE64 {
		out.ImageBase = hexU64(p.ImageBase)
		pp := p.PDataPresent
		pc := p.PDataCount
		out.PDataPresent = &pp
		out.PDataCount = &pc
	} else if p.Format == abi.FormatELF64 {
		rp := p.RELRPresent
		ep := p.EHFrameHdrPresent
		ec := p.EHFrameFDECount
		out.RELRPresent = &rp
		out.EHFrameHdrPresent = &ep
		out.EHFrameFDECount = &ec
	}

	for _, s := range p.Sections {
		out.Sections = append(out.Sections, jsonSection{
			Name:  s.Name,
			VA:    hexU64(s.VirtualAddress),
			Size:  s.Size,
			Flags: fmt.Sprintf("0x%x", s.Flags),
		})
	}

	for sym, entries := range p.RTTI {
		list := make([]jsonRTTIEntry, 0, len(entries))
		for _, e := range entries {
			je := jsonRTTIEntry{
				VTable:   hexU64(e.VTableRVA),
				Offset:   e.Offset,
				CDOffset: e.CDOffset,
				TD:       hexOpt(e.TypeDescRVA),
				COL:      hexOpt(e.ColRVA),
			}
			if p.Format == abi.FormatELF64 {
				ott := e.Offset
				je.OffsetToTop = &ott
			}
			list = append(list, je)
		}
		out.RTTI[sym] = list
	}

	for name, ar := range p.Anchors {
		hits := make([]string, 0, len(ar.Hits))
		for _, h := range ar.Hits {
			hits = append(hits, hexU64(h))
		}
		refs := make([]jsonAnchorRef, 0, len(ar.Refs))
		for _, r := range ar.Refs {
			jr := jsonAnchorRef{
				Insn:   hexU64(r.InsnRVA),
				Target: hexU64(r.TargetRVA),
			}
			if r.HasFuncStart {
				jr.FuncStart = hexU64(r.FuncStartRVA)
				if r.FuncEndRVA > r.FuncStartRVA {
					jr.FuncEnd = hexU64(r.FuncEndRVA)
				}
			}
			refs = append(refs, jr)
		}
		out.Anchors[name] = jsonAnchorResult{Hits: hits, Refs: refs}
	}
	return out
}

func renderTextReport(w io.Writer, rep *abi.DiagnoseReport, qqVersion string) {
	p := rep.Probe
	fmt.Fprintf(w, "file: %s (%d bytes)\n", p.File, p.Size)
	fmt.Fprintf(w, "platform: %s (format=%s arch=%s)\n", p.Platform, p.Format, p.Arch)
	fmt.Fprintf(w, "sha256: %s\n", p.SHA256)
	if p.Format == abi.FormatPE64 {
		fmt.Fprintf(w, "pe64: image_base=%s pdata_present=%v pdata_count=%d\n", hexU64(p.ImageBase), p.PDataPresent, p.PDataCount)
	} else {
		fmt.Fprintf(w, "elf64: eh_frame_hdr_present=%v eh_frame_fde_count=%d relr_present=%v\n", p.EHFrameHdrPresent, p.EHFrameFDECount, p.RELRPresent)
	}
	if strings.TrimSpace(qqVersion) != "" {
		fmt.Fprintf(w, "qq_version: %s\n", strings.TrimSpace(qqVersion))
	}
	if p.QQAppID != "" {
		fmt.Fprintf(w, "qq_app_id: %s\n", p.QQAppID)
	}
	if p.QUA != "" {
		fmt.Fprintf(w, "qua: %s\n", p.QUA)
	}

	fmt.Fprintf(w, "\n[compat]\n")
	fmt.Fprintf(w, "  allowed: %v\n", rep.Compat.Allowed)
	fmt.Fprintf(w, "  tier: %s\n", rep.Compat.Tier)
	fmt.Fprintf(w, "  reason: %s\n", rep.Compat.Reason)
	fmt.Fprintf(w, "  diagnostic: %s\n", rep.Compat.Diagnostic)
	if rep.Compat.Entry != nil {
		fmt.Fprintf(w, "  matched_range: %s\n", rep.Compat.Entry.QQVersionRange)
		modes := make([]string, 0, len(rep.Compat.Entry.MSFModes))
		for _, m := range rep.Compat.Entry.MSFModes {
			modes = append(modes, string(m))
		}
		fmt.Fprintf(w, "  compat_modes: %s\n", strings.Join(modes, ","))
		if rep.Compat.Entry.ABI != nil {
			if abiJSON, err := json.Marshal(rep.Compat.Entry.ABI); err == nil {
				fmt.Fprintf(w, "  abi: %s\n", string(abiJSON))
			}
		}
	}

	fmt.Fprintf(w, "\n[symbols]\n")
	symModes := make([]string, 0, len(p.Symbols.Modes))
	for _, m := range p.Symbols.Modes {
		symModes = append(symModes, string(m))
	}
	if len(symModes) == 0 {
		fmt.Fprintf(w, "  modes: none\n")
	} else {
		fmt.Fprintf(w, "  modes: %s\n", strings.Join(symModes, ","))
	}
	if p.Symbols.CorePrimaryVTableRVA != 0 || p.Symbols.CoreAPIVTableRVA != 0 || p.Symbols.CoreSendFuncRVA != 0 || p.Symbols.CoreRecvFuncRVA != 0 {
		fmt.Fprintf(w, "  core: primary_vt=%s api_vt=%s (offset=0x%x) send=%s (slot=%d) recv=%s\n",
			orNone(p.Symbols.CorePrimaryVTableRVA),
			orNone(p.Symbols.CoreAPIVTableRVA),
			p.Symbols.CoreAPIOffset,
			orNone(p.Symbols.CoreSendFuncRVA),
			p.Symbols.CoreSendVTableSlot,
			orNone(p.Symbols.CoreRecvFuncRVA),
		)
	}
	if p.Symbols.LegacyPrimaryVTableRVA != 0 || p.Symbols.LegacyAPIVTableRVA != 0 || p.Symbols.LegacySendFuncRVA != 0 || p.Symbols.LegacyRecvFuncRVA != 0 {
		fmt.Fprintf(w, "  legacy: primary_vt=%s api_vt=%s (offset=0x%x) send=%s (slot=%d) recv=%s\n",
			orNone(p.Symbols.LegacyPrimaryVTableRVA),
			orNone(p.Symbols.LegacyAPIVTableRVA),
			p.Symbols.LegacyAPIOffset,
			orNone(p.Symbols.LegacySendFuncRVA),
			p.Symbols.LegacySendVTableSlot,
			orNone(p.Symbols.LegacyRecvFuncRVA),
		)
	}

	fmt.Fprintf(w, "\n[rtti]\n")
	rttiKeys := make([]string, 0, len(p.RTTI))
	for k := range p.RTTI {
		rttiKeys = append(rttiKeys, k)
	}
	sort.Strings(rttiKeys)
	for _, k := range rttiKeys {
		entries := p.RTTI[k]
		if len(entries) == 0 {
			fmt.Fprintf(w, "  %s: none\n", k)
			continue
		}
		for _, e := range entries {
			fmt.Fprintf(w, "  %s: vtable=%s offset=%d td=%s\n", k, hexU64(e.VTableRVA), e.Offset, orNone(e.TypeDescRVA))
		}
	}

	fmt.Fprintf(w, "\n[anchors]\n")
	anchorKeys := make([]string, 0, len(p.Anchors))
	for k := range p.Anchors {
		anchorKeys = append(anchorKeys, k)
	}
	sort.Strings(anchorKeys)
	for _, k := range anchorKeys {
		ar := p.Anchors[k]
		if len(ar.Hits) == 0 && len(ar.Refs) == 0 {
			continue
		}
		fmt.Fprintf(w, "  %q: hits=%d refs=%d\n", k, len(ar.Hits), len(ar.Refs))
		for _, r := range ar.Refs {
			if r.HasFuncStart {
				fmt.Fprintf(w, "    insn=%s target=%s func=[%s, %s)\n",
					hexU64(r.InsnRVA), hexU64(r.TargetRVA), hexU64(r.FuncStartRVA), hexU64(r.FuncEndRVA))
			} else {
				fmt.Fprintf(w, "    insn=%s target=%s func=unknown\n", hexU64(r.InsnRVA), hexU64(r.TargetRVA))
			}
		}
	}
}

func orNone(v uint64) string {
	if v == 0 {
		return "none"
	}
	return hexU64(v)
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("msfprobe", flag.ContinueOnError)
	fs.SetOutput(stderr)

	filePath := fs.String("file", "", "path to wrapper.node (PE64 or ELF64 binary)")
	compatPath := fs.String("compat", "", "optional path to external compat qq.json (defaults to embedded manifest)")
	qqVersion := fs.String("qq-version", "", "optional QQ version string (e.g. 9.9.37-54395 or 3.2.36-55173)")
	allowUnverified := fs.Bool("allow-unverified", false, "allow experimental or unverified versions in compat resolution")
	asJSON := fs.Bool("json", false, "output diagnostic report as formatted JSON")
	var extraAnchors multiFlag
	fs.Var(&extraAnchors, "anchor", "extra UTF-8 anchor string to probe (repeatable)")

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*filePath) == "" {
		fmt.Fprintln(stderr, "msfprobe: -file is required")
		return 2
	}

	manifest, err := abi.LoadCompatManifest(*compatPath)
	if err != nil {
		fmt.Fprintf(stderr, "msfprobe: %v\n", err)
		return 1
	}

	rep, err := abi.DiagnoseFile(*filePath, manifest, &abi.DiagnoseOptions{
		QQVersion:       *qqVersion,
		AllowUnverified: *allowUnverified,
		ExtraAnchors:    extraAnchors,
	})
	if err != nil {
		fmt.Fprintf(stderr, "msfprobe: %v\n", err)
		return 1
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(buildJSONReport(rep, *qqVersion)); err != nil {
			fmt.Fprintf(stderr, "msfprobe: encode json: %v\n", err)
			return 1
		}
		return 0
	}

	renderTextReport(stdout, rep, *qqVersion)
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
