package resource

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/omega-vps/protocol"
)

// CapacityState describes evidence, never exclusive ownership or a reservation.
type CapacityState string

const (
	CapacityMeasured  CapacityState = "measured"
	CapacityUnlimited CapacityState = "unlimited"
	CapacityUnknown   CapacityState = "unknown"
)

// CapacitySample is a ceiling sampled from the visible environment. Unlimited
// means no finite limit was observed in a completely readable visible hierarchy.
// For unknown samples, Value may retain a known upper bound; it is NOT an
// established effective capacity. A nil Value means no numeric bound was found.
type CapacitySample struct {
	Value       *int64                         `json:"value"`
	State       CapacityState                  `json:"state"`
	Sources     []string                       `json:"sources"`
	Issues      []string                       `json:"issues,omitempty"`
	Uncertainty []protocol.CapacityUncertainty `json:"uncertainty,omitempty"`
}

// EffectiveResources reports ceilings, not dedicated resources or guarantees of
// throughput/free memory. Measured is scoped to the visible mounts and sampled
// process affinity; callers must also consider Limitations and sample age.
type EffectiveResources struct {
	CPUMillicores        CapacitySample `json:"cpu_millicores"`
	MemoryTotalBytes     CapacitySample `json:"memory_total_bytes"`
	MemoryAvailableBytes CapacitySample `json:"memory_available_bytes"`
	AffinityCPUCount     CapacitySample `json:"affinity_cpu_count"`
	CPUQuotaMillicores   CapacitySample `json:"cpu_quota_millicores"`
	MemoryLimitBytes     CapacitySample `json:"memory_limit_bytes"`
	Limitations          []string       `json:"limitations"`
}

func measuredCapacity(value int64, source string) CapacitySample {
	return CapacitySample{Value: &value, State: CapacityMeasured, Sources: []string{source}}
}

func unknownCapacity(source, issue string) CapacitySample {
	sample := CapacitySample{Sources: []string{source}}
	sample.unknown(issue)
	return sample
}

func (s *CapacitySample) unknown(issue string) {
	s.uncertain(protocol.CapacityIncompleteSample, issue)
}

func (s *CapacitySample) uncertain(reason protocol.CapacityUncertainty, issue string) {
	s.State = CapacityUnknown
	s.Issues = append(s.Issues, issue)
	for _, existing := range s.Uncertainty {
		if existing == reason {
			return
		}
	}
	s.Uncertainty = append(s.Uncertainty, reason)
}

func (s *CapacitySample) bound(value int64) {
	if s.Value == nil || value < *s.Value {
		s.Value = &value
	}
	if s.State != CapacityUnknown {
		s.State = CapacityMeasured
	}
}

func measuredValue(s CapacitySample) int64 {
	if s.State == CapacityMeasured && s.Value != nil {
		return *s.Value
	}
	return 0
}

func memoryObservation(value uint64, source string) CapacitySample {
	if value > math.MaxInt64 {
		return unknownCapacity(source, "memory observation overflows int64")
	}
	return measuredCapacity(int64(value), source)
}

// readEffectiveResources is also the read-only acceptance seam: fixtures can
// supply proc/cgroup files and Linux acceptance tests can pass os.ReadFile.
func readEffectiveResources(goos string, readFile func(string) ([]byte, error), cpuCount int, hostTotal, hostAvailable CapacitySample) EffectiveResources {
	r := EffectiveResources{
		Limitations: []string{
			"Ceilings are shared, sampled bounds; unlimited quotas and affinity do not establish dedicated ownership.",
			"Only visible cgroup mounts/ancestors are inspected; a cgroup namespace may hide host ancestors even when its mount root is /.",
			"Affinity is sampled from /proc/self/status; differing thread affinity, threaded cgroups, and namespace-relative membership remapping are not fully resolved.",
			"Samples are not atomic or reservations; sibling usage and limits can change, and inventory is cached for its configured TTL.",
			"Swap fields remain host observations; swap, memory.high, CPU shares/weights, and external scheduler guarantees are not effective capacity measurements.",
		},
	}
	r.AffinityCPUCount = unknownCapacity("/proc/self/status", "Linux affinity not sampled")
	r.CPUQuotaMillicores = unknownCapacity("/proc/self/cgroup", "cgroup CPU hierarchy not resolved")
	r.MemoryLimitBytes = unknownCapacity("/proc/self/cgroup", "cgroup memory hierarchy not resolved")
	headroom := unknownCapacity("/proc/self/cgroup", "cgroup memory headroom not resolved")
	if goos == "linux" {
		r.AffinityCPUCount = readAffinity(readFile)
		membership, membershipErr := readFile("/proc/self/cgroup")
		mountinfo, mountErr := readFile("/proc/self/mountinfo")
		groups, groupErr := parseCgroupMembership(string(membership))
		mounts, parseMountErr := parseCgroupMounts(string(mountinfo))
		if err := errors.Join(membershipErr, mountErr, groupErr, parseMountErr); err != nil {
			r.CPUQuotaMillicores.unknown(err.Error())
			r.MemoryLimitBytes.unknown(err.Error())
			headroom.unknown(err.Error())
		} else {
			if view, err := resolveCgroup(groups, mounts, "cpu"); err != nil {
				r.CPUQuotaMillicores.unknown(err.Error())
			} else {
				r.CPUQuotaMillicores = readCPUQuota(readFile, view)
			}
			if view, err := resolveCgroup(groups, mounts, "memory"); err != nil {
				r.MemoryLimitBytes.unknown(err.Error())
			} else {
				r.MemoryLimitBytes, headroom = readMemoryLimits(readFile, view)
			}
			// Detect a visible migration/remount during the walk instead of mixing
			// measurements from different hierarchies into a measured result.
			membershipAfter, err1 := readFile("/proc/self/cgroup")
			mountinfoAfter, err2 := readFile("/proc/self/mountinfo")
			if err1 != nil || err2 != nil || !bytes.Equal(membership, membershipAfter) || !bytes.Equal(mountinfo, mountinfoAfter) {
				issue := "cgroup membership or mounts changed/unreadable during discovery"
				r.CPUQuotaMillicores.uncertain(protocol.CapacityHierarchyChanged, issue)
				r.MemoryLimitBytes.uncertain(protocol.CapacityHierarchyChanged, issue)
				headroom.uncertain(protocol.CapacityHierarchyChanged, issue)
				r.CPUQuotaMillicores.Value = nil
				r.MemoryLimitBytes.Value = nil
				headroom.Value = nil
			}
		}
	} else {
		r.Limitations = append(r.Limitations, "Effective limit discovery is implemented only for Linux; host observations are retained separately.")
		r.AffinityCPUCount.uncertain(protocol.CapacityUnsupported, "platform limit detection unsupported")
		r.CPUQuotaMillicores.uncertain(protocol.CapacityUnsupported, "platform limit detection unsupported")
		r.MemoryLimitBytes.uncertain(protocol.CapacityUnsupported, "platform limit detection unsupported")
		headroom.uncertain(protocol.CapacityUnsupported, "platform limit detection unsupported")
	}

	baseCPU := unknownCapacity("runtime.NumCPU", "invalid runtime CPU count")
	if cpuCount > 0 && uint64(cpuCount) <= uint64(math.MaxInt64/1000) {
		baseCPU = measuredCapacity(int64(cpuCount)*1000, "runtime.NumCPU")
	}
	affinity := cloneCapacitySample(r.AffinityCPUCount)
	if affinity.Value != nil {
		*affinity.Value *= 1000 // parseCPUList bounds this multiplication.
	}
	r.CPUMillicores = intersectCapacity(baseCPU, affinity, r.CPUQuotaMillicores)
	r.MemoryTotalBytes = intersectCapacity(hostTotal, r.MemoryLimitBytes)
	r.MemoryAvailableBytes = intersectCapacity(hostAvailable, r.MemoryTotalBytes, headroom)
	return r
}

func intersectCapacity(samples ...CapacitySample) CapacitySample {
	result := CapacitySample{State: CapacityUnlimited}
	for _, sample := range samples {
		result.Sources = append(result.Sources, sample.Sources...)
		result.Issues = append(result.Issues, sample.Issues...)
		result.Uncertainty = append(result.Uncertainty, sample.Uncertainty...)
		if sample.State == CapacityUnknown || sample.State == "" {
			result.State = CapacityUnknown
			if len(sample.Uncertainty) == 0 {
				result.Uncertainty = append(result.Uncertainty, protocol.CapacityIncompleteSample)
			}
		}
		if sample.Value != nil {
			result.bound(*sample.Value)
		}
	}
	return result
}

func readAffinity(readFile func(string) ([]byte, error)) CapacitySample {
	const source = "/proc/self/status"
	raw, err := readFile(source)
	if err != nil {
		return unknownCapacity(source, err.Error())
	}
	var value string
	found := false
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "Cpus_allowed_list:") {
			if found {
				return unknownCapacity(source, "duplicate Cpus_allowed_list")
			}
			found, value = true, strings.TrimSpace(strings.TrimPrefix(line, "Cpus_allowed_list:"))
		}
	}
	count, err := parseCPUList(value)
	if err != nil || !found {
		return unknownCapacity(source, "missing or invalid Cpus_allowed_list")
	}
	return measuredCapacity(count, source)
}

// Count interval unions without expanding CPU IDs into an attacker-sized map.
func parseCPUList(raw string) (int64, error) {
	var ranges [][2]int64
	for _, item := range strings.Split(strings.TrimSpace(raw), ",") {
		pair := strings.Split(item, "-")
		if len(pair) > 2 {
			return 0, fmt.Errorf("invalid CPU range %q", item)
		}
		lo, err := parseNonnegative(pair[0])
		if err != nil {
			return 0, err
		}
		hi := lo
		if len(pair) == 2 {
			hi, err = parseNonnegative(pair[1])
		}
		if err != nil || hi < lo {
			return 0, fmt.Errorf("invalid CPU range %q", item)
		}
		ranges = append(ranges, [2]int64{lo, hi})
	}
	sort.Slice(ranges, func(i, j int) bool { return ranges[i][0] < ranges[j][0] })
	count, last := int64(0), int64(-1)
	for _, interval := range ranges {
		lo, hi := interval[0], interval[1]
		if hi <= last {
			continue
		}
		if lo <= last {
			lo = last + 1
		}
		if hi-lo >= math.MaxInt64/1000-count {
			return 0, fmt.Errorf("CPU count overflows millicores")
		}
		count += hi - lo + 1
		last = hi
	}
	return count, nil
}

func parseNonnegative(raw string) (int64, error) {
	if raw == "" || strings.IndexFunc(raw, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return 0, fmt.Errorf("invalid nonnegative integer %q", raw)
	}
	return strconv.ParseInt(raw, 10, 64)
}

func parseCPUQuota(quota, period string, v2 bool) (int64, bool, error) {
	p, err := parseNonnegative(strings.TrimSpace(period))
	if err != nil || p == 0 {
		return 0, false, fmt.Errorf("invalid CPU period %q", period)
	}
	quota = strings.TrimSpace(quota)
	if (v2 && quota == "max") || (!v2 && quota == "-1") {
		return 0, false, nil
	}
	q, err := parseNonnegative(quota)
	if err != nil || q == 0 {
		return 0, false, fmt.Errorf("invalid CPU quota %q", quota)
	}
	// Floor fractions and saturate huge valid ratios without overflow.
	hi, lo := bits.Mul64(uint64(q), 1000)
	if hi >= uint64(p) {
		return math.MaxInt64, true, nil
	}
	value, _ := bits.Div64(hi, lo, uint64(p))
	if value > math.MaxInt64 {
		value = math.MaxInt64
	}
	return int64(value), true, nil
}

func parseMemoryLimit(raw string, v2 bool) (int64, bool, error) {
	raw = strings.TrimSpace(raw)
	if (v2 && raw == "max") || (!v2 && raw == "-1") {
		return 0, false, nil
	}
	value, err := parseNonnegative(raw)
	if err != nil {
		return 0, false, err
	}
	// v1 reads back PAGE_COUNTER_MAX * PAGE_SIZE for an unlimited limit.
	// Do not use a broad "large number" heuristic: large finite limits exist.
	pageSize := int64(os.Getpagesize())
	if !v2 && (value == math.MaxInt64 || value == math.MaxInt64-math.MaxInt64%pageSize) {
		return 0, false, nil
	}
	if !v2 && strconv.IntSize == 32 && (value == math.MaxInt32 || value == math.MaxInt32-math.MaxInt32%pageSize) {
		return 0, false, fmt.Errorf("v1 memory sentinel is ambiguous with a 32-bit process on a 64-bit kernel")
	}
	return value, true, nil
}

type cgroupMount struct {
	root, mountpoint string
	v2               bool
	controllers      map[string]bool
}

type cgroupView struct {
	cgroupMount
	ancestors []string // leaf first, mountpoint last
}

func cgroupPath(raw string) (string, error) {
	if !strings.HasPrefix(raw, "/") || strings.ContainsRune(raw, '\x00') {
		return "", fmt.Errorf("invalid absolute cgroup path %q", raw)
	}
	for _, part := range strings.Split(raw, "/") {
		if part == ".." || part == "." {
			return "", fmt.Errorf("unresolved namespace/traversal in cgroup path %q", raw)
		}
	}
	return path.Clean(raw), nil
}

func parseCgroupMembership(raw string) (map[string]string, error) {
	groups := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSuffix(raw, "\n"), "\n") {
		fields := strings.SplitN(line, ":", 3)
		if len(fields) != 3 {
			return nil, fmt.Errorf("invalid cgroup membership")
		}
		id, err := parseNonnegative(fields[0])
		if err != nil || (id == 0) != (fields[1] == "") {
			return nil, fmt.Errorf("invalid cgroup hierarchy ID/controllers")
		}
		group, err := cgroupPath(fields[2])
		if err != nil {
			return nil, err
		}
		for _, controller := range strings.Split(fields[1], ",") {
			if _, exists := groups[controller]; exists {
				return nil, fmt.Errorf("duplicate cgroup controller %q", controller)
			}
			groups[controller] = group
		}
	}
	return groups, nil
}

func unescapeMountPath(raw string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			b.WriteByte(raw[i])
			continue
		}
		if i+3 >= len(raw) {
			return "", fmt.Errorf("truncated mountinfo escape")
		}
		switch raw[i+1 : i+4] {
		case "040":
			b.WriteByte(' ')
		case "011":
			b.WriteByte('\t')
		case "012":
			b.WriteByte('\n')
		case "134":
			b.WriteByte('\\')
		default:
			return "", fmt.Errorf("invalid mountinfo escape")
		}
		i += 3
	}
	return cgroupPath(b.String())
}

func parseCgroupMounts(raw string) ([]cgroupMount, error) {
	var mounts []cgroupMount
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		parts := strings.SplitN(line, " - ", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid mountinfo separator")
		}
		before, after := strings.Fields(parts[0]), strings.Fields(parts[1])
		if len(before) < 6 || len(after) < 3 {
			return nil, fmt.Errorf("truncated mountinfo entry")
		}
		if after[0] != "cgroup" && after[0] != "cgroup2" {
			continue
		}
		root, err := unescapeMountPath(before[3])
		if err != nil {
			return nil, err
		}
		mountpoint, err := unescapeMountPath(before[4])
		if err != nil {
			return nil, err
		}
		mount := cgroupMount{root: root, mountpoint: mountpoint, v2: after[0] == "cgroup2", controllers: make(map[string]bool)}
		for _, controller := range strings.Split(after[2], ",") {
			mount.controllers[controller] = true
		}
		mounts = append(mounts, mount)
	}
	return mounts, nil
}

func withinCgroup(child, parent string) bool {
	return child == parent || parent == "/" || strings.HasPrefix(child, parent+"/")
}

func visibleAncestors(leaf, mountpoint string) ([]string, error) {
	var err error
	leaf, err = cgroupPath(leaf)
	if err != nil {
		return nil, err
	}
	mountpoint, err = cgroupPath(mountpoint)
	if err != nil {
		return nil, err
	}
	if !withinCgroup(leaf, mountpoint) {
		return nil, fmt.Errorf("cgroup path is outside visible mount")
	}
	var ancestors []string
	for current := leaf; ; current = path.Dir(current) {
		ancestors = append(ancestors, current)
		if current == mountpoint {
			return ancestors, nil
		}
		if current == "/" {
			return nil, fmt.Errorf("cgroup mount boundary not reached")
		}
	}
}

func resolveCgroup(groups map[string]string, mounts []cgroupMount, controller string) (cgroupView, error) {
	group, v1 := groups[controller]
	if !v1 {
		var exists bool
		group, exists = groups[""]
		if !exists {
			return cgroupView{}, fmt.Errorf("%s cgroup membership unavailable", controller)
		}
	}
	var chosen *cgroupMount
	for i := range mounts {
		mount := &mounts[i]
		if mount.v2 == v1 || (!mount.v2 && !mount.controllers[controller]) || !withinCgroup(group, mount.root) {
			continue
		}
		// Prefer the broadest matching mount so visible ancestor restrictions
		// are not lost to a more specific bind mount of the same hierarchy.
		if chosen == nil || len(mount.root) < len(chosen.root) {
			chosen = mount
		}
	}
	if chosen == nil {
		return cgroupView{}, fmt.Errorf("%s membership cannot be resolved through visible mount roots", controller)
	}
	relative := strings.TrimPrefix(strings.TrimPrefix(group, chosen.root), "/")
	leaf := path.Join(chosen.mountpoint, relative)
	ancestors, err := visibleAncestors(leaf, chosen.mountpoint)
	return cgroupView{cgroupMount: *chosen, ancestors: ancestors}, err
}

func hierarchySample(view cgroupView) CapacitySample {
	sample := CapacitySample{State: CapacityUnlimited, Sources: []string{"/proc/self/cgroup", "/proc/self/mountinfo"}}
	if view.root != "/" {
		sample.uncertain(protocol.CapacityHiddenAncestors, fmt.Sprintf("ancestors above cgroup mount root %q are hidden", view.root))
	}
	return sample
}

func readCPUQuota(readFile func(string) ([]byte, error), view cgroupView) CapacitySample {
	sample := hierarchySample(view)
	for _, dir := range view.ancestors {
		name := "cpu.cfs_quota_us"
		if view.v2 {
			name = "cpu.max"
		}
		source := path.Join(dir, name)
		sample.Sources = append(sample.Sources, source)
		raw, err := readFile(source)
		if errors.Is(err, os.ErrNotExist) && dir == view.mountpoint && view.root == "/" {
			continue // The hierarchy root has no quota interface.
		}
		if err != nil {
			sample.unknown(source + ": " + err.Error())
			continue
		}
		quota, period := string(raw), ""
		if view.v2 {
			fields := strings.Fields(quota)
			if len(fields) != 2 {
				sample.unknown(source + ": invalid cpu.max")
				continue
			}
			quota, period = fields[0], fields[1]
		} else {
			periodSource := path.Join(dir, "cpu.cfs_period_us")
			sample.Sources = append(sample.Sources, periodSource)
			rawPeriod, readErr := readFile(periodSource)
			if readErr != nil {
				sample.unknown(periodSource + ": " + readErr.Error())
				continue
			}
			period = string(rawPeriod)
		}
		value, limited, err := parseCPUQuota(quota, period, view.v2)
		if err != nil {
			sample.unknown(source + ": " + err.Error())
		} else if limited {
			sample.bound(value)
		}
	}
	return sample
}

func readMemoryLimits(readFile func(string) ([]byte, error), view cgroupView) (CapacitySample, CapacitySample) {
	limit, headroom := hierarchySample(view), hierarchySample(view)
	for i, dir := range view.ancestors {
		if !view.v2 && i > 0 {
			// v1 parent limits cover descendants only with hierarchy accounting.
			source := path.Join(dir, "memory.use_hierarchy")
			limit.Sources = append(limit.Sources, source)
			headroom.Sources = append(headroom.Sources, source)
			raw, err := readFile(source)
			flag := strings.TrimSpace(string(raw))
			if err != nil || (flag != "0" && flag != "1") {
				limit.unknown(source + ": hierarchy accounting unreadable/invalid")
				headroom.unknown(source + ": hierarchy accounting unreadable/invalid")
				continue
			}
			if flag == "0" {
				continue
			}
		}
		limitName, usageName := "memory.limit_in_bytes", "memory.usage_in_bytes"
		if view.v2 {
			limitName, usageName = "memory.max", "memory.current"
		}
		source := path.Join(dir, limitName)
		limit.Sources = append(limit.Sources, source)
		headroom.Sources = append(headroom.Sources, source)
		raw, err := readFile(source)
		if errors.Is(err, os.ErrNotExist) && dir == view.mountpoint && view.root == "/" {
			continue // The hierarchy root has no memory limit interface.
		}
		if err != nil {
			limit.unknown(source + ": " + err.Error())
			headroom.unknown(source + ": " + err.Error())
			continue
		}
		value, limited, err := parseMemoryLimit(string(raw), view.v2)
		if err != nil {
			limit.unknown(source + ": " + err.Error())
			headroom.unknown(source + ": " + err.Error())
			continue
		}
		if !limited {
			continue
		}
		limit.bound(value)
		usageSource := path.Join(dir, usageName)
		headroom.Sources = append(headroom.Sources, usageSource)
		rawUsage, err := readFile(usageSource)
		usage, parseErr := parseNonnegative(strings.TrimSpace(string(rawUsage)))
		if err != nil || parseErr != nil {
			headroom.unknown(usageSource + ": usage unreadable/invalid")
			continue
		}
		headroom.bound(max(int64(0), value-usage))
	}
	return limit, headroom
}

func cloneCapacitySample(s CapacitySample) CapacitySample {
	if s.Value != nil {
		value := *s.Value
		s.Value = &value
	}
	s.Sources = append([]string(nil), s.Sources...)
	s.Issues = append([]string(nil), s.Issues...)
	s.Uncertainty = append([]protocol.CapacityUncertainty(nil), s.Uncertainty...)
	return s
}

func cloneEffectiveResources(r EffectiveResources) EffectiveResources {
	r.CPUMillicores = cloneCapacitySample(r.CPUMillicores)
	r.MemoryTotalBytes = cloneCapacitySample(r.MemoryTotalBytes)
	r.MemoryAvailableBytes = cloneCapacitySample(r.MemoryAvailableBytes)
	r.AffinityCPUCount = cloneCapacitySample(r.AffinityCPUCount)
	r.CPUQuotaMillicores = cloneCapacitySample(r.CPUQuotaMillicores)
	r.MemoryLimitBytes = cloneCapacitySample(r.MemoryLimitBytes)
	r.Limitations = append([]string(nil), r.Limitations...)
	return r
}
