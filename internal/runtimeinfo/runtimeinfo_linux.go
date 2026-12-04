//go:build linux

package runtimeinfo

import (
	"os"
	"strconv"
	"strings"
)

func platformSnapshot() (string, uint64, uint64, uint64, uint64) {
	osName := platformFallback()
	if b, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		osName += " kernel " + strings.TrimSpace(string(b))
	}
	procCPU := processTicks()
	sysCPU := systemTicks()
	procMem, totalMem := processRSS(), totalMemory()
	return osName, procCPU, sysCPU, procMem, totalMem
}

func processTicks() uint64 {
	b, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		return 0
	}
	s := string(b)
	end := strings.LastIndexByte(s, ')')
	if end < 0 {
		return 0
	}
	f := strings.Fields(s[end+1:])
	if len(f) <= 12 {
		return 0
	}
	ut, _ := strconv.ParseUint(f[11], 10, 64)
	st, _ := strconv.ParseUint(f[12], 10, 64)
	return ut + st
}

func systemTicks() uint64 {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0
	}
	line, _, _ := strings.Cut(string(b), "\n")
	f := strings.Fields(line)
	if len(f) < 2 || f[0] != "cpu" {
		return 0
	}
	var total uint64
	for _, x := range f[1:] {
		v, _ := strconv.ParseUint(x, 10, 64)
		total += v
	}
	return total
}

func processRSS() uint64 {
	b, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) < 2 {
		return 0
	}
	pages, _ := strconv.ParseUint(f[1], 10, 64)
	return pages * uint64(os.Getpagesize())
}

func totalMemory() uint64 {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "MemTotal:" {
			continue
		}
		v, _ := strconv.ParseUint(f[1], 10, 64)
		return v * 1024
	}
	return 0
}
