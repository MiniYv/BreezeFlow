//go:build !windows

package main

// tick_other.go — a monotonic process-relative tick for the grab log. The
// Linux C shell has no boot-tick diagnostic to correlate against, so ms since
// process start is enough.

import "time"

var processStart = time.Now()

func tickCount() uint64 {
	return uint64(time.Since(processStart).Milliseconds())
}
