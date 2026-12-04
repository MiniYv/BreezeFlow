//go:build linux

package uiapi

// sysstat_linux.go -- reads the same counters the kernel exposes as plain text.

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// platformCPU reads the aggregate cpu line of /proc/stat.
func platformCPU() (idle, total uint64, err error) {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	if !sc.Scan() {
		return 0, 0, os.ErrInvalid
	}
	fields := strings.Fields(sc.Text())
	if len(fields) < 5 || fields[0] != "cpu" {
		return 0, 0, os.ErrInvalid
	}
	var vals []uint64
	for _, s := range fields[1:] {
		v, _ := strconv.ParseUint(s, 10, 64)
		vals = append(vals, v)
	}
	// idle is the 4th value, iowait the 5th; both count as not busy.
	idle = vals[3]
	if len(vals) > 4 {
		idle += vals[4]
	}
	for _, v := range vals {
		total += v
	}
	return idle, total, nil
}

// platformMem reads MemTotal/MemAvailable and the swap pair from /proc/meminfo.
func platformMem() (memUsed, memTotal, swapUsed, swapTotal uint64, err error) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return
	}
	defer f.Close()
	vals := map[string]uint64{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		parts := strings.Fields(sc.Text())
		if len(parts) < 2 {
			continue
		}
		key := strings.TrimSuffix(parts[0], ":")
		n, _ := strconv.ParseUint(parts[1], 10, 64)
		vals[key] = n * 1024
	}
	memTotal = vals["MemTotal"]
	avail := vals["MemAvailable"]
	if avail == 0 {
		avail = vals["MemFree"]
	}
	if memTotal >= avail {
		memUsed = memTotal - avail
	}
	swapTotal = vals["SwapTotal"]
	if swapTotal >= vals["SwapFree"] {
		swapUsed = swapTotal - vals["SwapFree"]
	}
	return
}

// platformDisk reports the root filesystem.
func platformDisk() (used, total uint64, err error) {
	var st syscall.Statfs_t
	if err = syscall.Statfs("/", &st); err != nil {
		return
	}
	total = st.Blocks * uint64(st.Bsize)
	free := st.Bavail * uint64(st.Bsize)
	if total >= free {
		used = total - free
	}
	return
}

// platformCPUName reads the model name line of /proc/cpuinfo.
func platformCPUName() string {
	f, err := os.Open("/proc/cpuinfo")
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if i := strings.IndexByte(line, ':'); i > 0 {
			key := strings.TrimSpace(line[:i])
			if key == "model name" || key == "Model" || key == "cpu model" {
				return strings.TrimSpace(line[i+1:])
			}
		}
	}
	return ""
}

// platformOSName reports distribution plus kernel: the distro name alone hides
// which kernel is actually running, and both matter when diagnosing a box.
func platformOSName() string {
	name := "Linux"
	if f, err := os.Open("/etc/os-release"); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "PRETTY_NAME=") {
				name = strings.Trim(strings.TrimPrefix(line, "PRETTY_NAME="), `"`)
				break
			}
		}
		f.Close()
	}
	var u syscall.Utsname
	if syscall.Uname(&u) == nil {
		b := make([]byte, 0, len(u.Release))
		for _, c := range u.Release {
			if c == 0 {
				break
			}
			b = append(b, byte(c))
		}
		if len(b) > 0 {
			return name + " · " + string(b)
		}
	}
	return name
}
