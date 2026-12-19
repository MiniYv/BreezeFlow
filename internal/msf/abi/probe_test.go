package abi

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func putU16(b []byte, off int, v uint16) { binary.LittleEndian.PutUint16(b[off:off+2], v) }
func putU32(b []byte, off int, v uint32) { binary.LittleEndian.PutUint32(b[off:off+4], v) }
func putI32(b []byte, off int, v int32)  { binary.LittleEndian.PutUint32(b[off:off+4], uint32(v)) }
func putU64(b []byte, off int, v uint64) { binary.LittleEndian.PutUint64(b[off:off+8], v) }
func putI64(b []byte, off int, v int64)  { binary.LittleEndian.PutUint64(b[off:off+8], uint64(v)) }
func putCStr(b []byte, off int, s string) {
	copy(b[off:], s)
	b[off+len(s)] = 0
}

// buildSyntheticPE64X64 constructs an in-memory PE32+ x64 fixture containing:
//   - .text (VA 0x1000, file 0x400): core_send (0x1000), core_recv (0x1040), legacy_send (0x1080),
//     legacy_thunk (0x10C0 calling legacy_send via CALL rel32), legacy_recv (0x1100)
//   - .rdata (VA 0x2000, file 0x600): COLs, vtables (core primary+api@+0x10 slot 3, legacy primary@0 slot 3),
//     anchor strings (including prefix pair "recv msf push, cmd={}, size={}" and "recv msf push, cmd={}"),
//     and QQAppId/ format noise + real "QQAppId/537403723"
//   - .data (VA 0x3000, file 0xA00): MSVC TypeDescriptors for MSFCoreService and MSFService
//   - .pdata (VA 0x4000, file 0xC00): sorted x64 RUNTIME_FUNCTION entries
func buildSyntheticPE64X64() []byte {
	const imgBase = uint64(0x140000000)
	b := make([]byte, 0x1000)
	copy(b[0:], "MZ")
	putU32(b, 0x3C, 0x80)
	copy(b[0x80:], "PE\x00\x00")
	putU16(b, 0x84, 0x8664) // AMD64
	putU16(b, 0x86, 4)      // 4 sections
	putU16(b, 0x94, 0xF0)   // SizeOfOptionalHeader
	putU16(b, 0x98, 0x20B)  // PE32+ magic
	putU64(b, 0xB0, imgBase)
	putU32(b, 0xB8, 0x1000) // SectionAlignment
	putU32(b, 0xBC, 0x200)  // FileAlignment
	putU32(b, 0xD0, 0x5000) // SizeOfImage
	putU32(b, 0x104, 16)    // NumberOfRvaAndSizes
	putU32(b, 0x120, 0x4000)
	putU32(b, 0x124, 5*12) // 5 x64 RUNTIME_FUNCTION entries

	type secDef struct {
		name  string
		vsize uint32
		va    uint32
		rsize uint32
		rptr  uint32
		flags uint32
	}
	secs := []secDef{
		{".text", 0x200, 0x1000, 0x200, 0x400, 0x60000020},
		{".rdata", 0x400, 0x2000, 0x400, 0x600, 0x40000040},
		{".data", 0x200, 0x3000, 0x200, 0xA00, 0xC0000040},
		{".pdata", 0x200, 0x4000, 0x200, 0xC00, 0x40000040},
	}
	for i, s := range secs {
		o := 0x188 + i*40
		copy(b[o:], s.name)
		putU32(b, o+8, s.vsize)
		putU32(b, o+12, s.va)
		putU32(b, o+16, s.rsize)
		putU32(b, o+20, s.rptr)
		putU32(b, o+36, s.flags)
	}

	// .data: TypeDescriptors (name at +0x10).
	// Core TD at RVA 0x3000 (file 0xA00), Legacy TD at RVA 0x3080 (file 0xA80).
	putCStr(b, 0xA10, DefaultPERTTICore)
	putCStr(b, 0xA90, DefaultPERTTILegacy)

	// .rdata: CompleteObjectLocators (sig=1, off, cdOff, pTD, pCD, pSelf).
	// Core primary COL (offset=0) at RVA 0x2000 (file 0x600)
	putU32(b, 0x600, 1)
	putU32(b, 0x604, 0)
	putU32(b, 0x60C, 0x3000)
	putU32(b, 0x614, 0x2000)
	// Core API COL (offset=0x10) at RVA 0x2020 (file 0x620)
	putU32(b, 0x620, 1)
	putU32(b, 0x624, 0x10)
	putU32(b, 0x62C, 0x3000)
	putU32(b, 0x634, 0x2020)
	// Legacy primary COL (offset=0) at RVA 0x2040 (file 0x640)
	putU32(b, 0x640, 1)
	putU32(b, 0x644, 0)
	putU32(b, 0x64C, 0x3080)
	putU32(b, 0x654, 0x2040)

	// .rdata: vtables (vtable[-1] points to imgBase + colRVA).
	// Core primary vtable at RVA 0x2088 (meta at 0x2080, file 0x680)
	putU64(b, 0x680, imgBase+0x2000)
	// Core API vtable at RVA 0x2108 (meta at 0x2100, file 0x700), slot 3 = core_send (0x1000)
	putU64(b, 0x700, imgBase+0x2020)
	putU64(b, 0x708+3*8, imgBase+0x1000)
	// Legacy primary vtable at RVA 0x2188 (meta at 0x2180, file 0x780), slot 3 = legacy_thunk (0x10C0)
	putU64(b, 0x780, imgBase+0x2040)
	putU64(b, 0x788+3*8, imgBase+0x10C0)

	// .rdata: anchor strings and QQAppId marker.
	putCStr(b, 0x800, DefaultCoreSendLog)   // RVA 0x2200
	putCStr(b, 0x840, DefaultCoreRecvLog)   // RVA 0x2240 ("recv msf push, cmd={}, size={}")
	putCStr(b, 0x880, DefaultLegacySendLog) // RVA 0x2280
	putCStr(b, 0x8C0, DefaultLegacyRecvLog) // RVA 0x22C0 ("recv msf push, cmd={}")
	putCStr(b, 0x900, "QQAppId/%s")         // format noise — must be skipped
	putCStr(b, 0x920, "QQAppId/537403723")  // valid 9-digit AppID

	// .text: x64 RIP-relative LEA instructions (0x48 and 0x4C REX prefixes).
	emitLEA := func(fileOff int, insnRVA, targetRVA uint64, rex byte, modrm byte) {
		b[fileOff] = rex
		b[fileOff+1] = 0x8D
		b[fileOff+2] = modrm
		putI32(b, fileOff+3, int32(int64(targetRVA)-int64(insnRVA+7)))
	}
	// core_send @ 0x1000 (file 0x400): LEA RAX, [RIP + (0x2200 - 0x1017)] at 0x1010
	emitLEA(0x410, 0x1010, 0x2200, 0x48, 0x05)
	// core_recv @ 0x1040 (file 0x440): LEA R8, [RIP + (0x2240 - 0x104F)] at 0x1048
	emitLEA(0x448, 0x1048, 0x2240, 0x4C, 0x05)
	// legacy_send @ 0x1080 (file 0x480): LEA RDX, [RIP + (0x2280 - 0x108B)] at 0x1084
	emitLEA(0x484, 0x1084, 0x2280, 0x48, 0x15)
	// legacy_thunk @ 0x10C0 (file 0x4C0): CALL rel32 -> 0x1080; RET
	b[0x4C0] = 0xE8
	putI32(b, 0x4C1, int32(0x1080-0x10C5))
	b[0x4C5] = 0xC3
	// legacy_recv @ 0x1100 (file 0x500): LEA RCX, [RIP + (0x22C0 - 0x110B)] at 0x1104
	emitLEA(0x504, 0x1104, 0x22C0, 0x48, 0x0D)

	// .pdata: 5 x64 RUNTIME_FUNCTION entries (12 bytes each).
	pOff := 0xC00
	writeRF := func(beg, end uint32) {
		putU32(b, pOff, beg)
		putU32(b, pOff+4, end)
		pOff += 12
	}
	writeRF(0x1000, 0x1030)
	writeRF(0x1040, 0x1070)
	writeRF(0x1080, 0x10B0)
	writeRF(0x10C0, 0x10E0)
	writeRF(0x1100, 0x1130)

	return b
}

// buildSyntheticPE64ARM64 constructs an in-memory PE32+ ARM64 fixture with:
// - Packed .pdata entry (flag=1, len=0x80) and unpacked .xdata entry (flag=0, len=0x100)
// - Valid ADRP+NOP+ADD hit, clobbered ADRP+MOVZ+ADD rejection, out-of-window (9 NOPs) rejection
// - MSVC RTTI 3-hop vtable discovery on ARM64
func buildSyntheticPE64ARM64() []byte {
	const imgBase = uint64(0x140000000)
	b := make([]byte, 0x1200)
	copy(b[0:], "MZ")
	putU32(b, 0x3C, 0x80)
	copy(b[0x80:], "PE\x00\x00")
	putU16(b, 0x84, 0xAA64) // ARM64
	putU16(b, 0x86, 5)      // 5 sections
	putU16(b, 0x94, 0xF0)
	putU16(b, 0x98, 0x20B)
	putU64(b, 0xB0, imgBase)
	putU32(b, 0xB8, 0x1000)
	putU32(b, 0xBC, 0x200)
	putU32(b, 0xD0, 0x6000)
	putU32(b, 0x104, 16)
	putU32(b, 0x120, 0x4000)
	putU32(b, 0x124, 2*8) // 2 ARM64 RUNTIME_FUNCTION entries

	secs := []struct {
		name                 string
		vsize, va, rs, rp, f uint32
	}{
		{".text", 0x200, 0x1000, 0x200, 0x400, 0x60000020},
		{".rdata", 0x200, 0x2000, 0x200, 0x600, 0x40000040},
		{".data", 0x200, 0x3000, 0x200, 0x800, 0xC0000040},
		{".pdata", 0x200, 0x4000, 0x200, 0xA00, 0x40000040},
		{".xdata", 0x200, 0x5000, 0x200, 0xC00, 0x40000040},
	}
	for i, s := range secs {
		o := 0x188 + i*40
		copy(b[o:], s.name)
		putU32(b, o+8, s.vsize)
		putU32(b, o+12, s.va)
		putU32(b, o+16, s.rs)
		putU32(b, o+20, s.rp)
		putU32(b, o+36, s.f)
	}

	// RTTI: Core TD at RVA 0x3000 (file 0x800), COL (offset=0x10) at RVA 0x2000 (file 0x600), vtable at RVA 0x2048.
	putCStr(b, 0x810, DefaultPERTTICore)
	putU32(b, 0x600, 1)
	putU32(b, 0x604, 0x10)
	putU32(b, 0x60C, 0x3000)
	putU32(b, 0x614, 0x2000)
	putU64(b, 0x640, imgBase+0x2000)

	// Anchor strings in .rdata:
	putCStr(b, 0x680, DefaultCoreSendLog) // RVA 0x2080
	putCStr(b, 0x6C0, DefaultCoreRecvLog) // RVA 0x20C0

	// Function 1 (packed .pdata [0x1000, 0x1080)):
	// - Valid ADRP X0, 0x2000; NOP; ADD X1, X0, #0x80 (hits 0x2080)
	putU32(b, 0x408, 0xB0000000) // ADRP X0, +0x1000
	putU32(b, 0x40C, 0xD503201F) // NOP
	putU32(b, 0x410, 0x91020001) // ADD X1, X0, #0x80
	// - Clobbered sequence: ADRP X3, 0x2000; MOVZ X3, #0; ADD X3, X3, #0x80 (MUST be rejected)
	putU32(b, 0x420, 0xB0000003) // ADRP X3, +0x1000
	putU32(b, 0x424, 0xD2800003) // MOVZ X3, #0
	putU32(b, 0x428, 0x91020063) // ADD X3, X3, #0x80
	// - Out-of-window (9 NOPs between ADRP and ADD, MUST be rejected)
	putU32(b, 0x430, 0xB0000004) // ADRP X4, +0x1000
	for k := 1; k <= 9; k++ {
		putU32(b, 0x430+k*4, 0xD503201F)
	}
	putU32(b, 0x458, 0x91020084) // ADD X4, X4, #0x80

	// Function 2 (unpacked .xdata [0x1100, 0x1200)):
	// ADRP X2, 0x2000; ADD X2, X2, #0xC0 (hits 0x20C0)
	putU32(b, 0x504, 0xB0000002) // ADRP X2, +0x1000
	putU32(b, 0x508, 0x91030042) // ADD X2, X2, #0xC0

	// .pdata:
	// Entry 0: begin=0x1000, packed flag=1, funcLen=0x20*4=0x80
	putU32(b, 0xA00, 0x1000)
	putU32(b, 0xA04, (0x20<<2)|1)
	// Entry 1: begin=0x1100, unpacked flag=0 -> .xdata RVA 0x5000
	putU32(b, 0xA08, 0x1100)
	putU32(b, 0xA0C, 0x5000)
	// .xdata @ RVA 0x5000 (file 0xC00): funcLen = 0x40*4 = 0x100
	putU32(b, 0xC00, 0x40)

	return b
}

// buildSyntheticELF64X64 builds an ELF64 x86_64 shared object with PT_GNU_EH_FRAME,
// .rela.dyn Itanium ABI RTTI (core primary ott=0 slot 36 + secondary ott=-16),
// x64 LEA RIP xrefs, and QQAppId/.
func buildSyntheticELF64X64() []byte {
	b := make([]byte, 0x4000)
	copy(b[0:], []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
	putU16(b, 16, 3)  // ET_DYN
	putU16(b, 18, 62) // EM_X86_64
	putU32(b, 20, 1)
	putU64(b, 32, 0x40)   // e_phoff
	putU64(b, 40, 0x3800) // e_shoff
	putU16(b, 52, 64)     // e_ehsize
	putU16(b, 54, 56)     // e_phentsize
	putU16(b, 56, 3)      // e_phnum
	putU16(b, 58, 64)     // e_shentsize
	putU16(b, 60, 3)      // e_shnum
	putU16(b, 62, 2)      // e_shstrndx

	// Program headers: PT_LOAD RX (0x1000), PT_LOAD RW (0x2000), PT_GNU_EH_FRAME (0x2200)
	phs := [][4]uint64{
		{1, 5, 0x1000, 0x1000},
		{1, 6, 0x2000, 0x1000},
		{0x6474E550, 4, 0x2200, 0x1C},
	}
	for i, ph := range phs {
		o := 0x40 + i*56
		putU32(b, o, uint32(ph[0]))
		putU32(b, o+4, uint32(ph[1]))
		putU64(b, o+8, ph[2])
		putU64(b, o+16, ph[2])
		putU64(b, o+32, ph[3])
		putU64(b, o+40, ph[3])
	}

	// .eh_frame_hdr at 0x2200 (2 FDE entries: 0x1000 and 0x1080)
	copy(b[0x2200:], []byte{1, 0x1B, 0x03, 0x3B})
	putI32(b, 0x2204, 0xFC) // eh_frame_ptr -> 0x2300
	putU32(b, 0x2208, 2)    // fde_count = 2
	// Entry 0: init_loc=0x1000, fde_va=0x2314
	putI32(b, 0x220C, 0x1000-0x2200)
	putI32(b, 0x2210, 0x114)
	// Entry 1: init_loc=0x1080, fde_va=0x2328
	putI32(b, 0x2214, 0x1080-0x2200)
	putI32(b, 0x2218, 0x128)

	// CIE at 0x2300 (len=16, cie_id=0, ver=1, aug="zR", code_align=1, data_align=-8, ra=16, aug_len=1, R=0x1B)
	putU32(b, 0x2300, 16)
	putU32(b, 0x2304, 0)
	b[0x2308] = 1
	putCStr(b, 0x2309, "zR")
	copy(b[0x230C:], []byte{1, 0x78, 16, 1, 0x1B})

	// FDE 0 at 0x2314: [0x1000, 0x1040)
	putU32(b, 0x2314, 16)
	putU32(b, 0x2318, 0x18) // cie_ptr -> 0x2300
	putI32(b, 0x231C, 0x1000-0x231C)
	putI32(b, 0x2320, 0x40)

	// FDE 1 at 0x2328: [0x1080, 0x10C0)
	putU32(b, 0x2328, 16)
	putU32(b, 0x232C, 0x2C) // cie_ptr -> 0x2300
	putI32(b, 0x2330, 0x1080-0x2330)
	putI32(b, 0x2334, 0x40)

	// Strings + LEA RIP xrefs + QQAppId
	putCStr(b, 0x2040, DefaultCoreSendLog)
	putCStr(b, 0x2080, DefaultELFRTTICore)
	putCStr(b, 0x20A0, DefaultCoreRecvLog)
	putCStr(b, 0x20D0, "QQAppId/537404842")

	// core_send @ 0x1000: LEA RAX, [RIP + disp] -> 0x2040
	b[0x1010] = 0x48
	b[0x1011] = 0x8D
	b[0x1012] = 0x05
	putI32(b, 0x1013, 0x2040-0x1017)

	// core_recv @ 0x1080: LEA RAX, [RIP + disp] -> 0x20A0
	b[0x1090] = 0x48
	b[0x1091] = 0x8D
	b[0x1092] = 0x05
	putI32(b, 0x1093, 0x20A0-0x1097)

	// Core secondary vtable at 0x2150 (slotVA 0x2148, ott=-0x10 at 0x2140)
	putI64(b, 0x2140, -0x10)
	// Core primary vtable at 0x2410 (slotVA 0x2408, ott=0 at 0x2400), slot 36 = 0x1000 via .rela.dyn!
	putI64(b, 0x2400, 0)

	// .rela.dyn at file offset 0x3000 (4 entries * 24 bytes = 96 bytes):
	writeRela := func(idx int, rOff, rInfo uint64, rAdd int64) {
		o := 0x3000 + idx*24
		putU64(b, o, rOff)
		putU64(b, o+8, rInfo)
		putI64(b, o+16, rAdd)
	}
	// typeinfo @ 0x2100 -> name @ 0x2080
	writeRela(0, 0x2108, 8, 0x2080)
	// secondary vtable[-1] @ 0x2148 -> typeinfo @ 0x2100
	writeRela(1, 0x2148, 8, 0x2100)
	// primary vtable[-1] @ 0x2408 -> typeinfo @ 0x2100
	writeRela(2, 0x2408, 8, 0x2100)
	// primary vtable[36] @ 0x2410 + 36*8 (0x2530) -> core_send @ 0x1000
	writeRela(3, 0x2410+36*8, 8, 0x1000)

	// Section headers: NULL, .rela.dyn, .shstrtab
	copy(b[0x3100:], "\x00.rela.dyn\x00.shstrtab\x00")
	// sec 1: .rela.dyn
	putU32(b, 0x3840, 1)
	putU32(b, 0x3844, 4) // SHT_RELA
	putU64(b, 0x3858, 0x3000)
	putU64(b, 0x3860, 4*24)
	putU64(b, 0x3878, 24)
	// sec 2: .shstrtab
	putU32(b, 0x3880, 11)
	putU32(b, 0x3884, 3) // SHT_STRTAB
	putU64(b, 0x3898, 0x3100)
	putU64(b, 0x38A0, 21)

	return b
}

// buildSyntheticELF64ARM64 builds a sectionless stripped ELF64 AArch64 fixture with
// negative-delta ADRP+ADD and direct Itanium ABI RTTI.
func buildSyntheticELF64ARM64() []byte {
	b := make([]byte, 0x3000)
	copy(b[0:], []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
	putU16(b, 16, 3)   // ET_DYN
	putU16(b, 18, 183) // EM_AARCH64
	putU32(b, 20, 1)
	putU64(b, 32, 0x40)
	putU16(b, 52, 64)
	putU16(b, 54, 56)
	putU16(b, 56, 2)

	phs := [][4]uint64{
		{1, 4, 0x1000, 0x1000}, // PF_R
		{1, 5, 0x2000, 0x1000}, // PF_RX
	}
	for i, ph := range phs {
		o := 0x40 + i*56
		putU32(b, o, uint32(ph[0]))
		putU32(b, o+4, uint32(ph[1]))
		putU64(b, o+8, ph[2])
		putU64(b, o+16, ph[2])
		putU64(b, o+32, ph[3])
		putU64(b, o+40, ph[3])
	}

	putCStr(b, 0x1034, "107775_switch")
	putCStr(b, 0x1080, DefaultELFRTTILegacy)
	putU64(b, 0x1108, 0x1080) // typeinfo @ 0x1100 -> name @ 0x1080
	putU64(b, 0x1148, 0x1100) // vtable @ 0x1150, ott=0 at 0x1140

	putU32(b, 0x2004, 0xF0FFFFE2) // ADRP X2, 0x1000 (delta -1)
	putU32(b, 0x2008, 0x9100D042) // ADD X2, X2, #0x34
	return b
}

// buildSyntheticELF64LinearEHFrame builds an ELF64 x64 binary with NO PT_GNU_EH_FRAME,
// relying on linear .eh_frame FDE parsing (DWARF v4 CIE).
func buildSyntheticELF64LinearEHFrame() []byte {
	b := make([]byte, 0x4000)
	copy(b[0:], []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
	putU16(b, 16, 3)
	putU16(b, 18, 62)
	putU32(b, 20, 1)
	putU64(b, 32, 0x40)
	putU64(b, 40, 0x3800)
	putU16(b, 52, 64)
	putU16(b, 54, 56)
	putU16(b, 56, 2)
	putU16(b, 58, 64)
	putU16(b, 60, 3)
	putU16(b, 62, 2)

	phs := [][4]uint64{
		{1, 5, 0x1000, 0x1000},
		{1, 4, 0x2000, 0x1000},
	}
	for i, ph := range phs {
		o := 0x40 + i*56
		putU32(b, o, uint32(ph[0]))
		putU32(b, o+4, uint32(ph[1]))
		putU64(b, o+8, ph[2])
		putU64(b, o+16, ph[2])
		putU64(b, o+32, ph[3])
		putU64(b, o+40, ph[3])
	}

	putCStr(b, 0x2040, DefaultCoreSendLog)
	b[0x1010] = 0x48
	b[0x1011] = 0x8D
	b[0x1012] = 0x05
	putI32(b, 0x1013, 0x2040-0x1017)

	// .eh_frame at 0x2200: DWARF v4 CIE + FDE
	// CIE @ 0x2200: len=18, cie_id=0, ver=4, aug="zR\0", addr_sz=8, seg_sz=0, code_align=1, data_align=-8, ra=16, aug_len=1, R=0x1B
	putU32(b, 0x2200, 18)
	putU32(b, 0x2204, 0)
	b[0x2208] = 4
	putCStr(b, 0x2209, "zR")
	copy(b[0x220C:], []byte{8, 0, 1, 0x78, 16, 1, 0x1B})
	// FDE @ 0x2216: len=16, cie_ptr=0x1A -> 0x2200, [0x1000, 0x1050)
	putU32(b, 0x2216, 16)
	putU32(b, 0x221A, 0x1A)
	putI32(b, 0x221E, 0x1000-0x221E)
	putI32(b, 0x2222, 0x50)

	copy(b[0x3100:], "\x00.eh_frame\x00.shstrtab\x00")
	// sec 1: .eh_frame
	putU32(b, 0x3840, 1)
	putU32(b, 0x3844, 1) // SHT_PROGBITS
	putU64(b, 0x3850, 0x2200)
	putU64(b, 0x3858, 0x2200)
	putU64(b, 0x3860, 0x30)
	// sec 2: .shstrtab
	putU32(b, 0x3880, 11)
	putU32(b, 0x3884, 3)
	putU64(b, 0x3898, 0x3100)
	putU64(b, 0x38A0, 21)

	return b
}

// buildSyntheticELF64FalsePositiveRTTI places 5 forged RTTI patterns alongside one genuine vtable.
func buildSyntheticELF64FalsePositiveRTTI() []byte {
	b := make([]byte, 0x5000)
	copy(b[0:], []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
	putU16(b, 16, 3)
	putU16(b, 18, 62)
	putU32(b, 20, 1)
	putU64(b, 32, 0x40)
	putU64(b, 40, 0x4800)
	putU16(b, 52, 64)
	putU16(b, 54, 56)
	putU16(b, 56, 3)
	putU16(b, 58, 64)
	putU16(b, 60, 3)
	putU16(b, 62, 2)

	// 0x1000: PF_R (.rela.dyn + .rodata), 0x2000: PF_RX (.text), 0x3000: PF_RW (.data)
	phs := [][4]uint64{
		{1, 4, 0x1000, 0x1000},
		{1, 5, 0x2000, 0x1000},
		{1, 6, 0x3000, 0x1000},
	}
	for i, ph := range phs {
		o := 0x40 + i*56
		putU32(b, o, uint32(ph[0]))
		putU32(b, o+4, uint32(ph[1]))
		putU64(b, o+8, ph[2])
		putU64(b, o+16, ph[2])
		putU64(b, o+32, ph[3])
		putU64(b, o+40, ph[3])
	}

	putCStr(b, 0x1200, DefaultELFRTTICore)

	// .rela.dyn mapped inside PF_R PT_LOAD (0x1000..0x1030): r_info=8 adjacent to r_addend=ti_va
	putU64(b, 0x1000, 0x3108)
	putU64(b, 0x1008, 8)
	putI64(b, 0x1010, 0x1200)
	putU64(b, 0x1018, 0x3148)
	putU64(b, 0x1020, 8)
	putI64(b, 0x1028, 0x3100)

	// Sole genuine vtable: in PF_RW at 0x3150 (ott = -16 at 0x3140)
	putI64(b, 0x3140, -16)

	// Trap 1: .rodata (PF_R non-data) forged ti_va + positive ott=+8
	putI64(b, 0x1100, 8)
	putU64(b, 0x1108, 0x3100)
	// Trap 2: .rodata (PF_R non-data) forged ti_va + ott=0
	putI64(b, 0x1120, 0)
	putU64(b, 0x1128, 0x3100)
	// Trap 3: .text (PF_RX executable) forged ti_va + ott=0
	putI64(b, 0x2100, 0)
	putU64(b, 0x2108, 0x3100)
	// Trap 4: .data (PF_RW) forged positive ott=+8
	putI64(b, 0x3180, 8)
	putU64(b, 0x3188, 0x3100)
	// Trap 5: .data (PF_RW) forged out-of-bounds negative ott=-0x20000
	putI64(b, 0x31A0, -0x20000)
	putU64(b, 0x31A8, 0x3100)

	copy(b[0x4100:], "\x00.rela.dyn\x00.shstrtab\x00")
	// sec 1: .rela.dyn
	putU32(b, 0x4840, 1)
	putU32(b, 0x4844, 4) // SHT_RELA
	putU64(b, 0x4850, 0x1000)
	putU64(b, 0x4858, 0x1000)
	putU64(b, 0x4860, 48)
	putU64(b, 0x4878, 24)
	// sec 2: .shstrtab
	putU32(b, 0x4880, 11)
	putU32(b, 0x4884, 3)
	putU64(b, 0x4898, 0x4100)
	putU64(b, 0x48A0, 21)

	return b
}

func TestProbePE64X64FullDiscovery(t *testing.T) {
	t.Parallel()

	raw := buildSyntheticPE64X64()
	res, err := ProbeBytes(raw, &ProbeOptions{QQVersion: "9.9.37-54395"})
	if err != nil {
		t.Fatalf("ProbeBytes PE64 x64 failed: %v", err)
	}
	if res.Format != FormatPE64 || res.Arch != ArchX64 || res.Platform != PlatformWinX64 {
		t.Fatalf("unexpected format/arch/platform: %s/%s/%s", res.Format, res.Arch, res.Platform)
	}
	if res.SHA256 != ComputeSHA256(raw) || !IsValidSHA256Hex(res.SHA256) {
		t.Fatalf("unexpected SHA256: %s", res.SHA256)
	}
	if !res.PDataPresent || res.PDataCount != 5 {
		t.Fatalf("expected 5 .pdata entries, got present=%v count=%d", res.PDataPresent, res.PDataCount)
	}
	if res.QQAppID != "537403723" {
		t.Fatalf("expected QQAppID=537403723, got %q", res.QQAppID)
	}
	if res.QUA != "V1_WIN_NQ_9.9.37_54395_GW_B" {
		t.Fatalf("unexpected QUA: %q", res.QUA)
	}

	// RTTI checks
	coreRTTI := res.RTTI[DefaultPERTTICore]
	if len(coreRTTI) != 2 {
		t.Fatalf("expected 2 Core RTTI entries, got %+v", coreRTTI)
	}
	if coreRTTI[0].Offset != 0 || coreRTTI[0].VTableRVA != 0x2088 || coreRTTI[1].Offset != 0x10 || coreRTTI[1].VTableRVA != 0x2108 {
		t.Fatalf("unexpected Core RTTI entries: %+v", coreRTTI)
	}

	// Prefix collision guard: "recv msf push, cmd={}" must NOT match "recv msf push, cmd={}, size={}".
	coreRecvRefs := res.Anchors[DefaultCoreRecvLog].Refs
	legRecvRefs := res.Anchors[DefaultLegacyRecvLog].Refs
	if len(coreRecvRefs) != 1 || coreRecvRefs[0].FuncStartRVA != 0x1040 || coreRecvRefs[0].FuncEndRVA != 0x1070 {
		t.Fatalf("unexpected core_recv refs: %+v", coreRecvRefs)
	}
	if len(legRecvRefs) != 1 || legRecvRefs[0].FuncStartRVA != 0x1100 || legRecvRefs[0].FuncEndRVA != 0x1130 {
		t.Fatalf("unexpected legacy_recv refs (prefix collision check): %+v", legRecvRefs)
	}

	// High-level symbol discovery + vtable slot + legacy thunk cross-check.
	s := res.Symbols
	if len(s.Modes) != 2 || s.Modes[0] != ModeLegacy || s.Modes[1] != ModeCore {
		t.Fatalf("expected modes [legacy core], got %v", s.Modes)
	}
	if s.CorePrimaryVTableRVA != 0x2088 || s.CoreAPIVTableRVA != 0x2108 || s.CoreAPIOffset != 0x10 {
		t.Fatalf("unexpected core vtables: %+v", s)
	}
	if s.CoreSendFuncRVA != 0x1000 || s.CoreSendVTableSlot != 3 || s.CoreRecvFuncRVA != 0x1040 {
		t.Fatalf("unexpected core send/recv: %+v", s)
	}
	if s.LegacyPrimaryVTableRVA != 0x2188 || s.LegacySendFuncRVA != 0x10C0 || s.LegacySendVTableSlot != 3 || s.LegacyRecvFuncRVA != 0x1100 {
		t.Fatalf("unexpected legacy send/recv/thunk resolution: %+v", s)
	}
}

func TestProbePE64ARM64PackedUnpackedAndClobber(t *testing.T) {
	t.Parallel()

	raw := buildSyntheticPE64ARM64()
	res, err := ProbeBytes(raw, nil)
	if err != nil {
		t.Fatalf("ProbeBytes PE64 ARM64 failed: %v", err)
	}
	if res.Format != FormatPE64 || res.Arch != ArchARM64 || res.Platform != PlatformWinARM64 {
		t.Fatalf("unexpected format/arch/platform: %s/%s/%s", res.Format, res.Arch, res.Platform)
	}
	if !res.PDataPresent || res.PDataCount != 2 {
		t.Fatalf("expected 2 ARM64 .pdata entries, got present=%v count=%d", res.PDataPresent, res.PDataCount)
	}

	// Only the valid ADRP+NOP+ADD should survive (clobbered MOVZ and 9-NOP out-of-window rejected).
	sendRefs := res.Anchors[DefaultCoreSendLog].Refs
	if len(sendRefs) != 1 {
		t.Fatalf("expected exactly 1 valid ARM64 xref (clobber & window filtered), got %+v", sendRefs)
	}
	if sendRefs[0].InsnRVA != 0x1008 || !sendRefs[0].HasFuncStart || sendRefs[0].FuncStartRVA != 0x1000 || sendRefs[0].FuncEndRVA != 0x1080 {
		t.Fatalf("unexpected packed .pdata ref: %+v", sendRefs[0])
	}

	// Unpacked .xdata function range [0x1100, 0x1200).
	recvRefs := res.Anchors[DefaultCoreRecvLog].Refs
	if len(recvRefs) != 1 || !recvRefs[0].HasFuncStart || recvRefs[0].FuncStartRVA != 0x1100 || recvRefs[0].FuncEndRVA != 0x1200 {
		t.Fatalf("unexpected unpacked .xdata ref: %+v", recvRefs)
	}

	if res.Symbols.CoreAPIVTableRVA != 0x2048 || res.Symbols.CoreAPIOffset != 0x10 {
		t.Fatalf("unexpected ARM64 MSVC RTTI vtable: %+v", res.Symbols)
	}
}

func TestProbeELF64X64AndARM64AndLinearEHFrame(t *testing.T) {
	t.Parallel()

	// 1. ELF64 x64 with PT_GNU_EH_FRAME + .rela.dyn + primary ott=0 slot 36 fallback.
	exRaw := buildSyntheticELF64X64()
	ex, err := ProbeBytes(exRaw, &ProbeOptions{QQVersion: "3.2.36-55173"})
	if err != nil {
		t.Fatalf("ProbeBytes ELF64 x64 failed: %v", err)
	}
	if ex.Format != FormatELF64 || ex.Arch != ArchX64 || ex.Platform != PlatformLinuxX64 {
		t.Fatalf("unexpected ELF x64 platform: %s/%s/%s", ex.Format, ex.Arch, ex.Platform)
	}
	if !ex.EHFrameHdrPresent || ex.EHFrameFDECount != 2 {
		t.Fatalf("expected eh_frame_hdr with 2 FDEs, got present=%v count=%d", ex.EHFrameHdrPresent, ex.EHFrameFDECount)
	}
	if ex.QQAppID != "537404842" || ex.QUA != "V1_LNX_NQ_3.2.36_55173_GW_B" {
		t.Fatalf("unexpected AppID/QUA: %q / %q", ex.QQAppID, ex.QUA)
	}
	coreRTTI := ex.RTTI[DefaultELFRTTICore]
	if len(coreRTTI) != 2 || coreRTTI[0].Offset != -16 || coreRTTI[0].VTableRVA != 0x2150 || coreRTTI[1].Offset != 0 || coreRTTI[1].VTableRVA != 0x2410 {
		t.Fatalf("unexpected ELF x64 RTTI: %+v", coreRTTI)
	}
	// Core send is in primary vtable (ott=0) slot 36, so CoreAPIVTableRVA falls back to primary vtable!
	if ex.Symbols.CoreSendFuncRVA != 0x1000 || ex.Symbols.CoreSendVTableSlot != 36 || ex.Symbols.CoreAPIVTableRVA != 0x2410 || ex.Symbols.CoreAPIOffset != 0 {
		t.Fatalf("unexpected ELF x64 core send/vtable fallback: %+v", ex.Symbols)
	}
	if ex.Symbols.CoreRecvFuncRVA != 0x1080 {
		t.Fatalf("expected core_recv=0x1080, got 0x%x", ex.Symbols.CoreRecvFuncRVA)
	}

	// 2. ELF64 ARM64 stripped (no section headers, negative ADRP delta).
	eaRaw := buildSyntheticELF64ARM64()
	ea, err := ProbeBytes(eaRaw, nil)
	if err != nil {
		t.Fatalf("ProbeBytes ELF64 ARM64 failed: %v", err)
	}
	if ea.Format != FormatELF64 || ea.Arch != ArchARM64 || ea.Platform != PlatformLinuxARM64 {
		t.Fatalf("unexpected ELF ARM64 platform: %s/%s/%s", ea.Format, ea.Arch, ea.Platform)
	}
	if ea.EHFrameHdrPresent {
		t.Fatalf("expected eh_frame_hdr_present=false")
	}
	legRTTI := ea.RTTI[DefaultELFRTTILegacy]
	if len(legRTTI) != 1 || legRTTI[0].Offset != 0 || legRTTI[0].VTableRVA != 0x1150 {
		t.Fatalf("unexpected ELF ARM64 RTTI: %+v", legRTTI)
	}
	swRefs := ea.Anchors["107775_switch"].Refs
	if len(swRefs) != 1 || swRefs[0].InsnRVA != 0x2004 || swRefs[0].TargetRVA != 0x1034 {
		t.Fatalf("unexpected ELF ARM64 ADRP+ADD ref: %+v", swRefs)
	}

	// 3. ELF64 without .eh_frame_hdr, using linear .eh_frame (DWARF v4 CIE) fallback.
	linRaw := buildSyntheticELF64LinearEHFrame()
	lin, err := ProbeBytes(linRaw, nil)
	if err != nil {
		t.Fatalf("ProbeBytes ELF64 linear .eh_frame failed: %v", err)
	}
	if lin.EHFrameHdrPresent || lin.EHFrameFDECount != 1 {
		t.Fatalf("expected linear .eh_frame fallback FDE count=1, got hdr=%v count=%d", lin.EHFrameHdrPresent, lin.EHFrameFDECount)
	}
	if lin.Symbols.CoreSendFuncRVA != 0x1000 {
		t.Fatalf("expected core_send=0x1000 via linear .eh_frame, got 0x%x", lin.Symbols.CoreSendFuncRVA)
	}
}

func TestProbeELF64FiltersFalsePositiveRTTI(t *testing.T) {
	t.Parallel()

	raw := buildSyntheticELF64FalsePositiveRTTI()
	res, err := ProbeBytes(raw, nil)
	if err != nil {
		t.Fatalf("ProbeBytes ELF64 false-positive fixture failed: %v", err)
	}
	got := res.RTTI[DefaultELFRTTICore]
	if len(got) != 1 || got[0].VTableRVA != 0x3150 || got[0].Offset != -16 {
		t.Fatalf("expected only genuine vtable 0x3150 (ott=-16), got %+v", got)
	}
}

func TestProbeRejectsMalformedAndDeterminism(t *testing.T) {
	t.Parallel()

	badInputs := [][]byte{
		{},
		[]byte("BAD"),
		[]byte("MZ\x00\x00truncated"),
		[]byte{0x7f, 'E', 'L', 'F', 1, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0}, // ELF32
	}
	for i, in := range badInputs {
		if _, err := ProbeBytes(in, nil); err == nil {
			t.Fatalf("case %d: expected error for malformed binary", i)
		}
	}

	// ProbeFile & DiagnoseFile determinism on disk (temp dir).
	dir := t.TempDir()
	fp := filepath.Join(dir, "wrapper.node")
	raw := buildSyntheticPE64X64()
	if err := os.WriteFile(fp, raw, 0o600); err != nil {
		t.Fatalf("write temp fixture: %v", err)
	}
	r1, err := DiagnoseFile(fp, nil, &DiagnoseOptions{QQVersion: "9.9.37-54395"})
	if err != nil {
		t.Fatalf("DiagnoseFile #1 failed: %v", err)
	}
	r2, err := DiagnoseFile(fp, nil, &DiagnoseOptions{QQVersion: "9.9.37-54395"})
	if err != nil {
		t.Fatalf("DiagnoseFile #2 failed: %v", err)
	}
	if r1.Probe.SHA256 != r2.Probe.SHA256 || r1.Probe.Symbols.CoreSendFuncRVA != r2.Probe.Symbols.CoreSendFuncRVA {
		t.Fatalf("non-deterministic DiagnoseFile results")
	}
	if r1.Probe.File != "wrapper.node" {
		t.Fatalf("expected File basename wrapper.node, got %q", r1.Probe.File)
	}
}

func TestProbeExtremeOverflowAndMalformedNoPanic(t *testing.T) {
	t.Parallel()

	// 1. Direct unit checks for overflow-proof offset translation and EH frame parsing.
	buf := make([]byte, 64)
	buf[0] = 1
	loads := []elfLoadSeg{
		{flags: 6, off: 0, va: 0x1000, filesz: 64, memsz: 64},
		{flags: 6, off: math.MaxUint64 - 4, va: 0x2000, filesz: 64, memsz: 64},
	}
	for _, tc := range []struct {
		va     uint64
		length uint64
	}{
		{math.MaxUint64, 8},
		{math.MaxUint64 - 4, 8},
		{math.MaxUint64 - 7, 8},
		{0x1000, math.MaxUint64},
		{0x1000, math.MaxUint64 - 8},
		{0x2000, 8},
	} {
		if off, ok := elfVAToOffset(loads, tc.va, tc.length, len(buf)); ok || off < 0 {
			t.Fatalf("elfVAToOffset(va=0x%x, len=0x%x) unexpectedly succeeded: off=%d ok=%v", tc.va, tc.length, off, ok)
		}
	}
	if _, ok := elfVAToOffset(loads, 0x1000, 8, -1); ok {
		t.Fatal("elfVAToOffset must reject negative fileLen")
	}

	peSecs := []peSection{
		{name: ".rdata", va: 0x1000, rawSize: 64, rawPtr: 0},
		{name: ".bad", va: 0x2000, rawSize: 0xFFFFFFFF, rawPtr: 0xFFFFFFFC},
	}
	for _, tc := range []struct {
		rva    uint64
		length uint64
	}{
		{math.MaxUint64, 8},
		{math.MaxUint64 - 4, 8},
		{math.MaxUint64 - 7, 8},
		{0x1000, math.MaxUint64},
		{0x2000, 8},
	} {
		if off, ok := peRVAToOffset(peSecs, tc.rva, tc.length, len(buf)); ok || off < 0 {
			t.Fatalf("peRVAToOffset(rva=0x%x, len=0x%x) unexpectedly succeeded: off=%d ok=%v", tc.rva, tc.length, off, ok)
		}
	}
	if _, ok := peRVAToOffset(peSecs, 0x1000, 8, -1); ok {
		t.Fatal("peRVAToOffset must reject negative fileLen")
	}

	// Extreme hdrOff / hdrSz / ehOff / ehSize must never wrap uint64 or panic.
	for _, off := range []uint64{math.MaxUint64, math.MaxUint64 - 3, math.MaxUint64 - 15, uint64(len(buf)) - 2, uint64(len(buf))} {
		if got := parseEHFrameHdr(buf, 0x1000, off, 64); got != nil {
			t.Fatalf("parseEHFrameHdr(off=0x%x) expected nil, got %+v", off, got)
		}
		if got := parseEHFrameLinear(buf, 0x1000, off, 64); got != nil {
			t.Fatalf("parseEHFrameLinear(off=0x%x) expected nil, got %+v", off, got)
		}
	}
	if got := parseEHFrameHdr(buf, 0x1000, 0, math.MaxUint64); len(got) != 0 {
		t.Fatalf("parseEHFrameHdr with MaxUint64 size expected empty, got %+v", got)
	}
	if got := parseEHFrameLinear(buf, 0x1000, 0, math.MaxUint64); got != nil {
		t.Fatalf("parseEHFrameLinear with MaxUint64 size expected nil, got %+v", got)
	}

	// 2a. End-to-end malformed ELF64 with p_offset = MaxInt64 - 3 and huge p_filesz (passes debug/elf.NewFile
	// because int64(Off) >= 0, exercising probeELF64 + parseEHFrameHdr + parseEHFrameLinear overflow guards directly).
	buildMalformedELF := func(ehOff, ehSz uint64) []byte {
		elfBad := make([]byte, 0x3000)
		copy(elfBad[0:], []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
		putU16(elfBad, 16, 3)  // ET_DYN
		putU16(elfBad, 18, 62) // EM_X86_64
		putU32(elfBad, 20, 1)
		putU64(elfBad, 32, 0x40)   // e_phoff
		putU64(elfBad, 40, 0x2800) // e_shoff
		putU16(elfBad, 52, 64)
		putU16(elfBad, 54, 56)
		putU16(elfBad, 56, 4) // 4 phdrs
		putU16(elfBad, 58, 64)
		putU16(elfBad, 60, 4) // 4 shdrs
		putU16(elfBad, 62, 3) // .shstrtab

		writePhdr := func(idx int, ptype, pflags uint32, poff, pva, pfsz, pmsz uint64) {
			o := 0x40 + idx*56
			putU32(elfBad, o, ptype)
			putU32(elfBad, o+4, pflags)
			putU64(elfBad, o+8, poff)
			putU64(elfBad, o+16, pva)
			putU64(elfBad, o+32, pfsz)
			putU64(elfBad, o+40, pmsz)
		}
		// Normal PF_RW load
		writePhdr(0, 1, 6, 0x1000, 0x1000, 0x1000, 0x1000)
		// Wrapping PT_LOAD Vaddr + Filesz > MaxUint64
		writePhdr(1, 1, 7, 0x1000, math.MaxUint64-0x100, 0x400, 0x400)
		// Malformed PT_GNU_EH_FRAME
		writePhdr(2, 0x6474E550, 4, ehOff, 0x1000, ehSz, ehSz)
		// Wrapping PT_GNU_RELRO
		writePhdr(3, 0x6474E552, 4, 0x1000, math.MaxUint64-0x10, 0x100, 0x100)

		// .rela.dyn with extreme r_offset near MaxUint64
		putU64(elfBad, 0x2000, math.MaxUint64-7)
		putU64(elfBad, 0x2008, 8)
		putI64(elfBad, 0x2010, 0x1000)

		// .eh_frame with huge ciePtr & huge record length
		putU32(elfBad, 0x2100, 0xFFFFFFFE)
		putU32(elfBad, 0x2104, 0xFFFFFF00)

		copy(elfBad[0x2200:], "\x00.rela.dyn\x00.eh_frame\x00.shstrtab\x00")
		// sec 1: .rela.dyn
		putU32(elfBad, 0x2840, 1)
		putU32(elfBad, 0x2844, 4)
		putU64(elfBad, 0x2858, 0x2000)
		putU64(elfBad, 0x2860, 24)
		putU64(elfBad, 0x2878, 24)
		// sec 2: .eh_frame
		putU32(elfBad, 0x2880, 11)
		putU32(elfBad, 0x2884, 1)
		putU64(elfBad, 0x2890, 0x2100)
		putU64(elfBad, 0x2898, 0x2100)
		putU64(elfBad, 0x28A0, 32)
		// sec 3: .shstrtab
		putU32(elfBad, 0x28C0, 21)
		putU32(elfBad, 0x28C4, 3)
		putU64(elfBad, 0x28D8, 0x2200)
		putU64(elfBad, 0x28E0, 31)
		return elfBad
	}

	if _, err := ProbeBytes(buildMalformedELF(math.MaxInt64-3, 0x100), nil); err != nil {
		t.Fatalf("malformed-bounds ELF64 (MaxInt64-3 eh_off) should degrade safely without panic, got: %v", err)
	}
	if _, err := ProbeBytes(buildMalformedELF(0x1000, math.MaxInt64), nil); err != nil {
		t.Fatalf("malformed-bounds ELF64 (MaxInt64 eh_sz) should degrade safely without panic, got: %v", err)
	}
	// 2b. Negative-as-int64 p_offset (0xFFFFFFFFFFFFFFFC): rejected cleanly by debug/elf without panic.
	if _, err := ProbeBytes(buildMalformedELF(math.MaxUint64-3, 0x100), nil); err == nil {
		t.Fatalf("expected error for uint64-max p_offset ELF64, got nil")
	}

	// 3. End-to-end malformed PE64 with wrapping ImageBase and extreme .pdata/section offsets.
	peBad := buildSyntheticPE64X64()
	putU64(peBad, 0xB0, math.MaxUint64-0x100) // imgBase + colRVA wraparound
	putU32(peBad, 0x120, 0xFFFFFFFC)          // excRVA near MaxUint32
	putU32(peBad, 0x124, 0x40)                // excSize
	if _, err := ProbeBytes(peBad, nil); err != nil {
		t.Fatalf("malformed-bounds PE64 should degrade safely without panic, got: %v", err)
	}
}

// buildSyntheticPE64LegacySecondary builds a PE64 x64 fixture where Legacy MSFService has
// a primary vtable (offset=0, without send) plus secondary vtable(s) at decoys / targetOffset
// whose slot 3 holds the legacy send thunk (CALL rel32 -> legacy_send), matching real Win 9.9.38 layout.
func buildSyntheticPE64LegacySecondary(targetOffset uint32, addDecoyAt0x10 bool, omitQQAppID bool) []byte {
	const imgBase = uint64(0x140000000)
	b := make([]byte, 0x1200)
	copy(b[0:], "MZ")
	putU32(b, 0x3C, 0x80)
	copy(b[0x80:], "PE\x00\x00")
	putU16(b, 0x84, 0x8664)
	putU16(b, 0x86, 4)
	putU16(b, 0x94, 0xF0)
	putU16(b, 0x98, 0x20B)
	putU64(b, 0xB0, imgBase)
	putU32(b, 0xB8, 0x1000)
	putU32(b, 0xBC, 0x200)
	putU32(b, 0xD0, 0x5000)
	putU32(b, 0x104, 16)
	putU32(b, 0x120, 0x4000)
	putU32(b, 0x124, 5*12)

	secs := []struct {
		name                 string
		vsize, va, rs, rp, f uint32
	}{
		{".text", 0x200, 0x1000, 0x200, 0x400, 0x60000020},
		{".rdata", 0x600, 0x2000, 0x600, 0x600, 0x40000040},
		{".data", 0x200, 0x3000, 0x200, 0xC00, 0xC0000040},
		{".pdata", 0x200, 0x4000, 0x200, 0xE00, 0x40000040},
	}
	for i, s := range secs {
		o := 0x188 + i*40
		copy(b[o:], s.name)
		putU32(b, o+8, s.vsize)
		putU32(b, o+12, s.va)
		putU32(b, o+16, s.rs)
		putU32(b, o+20, s.rp)
		putU32(b, o+36, s.f)
	}

	// .data TypeDescriptors (Core at RVA 0x3000/file 0xC00, Legacy at RVA 0x3080/file 0xC80)
	putCStr(b, 0xC10, DefaultPERTTICore)
	putCStr(b, 0xC90, DefaultPERTTILegacy)

	// .rdata COLs:
	writeCOL := func(fileOff int, colRVA, off, tdRVA uint32) {
		putU32(b, fileOff, 1)
		putU32(b, fileOff+4, off)
		putU32(b, fileOff+12, tdRVA)
		putU32(b, fileOff+20, colRVA)
	}
	writeCOL(0x600, 0x2000, 0, 0x3000)            // Core primary
	writeCOL(0x620, 0x2020, 0x10, 0x3000)         // Core API @ +0x10
	writeCOL(0x640, 0x2040, 0, 0x3080)            // Legacy primary (empty slots)
	writeCOL(0x660, 0x2060, targetOffset, 0x3080) // Legacy target secondary
	if addDecoyAt0x10 {
		writeCOL(0x680, 0x2080, 0x10, 0x3080) // Legacy decoy secondary @ +0x10 (empty slots)
	}

	// .rdata vtables:
	putU64(b, 0x6C0, imgBase+0x2000) // Core primary vt @ 0x20C8
	putU64(b, 0x700, imgBase+0x2020) // Core API vt @ 0x2108, slot 3 = core_send (0x1000)
	putU64(b, 0x708+3*8, imgBase+0x1000)
	putU64(b, 0x780, imgBase+0x2040) // Legacy primary vt @ 0x2188 (no send)
	putU64(b, 0x800, imgBase+0x2060) // Legacy target secondary vt @ 0x2208, slot 3 = legacy_thunk (0x10C0)
	putU64(b, 0x808+3*8, imgBase+0x10C0)
	if addDecoyAt0x10 {
		putU64(b, 0x880, imgBase+0x2080) // Legacy decoy secondary vt @ 0x2288 (no send)
	}

	// .rdata anchor strings
	putCStr(b, 0x900, DefaultCoreSendLog)   // RVA 0x2300
	putCStr(b, 0x940, DefaultCoreRecvLog)   // RVA 0x2340
	putCStr(b, 0x980, DefaultLegacySendLog) // RVA 0x2380
	putCStr(b, 0x9C0, DefaultLegacyRecvLog) // RVA 0x23C0
	if !omitQQAppID {
		putCStr(b, 0xA00, "QQAppId/537410808")
	}

	emitLEA := func(fileOff int, insnRVA, targetRVA uint64) {
		b[fileOff] = 0x48
		b[fileOff+1] = 0x8D
		b[fileOff+2] = 0x05
		putI32(b, fileOff+3, int32(int64(targetRVA)-int64(insnRVA+7)))
	}
	emitLEA(0x410, 0x1010, 0x2300) // core_send @ 0x1000
	emitLEA(0x448, 0x1048, 0x2340) // core_recv @ 0x1040
	emitLEA(0x484, 0x1084, 0x2380) // legacy_send @ 0x1080
	b[0x4C0] = 0xE8                // legacy_thunk @ 0x10C0 -> CALL 0x1080
	putI32(b, 0x4C1, int32(0x1080-0x10C5))
	b[0x4C5] = 0xC3
	emitLEA(0x504, 0x1104, 0x23C0) // legacy_recv @ 0x1100

	pOff := 0xE00
	writeRF := func(beg, end uint32) {
		putU32(b, pOff, beg)
		putU32(b, pOff+4, end)
		pOff += 12
	}
	writeRF(0x1000, 0x1030)
	writeRF(0x1040, 0x1070)
	writeRF(0x1080, 0x10B0)
	writeRF(0x10C0, 0x10E0)
	writeRF(0x1100, 0x1130)
	return b
}

// buildSyntheticELF64LegacySecondary builds an ELF64 x64 fixture testing Legacy secondary
// vtable fallback without ABI hints (either send in secondary ott=-16 or fallback to primary ott=0).
func buildSyntheticELF64LegacySecondary(sendInSecondary bool) []byte {
	b := make([]byte, 0x4000)
	copy(b[0:], []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
	putU16(b, 16, 3)
	putU16(b, 18, 62)
	putU32(b, 20, 1)
	putU64(b, 32, 0x40)
	putU64(b, 40, 0x3800)
	putU16(b, 52, 64)
	putU16(b, 54, 56)
	putU16(b, 56, 3)
	putU16(b, 58, 64)
	putU16(b, 60, 3)
	putU16(b, 62, 2)

	phs := [][4]uint64{
		{1, 5, 0x1000, 0x1000},
		{1, 6, 0x2000, 0x1000},
		{0x6474E550, 4, 0x2200, 0x14},
	}
	for i, ph := range phs {
		o := 0x40 + i*56
		putU32(b, o, uint32(ph[0]))
		putU32(b, o+4, uint32(ph[1]))
		putU64(b, o+8, ph[2])
		putU64(b, o+16, ph[2])
		putU64(b, o+32, ph[3])
		putU64(b, o+40, ph[3])
	}

	// .eh_frame_hdr at 0x2200 (1 FDE for legacy_send @ 0x1000..0x1040)
	copy(b[0x2200:], []byte{1, 0x1B, 0x03, 0x3B})
	putI32(b, 0x2204, 0xFC)
	putU32(b, 0x2208, 1)
	putI32(b, 0x220C, 0x1000-0x2200)
	putI32(b, 0x2210, 0x114)

	// CIE @ 0x2300, FDE 0 @ 0x2314
	putU32(b, 0x2300, 16)
	putU32(b, 0x2304, 0)
	b[0x2308] = 1
	putCStr(b, 0x2309, "zR")
	copy(b[0x230C:], []byte{1, 0x78, 16, 1, 0x1B})
	putU32(b, 0x2314, 16)
	putU32(b, 0x2318, 0x18)
	putI32(b, 0x231C, 0x1000-0x231C)
	putI32(b, 0x2320, 0x40)

	putCStr(b, 0x2040, DefaultLegacySendLog)
	putCStr(b, 0x2080, DefaultELFRTTILegacy)

	// legacy_send @ 0x1000: LEA RAX, [RIP + disp] -> 0x2040
	b[0x1010] = 0x48
	b[0x1011] = 0x8D
	b[0x1012] = 0x05
	putI32(b, 0x1013, 0x2040-0x1017)

	// Legacy secondary vtable at 0x2150 (ott = -0x10 at 0x2140)
	putI64(b, 0x2140, -0x10)
	// Legacy primary vtable at 0x2410 (ott = 0 at 0x2400)
	putI64(b, 0x2400, 0)

	writeRela := func(idx int, rOff, rInfo uint64, rAdd int64) {
		o := 0x3000 + idx*24
		putU64(b, o, rOff)
		putU64(b, o+8, rInfo)
		putI64(b, o+16, rAdd)
	}
	writeRela(0, 0x2108, 8, 0x2080) // typeinfo @ 0x2100 -> name
	writeRela(1, 0x2148, 8, 0x2100) // secondary vt[-1] -> typeinfo
	writeRela(2, 0x2408, 8, 0x2100) // primary vt[-1] -> typeinfo
	if sendInSecondary {
		writeRela(3, 0x2150+5*8, 8, 0x1000) // secondary slot 5 = legacy_send
	} else {
		writeRela(3, 0x2410+7*8, 8, 0x1000) // primary slot 7 = legacy_send
	}

	copy(b[0x3100:], "\x00.rela.dyn\x00.shstrtab\x00")
	putU32(b, 0x3840, 1)
	putU32(b, 0x3844, 4)
	putU64(b, 0x3858, 0x3000)
	putU64(b, 0x3860, 4*24)
	putU64(b, 0x3878, 24)
	putU32(b, 0x3880, 11)
	putU32(b, 0x3884, 3)
	putU64(b, 0x3898, 0x3100)
	putU64(b, 0x38A0, 21)
	return b
}

func TestProbeLegacySecondaryVTableFallbackPE64AndELF64(t *testing.T) {
	t.Parallel()

	// 1. PE64 without ABI hints: Legacy secondary vtable at +0x10 with slot 3 thunk (matches Win 9.9.38).
	pe10 := buildSyntheticPE64LegacySecondary(0x10, false, false)
	res10, err := ProbeBytes(pe10, nil)
	if err != nil {
		t.Fatalf("ProbeBytes PE64 legacy+0x10 failed: %v", err)
	}
	s10 := res10.Symbols
	if s10.LegacyPrimaryVTableRVA != 0x2188 || s10.LegacyAPIVTableRVA != 0x2208 || s10.LegacyAPIOffset != 0x10 {
		t.Fatalf("expected Legacy API secondary vtable @ +0x10 (0x2208), got %+v", s10)
	}
	if s10.LegacySendVTableSlot != 3 || s10.LegacySendFuncRVA != 0x10C0 {
		t.Fatalf("expected LegacySend slot=3 thunk=0x10C0 without ABI hints, got %+v", s10)
	}

	// 2. PE64 without ABI hints + decoy secondary @ +0x10: must advance to +0x18 where slot 3 matches.
	pe18 := buildSyntheticPE64LegacySecondary(0x18, true, false)
	res18, err := ProbeBytes(pe18, nil)
	if err != nil {
		t.Fatalf("ProbeBytes PE64 legacy+0x18 failed: %v", err)
	}
	s18 := res18.Symbols
	if s18.LegacyAPIVTableRVA != 0x2208 || s18.LegacyAPIOffset != 0x18 || s18.LegacySendVTableSlot != 3 || s18.LegacySendFuncRVA != 0x10C0 {
		t.Fatalf("expected Legacy API fallback to skip decoy +0x10 and match +0x18 slot 3, got %+v", s18)
	}

	// 3. ELF64 without ABI hints: Legacy send in secondary vtable (ott=-16) slot 5.
	elfSec := buildSyntheticELF64LegacySecondary(true)
	resESec, err := ProbeBytes(elfSec, nil)
	if err != nil {
		t.Fatalf("ProbeBytes ELF64 legacy secondary failed: %v", err)
	}
	if resESec.Symbols.LegacyAPIVTableRVA != 0x2150 || resESec.Symbols.LegacyAPIOffset != 0x10 ||
		resESec.Symbols.LegacySendVTableSlot != 5 || resESec.Symbols.LegacySendFuncRVA != 0x1000 {
		t.Fatalf("unexpected ELF64 legacy secondary discovery: %+v", resESec.Symbols)
	}

	// 4. ELF64 without ABI hints: Legacy secondary vtable has no send, falls back to primary (ott=0) slot 7.
	elfPri := buildSyntheticELF64LegacySecondary(false)
	resEPri, err := ProbeBytes(elfPri, nil)
	if err != nil {
		t.Fatalf("ProbeBytes ELF64 legacy primary fallback failed: %v", err)
	}
	if resEPri.Symbols.LegacyAPIVTableRVA != 0x2410 || resEPri.Symbols.LegacyAPIOffset != 0 ||
		resEPri.Symbols.LegacySendVTableSlot != 7 || resEPri.Symbols.LegacySendFuncRVA != 0x1000 {
		t.Fatalf("unexpected ELF64 legacy primary fallback: %+v", resEPri.Symbols)
	}
}

func TestProbeSiblingMajorNodeQQAppIDAndAutoQUA(t *testing.T) {
	t.Parallel()

	// 1. Streaming reader boundary-split property test: must strictly match ExtractQQAppID
	// across every chunk boundary cut position.
	cases := []struct {
		name    string
		payload string
		want    string
	}{
		{"valid_9digit", "QQAppId/%s\x00noise\x00QQAppId/537410808\x00tail", "537410808"},
		{"min_6digit", "QQAppId/12345\x00QQAppId/123456\x00", "123456"},
		{"max_12digit", "QQAppId/1234567890123\x00QQAppId/123456789012\x00", "123456789012"},
		{"only_overlong_13digit", "prefixQQAppId/1234567890123suffix", ""},
		{"at_exact_eof", "abcQQAppId/537403723", "537403723"},
	}
	for _, tc := range cases {
		for pad := 0; pad < 64; pad++ {
			buf := append(bytes.Repeat([]byte{'X'}, pad), []byte(tc.payload)...)
			full := ExtractQQAppID(buf)
			if full != tc.want {
				t.Fatalf("%s pad=%d: ExtractQQAppID=%q want %q", tc.name, pad, full, tc.want)
			}
			streamed, err := extractQQAppIDFromReader(bytes.NewReader(buf), MaxProbeFileBytes, 64)
			if err != nil {
				t.Fatalf("%s pad=%d: extractQQAppIDFromReader err=%v", tc.name, pad, err)
			}
			if streamed != full {
				t.Fatalf("%s pad=%d: streamed=%q != full=%q", tc.name, pad, streamed, full)
			}
		}
	}

	// 2. Sibling major.node read-only streaming scan + auto QUA backfill by unique SHA-256.
	dir := t.TempDir()
	wrapperPath := filepath.Join(dir, "wrapper.node")
	majorPath := filepath.Join(dir, "major.node")
	wrapperRaw := buildSyntheticPE64LegacySecondary(0x10, false, true) // no QQAppId inside wrapper.node
	if err := os.WriteFile(wrapperPath, wrapperRaw, 0o600); err != nil {
		t.Fatalf("write wrapper.node: %v", err)
	}
	// Place QQAppId past multiple 256 KiB chunk boundaries to exercise real streaming overlap.
	majorBuf := bytes.Repeat([]byte{0x00}, qqAppIDStreamChunkSize+qqAppIDStreamChunkSize-10)
	majorBuf = append(majorBuf, []byte("QQAppId/%s\x00QQAppId/537410808\x00trailing")...)
	if err := os.WriteFile(majorPath, majorBuf, 0o600); err != nil {
		t.Fatalf("write major.node: %v", err)
	}

	pRes, err := ProbeFile(wrapperPath, nil)
	if err != nil {
		t.Fatalf("ProbeFile with sibling major.node failed: %v", err)
	}
	if pRes.QQAppID != "537410808" {
		t.Fatalf("ProbeFile expected sibling major.node QQAppID=537410808, got %q", pRes.QQAppID)
	}

	sha := ComputeSHA256(wrapperRaw)
	exactManifest, err := ParseCompatManifest([]byte(fmt.Sprintf(`{
  "schema_version": 1,
  "entries": [
    {
      "platform": "win-x64",
      "qq_version_range": "=9.9.38-55723",
      "tier": "experimental",
      "msf_modes": ["legacy", "core"],
      "wrapper_sha256": [%q],
      "anchors": {
        "core_send_log": "SendSSORequest cmd={} req_size={}",
        "legacy_send_log": "msf.SendSSORequest",
        "rtti_legacy": ".?AVMSFService@nt@@",
        "rtti_core": ".?AVMSFCoreService@nt@@"
      }
    }
  ]
}`, sha)))
	if err != nil {
		t.Fatalf("ParseCompatManifest: %v", err)
	}

	// Without explicit QQVersion: QUA must be auto-populated from unique exact SHA-256 entry,
	// and QQAppID must be populated from sibling major.node.
	diagRep, err := DiagnoseFile(wrapperPath, exactManifest, &DiagnoseOptions{AllowUnverified: false})
	if err != nil {
		t.Fatalf("DiagnoseFile without QQVersion failed: %v", err)
	}
	if diagRep.Probe.QQAppID != "537410808" {
		t.Fatalf("DiagnoseFile expected QQAppID=537410808 from major.node, got %q", diagRep.Probe.QQAppID)
	}
	if diagRep.Probe.QUA != "V1_WIN_NQ_9.9.38_55723_GW_B" {
		t.Fatalf("DiagnoseFile expected auto-backfilled QUA=V1_WIN_NQ_9.9.38_55723_GW_B, got %q", diagRep.Probe.QUA)
	}

	// Non-exact version range must NOT fabricate a QUA even when SHA-256 matches.
	rangeManifest, err := ParseCompatManifest([]byte(fmt.Sprintf(`{
  "schema_version": 1,
  "entries": [
    {
      "platform": "win-x64",
      "qq_version_range": ">=9.9.30 <9.10.0",
      "tier": "experimental",
      "msf_modes": ["core"],
      "wrapper_sha256": [%q],
      "anchors": { "core_send_log": "SendSSORequest cmd={} req_size={}" }
    }
  ]
}`, sha)))
	if err != nil {
		t.Fatalf("ParseCompatManifest range: %v", err)
	}
	rangeRep, err := DiagnoseBytes(wrapperRaw, rangeManifest, nil)
	if err != nil {
		t.Fatalf("DiagnoseBytes range: %v", err)
	}
	if strings.TrimSpace(rangeRep.Probe.QUA) != "" {
		t.Fatalf("ranged compat entry must not auto-populate QUA, got %q", rangeRep.Probe.QUA)
	}
}
