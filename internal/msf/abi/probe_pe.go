package abi

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
)

const (
	peMachineAMD64 = 0x8664
	peMachineARM64 = 0xAA64

	peScnMemExecute = 0x20000000
	peScnMemRead    = 0x40000000
)

type peSection struct {
	name    string
	vsize   uint32
	va      uint32
	rawSize uint32
	rawPtr  uint32
	flags   uint32
}

func peRVAToOffset(secs []peSection, rva uint64, length uint64, fileLen int) (int, bool) {
	if fileLen < 0 {
		return 0, false
	}
	uFileLen := uint64(fileLen)
	if length > uFileLen {
		return 0, false
	}
	for _, s := range secs {
		sva := uint64(s.va)
		rawSize := uint64(s.rawSize)
		rawPtr := uint64(s.rawPtr)
		if rva < sva || length > rawSize {
			continue
		}
		delta := rva - sva
		if delta > rawSize-length {
			continue
		}
		if rawPtr > uFileLen || delta > uFileLen-rawPtr || length > uFileLen-rawPtr-delta {
			continue
		}
		return int(rawPtr + delta), true
	}
	return 0, false
}

// parsePEPData parses x64 (12-byte RUNTIME_FUNCTION) or ARM64 (8-byte RUNTIME_FUNCTION)
// exception directory entries into a sorted slice of [Begin, End) function ranges.
func parsePEPData(data []byte, secs []peSection, arch string, excRVA, excSize uint32) []FuncRange {
	if excRVA == 0 || excSize == 0 {
		for _, s := range secs {
			if s.name == ".pdata" {
				excRVA = s.va
				if s.vsize > 0 && s.vsize < s.rawSize {
					excSize = s.vsize
				} else {
					excSize = s.rawSize
				}
				break
			}
		}
	}
	if excRVA == 0 || excSize == 0 {
		return nil
	}
	off, ok := peRVAToOffset(secs, uint64(excRVA), uint64(excSize), len(data))
	if !ok {
		return nil
	}

	var funcs []FuncRange
	if arch == ArchX64 {
		limit := int(excSize) - (int(excSize) % 12)
		for i := 0; i < limit; i += 12 {
			beg := binary.LittleEndian.Uint32(data[off+i : off+i+4])
			end := binary.LittleEndian.Uint32(data[off+i+4 : off+i+8])
			if beg != 0 && end > beg {
				funcs = append(funcs, FuncRange{Begin: uint64(beg), End: uint64(end)})
			}
		}
	} else {
		limit := int(excSize) - (int(excSize) % 8)
		for i := 0; i < limit; i += 8 {
			beg := binary.LittleEndian.Uint32(data[off+i : off+i+4])
			uw := binary.LittleEndian.Uint32(data[off+i+4 : off+i+8])
			if beg == 0 {
				continue
			}
			flag := uw & 0x3
			var flen uint32
			switch flag {
			case 1, 2:
				flen = ((uw >> 2) & 0x7FF) * 4
			case 0:
				xdataRVA := uint64(uw & ^uint32(0x3))
				if xoff, ok := peRVAToOffset(secs, xdataRVA, 4, len(data)); ok {
					flen = (binary.LittleEndian.Uint32(data[xoff:xoff+4]) & 0x3FFFF) * 4
				}
			}
			if flen > 0 {
				funcs = append(funcs, FuncRange{Begin: uint64(beg), End: uint64(beg) + uint64(flen)})
			}
		}
	}

	sort.Slice(funcs, func(i, j int) bool {
		if funcs[i].Begin != funcs[j].Begin {
			return funcs[i].Begin < funcs[j].Begin
		}
		return funcs[i].End < funcs[j].End
	})
	return funcs
}

func lookupFuncRange(funcs []FuncRange, rva uint64) (FuncRange, bool) {
	if len(funcs) == 0 {
		return FuncRange{}, false
	}
	idx := sort.Search(len(funcs), func(i int) bool {
		return funcs[i].Begin > rva
	}) - 1
	if idx >= 0 && rva >= funcs[idx].Begin && rva < funcs[idx].End {
		return funcs[idx], true
	}
	return FuncRange{}, false
}

func inspectPE64Header(data []byte) (string, Platform, error) {
	f, err := pe.NewFile(bytes.NewReader(data))
	if err != nil {
		return "", "", fmt.Errorf("parse PE64: %w", err)
	}
	defer f.Close()
	if _, ok := f.OptionalHeader.(*pe.OptionalHeader64); !ok {
		return "", "", errors.New("PE file is not PE32+ (64-bit)")
	}
	switch f.Machine {
	case peMachineAMD64:
		return ArchX64, PlatformWinX64, nil
	case peMachineARM64:
		return ArchARM64, PlatformWinARM64, nil
	default:
		return "", "", fmt.Errorf("unsupported PE machine: 0x%x", f.Machine)
	}
}

func probePE64(data []byte, opts *ProbeOptions) (*ProbeResult, error) {
	f, err := pe.NewFile(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("parse PE64: %w", err)
	}
	defer f.Close()

	var arch string
	var platform Platform
	switch f.Machine {
	case peMachineAMD64:
		arch = ArchX64
		platform = PlatformWinX64
	case peMachineARM64:
		arch = ArchARM64
		platform = PlatformWinARM64
	default:
		return nil, fmt.Errorf("unsupported PE machine: 0x%x", f.Machine)
	}

	oh, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	if !ok {
		return nil, errors.New("PE file is not PE32+ (64-bit)")
	}
	imgBase := oh.ImageBase

	var excRVA, excSize uint32
	if len(oh.DataDirectory) > pe.IMAGE_DIRECTORY_ENTRY_EXCEPTION {
		dir := oh.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_EXCEPTION]
		excRVA = dir.VirtualAddress
		excSize = dir.Size
	}

	secs := make([]peSection, 0, len(f.Sections))
	secInfos := make([]SectionInfo, 0, len(f.Sections))
	for _, s := range f.Sections {
		secs = append(secs, peSection{
			name:    s.Name,
			vsize:   s.VirtualSize,
			va:      s.VirtualAddress,
			rawSize: s.Size,
			rawPtr:  s.Offset,
			flags:   s.Characteristics,
		})
		secInfos = append(secInfos, SectionInfo{
			Name:           s.Name,
			VirtualAddress: uint64(s.VirtualAddress),
			Size:           uint64(s.Size),
			Flags:          s.Characteristics,
		})
	}

	funcs := parsePEPData(data, secs, arch, excRVA, excSize)

	uDataLen := uint64(len(data))
	var roSecs, exSecs []peSection
	for _, s := range secs {
		rawPtr := uint64(s.rawPtr)
		rawSize := uint64(s.rawSize)
		if rawSize == 0 || rawPtr > uDataLen || rawSize > uDataLen-rawPtr {
			continue
		}
		if (s.flags & peScnMemRead) != 0 {
			roSecs = append(roSecs, s)
		}
		if (s.flags & peScnMemExecute) != 0 {
			exSecs = append(exSecs, s)
		}
	}

	plan := buildProbePlan(false, opts)

	// 1. MSVC 64-bit RTTI 3-hop discovery:
	//    TypeDescriptor (name @ +0x10) -> CompleteObjectLocator (sig=1, pTD=tdRVA, pSelf=colRVA) -> vtable[-1] == imgBase + colRVA.
	rttiOut := make(map[string][]RTTIEntry, len(plan.rttiList))
	for _, sym := range plan.rttiList {
		needle := []byte(sym)
		type rttiKey struct {
			vtable uint64
			offset int64
		}
		seen := make(map[rttiKey]bool)
		var found []RTTIEntry

		for _, s := range roSecs {
			sStart := int(s.rawPtr)
			sEnd := sStart + int(s.rawSize)
			for _, pos := range findAllCStrings(data, needle, sStart, sEnd) {
				if pos-sStart < 0x10 {
					continue
				}
				tdRVA := uint64(s.va) + uint64(pos-sStart-0x10)
				if tdRVA > 0xFFFFFFFF {
					continue
				}
				var tdBytes [4]byte
				binary.LittleEndian.PutUint32(tdBytes[:], uint32(tdRVA))

				for _, cs := range roSecs {
					csStart := int(cs.rawPtr)
					csEnd := csStart + int(cs.rawSize)
					if csEnd-csStart < 24 {
						continue
					}
					for _, cp := range findAllBytes(data, tdBytes[:], csStart+12, csEnd-8) {
						colOff := cp - 12
						if (colOff-csStart)%4 != 0 || colOff+24 > csEnd {
							continue
						}
						colRVA := uint64(cs.va) + uint64(colOff-csStart)
						sig := binary.LittleEndian.Uint32(data[colOff : colOff+4])
						offTop := binary.LittleEndian.Uint32(data[colOff+4 : colOff+8])
						cdOff := binary.LittleEndian.Uint32(data[colOff+8 : colOff+12])
						pTD := binary.LittleEndian.Uint32(data[colOff+12 : colOff+16])
						pSelf := binary.LittleEndian.Uint32(data[colOff+20 : colOff+24])
						if sig != 1 || uint64(pTD) != tdRVA || uint64(pSelf) != colRVA {
							continue
						}

						if colRVA > ^uint64(0)-imgBase {
							continue
						}
						var colVABytes [8]byte
						binary.LittleEndian.PutUint64(colVABytes[:], imgBase+colRVA)
						for _, vs := range roSecs {
							vsStart := int(vs.rawPtr)
							vsEnd := vsStart + int(vs.rawSize)
							for _, vp := range findAllBytes(data, colVABytes[:], vsStart, vsEnd) {
								metaRVA := uint64(vs.va) + uint64(vp-vsStart)
								if metaRVA%8 != 0 || metaRVA > ^uint64(0)-8 {
									continue
								}
								vtRVA := metaRVA + 8
								k := rttiKey{vtable: vtRVA, offset: int64(offTop)}
								if seen[k] {
									continue
								}
								seen[k] = true
								found = append(found, RTTIEntry{
									VTableRVA:   vtRVA,
									Offset:      int64(offTop),
									CDOffset:    cdOff,
									TypeDescRVA: tdRVA,
									ColRVA:      colRVA,
								})
							}
						}
					}
				}
			}
		}

		sort.Slice(found, func(i, j int) bool {
			if found[i].Offset != found[j].Offset {
				return found[i].Offset < found[j].Offset
			}
			return found[i].VTableRVA < found[j].VTableRVA
		})
		if found == nil {
			found = []RTTIEntry{}
		}
		rttiOut[sym] = found
	}

	// 2. Anchor string lookup and executable code xref scan.
	strMap := make(map[string][]uint64, len(plan.allAnchors))
	targetSet := make(map[uint64]bool)
	for _, a := range plan.allAnchors {
		nb := []byte(a)
		hitSet := make(map[uint64]bool)
		strict := plan.strictNames[a]
		for _, s := range roSecs {
			sStart := int(s.rawPtr)
			sEnd := sStart + int(s.rawSize)
			positions := findAllCStrings(data, nb, sStart, sEnd)
			if len(positions) == 0 && !strict {
				positions = findAllBytes(data, nb, sStart, sEnd)
			}
			for _, pos := range positions {
				rva := uint64(s.va) + uint64(pos-sStart)
				hitSet[rva] = true
				targetSet[rva] = true
			}
		}
		rvas := make([]uint64, 0, len(hitSet))
		for rva := range hitSet {
			rvas = append(rvas, rva)
		}
		sort.Slice(rvas, func(i, j int) bool { return rvas[i] < rvas[j] })
		strMap[a] = rvas
	}

	refsByTarget := make(map[uint64][]AnchorRef)
	for _, s := range exSecs {
		sStart := int(s.rawPtr)
		sEnd := sStart + int(s.rawSize)
		var hits []insnTargetHit
		if arch == ArchX64 {
			hits = scanX64LEA(data, sStart, sEnd, uint64(s.va), targetSet)
		} else {
			hits = scanARM64ADRPAdd(data, sStart, sEnd, uint64(s.va), targetSet)
		}
		for _, h := range hits {
			ref := AnchorRef{
				InsnRVA:   h.insnVA,
				TargetRVA: h.targetVA,
			}
			if fn, ok := lookupFuncRange(funcs, h.insnVA); ok {
				ref.HasFuncStart = true
				ref.FuncStartRVA = fn.Begin
				ref.FuncEndRVA = fn.End
			}
			refsByTarget[h.targetVA] = append(refsByTarget[h.targetVA], ref)
		}
	}

	anchorOut := make(map[string]AnchorResult, len(plan.allAnchors))
	for _, a := range plan.allAnchors {
		var refs []AnchorRef
		for _, t := range strMap[a] {
			refs = append(refs, refsByTarget[t]...)
		}
		sort.Slice(refs, func(i, j int) bool {
			if refs[i].InsnRVA != refs[j].InsnRVA {
				return refs[i].InsnRVA < refs[j].InsnRVA
			}
			return refs[i].TargetRVA < refs[j].TargetRVA
		})
		if refs == nil {
			refs = []AnchorRef{}
		}
		hits := strMap[a]
		if hits == nil {
			hits = []uint64{}
		}
		anchorOut[a] = AnchorResult{Hits: hits, Refs: refs}
	}

	// 3. High-level symbol & vtable slot resolution.
	readPEVTableEntry := func(vtableRVA uint64, slot int) (uint64, bool) {
		if slot < 0 {
			return 0, false
		}
		slotOff := uint64(slot) * 8
		if slotOff > ^uint64(0)-vtableRVA {
			return 0, false
		}
		entryRVA := vtableRVA + slotOff
		off, ok := peRVAToOffset(secs, entryRVA, 8, len(data))
		if !ok {
			return 0, false
		}
		va := binary.LittleEndian.Uint64(data[off : off+8])
		if va < imgBase {
			return 0, true
		}
		return va - imgBase, true
	}

	peFnCallsDirect := func(fnRVA, targetRVA uint64) bool {
		scanLen := uint64(maxThunkScanBytes)
		if fn, ok := lookupFuncRange(funcs, fnRVA); ok && fn.End > fn.Begin && fn.End-fn.Begin < scanLen {
			scanLen = fn.End - fn.Begin
		}
		for scanLen >= 4 {
			if off, ok := peRVAToOffset(secs, fnRVA, scanLen, len(data)); ok {
				return fnCallsTargetDirect(arch, data[off:off+int(scanLen)], fnRVA, targetRVA)
			}
			scanLen /= 2
		}
		return false
	}

	syms := resolveDiscoveredSymbols(plan, false, rttiOut, anchorOut, readPEVTableEntry, peFnCallsDirect)

	return &ProbeResult{
		Format:       FormatPE64,
		Arch:         arch,
		Platform:     platform,
		ImageBase:    imgBase,
		PDataPresent: len(funcs) > 0,
		PDataCount:   len(funcs),
		Sections:     secInfos,
		RTTI:         rttiOut,
		Anchors:      anchorOut,
		Symbols:      syms,
	}, nil
}
