//go:build windows

// Package-level: manual PE mapping into the target process without
// LoadLibrary, so the module never appears in the loader's module lists
// (QQ's real-time protection walks those lists and kills the process).
package qq

import (
	"encoding/binary"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

func osReadFile(path string) ([]byte, error) { return os.ReadFile(path) }

const (
	pageCommitReserve = 0x3000
	pageRWX           = 0x40
	imageRelBasedDir64 = 10
	peSig32           = 0x4550
)

type secEntry struct{ va, raw, rawSize, virtSize int }
type secTable []secEntry

// manualMap writes a PE image into the target and returns the remote address
// of its entry point (DllMain). Does not execute anything.
func manualMap(proc windows.Handle, dll []byte) (uintptr, uintptr, error) {
	if len(dll) < 0x400 {
		return 0, 0, fmt.Errorf("qq: dll too small")
	}
	// DOS header
	if binary.LittleEndian.Uint16(dll) != 0x5A4D {
		return 0, 0, fmt.Errorf("qq: not a PE file")
	}
	peOff := int(binary.LittleEndian.Uint32(dll[0x3C:]))
	if peOff+24 > len(dll) || binary.LittleEndian.Uint32(dll[peOff:]) != peSig32 {
		return 0, 0, fmt.Errorf("qq: bad PE signature")
	}
	coff := peOff + 4
	opt := coff + 20
	magic := binary.LittleEndian.Uint16(dll[opt:])
	if magic != 0x20B {
		return 0, 0, fmt.Errorf("qq: not PE32+ (magic %x)", magic)
	}
	sizeOfImage := int(binary.LittleEndian.Uint32(dll[opt+56:]))

	// allocate in target
	remote, err := allocMem(proc, sizeOfImage)
	if err != nil {
		return 0, 0, err
	}
	return manualMapInto(proc, dll, remote)
}

// manualMapInto maps the DLL at a FIXED remote address (already allocated).
func manualMapInto(proc windows.Handle, dll []byte, remote uintptr) (uintptr, uintptr, error) {
	peOff := int(binary.LittleEndian.Uint32(dll[0x3C:]))
	coff := peOff + 4
	opt := coff + 20
	numSections := int(binary.LittleEndian.Uint16(dll[coff+2:]))
	optSize := int(binary.LittleEndian.Uint16(dll[coff+16:]))
	entryRVA := uintptr(binary.LittleEndian.Uint32(dll[opt+16:]))
	imageBase := uintptr(binary.LittleEndian.Uint64(dll[opt+24:]))
	relDirOff := opt + 112
	relRVA := int(binary.LittleEndian.Uint32(dll[relDirOff:]))
	relSize := int(binary.LittleEndian.Uint32(dll[relDirOff+4:]))
	impDirOff := opt + 120
	impRVA := int(binary.LittleEndian.Uint32(dll[impDirOff:]))
	impSize := int(binary.LittleEndian.Uint32(dll[impDirOff+4:]))

	// section table
	sections := dll[opt+optSize:]
	var secs secTable
	for i := 0; i < numSections; i++ {
		s := sections[i*40:]
		va := int(binary.LittleEndian.Uint32(s[12:]))
		rawSize := int(binary.LittleEndian.Uint32(s[16:]))
		raw := int(binary.LittleEndian.Uint32(s[20:]))
		virtSize := int(binary.LittleEndian.Uint32(s[8:]))
		secs = append(secs, secEntry{va, raw, rawSize, virtSize})
	}

	// write headers
	if err := writeMem(proc, remote, dll[:maxSectionRaw(secs)]); err != nil {
		return 0, 0, err
	}
	// write sections
	for _, s := range secs {
		if s.rawSize == 0 {
			continue
		}
		if err := writeMem(proc, remote+uintptr(s.va), dll[s.raw:s.raw+s.rawSize]); err != nil {
			return 0, 0, err
		}
	}

	// relocations (delta = remote - imageBase)
	delta := remote - imageBase
	if relRVA > 0 && relSize > 0 {
		if err := applyRelocs(proc, dll, remote, relRVA, relSize, delta, secs); err != nil {
			return 0, 0, err
		}
	}

	// imports
	if impRVA > 0 && impSize > 0 {
		if err := resolveImports(proc, dll, remote, impRVA, secs); err != nil {
			return 0, 0, err
		}
	}

	return remote, remote + entryRVA, nil
}

func maxSectionRaw(secs secTable) int {
	m := 0x400
	for _, s := range secs {
		if s.raw+s.rawSize > m {
			m = s.raw + s.rawSize
		}
	}
	return m
}

// rvaToOff converts an RVA to a file offset using the section table.

func rvaToOff(rva int, secs secTable) (int, error) {
	for _, s := range secs {
		if rva >= s.va && rva < s.va+max(s.virtSize, s.rawSize) {
			return s.raw + (rva - s.va), nil
		}
	}
	if rva < 0x400 {
		return rva, nil
	}
	return 0, fmt.Errorf("rva %x not in any section", rva)
}

func applyRelocs(proc windows.Handle, dll []byte, remote uintptr, relRVA, relSize int, delta uintptr, secs secTable) error {
	// Build relocated copy of the whole image in memory, then write once.
	img := make([]byte, len(dll))
	copy(img, dll)
	off, err := rvaToOff(relRVA, secs)
	if err != nil {
		return err
	}
	end := off + relSize
	for off < end && off+8 <= len(dll) {
		page := int(binary.LittleEndian.Uint32(dll[off:]))
		blockSize := int(binary.LittleEndian.Uint32(dll[off+4:]))
		if blockSize < 8 {
			break
		}
		entries := dll[off+8 : off+blockSize]
		for i := 0; i+2 <= len(entries); i += 2 {
			e := binary.LittleEndian.Uint16(entries[i:])
			typ := e >> 12
			ro := int(e & 0xFFF)
			target := page + ro
			if typ == imageRelBasedDir64 {
				fileOff, err := rvaToOff(target, secs)
				if err != nil {
					continue
				}
				if fileOff+8 <= len(img) {
					v := binary.LittleEndian.Uint64(img[fileOff:])
					binary.LittleEndian.PutUint64(img[fileOff:], v+uint64(delta))
				}
			}
		}
		off += blockSize
	}
	// write relocated image (headers + sections)
	if err := writeMem(proc, remote, img[:maxSectionRaw(secs)]); err != nil {
		return err
	}
	for _, s := range secs {
		if s.rawSize == 0 {
			continue
		}
		if err := writeMem(proc, remote+uintptr(s.va), img[s.raw:s.raw+s.rawSize]); err != nil {
			return err
		}
	}
	return nil
}

func resolveImports(proc windows.Handle, dll []byte, remote uintptr, impRVA int, secs secTable) error {
	off, err := rvaToOff(impRVA, secs)
	if err != nil {
		return err
	}
	for {
		if off+20 > len(dll) {
			break
		}
		iatRVA := int(binary.LittleEndian.Uint32(dll[off:]))
		nameRVA := int(binary.LittleEndian.Uint32(dll[off+12:]))
		iatRVA2 := int(binary.LittleEndian.Uint32(dll[off+16:]))
		if nameRVA == 0 && iatRVA == 0 {
			break
		}
		nameOff, err := rvaToOff(nameRVA, secs)
		if err != nil {
			return err
		}
		end := nameOff
		for end < len(dll) && dll[end] != 0 {
			end++
		}
		dllName := string(dll[nameOff:end])
		h := windows.NewLazySystemDLL(dllName)
		if err := h.Load(); err != nil {
			return fmt.Errorf("qq: load %s: %w", dllName, err)
		}
		thunkRVA := iatRVA2
		if thunkRVA == 0 {
			thunkRVA = iatRVA
		}
		tOff, err := rvaToOff(thunkRVA, secs)
		if err != nil {
			return err
		}
		i := 0
		for {
			if tOff+i*8+8 > len(dll) {
				break
			}
			ord := binary.LittleEndian.Uint64(dll[tOff+i*8:])
			if ord == 0 {
				break
			}
			var addr uintptr
			if ord&(1<<63) != 0 {
				return fmt.Errorf("qq: ordinal import %d in %s not supported", ord&0xFFFF, dllName)
			} else {
				fnOff, err := rvaToOff(int(ord), secs)
				if err != nil {
					return err
				}
				fnNameOff := fnOff + 2
				fnEnd := fnNameOff
				for fnEnd < len(dll) && dll[fnEnd] != 0 {
					fnEnd++
				}
				fnName := string(dll[fnNameOff:fnEnd])
				addr = h.NewProc(fnName).Addr()
			}
			if addr == 0 {
				return fmt.Errorf("qq: unresolved import in %s", dllName)
			}
			// write into target IAT
			iatTarget := remote + uintptr(thunkRVA) + uintptr(i*8)
			var buf [8]byte
			binary.LittleEndian.PutUint64(buf[:], uint64(addr))
			if err := writeMem(proc, iatTarget, buf[:]); err != nil {
				return err
			}
			i++
		}
		off += 20
	}
	return nil
}

// buildDllMainStub emits: sub rsp,0x28; mov rcx,base; mov rdx,1; xor r8,r8;
// mov rax,DllMain; call rax; add rsp,0x28; ret. Byte offsets verified:
// 0..3 sub | 4..13 mov rcx (imm at 6) | 14..20 mov rdx | 21..23 xor r8
// 24..33 mov rax (imm at 26) | 34..35 call | 36..39 add | 40 ret.
func buildDllMainStub(base, dllMain uintptr) []byte {
	code := make([]byte, 44)
	copy(code, []byte{
		0x53,                         // push rbx
		0x48, 0x89, 0xE3,             // mov rbx, rsp
		0x48, 0x83, 0xE4, 0xF0,       // and rsp, -16
		0x48, 0xB9,                   // mov rcx, imm64 (base)
	})
	binary.LittleEndian.PutUint64(code[9:], uint64(base))
	copy(code[17:], []byte{
		0x48, 0xC7, 0xC2, 0x01, 0x00, 0x00, 0x00, // mov rdx, 1
		0x4D, 0x31, 0xC0,                         // xor r8, r8
		0x48, 0xB8,                               // mov rax, imm64
	})
	binary.LittleEndian.PutUint64(code[29:], uint64(dllMain))
	copy(code[37:], []byte{
		0xFF, 0xD0,       // call rax
		0x48, 0x89, 0xDC, // mov rsp, rbx
		0x5B,             // pop rbx
		0xC3,             // ret
	})
	return code
}
func MapAndAPC(pid uint32, dllPath string) error {
	dll, err := readFileBytes(dllPath)
	if err != nil {
		return err
	}
	proc, err := windows.OpenProcess(
		windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_OPERATION|
			windows.PROCESS_VM_WRITE|windows.PROCESS_VM_READ,
		false, pid)
	if err != nil {
		return fmt.Errorf("qq: open %d: %w", pid, err)
	}
	defer windows.CloseHandle(proc)

	remote, entry, err := manualMap(proc, dll)
	if err != nil {
		return fmt.Errorf("qq: manual map: %w", err)
	}
	dllMain := entry
	stub := buildDllMainStub(remote, dllMain)

	slot, err := allocMem(proc, len(stub)+16)
	if err != nil {
		return err
	}
	if err := writeMem(proc, slot, stub); err != nil {
		return err
	}

	thread, err := firstThread(pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(thread)

	kernel32 := windows.NewLazySystemDLL("kernel32.dll")
	st, _, cerr := kernel32.NewProc("QueueUserAPC").Call(uintptr(slot), uintptr(thread), 0)
	if st == 0 {
		return fmt.Errorf("qq: QueueUserAPC: %v", cerr)
	}
	return nil
}

func remoteBaseFor(_ windows.Handle, remote uintptr) uintptr {
	return remote
}

func readFileBytes(path string) ([]byte, error) {
	return osReadFile(path)
}

// ManualMapExport maps a DLL image into the target without loader
// registration; returns (base, entry).
func ManualMapExport(pid uint32, dll []byte) (uintptr, uintptr, error) {
	proc, err := windows.OpenProcess(
		windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_OPERATION|
			windows.PROCESS_VM_WRITE|windows.PROCESS_VM_READ,
		false, pid)
	if err != nil {
		return 0, 0, err
	}
	defer windows.CloseHandle(proc)
	return manualMap(proc, dll)
}
// ManualMapExportNear maps the DLL within +-2GB of nearBase.
func ManualMapExportNear(pid uint32, dll []byte, nearBase uintptr) (uintptr, uintptr, error) {
	proc, err := windows.OpenProcess(
		windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_OPERATION|
			windows.PROCESS_VM_WRITE|windows.PROCESS_VM_READ,
		false, pid)
	if err != nil {
		return 0, 0, err
	}
	defer windows.CloseHandle(proc)
	k32 := windows.NewLazySystemDLL("kernel32.dll")
	va := k32.NewProc("VirtualAllocEx")
	size := imageSizeOf(dll)
	for i := 0; i < 512; i++ {
		cand := nearBase - uintptr(0x20000000) + uintptr(i)*0x10000
		addr, _, _ := va.Call(uintptr(proc), cand, uintptr(size), 0x3000, 0x40)
		if addr != 0 {
			return manualMapInto(proc, dll, uintptr(addr))
		}
	}
	return ManualMapExport(pid, dll)
}

func imageSizeOf(dll []byte) int {
	peOff := int(binary.LittleEndian.Uint32(dll[0x3C:]))
	opt := peOff + 4 + 20
	return int(binary.LittleEndian.Uint32(dll[opt+56:]))
}