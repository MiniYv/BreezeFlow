package runtimeinfo

import (
	"fmt"
	"runtime"
	"sync"
	"time"

	"obrt/internal/onebot"
)

type Provider struct {
	Version string
	Started time.Time
	MCP     bool
}

var cpuMu sync.Mutex
var cpuPrevious cpuSample

func (p Provider) Info() onebot.RuntimeInfo {
	osName, processCPU, systemCPU, processMemory, totalMemory := platformSnapshot()
	cpuMu.Lock()
	cpu := percentCPU(cpuPrevious, cpuSample{process: processCPU, system: systemCPU})
	cpuPrevious = cpuSample{process: processCPU, system: systemCPU}
	cpuMu.Unlock()
	mcp := "未启动"
	if p.MCP {
		mcp = "已启动"
	}
	return onebot.RuntimeInfo{
		OS: osName, CPU: fmt.Sprintf("%.1f%%", cpu),
		Memory: fmt.Sprintf("%s/%s %.1f%%", bytes(processMemory), bytes(totalMemory), percent(processMemory, totalMemory)),
		MCP:    mcp, Uptime: time.Since(p.Started),
	}
}

type cpuSample struct{ process, system uint64 }

func percentCPU(prev, now cpuSample) float64 {
	if prev.system == 0 || now.system <= prev.system || now.process < prev.process {
		return 0
	}
	return percent(now.process-prev.process, now.system-prev.system)
}

func percent(used, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return float64(used) * 100 / float64(total)
}

func bytes(v uint64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	i := 0
	f := float64(v)
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	return fmt.Sprintf("%.1f%s", f, units[i])
}

func platformFallback() string { return runtime.GOOS + "/" + runtime.GOARCH }
