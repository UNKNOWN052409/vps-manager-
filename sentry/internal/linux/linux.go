// Package linux provides all-platform implementations for /proc and /sys
// filesystem parsing and capability detection from /proc/<pid>/status.
//
// These implementations work on Linux. On non-Linux, the build-tag stubs
// in linux_other.go return appropriate "not supported" errors.
package linux

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// ─────────────────────────────────────────────────────────────────────
// NamespaceManager
// ─────────────────────────────────────────────────────────────────────

func NewNamespaceManager() NamespaceManager {
	return &namespacesManager{}
}

// ─────────────────────────────────────────────────────────────────────
// /proc filesystem
// ─────────────────────────────────────────────────────────────────────

type procFS struct{}

func (p *procFS) LoadAvg() (LoadAvg, error) {
	raw, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return LoadAvg{}, err
	}
	fields := strings.Fields(string(raw))
	if len(fields) < 3 {
		return LoadAvg{}, fmt.Errorf("linux: unexpected /proc/loadavg format")
	}
	var la LoadAvg
	la.Load1, _ = strconv.ParseFloat(fields[0], 64)
	la.Load5, _ = strconv.ParseFloat(fields[1], 64)
	la.Load15, _ = strconv.ParseFloat(fields[2], 64)
	return la, nil
}

func (p *procFS) Stat() (ProcStat, error) {
	raw, err := os.ReadFile("/proc/stat")
	if err != nil {
		return ProcStat{}, err
	}
	return parseProcStat(string(raw))
}

func parseProcStat(s string) (ProcStat, error) {
	var st ProcStat
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch {
		case strings.HasPrefix(fields[0], "cpu"):
			if len(fields) >= 8 && fields[0] == "cpu" {
				var ct CPUTimes
				ct.User, _ = strconv.ParseUint(fields[1], 10, 64)
				ct.Nice, _ = strconv.ParseUint(fields[2], 10, 64)
				ct.System, _ = strconv.ParseUint(fields[3], 10, 64)
				ct.Idle, _ = strconv.ParseUint(fields[4], 10, 64)
				ct.IOWait, _ = strconv.ParseUint(fields[5], 10, 64)
				ct.IRQ, _ = strconv.ParseUint(fields[6], 10, 64)
				ct.SoftIRQ, _ = strconv.ParseUint(fields[7], 10, 64)
				st.CPU = append(st.CPU, ct)
			}
		case fields[0] == "intr":
			st.Intr, _ = strconv.ParseUint(fields[1], 10, 64)
		case fields[0] == "ctxt":
			st.Ctxt, _ = strconv.ParseUint(fields[1], 10, 64)
		case fields[0] == "btime":
			st.BootTime, _ = strconv.ParseUint(fields[1], 10, 64)
		case fields[0] == "procs_running":
			st.ProcsRunning, _ = strconv.Atoi(fields[1])
		case fields[0] == "procs_blocked":
			st.ProcsBlocked, _ = strconv.Atoi(fields[1])
		}
	}
	return st, nil
}

func (p *procFS) CPUInfo() ([]CPUInfo, error) {
	raw, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return nil, err
	}
	return parseCPUInfo(string(raw))
}

func parseCPUInfo(s string) ([]CPUInfo, error) {
	var cpus []CPUInfo
	var cur CPUInfo
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			if cur.Processor > 0 || cur.ModelName != "" {
				cpus = append(cpus, cur)
				cur = CPUInfo{}
			}
			continue
		}
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		val := strings.TrimSpace(parts[1])
		switch key {
		case "processor":
			cur.Processor, _ = strconv.Atoi(val)
		case "vendor_id":
			cur.VendorID = val
		case "model name":
			cur.ModelName = val
		case "cpu MHz":
			cur.CPUMHz, _ = strconv.ParseFloat(val, 64)
		case "cache size":
			cur.CacheSize = val
		case "physical id":
			cur.PhysicalID, _ = strconv.Atoi(val)
		case "core id":
			cur.CoreID, _ = strconv.Atoi(val)
		case "cpu cores":
			cur.CPUCores, _ = strconv.Atoi(val)
		}
	}
	if cur.Processor > 0 || cur.ModelName != "" {
		cpus = append(cpus, cur)
	}
	return cpus, nil
}

func (p *procFS) MemInfo() (MemInfo, error) {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return MemInfo{}, err
	}
	return parseMemInfo(string(raw))
}

func parseMemInfo(s string) (MemInfo, error) {
	var mi MemInfo
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		valStr := strings.TrimSpace(strings.TrimSuffix(parts[1], " kB"))
		val, _ := strconv.ParseInt(valStr, 10, 64)
		val *= 1024
		switch key {
		case "MemTotal":
			mi.Total = val
		case "MemFree":
			mi.Free = val
		case "MemAvailable":
			mi.Available = val
		case "Buffers":
			mi.Buffers = val
		case "Cached":
			mi.Cached = val
		case "SwapTotal":
			mi.SwapTotal = val
		case "SwapFree":
			mi.SwapFree = val
		case "Dirty":
			mi.Dirty = val
		case "Writeback":
			mi.Writeback = val
		case "AnonPages":
			mi.AnonPages = val
		case "Mapped":
			mi.Mapped = val
		case "Slab":
			mi.Slab = val
		case "PageTables":
			mi.PageTables = val
		case "Committed_AS":
			mi.CommittedAS = val
		}
	}
	return mi, nil
}

func (p *procFS) DiskStats() ([]DiskStat, error) {
	raw, err := os.ReadFile("/proc/diskstats")
	if err != nil {
		return nil, err
	}
	return parseDiskStats(string(raw))
}

func parseDiskStats(s string) ([]DiskStat, error) {
	lines := strings.Split(s, "\n")
	stats := make([]DiskStat, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 14 {
			continue
		}
		var d DiskStat
		d.Major, _ = strconv.Atoi(fields[0])
		d.Minor, _ = strconv.Atoi(fields[1])
		d.DeviceName = fields[2]
		d.ReadIOs, _ = strconv.ParseUint(fields[3], 10, 64)
		d.ReadMerges, _ = strconv.ParseUint(fields[4], 10, 64)
		d.ReadSectors, _ = strconv.ParseUint(fields[5], 10, 64)
		d.ReadTicks, _ = strconv.ParseUint(fields[6], 10, 64)
		d.WriteIOs, _ = strconv.ParseUint(fields[7], 10, 64)
		d.WriteMerges, _ = strconv.ParseUint(fields[8], 10, 64)
		d.WriteSectors, _ = strconv.ParseUint(fields[9], 10, 64)
		d.WriteTicks, _ = strconv.ParseUint(fields[10], 10, 64)
		d.InFlight, _ = strconv.ParseUint(fields[11], 10, 64)
		d.IOTicks, _ = strconv.ParseUint(fields[12], 10, 64)
		d.TimeInQueue, _ = strconv.ParseUint(fields[13], 10, 64)
		stats = append(stats, d)
	}
	return stats, nil
}

func (p *procFS) NetDev() ([]NetDevStat, error) {
	raw, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return nil, err
	}
	return parseNetDev(string(raw))
}

func parseNetDev(s string) ([]NetDevStat, error) {
	lines := strings.Split(s, "\n")
	var stats []NetDevStat
	for _, line := range lines[2:] {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		iface := strings.TrimSpace(parts[0])
		fields := strings.Fields(parts[1])
		if len(fields) < 16 {
			continue
		}
		var nd NetDevStat
		nd.Interface = iface
		nd.RXBytes, _ = strconv.ParseUint(fields[0], 10, 64)
		nd.RXPackets, _ = strconv.ParseUint(fields[1], 10, 64)
		nd.RXErrors, _ = strconv.ParseUint(fields[2], 10, 64)
		nd.RXDrop, _ = strconv.ParseUint(fields[3], 10, 64)
		nd.TXBytes, _ = strconv.ParseUint(fields[8], 10, 64)
		nd.TXPackets, _ = strconv.ParseUint(fields[9], 10, 64)
		nd.TXErrors, _ = strconv.ParseUint(fields[10], 10, 64)
		nd.TXDrop, _ = strconv.ParseUint(fields[11], 10, 64)
		stats = append(stats, nd)
	}
	return stats, nil
}

func (p *procFS) Uptime() (time.Duration, error) {
	raw, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(string(raw))
	if len(fields) < 1 {
		return 0, fmt.Errorf("linux: unexpected /proc/uptime format")
	}
	secs, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0, err
	}
	return time.Duration(secs * float64(time.Second)), nil
}

func (p *procFS) Processes() ([]int, error) {
	d, err := os.Open("/proc")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	entries, err := d.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	var pids []int
	for _, e := range entries {
		pid, err2 := strconv.Atoi(e)
		if err2 == nil {
			pids = append(pids, pid)
		}
	}
	return pids, nil
}

func (p *procFS) ProcessStat(pid int) (ProcProcessStat, error) {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return ProcProcessStat{}, err
	}
	return parseProcessStat(string(raw))
}

func parseProcessStat(s string) (ProcProcessStat, error) {
	closeParen := strings.LastIndex(s, ")")
	if closeParen < 0 {
		return ProcProcessStat{}, fmt.Errorf("linux: invalid /proc/stat format")
	}
	after := strings.Fields(strings.TrimSpace(s[closeParen+1:]))
	commStart := strings.Index(s, "(")
	commEnd := strings.LastIndex(s, ")")
	comm := ""
	if commStart >= 0 && commEnd > commStart {
		comm = s[commStart+1 : commEnd]
	}
	pidFields := strings.Fields(s[:commStart])
	pid := 0
	if len(pidFields) > 0 {
		pid, _ = strconv.Atoi(pidFields[0])
	}
	var st ProcProcessStat
	st.PID = pid
	st.Comm = comm
	if len(after) < 22 {
		return st, nil
	}
	st.State = after[0]
	st.PPID, _ = strconv.Atoi(after[1])
	st.PGRP, _ = strconv.Atoi(after[2])
	st.Session, _ = strconv.Atoi(after[3])
	st.Priority, _ = strconv.Atoi(after[12])
	st.Nice, _ = strconv.Atoi(after[13])
	st.Threads, _ = strconv.Atoi(after[17])
	st.UTime, _ = strconv.ParseUint(after[11], 10, 64)
	st.STime, _ = strconv.ParseUint(after[12], 10, 64)
	st.VMSize, _ = strconv.ParseInt(after[20], 10, 64)
	st.RSS, _ = strconv.ParseInt(after[21], 10, 64)
	return st, nil
}

func (p *procFS) ProcessFDCount(pid int) (int, error) {
	d, err := os.Open(fmt.Sprintf("/proc/%d/fd", pid))
	if err != nil {
		return 0, err
	}
	defer d.Close()
	entries, err := d.Readdirnames(-1)
	if err != nil {
		return 0, err
	}
	return len(entries), nil
}

// ─────────────────────────────────────────────────────────────────────
// /sys filesystem
// ─────────────────────────────────────────────────────────────────────

type sysFS struct{}

func (s *sysFS) BlockDevices() ([]BlockDevice, error) {
	d, err := os.Open("/sys/block")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	entries, err := d.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	devices := make([]BlockDevice, 0, len(entries))
	for _, name := range entries {
		var dev BlockDevice
		dev.Name = name
		if size, err2 := readInt64File(fmt.Sprintf("/sys/block/%s/size", name)); err2 == nil {
			dev.Size = size * 512
		}
		if rem, err2 := readInt64File(fmt.Sprintf("/sys/block/%s/removable", name)); err2 == nil {
			dev.Removable = rem == 1
		}
		if ro, err2 := readInt64File(fmt.Sprintf("/sys/block/%s/ro", name)); err2 == nil {
			dev.ReadOnly = ro == 1
		}
		devices = append(devices, dev)
	}
	return devices, nil
}

func (s *sysFS) ClassNet() ([]SysNetDev, error) {
	d, err := os.Open("/sys/class/net")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	entries, err := d.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	devs := make([]SysNetDev, 0, len(entries))
	for _, name := range entries {
		var dev SysNetDev
		dev.Name = name
		if addr, err2 := os.ReadFile(fmt.Sprintf("/sys/class/net/%s/address", name)); err2 == nil {
			dev.Address = strings.TrimSpace(string(addr))
		}
		if oper, err2 := os.ReadFile(fmt.Sprintf("/sys/class/net/%s/operstate", name)); err2 == nil {
			dev.OperState = strings.TrimSpace(string(oper))
		}
		if speed, err2 := readInt64File(fmt.Sprintf("/sys/class/net/%s/speed", name)); err2 == nil {
			dev.Speed = int(speed)
		}
		devs = append(devs, dev)
	}
	return devs, nil
}

func (s *sysFS) FirmwareInfo() (map[string]string, error) {
	info := make(map[string]string)
	// Try DMI path; fall back to /sys/firmware
	for _, base := range []string{"/sys/devices/virtual/dmi/id", "/sys/firmware"} {
		d, err := os.Open(base)
		if err != nil {
			continue
		}
		entries, err2 := d.Readdirnames(-1)
		d.Close()
		if err2 != nil {
			continue
		}
		for _, name := range entries {
			val, err3 := os.ReadFile(fmt.Sprintf("%s/%s", base, name))
			if err3 == nil {
				info[name] = strings.TrimSpace(string(val))
			}
		}
		break
	}
	return info, nil
}

func (s *sysFS) NUMAInfo() ([]NUMANode, error) {
	d, err := os.Open("/sys/devices/system/node")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	entries, err := d.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	var nodes []NUMANode
	for _, name := range entries {
		if strings.HasPrefix(name, "node") {
			idStr := strings.TrimPrefix(name, "node")
			id, _ := strconv.Atoi(idStr)
			node := NUMANode{ID: id}
			if cpuRaw, err2 := os.ReadFile(fmt.Sprintf("/sys/devices/system/node/%s/cpulist", name)); err2 == nil {
				node.CPUs = parseCPUSetList(strings.TrimSpace(string(cpuRaw)))
			}
			nodes = append(nodes, node)
		}
	}
	return nodes, nil
}

func parseCPUSetList(s string) []int {
	var cpus []int
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		rp := strings.SplitN(part, "-", 2)
		start, _ := strconv.Atoi(rp[0])
		if len(rp) == 2 {
			end, _ := strconv.Atoi(rp[1])
			for i := start; i <= end; i++ {
				cpus = append(cpus, i)
			}
		} else {
			cpus = append(cpus, start)
		}
	}
	return cpus
}

// ─────────────────────────────────────────────────────────────────────
// Capabilities implementation (from /proc/<pid>/status)
// ─────────────────────────────────────────────────────────────────────

type capabilitiesManager struct{}

func (c *capabilitiesManager) Available() bool { return runtime.GOOS == "linux" }

func (c *capabilitiesManager) ProcessCapabilities(pid int) (*CapabilitySet, error) {
	if runtime.GOOS != "linux" {
		return nil, fmt.Errorf("linux: capabilities not supported on %s", runtime.GOOS)
	}
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return nil, err
	}
	return parseCapStatus(string(raw))
}

func (c *capabilitiesManager) SelfCapabilities() (*CapabilitySet, error) {
	return c.ProcessCapabilities(os.Getpid())
}

func (c *capabilitiesManager) HasCapability(cap Capability) (bool, error) {
	cs, err := c.SelfCapabilities()
	if err != nil {
		return false, err
	}
	for _, e := range cs.Effective {
		if e == cap {
			return true, nil
		}
	}
	return false, nil
}

func (c *capabilitiesManager) AllCapabilities() []Capability {
	return []Capability{
		CapCHOWN, CapDACOverride, CapDACReadSearch, CapFOWNER, CapFSETID,
		CapKILL, CapSETGID, CapSETUID, CapSETPCAP, CapNETRaw, CapNETAdmin,
		CapNETBindService, CapSysAdmin, CapSysNice, CapSysResource, CapSysTime,
		CapSysPTrace, CapSysModule, CapSysBoot, CapSysRawIO, CapSysLOG,
		CapAuditWrite, CapAuditControl, CapNetBroadcast, CapMACAdmin, CapMACOverride,
		CapSETFCAP, CapWAKEALARM, CapBlockSuspend,
	}
}

func parseCapStatus(s string) (*CapabilitySet, error) {
	cs := &CapabilitySet{}
	for _, line := range strings.Split(s, "\n") {
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		val := strings.TrimSpace(parts[1])
		caps := parseCapHex(val)
		switch key {
		case "CapEff":
			cs.Effective = caps
		case "CapPrm":
			cs.Permitted = caps
		case "CapInh":
			cs.Inheritable = caps
		case "CapAmb":
			cs.Ambient = caps
		case "CapBnd":
			cs.Bounding = caps
		}
	}
	return cs, nil
}

func parseCapHex(s string) []Capability {
	v, err := strconv.ParseUint(strings.TrimSpace(s), 16, 64)
	if err != nil {
		return nil
	}
	var caps []Capability
	for i := Capability(0); i < 40; i++ {
		if v&(1<<uint(i)) != 0 {
			caps = append(caps, i)
		}
	}
	return caps
}

// ─────────────────────────────────────────────────────────────────────
// NamespaceManager (Linux only)
// ─────────────────────────────────────────────────────────────────────

type namespacesManager struct{}

func (n *namespacesManager) Available() bool   { return runtime.GOOS == "linux" }
func (n *namespacesManager) Unshare(types []NamespaceType) error {
	return fmt.Errorf("linux: namespaces not implemented in this build")
}
func (n *namespacesManager) SetID(uidMap, gidMap string) error {
	return fmt.Errorf("linux: namespaces not implemented in this build")
}
func (n *namespacesManager) Enter(pid int, types []NamespaceType) error {
	return fmt.Errorf("linux: namespaces not implemented in this build")
}
func (n *namespacesManager) Supported() []NamespaceType { return nil }

// ─────────────────────────────────────────────────────────────────────
// Helpers
// ─────────────────────────────────────────────────────────────────────

func readInt64File(path string) (int64, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
}
