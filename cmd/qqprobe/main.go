// Command qqprobe inspects PE images: export table listing and ASCII string extraction.
// Read-only.
package main

import (
	_ "obrt/internal/winconsole"
	"debug/pe"
	"encoding/binary"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
)

func main() {
	file := flag.String("file", "", "path to the PE file")
	filter := flag.String("filter", "", "comma separated substrings (case-insensitive)")
	limit := flag.Int("limit", 200, "max lines to print")
	mode := flag.String("mode", "exports", "exports | strings")
	minLen := flag.Int("min", 6, "minimum string length for -mode strings")
	flag.Parse()
	if *file == "" {
		fmt.Fprintln(os.Stderr, "qqprobe: -file is required")
		os.Exit(2)
	}
	var lines []string
	var err error
	switch *mode {
	case "exports":
		lines, err = exportNames(*file)
	case "imports":
		lines, err = importNames(*file)
	case "strings":
		lines, err = stringsIn(*file, *minLen)
	default:
		err = fmt.Errorf("unknown mode %q", *mode)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "qqprobe:", err)
		os.Exit(1)
	}
	needles := splitFilter(*filter)
	matched := make([]string, 0, len(lines))
	for _, l := range lines {
		if len(needles) == 0 || matchAny(l, needles) {
			matched = append(matched, l)
		}
	}
	sort.Strings(matched)
	fmt.Printf("file=%s mode=%s total=%d matched=%d\n", *file, *mode, len(lines), len(matched))
	for i, l := range matched {
		if i >= *limit {
			fmt.Printf("... %d more\n", len(matched)-*limit)
			break
		}
		fmt.Println(l)
	}
}

func splitFilter(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(strings.ToLower(p)); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func matchAny(name string, needles []string) bool {
	l := strings.ToLower(name)
	for _, n := range needles {
		if strings.Contains(l, n) {
			return true
		}
	}
	return false
}

func exportNames(path string) ([]string, error) {
	f, err := pe.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	var dirRVA, dirSize uint32
	switch oh := f.OptionalHeader.(type) {
	case *pe.OptionalHeader64:
		if len(oh.DataDirectory) == 0 {
			return nil, fmt.Errorf("no data directory")
		}
		dirRVA, dirSize = oh.DataDirectory[0].VirtualAddress, oh.DataDirectory[0].Size
	case *pe.OptionalHeader32:
		if len(oh.DataDirectory) == 0 {
			return nil, fmt.Errorf("no data directory")
		}
		dirRVA, dirSize = oh.DataDirectory[0].VirtualAddress, oh.DataDirectory[0].Size
	default:
		return nil, fmt.Errorf("unknown optional header")
	}
	if dirRVA == 0 || dirSize == 0 {
		return nil, fmt.Errorf("no export directory")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	off, err := rvaToOffset(f, dirRVA)
	if err != nil {
		return nil, err
	}
	if off+40 > uint32(len(raw)) {
		return nil, fmt.Errorf("export directory outside file")
	}
	dir := raw[off:]
	count := binary.LittleEndian.Uint32(dir[24:])
	namesRVA := binary.LittleEndian.Uint32(dir[32:])
	if count == 0 || namesRVA == 0 {
		return nil, fmt.Errorf("empty export table")
	}
	if count > 200000 {
		return nil, fmt.Errorf("implausible export count %d", count)
	}
	namesOff, err := rvaToOffset(f, namesRVA)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, count)
	for i := uint32(0); i < count; i++ {
		p := namesOff + i*4
		if p+4 > uint32(len(raw)) {
			break
		}
		nameRVA := binary.LittleEndian.Uint32(raw[p:])
		nameOff, err := rvaToOffset(f, nameRVA)
		if err != nil || nameOff >= uint32(len(raw)) {
			continue
		}
		end := nameOff
		for end < uint32(len(raw)) && raw[end] != 0 {
			end++
		}
		out = append(out, string(raw[nameOff:end]))
	}
	return out, nil
}

// stringsIn extracts printable ASCII runs. UTF-16 runs are widened to ASCII for matching.
func importNames(path string) ([]string, error) {
	f, err := pe.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	syms, err := f.ImportedSymbols()
	if err != nil {
		return nil, fmt.Errorf("imports: %w", err)
	}
	return syms, nil
}

func stringsIn(path string, minLen int) ([]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		if len(s) < minLen || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	var cur []byte
	for _, b := range raw {
		if b >= 0x20 && b < 0x7f {
			cur = append(cur, b)
			continue
		}
		add(string(cur))
		cur = cur[:0]
	}
	add(string(cur))

	// UTF-16LE runs (every other byte zero).
	var wide []byte
	for i := 0; i+1 < len(raw); i += 2 {
		lo, hi := raw[i], raw[i+1]
		if hi == 0 && lo >= 0x20 && lo < 0x7f {
			wide = append(wide, lo)
			continue
		}
		add(string(wide))
		wide = wide[:0]
	}
	return out, nil
}

func rvaToOffset(f *pe.File, rva uint32) (uint32, error) {
	for _, s := range f.Sections {
		if rva >= s.VirtualAddress && rva < s.VirtualAddress+s.VirtualSize {
			return rva - s.VirtualAddress + s.Offset, nil
		}
	}
	return 0, fmt.Errorf("rva 0x%x not mapped by any section", rva)
}
