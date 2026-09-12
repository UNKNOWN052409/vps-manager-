//go:build linux

// Real OS-based CPU monitor for the thermal engine, reading /proc and
// /sys directly. Nexus targets Linux servers; this gives the thermal
// governor genuine measurements instead of neutral constants.

package thermal

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

// osCPUMonitor samples the real system: usage from /proc/stat deltas,
// frequency from cpufreq (fallback /proc/cpuinfo), load from /proc/loadavg,
// temperature from the thermal zones.
type osCPUMonitor struct {
	mu        sync.Mutex
	prevTotal uint64
	prevIdle  uint64
	hasPrev   bool
}

func newCPUMonitor() CPUMonitor {
	return &osCPUMonitor{}
}

func (m *osCPUMonitor) Name() string { return "os_proc_cpu" }

// Usage computes the busy fraction of all cores across the sample window.
// The first call has no previous sample to diff against, so it primes the
// baseline and returns 0 (unknown), never a fabricated constant.
func (m *osCPUMonitor) Usage() float64 {
	raw, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0
	}
	var user, nice, system, idle, iowait, irq, softirq, steal uint64
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 8 {
			return 0
		}
		vals := make([]uint64, 8)
		for i := 0; i < 8; i++ {
			v, err := strconv.ParseUint(fields[i+1], 10, 64)
			if err != nil {
				return 0
			}
			vals[i] = v
		}
		user, nice, system, idle, iowait, irq, softirq, steal = vals[0], vals[1], vals[2], vals[3], vals[4], vals[5], vals[6], vals[7]
		break
	}

	total := user + nice + system + idle + iowait + irq + softirq + steal
	idleAll := idle + iowait

	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.hasPrev {
		m.prevTotal, m.prevIdle, m.hasPrev = total, idleAll, true
		return 0
	}
	dTotal := total - m.prevTotal
	dIdle := idleAll - m.prevIdle
	m.prevTotal, m.prevIdle = total, idleAll

	if dTotal == 0 {
		return 0
	}
	usage := 100 * float64(dTotal-dIdle) / float64(dTotal)
	if usage < 0 {
		usage = 0
	} else if usage > 100 {
		usage = 100
	}
	return usage
}

// Frequency returns the current CPU frequency in MHz from cpufreq, with a
// /proc/cpuinfo fallback. 0 means unavailable.
func (m *osCPUMonitor) Frequency() float64 {
	if raw, err := os.ReadFile("/sys/devices/system/cpu/cpu0/cpufreq/scaling_cur_freq"); err == nil {
		if khz, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64); err == nil && khz > 0 {
			return khz / 1000
		}
	}
	raw, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "cpu MHz") {
			if idx := strings.IndexByte(line, ':'); idx >= 0 {
				if mhz, err := strconv.ParseFloat(strings.TrimSpace(line[idx+1:]), 64); err == nil {
					return mhz
				}
			}
		}
	}
	return 0
}

// Load returns the 1-minute load average normalized by core count.
func (m *osCPUMonitor) Load() float64 {
	raw, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(raw))
	if len(fields) < 1 {
		return 0
	}
	load1, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0
	}
	cores := runtime.NumCPU()
	if cores == 0 {
		cores = 1
	}
	return load1 / float64(cores)
}

// Temperature returns the hottest thermal zone reading in °C. 0 means no
// zone exposed a valid value.
func (m *osCPUMonitor) Temperature() float64 {
	entries, err := os.ReadDir("/sys/class/thermal")
	if err != nil {
		return 0
	}
	hottest := 0.0
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "thermal_zone") {
			continue
		}
		raw, err := os.ReadFile("/sys/class/thermal/" + entry.Name() + "/temp")
		if err != nil {
			continue
		}
		if milli, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64); err == nil {
			c := milli / 1000
			if c > hottest && c < 150 { // sanity bound against nonsense sensors
				hottest = c
			}
		}
	}
	return hottest
}
