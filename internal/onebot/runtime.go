package onebot

import (
	"fmt"
	"runtime"
	"strings"
	"time"
)

type RuntimeInfo struct {
	OS     string
	CPU    string
	Memory string
	MCP    string
	Uptime time.Duration
}

func formatUptime(d time.Duration) string {
	sec := int64(d / time.Second)
	if sec < 60 {
		return fmt.Sprintf("%d秒", sec)
	}
	min := sec / 60
	if min < 60 {
		return fmt.Sprintf("%d分钟", min)
	}
	hour := min / 60
	if hour < 24 {
		return fmt.Sprintf("%d小时%d分钟", hour, min%60)
	}
	return fmt.Sprintf("%d天%d小时%d分钟", hour/24, hour%24, min%60)
}

func formatRuntime(version string, info RuntimeInfo) string {
	if info.OS == "" {
		info.OS = runtime.GOOS + "/" + runtime.GOARCH
	}
	if info.CPU == "" {
		info.CPU = "不可用"
	}
	if info.Memory == "" {
		info.Memory = "不可用"
	}
	if info.MCP == "" {
		info.MCP = "未启动"
	}
	return strings.Join([]string{
		"✦BreezeFlow 运行状态",
		"语言：Golang",
		"OS: " + info.OS,
		"当前版本：" + version,
		"运行时长：" + formatUptime(info.Uptime),
		"CPU占用：" + info.CPU,
		"运行内存：" + info.Memory,
		"MCP状态：" + info.MCP,
	}, "\n")
}
