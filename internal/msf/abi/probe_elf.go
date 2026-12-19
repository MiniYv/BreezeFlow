package abi

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"strings"
)

const (
	elfPTGnuEHFrame = elf.ProgType(0x6474E550)
	elfPTGnuRelro   = elf.ProgType(0x6474E552)
	elfSHTRelr      = elf.SectionType(19)

	elfRelX64Relative   = 8    // R_X86_64_RELATIVE
	elfRelARM64Relative = 1027 // R_AARCH64_RELATIVE

	maxEHFrameEntries   = 2_000_000
	maxItaniumNegOffset = -0x10000
)

type elfLoadSeg struct {
	flags  elf.ProgFlag
	off    uint64
	va     uint64
	filesz uint64
	memsz  uint64
}

type addrRange struct {
	lo uint64
	hi uint64
}

func inAnyRange(pos, size uint64, ranges []addrRange) bool {
	if size > ^uint64(0)-pos {
		return false
	}
	end := pos + size
	for _, r := range ranges {
		if pos >= r.lo && end <= r.hi {
			return true
		}
	}
	return false
}

func overlapsAnyRange(pos, size uint64, ranges []addrRange) bool {
	if size > ^uint64(0)-pos {
		return true
	}
	end := pos + size
	for _, r := range ranges {
		if pos < r.hi && end > r.lo {
			return true
		}
	}
	return false
}

func appendAddrRange(ranges []addrRange, lo, size uint64) []addrRange {
	if size == 0 || size > ^uint64(0)-lo {
		return ranges
	}
	return append(ranges, addrRange{lo: lo, hi: lo + size})
}

func elfVAToOffset(loads []elfLoadSeg, va, length uint64, fileLen int) (int, bool) {
	if fileLen < 0 {
		return 0, false
	}
	uFileLen := uint64(fileLen)
	if length > uFileLen {
		return 0, false
	}
	for _, p := range loads {
		if va < p.va || length > p.filesz {
			continue
		}
		delta := va - p.va
		if delta > p.filesz-length {
			continue
		}
		if p.off > uFileLen || delta > uFileLen-p.off || length > uFileLen-p.off-delta {
			continue
		}
		return int(p.off + delta), true
	}
	return 0, false
}

func readULEB128(data []byte, off int) (uint64, int, error) {
	if off < 0 || off >= len(data) {
		return 0, off, errors.New("truncated or overflowing ULEB128")
	}
	var val uint64
	var shift uint
	for i := 0; i < 10 && off < len(data); i++ {
		b := data[off]
		off++
		val |= uint64(b&0x7F) << shift
		if (b & 0x80) == 0 {
			return val, off, nil
		}
		shift += 7
	}
	return 0, off, errors.New("truncated or overflowing ULEB128")
}

func readSLEB128(data []byte, off int) (int64, int, error) {
	if off < 0 || off >= len(data) {
		return 0, off, errors.New("truncated or overflowing SLEB128")
	}
	var val uint64
	var shift uint
	for i := 0; i < 10 && off < len(data); i++ {
		b := data[off]
		off++
		val |= uint64(b&0x7F) << shift
		shift += 7
		if (b & 0x80) == 0 {
			if shift < 64 && (b&0x40) != 0 {
				val |= ^uint64(0) << shift
			}
			return int64(val), off, nil
		}
	}
	return 0, off, errors.New("truncated or overflowing SLEB128")
}

func readEHPtr(data []byte, off int, pcVA uint64, enc byte, dbase uint64) (int64, bool, int, error) {
	if enc == 0xFF {
		return 0, false, off, nil
	}
	if off < 0 || off > len(data) {
		return 0, false, off, errors.New("eh_ptr offset out of bounds")
	}
	fmtBits := enc & 0x0F
	appBits := enc & 0x70

	var v int64
	switch fmtBits {
	case 0x01: // uleb128
		u, next, err := readULEB128(data, off)
		if err != nil {
			return 0, false, off, err
		}
		v, off = int64(u), next
	case 0x09: // sleb128
		s, next, err := readSLEB128(data, off)
		if err != nil {
			return 0, false, off, err
		}
		v, off = s, next
	case 0x00, 0x04: // absptr / udata8
		if len(data)-off < 8 {
			return 0, false, off, errors.New("truncated eh_ptr u64")
		}
		v = int64(binary.LittleEndian.Uint64(data[off : off+8]))
		off += 8
	case 0x0C: // sdata8
		if len(data)-off < 8 {
			return 0, false, off, errors.New("truncated eh_ptr i64")
		}
		v = int64(binary.LittleEndian.Uint64(data[off : off+8]))
		off += 8
	case 0x03: // udata4
		if len(data)-off < 4 {
			return 0, false, off, errors.New("truncated eh_ptr u32")
		}
		v = int64(binary.LittleEndian.Uint32(data[off : off+4]))
		off += 4
	case 0x0B: // sdata4
		if len(data)-off < 4 {
			return 0, false, off, errors.New("truncated eh_ptr i32")
		}
		v = int64(int32(binary.LittleEndian.Uint32(data[off : off+4])))
		off += 4
	case 0x02: // udata2
		if len(data)-off < 2 {
			return 0, false, off, errors.New("truncated eh_ptr u16")
		}
		v = int64(binary.LittleEndian.Uint16(data[off : off+2]))
		off += 2
	case 0x0A: // sdata2
		if len(data)-off < 2 {
			return 0, false, off, errors.New("truncated eh_ptr i16")
		}
		v = int64(int16(binary.LittleEndian.Uint16(data[off : off+2])))
		off += 2
	default:
		return 0, false, off, fmt.Errorf("unsupported eh_ptr encoding 0x%x", enc)
	}

	switch appBits {
	case 0x00:
		// absolute
	case 0x10: // pcrel
		v += int64(pcVA)
	case 0x30: // datarel
		v += int64(dbase)
	}
	return v, true, off, nil
}

type ehFrameHdrEntry struct {
	initLoc uint64
	fdeVA   uint64
}

func parseEHFrameHdr(data []byte, hdrVA, hdrOff, hdrSz uint64) []ehFrameHdrEntry {
	uLen := uint64(len(data))
	if hdrSz < 4 || hdrOff > uLen || uLen-hdrOff < 4 {
		return nil
	}
	baseOff := int(hdrOff)
	avail := uLen - hdrOff
	if hdrSz < avail {
		avail = hdrSz
	}
	endOff := baseOff + int(avail)
	window := data[:endOff]
	if window[baseOff] != 1 {
		return nil
	}
	efEnc := window[baseOff+1]
	cntEnc := window[baseOff+2]
	tblEnc := window[baseOff+3]

	p := baseOff + 4
	_, _, p, err := readEHPtr(window, p, hdrVA+uint64(p-baseOff), efEnc, hdrVA)
	if err != nil {
		return nil
	}
	cntVal, ok, p, err := readEHPtr(window, p, hdrVA+uint64(p-baseOff), cntEnc, hdrVA)
	if err != nil || !ok || cntVal <= 0 || cntVal > maxEHFrameEntries {
		return nil
	}

	tbl := make([]ehFrameHdrEntry, 0, min(int(cntVal), 4096))
	for i := int64(0); i < cntVal; i++ {
		if p >= endOff {
			break
		}
		initLoc, ok1, nextP, err1 := readEHPtr(window, p, hdrVA+uint64(p-baseOff), tblEnc, hdrVA)
		if err1 != nil {
			break
		}
		p = nextP
		fdeVA, ok2, nextP, err2 := readEHPtr(window, p, hdrVA+uint64(p-baseOff), tblEnc, hdrVA)
		if err2 != nil {
			break
		}
		p = nextP
		if ok1 && ok2 && initLoc >= 0 && fdeVA >= 0 {
			tbl = append(tbl, ehFrameHdrEntry{initLoc: uint64(initLoc), fdeVA: uint64(fdeVA)})
		}
	}
	sort.Slice(tbl, func(i, j int) bool {
		if tbl[i].initLoc != tbl[j].initLoc {
			return tbl[i].initLoc < tbl[j].initLoc
		}
		return tbl[i].fdeVA < tbl[j].fdeVA
	})
	return tbl
}

func parseCIEFDEEncoding(data []byte, cieOff int, hdrVA uint64) (byte, bool) {
	if cieOff < 0 || len(data)-cieOff < 10 {
		return 0, false
	}
	cieLen := binary.LittleEndian.Uint32(data[cieOff : cieOff+4])
	cieID := binary.LittleEndian.Uint32(data[cieOff+4 : cieOff+8])
	if cieLen == 0 || cieLen == 0xFFFFFFFF || cieID != 0 {
		return 0, false
	}
	ver := data[cieOff+8]
	q := cieOff + 9
	nul := bytes.IndexByte(data[q:], 0)
	if nul < 0 {
		return 0, false
	}
	aug := string(data[q : q+nul])
	q += nul + 1
	if ver == 4 {
		// DWARF v4 CIE adds 1-byte address_size and 1-byte segment_selector_size before alignment factors.
		q += 2
		if q > len(data) {
			return 0, false
		}
	}

	var err error
	if _, q, err = readULEB128(data, q); err != nil {
		return 0, false
	}
	if _, q, err = readSLEB128(data, q); err != nil {
		return 0, false
	}
	if ver == 1 {
		q++
	} else {
		if _, q, err = readULEB128(data, q); err != nil {
			return 0, false
		}
	}
	if q > len(data) {
		return 0, false
	}

	fdeEnc := byte(0x00)
	if strings.HasPrefix(aug, "z") {
		if _, q, err = readULEB128(data, q); err != nil {
			return 0, false
		}
		for i := 1; i < len(aug); i++ {
			if q >= len(data) {
				break
			}
			switch aug[i] {
			case 'R':
				fdeEnc = data[q]
				q++
			case 'L':
				q++
			case 'P':
				peEnc := data[q]
				q++
				_, _, q, err = readEHPtr(data, q, 0, peEnc, hdrVA)
				if err != nil {
					return 0, false
				}
			}
		}
	}
	return fdeEnc, true
}

func decodeFDERangeAtOffset(data []byte, fo int, fdeVA, hdrVA uint64) (FuncRange, bool) {
	if fo < 0 || len(data)-fo < 16 {
		return FuncRange{}, false
	}
	flen := binary.LittleEndian.Uint32(data[fo : fo+4])
	ciePtr := binary.LittleEndian.Uint32(data[fo+4 : fo+8])
	if flen == 0 || flen == 0xFFFFFFFF || ciePtr == 0 {
		return FuncRange{}, false
	}
	if uint64(ciePtr) > uint64(fo+4) {
		return FuncRange{}, false
	}
	cieOff := fo + 4 - int(ciePtr)
	fdeEnc, ok := parseCIEFDEEncoding(data, cieOff, hdrVA)
	if !ok {
		return FuncRange{}, false
	}
	beg, ok1, r, err1 := readEHPtr(data, fo+8, fdeVA+8, fdeEnc, hdrVA)
	if err1 != nil || !ok1 || beg < 0 {
		return FuncRange{}, false
	}
	rng, ok2, _, err2 := readEHPtr(data, r, fdeVA+uint64(r-fo), fdeEnc&0x0F, 0)
	if err2 != nil || !ok2 || rng <= 0 {
		return FuncRange{}, false
	}
	uBeg, uRng := uint64(beg), uint64(rng)
	if uRng > ^uint64(0)-uBeg {
		return FuncRange{}, false
	}
	return FuncRange{Begin: uBeg, End: uBeg + uRng}, true
}

func decodeFDERange(data []byte, loads []elfLoadSeg, fdeVA, hdrVA uint64) (FuncRange, bool) {
	fo, ok := elfVAToOffset(loads, fdeVA, 16, len(data))
	if !ok {
		return FuncRange{}, false
	}
	return decodeFDERangeAtOffset(data, fo, fdeVA, hdrVA)
}

// parseEHFrameLinear linearly walks an .eh_frame section when .eh_frame_hdr is absent.
func parseEHFrameLinear(data []byte, ehVA, ehOff, ehSize uint64) []FuncRange {
	uLen := uint64(len(data))
	if ehSize < 16 || ehOff > uLen || ehSize > uLen-ehOff {
		return nil
	}
	var funcs []FuncRange
	start := int(ehOff)
	end := start + int(ehSize)
	off := start
	for end-off >= 4 {
		length := binary.LittleEndian.Uint32(data[off : off+4])
		if length == 0 || length == 0xFFFFFFFF {
			break
		}
		if uint64(length) > uint64(end-off-4) {
			break
		}
		next := off + 4 + int(length)
		if length >= 12 && binary.LittleEndian.Uint32(data[off+4:off+8]) != 0 {
			fdeVA := ehVA + uint64(off-start)
			if fr, ok := decodeFDERangeAtOffset(data, off, fdeVA, ehVA); ok {
				funcs = append(funcs, fr)
			}
		}
		off = next
	}
	sort.Slice(funcs, func(i, j int) bool {
		if funcs[i].Begin != funcs[j].Begin {
			return funcs[i].Begin < funcs[j].Begin
		}
		return funcs[i].End < funcs[j].End
	})
	return funcs
}

func inspectELF64Header(data []byte) (string, Platform, error) {
	f, err := elf.NewFile(bytes.NewReader(data))
	if err != nil {
		return "", "", fmt.Errorf("parse ELF64: %w", err)
	}
	defer f.Close()
	if f.Class != elf.ELFCLASS64 || f.Data != elf.ELFDATA2LSB {
		return "", "", errors.New("not little-endian ELF64")
	}
	switch f.Machine {
	case elf.EM_X86_64:
		return ArchX64, PlatformLinuxX64, nil
	case elf.EM_AARCH64:
		return ArchARM64, PlatformLinuxARM64, nil
	default:
		return "", "", fmt.Errorf("unsupported ELF e_machine: %d", f.Machine)
	}
}

func probeELF64(data []byte, opts *ProbeOptions) (*ProbeResult, error) {
	f, err := elf.NewFile(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("parse ELF64: %w", err)
	}
	defer f.Close()

	if f.Class != elf.ELFCLASS64 || f.Data != elf.ELFDATA2LSB {
		return nil, errors.New("not little-endian ELF64")
	}

	var arch string
	var platform Platform
	var relType uint32
	switch f.Machine {
	case elf.EM_X86_64:
		arch = ArchX64
		platform = PlatformLinuxX64
		relType = elfRelX64Relative
	case elf.EM_AARCH64:
		arch = ArchARM64
		platform = PlatformLinuxARM64
		relType = elfRelARM64Relative
	default:
		return nil, fmt.Errorf("unsupported ELF e_machine: %d", f.Machine)
	}

	var (
		loads      []elfLoadSeg
		dataRanges []addrRange
		execRanges []addrRange
		ehPH       *elf.ProgHeader
	)
	uDataLen := uint64(len(data))
	for _, p := range f.Progs {
		ph := p.ProgHeader
		if ph.Type == elf.PT_LOAD && ph.Filesz > 0 && ph.Off <= uDataLen && ph.Filesz <= uDataLen-ph.Off && ph.Filesz <= ^uint64(0)-ph.Vaddr {
			loads = append(loads, elfLoadSeg{
				flags:  ph.Flags,
				off:    ph.Off,
				va:     ph.Vaddr,
				filesz: ph.Filesz,
				memsz:  ph.Memsz,
			})
			if (ph.Flags & elf.PF_W) != 0 {
				dataRanges = appendAddrRange(dataRanges, ph.Vaddr, ph.Filesz)
			}
			if (ph.Flags & elf.PF_X) != 0 {
				execRanges = appendAddrRange(execRanges, ph.Vaddr, ph.Filesz)
			}
		}
		if ph.Type == elfPTGnuEHFrame && ph.Filesz >= 4 && ph.Off <= uDataLen && uDataLen-ph.Off >= 4 {
			cp := ph
			ehPH = &cp
		}
		if ph.Type == elfPTGnuRelro && ph.Filesz > 0 {
			dataRanges = appendAddrRange(dataRanges, ph.Vaddr, ph.Filesz)
		}
	}

	type relaSec struct {
		off  uint64
		size uint64
	}
	var (
		relas       []relaSec
		relocRanges []addrRange
		relrPresent bool
		secInfos    []SectionInfo
		ehFrameSec  *elf.SectionHeader
		ehHdrSec    *elf.SectionHeader
	)
	for _, s := range f.Sections {
		sh := s.SectionHeader
		if sh.Name != "" {
			secInfos = append(secInfos, SectionInfo{
				Name:           sh.Name,
				VirtualAddress: sh.Addr,
				Size:           sh.Size,
				Flags:          uint32(sh.Flags),
			})
		}
		inFile := sh.Size > 0 && sh.Offset <= uint64(len(data)) && sh.Size <= uint64(len(data))-sh.Offset
		if (sh.Type == elf.SHT_RELA || sh.Type == elf.SHT_REL || sh.Type == elfSHTRelr) && inFile {
			relocRanges = append(relocRanges, addrRange{lo: sh.Offset, hi: sh.Offset + sh.Size})
			if sh.Type == elf.SHT_RELA {
				relas = append(relas, relaSec{off: sh.Offset, size: sh.Size})
			}
		}
		if sh.Type == elfSHTRelr {
			relrPresent = true
		}
		if sh.Addr > 0 && sh.Size > 0 && (sh.Name == ".data" || sh.Name == ".data.rel.ro" || strings.HasPrefix(sh.Name, ".data.rel.ro.")) {
			dataRanges = appendAddrRange(dataRanges, sh.Addr, sh.Size)
		}
		if sh.Name == ".eh_frame" && inFile {
			cp := sh
			ehFrameSec = &cp
		}
		if sh.Name == ".eh_frame_hdr" && inFile {
			cp := sh
			ehHdrSec = &cp
		}
	}

	// Build unwind lookup from PT_GNU_EH_FRAME / .eh_frame_hdr, with .eh_frame linear fallback.
	var (
		ehHdrPresent bool
		ehHdrVA      uint64
		ehTbl        []ehFrameHdrEntry
		linearFuncs  []FuncRange
	)
	if ehPH != nil {
		ehHdrPresent = true
		ehHdrVA = ehPH.Vaddr
		ehTbl = parseEHFrameHdr(data, ehPH.Vaddr, ehPH.Off, ehPH.Filesz)
	} else if ehHdrSec != nil {
		ehHdrPresent = true
		ehHdrVA = ehHdrSec.Addr
		ehTbl = parseEHFrameHdr(data, ehHdrSec.Addr, ehHdrSec.Offset, ehHdrSec.Size)
	}
	if len(ehTbl) == 0 && ehFrameSec != nil {
		linearFuncs = parseEHFrameLinear(data, ehFrameSec.Addr, ehFrameSec.Offset, ehFrameSec.Size)
	}

	lookupFn := func(va uint64) (FuncRange, bool) {
		if len(ehTbl) > 0 {
			idx := sort.Search(len(ehTbl), func(i int) bool {
				return ehTbl[i].initLoc > va
			}) - 1
			if idx < 0 {
				return FuncRange{}, false
			}
			fr, ok := decodeFDERange(data, loads, ehTbl[idx].fdeVA, ehHdrVA)
			if ok && va >= fr.Begin && va < fr.End {
				return fr, true
			}
			return FuncRange{}, false
		}
		return lookupFuncRange(linearFuncs, va)
	}

	// Index R_*_RELATIVE relocations for both RTTI resolution and vtable slot reading.
	relaByOffset := make(map[uint64]uint64)
	relaByAddend := make(map[uint64][]uint64)
	for _, rs := range relas {
		base := int(rs.off)
		limit := int(rs.size) - (int(rs.size) % 24)
		for i := 0; i < limit; i += 24 {
			rOff := binary.LittleEndian.Uint64(data[base+i : base+i+8])
			rInfo := binary.LittleEndian.Uint64(data[base+i+8 : base+i+16])
			rAdd := int64(binary.LittleEndian.Uint64(data[base+i+16 : base+i+24]))
			if uint32(rInfo) != relType || rAdd < 0 || rOff%8 != 0 {
				continue
			}
			roffFile, ok := elfVAToOffset(loads, rOff, 8, len(data))
			if !ok || overlapsAnyRange(uint64(roffFile), 8, relocRanges) {
				continue
			}
			target := uint64(rAdd)
			relaByOffset[rOff] = target
			relaByAddend[target] = append(relaByAddend[target], rOff)
		}
	}

	findPtrsTo := func(targets map[uint64]bool) []uint64 {
		if len(targets) == 0 {
			return nil
		}
		outSet := make(map[uint64]bool)
		var buf [8]byte
		for tgt := range targets {
			binary.LittleEndian.PutUint64(buf[:], tgt)
			for _, ld := range loads {
				if (ld.flags & elf.PF_R) == 0 {
					continue
				}
				ldStart := int(ld.off)
				ldEnd := ldStart + int(ld.filesz)
				for _, pos := range findAllBytes(data, buf[:], ldStart, ldEnd) {
					if overlapsAnyRange(uint64(pos), 8, relocRanges) {
						continue
					}
					va := ld.va + uint64(pos-ldStart)
					if va%8 == 0 {
						outSet[va] = true
					}
				}
			}
			for _, rOff := range relaByAddend[tgt] {
				outSet[rOff] = true
			}
		}
		out := make([]uint64, 0, len(outSet))
		for va := range outSet {
			out = append(out, va)
		}
		sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
		return out
	}

	plan := buildProbePlan(true, opts)

	// 1. Itanium ABI RTTI discovery:
	//    typeinfo_name -> typeinfo (+0x8 points to name) -> vtable (-0x8 points to typeinfo, -0x10 is offset_to_top in [-0x10000, 0]).
	//    Strictly rejects pointers inside relocation tables, executable segments (PF_X),
	//    non-data RO sections (.rodata when dataRanges present), positive offset_to_top, and out-of-range negative offset_to_top.
	rttiOut := make(map[string][]RTTIEntry, len(plan.rttiList))
	for _, sym := range plan.rttiList {
		nb := []byte(sym)
		nameVAs := make(map[uint64]bool)
		for _, ld := range loads {
			if (ld.flags & elf.PF_R) == 0 {
				continue
			}
			ldStart := int(ld.off)
			ldEnd := ldStart + int(ld.filesz)
			for _, pos := range findAllCStrings(data, nb, ldStart, ldEnd) {
				nameVAs[ld.va+uint64(pos-ldStart)] = true
			}
		}

		tiVAs := make(map[uint64]bool)
		for _, ptrVA := range findPtrsTo(nameVAs) {
			if ptrVA >= 8 {
				tiVAs[ptrVA-8] = true
			}
		}

		type rttiKey struct {
			vtable uint64
			ott    int64
		}
		seen := make(map[rttiKey]bool)
		var entries []RTTIEntry
		for _, slotVA := range findPtrsTo(tiVAs) {
			if slotVA < 8 || slotVA > ^uint64(0)-8 {
				continue
			}
			slotOff, ok := elfVAToOffset(loads, slotVA, 8, len(data))
			if !ok || overlapsAnyRange(uint64(slotOff), 8, relocRanges) {
				continue
			}
			if overlapsAnyRange(slotVA, 8, execRanges) {
				continue
			}
			if len(dataRanges) > 0 && !inAnyRange(slotVA, 8, dataRanges) {
				continue
			}
			ottOff, ok := elfVAToOffset(loads, slotVA-8, 8, len(data))
			if !ok {
				continue
			}
			ott := int64(binary.LittleEndian.Uint64(data[ottOff : ottOff+8]))
			if ott < maxItaniumNegOffset || ott > 0 {
				continue
			}
			vtVA := slotVA + 8
			k := rttiKey{vtable: vtVA, ott: ott}
			if seen[k] {
				continue
			}
			seen[k] = true

			tiVA := binary.LittleEndian.Uint64(data[slotOff : slotOff+8])
			if relTarget, ok := relaByOffset[slotVA]; ok {
				tiVA = relTarget
			}
			entries = append(entries, RTTIEntry{
				VTableRVA:   vtVA,
				Offset:      ott,
				TypeDescRVA: tiVA,
			})
		}

		sort.Slice(entries, func(i, j int) bool {
			if entries[i].Offset != entries[j].Offset {
				return entries[i].Offset < entries[j].Offset
			}
			return entries[i].VTableRVA < entries[j].VTableRVA
		})
		if entries == nil {
			entries = []RTTIEntry{}
		}
		rttiOut[sym] = entries
	}

	// 2. Anchor string lookup and executable code xref scan.
	strMap := make(map[string][]uint64, len(plan.allAnchors))
	targetSet := make(map[uint64]bool)
	for _, a := range plan.allAnchors {
		nb := []byte(a)
		hitSet := make(map[uint64]bool)
		strict := plan.strictNames[a]
		for _, ld := range loads {
			if (ld.flags & elf.PF_R) == 0 {
				continue
			}
			ldStart := int(ld.off)
			ldEnd := ldStart + int(ld.filesz)
			positions := findAllCStrings(data, nb, ldStart, ldEnd)
			if len(positions) == 0 && !strict {
				positions = findAllBytes(data, nb, ldStart, ldEnd)
			}
			for _, pos := range positions {
				va := ld.va + uint64(pos-ldStart)
				hitSet[va] = true
				targetSet[va] = true
			}
		}
		vas := make([]uint64, 0, len(hitSet))
		for va := range hitSet {
			vas = append(vas, va)
		}
		sort.Slice(vas, func(i, j int) bool { return vas[i] < vas[j] })
		strMap[a] = vas
	}

	refsByTarget := make(map[uint64][]AnchorRef)
	for _, ld := range loads {
		if (ld.flags & elf.PF_X) == 0 {
			continue
		}
		ldStart := int(ld.off)
		ldEnd := ldStart + int(ld.filesz)
		var hits []insnTargetHit
		if arch == ArchX64 {
			hits = scanX64LEA(data, ldStart, ldEnd, ld.va, targetSet)
		} else {
			hits = scanARM64ADRPAdd(data, ldStart, ldEnd, ld.va, targetSet)
		}
		for _, h := range hits {
			ref := AnchorRef{
				InsnRVA:   h.insnVA,
				TargetRVA: h.targetVA,
			}
			if fn, ok := lookupFn(h.insnVA); ok {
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

	// 3. High-level symbol & vtable slot resolution (supporting both direct and SHT_RELA pointers).
	readELFVTableEntry := func(vtableVA uint64, slot int) (uint64, bool) {
		if slot < 0 {
			return 0, false
		}
		slotOff := uint64(slot) * 8
		if slotOff > ^uint64(0)-vtableVA {
			return 0, false
		}
		entryVA := vtableVA + slotOff
		if target, ok := relaByOffset[entryVA]; ok {
			return target, true
		}
		off, ok := elfVAToOffset(loads, entryVA, 8, len(data))
		if !ok {
			return 0, false
		}
		return binary.LittleEndian.Uint64(data[off : off+8]), true
	}

	elfFnCallsDirect := func(fnVA, targetVA uint64) bool {
		scanLen := uint64(maxThunkScanBytes)
		if fn, ok := lookupFn(fnVA); ok && fn.End > fn.Begin && fn.End-fn.Begin < scanLen {
			scanLen = fn.End - fn.Begin
		}
		for scanLen >= 4 {
			if off, ok := elfVAToOffset(loads, fnVA, scanLen, len(data)); ok {
				return fnCallsTargetDirect(arch, data[off:off+int(scanLen)], fnVA, targetVA)
			}
			scanLen /= 2
		}
		return false
	}

	syms := resolveDiscoveredSymbols(plan, true, rttiOut, anchorOut, readELFVTableEntry, elfFnCallsDirect)

	fdeCount := len(ehTbl)
	if fdeCount == 0 {
		fdeCount = len(linearFuncs)
	}

	return &ProbeResult{
		Format:            FormatELF64,
		Arch:              arch,
		Platform:          platform,
		RELRPresent:       relrPresent,
		EHFrameHdrPresent: ehHdrPresent,
		EHFrameFDECount:   fdeCount,
		Sections:          secInfos,
		RTTI:              rttiOut,
		Anchors:           anchorOut,
		Symbols:           syms,
	}, nil
}
