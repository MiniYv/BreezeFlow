package uiapi

// sysstat.go -- one small system snapshot for the dashboard card.
//
// Only what the card shows is collected: cpu percent, memory, swap and the root
// disk. Platform reads live in sysstat_<os>.go so this file stays portable.

import (
	"sync"
	"time"
)

// SystemStat is the payload of GET /api/system.
type SystemStat struct {
	OS         string  `json:"os"`
	CPUName    string  `json:"cpuName"`
	CPUPercent float64 `json:"cpuPercent"`
	MemUsed    uint64  `json:"memUsed"`
	MemTotal   uint64  `json:"memTotal"`
	SwapUsed   uint64  `json:"swapUsed"`
	SwapTotal  uint64  `json:"swapTotal"`
	DiskUsed   uint64  `json:"diskUsed"`
	DiskTotal  uint64  `json:"diskTotal"`
}

var (
	cpuMu   sync.Mutex
	cpuPrev struct {
		idle  uint64
		total uint64
		ok    bool
	}
)

// cpuPercent samples the cpu counters and reports the busy share since the last
// call. The first call has no baseline and answers 0 rather than a lie.
func cpuPercent() float64 {
	idle, total, err := platformCPU()
	if err != nil {
		return 0
	}
	cpuMu.Lock()
	defer cpuMu.Unlock()
	prev := cpuPrev
	cpuPrev.idle, cpuPrev.total, cpuPrev.ok = idle, total, true
	if !prev.ok || total <= prev.total {
		return 0
	}
	dTotal := total - prev.total
	dIdle := idle - prev.idle
	if dIdle > dTotal {
		dIdle = dTotal
	}
	return float64(dTotal-dIdle) * 100 / float64(dTotal)
}

// collectSystem builds one snapshot. Errors degrade to zero fields rather than
// failing the route: a card with a missing number beats a red error box.
func collectSystem() SystemStat {
	out := SystemStat{OS: platformOSName(), CPUName: platformCPUName()}
	out.CPUPercent = cpuPercent()
	if used, total, su, st, err := platformMem(); err == nil {
		out.MemUsed, out.MemTotal, out.SwapUsed, out.SwapTotal = used, total, su, st
	}
	if used, total, err := platformDisk(); err == nil {
		out.DiskUsed, out.DiskTotal = used, total
	}
	return out
}

// warmCPU takes one baseline sample so the first panel poll has a real number.
func warmCPU() {
	cpuPercent()
	time.Sleep(200 * time.Millisecond)
	cpuPercent()
}
