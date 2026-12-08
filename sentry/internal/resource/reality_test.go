package resource

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"os"
	"path"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/omega-vps/protocol"
)

type realityFiles map[string]string

func (f realityFiles) read(name string) ([]byte, error) {
	if value, ok := f[name]; ok {
		return []byte(value), nil
	}
	return nil, &os.PathError{Op: "read", Path: name, Err: os.ErrNotExist}
}

func realityV2Files() realityFiles {
	return realityFiles{
		"/proc/self/status":                  "Name:\tsentry\nCpus_allowed_list:\t0-11\n",
		"/proc/self/cgroup":                  "0::/pool/job\n",
		"/proc/self/mountinfo":               "29 1 0:26 / /sys/fs/cgroup ro,nosuid shared:1 - cgroup2 cgroup rw\n",
		"/sys/fs/cgroup/pool/job/cpu.max":    "max 100000\n",
		"/sys/fs/cgroup/pool/cpu.max":        "max 100000\n",
		"/sys/fs/cgroup/pool/job/memory.max": "max\n",
		"/sys/fs/cgroup/pool/memory.max":     "max\n",
	}
}

func realityRead(files realityFiles) EffectiveResources {
	return readEffectiveResources("linux", files.read, 24,
		measuredCapacity(8<<30, "host-total"), measuredCapacity(7<<30, "host-available"))
}

func realityWantSample(t *testing.T, got CapacitySample, state CapacityState, value *int64) {
	t.Helper()
	if got.State != state || !reflect.DeepEqual(got.Value, value) {
		t.Fatalf("sample = %+v (value %v), want state %s, value %v", got, got.Value, state, value)
	}
}

func realityInt(value int64) *int64 { return &value }

func TestRealityCPUQuotaParsing(t *testing.T) {
	tests := []struct {
		quota, period string
		v2            bool
		value         int64
		limited, bad  bool
	}{
		{"max", "100000", true, 0, false, false},
		{"-1", "100000", false, 0, false, false},
		{"150000", "100000", true, 1500, true, false},
		{"50000", "100000", false, 500, true, false},
		{"1", "3", true, 333, true, false},
		{"1", "1000000", true, 0, true, false},
		{"9223372036854775807", "1", true, math.MaxInt64, true, false},
		{"max", "0", true, 0, false, true},
		{"max", "bad", true, 0, false, true},
		{"-1", "100000", true, 0, false, true},
		{"max", "100000", false, 0, false, true},
		{"0", "100000", true, 0, false, true},
		{"-2", "100000", false, 0, false, true},
		{"+1", "100000", true, 0, false, true},
		{"1 2", "100000", true, 0, false, true},
		{"9223372036854775808", "1", true, 0, false, true},
		{"", "100000", true, 0, false, true},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%t/%s/%s", tt.v2, tt.quota, tt.period), func(t *testing.T) {
			value, limited, err := parseCPUQuota(tt.quota, tt.period, tt.v2)
			if (err != nil) != tt.bad || value != tt.value || limited != tt.limited {
				t.Fatalf("got (%d, %t, %v), want (%d, %t), bad=%t", value, limited, err, tt.value, tt.limited, tt.bad)
			}
		})
	}
}

func TestRealityGeneratedQuotaBoundaries(t *testing.T) {
	// An arbitrary-precision oracle checks floor/saturation at multiplication
	// and division boundaries, including quotas smaller than one millicore.
	values := []int64{1, 2, 3, 999, 1000, 1001, 99999, 100000, math.MaxInt64 / 1000, math.MaxInt64/1000 + 1, math.MaxInt64 - 1, math.MaxInt64}
	for _, quota := range values {
		for _, period := range values {
			want := new(big.Int).Mul(big.NewInt(quota), big.NewInt(1000))
			want.Quo(want, big.NewInt(period))
			if want.Cmp(big.NewInt(math.MaxInt64)) > 0 {
				want.SetInt64(math.MaxInt64)
			}
			for _, v2 := range []bool{false, true} {
				got, limited, err := parseCPUQuota(strconv.FormatInt(quota, 10), strconv.FormatInt(period, 10), v2)
				if err != nil || !limited || got != want.Int64() {
					t.Fatalf("v2=%t quota=%d period=%d: (%d,%t,%v), want %s", v2, quota, period, got, limited, err, want)
				}
			}
		}
	}
}

func TestRealityMemoryLimitParsing(t *testing.T) {
	sentinel := int64(math.MaxInt64 - math.MaxInt64%int64(os.Getpagesize()))
	tests := []struct {
		raw          string
		v2           bool
		value        int64
		limited, bad bool
	}{
		{"max\n", true, 0, false, false},
		{"-1", false, 0, false, false},
		{strconv.FormatInt(sentinel, 10), false, 0, false, false},
		{strconv.FormatInt(sentinel-1, 10), false, sentinel - 1, true, false},
		{strconv.FormatInt(sentinel, 10), true, sentinel, true, false},
		{"0", true, 0, true, false},
		{"0", false, 0, true, false},
		{"1073741824", false, 1 << 30, true, false},
		{"max", false, 0, false, true},
		{"-1", true, 0, false, true},
		{"-2", false, 0, false, true},
		{"+1", true, 0, false, true},
		{"1 2", true, 0, false, true},
		{"9223372036854775808", true, 0, false, true},
		{"", true, 0, false, true},
	}
	for _, tt := range tests {
		value, limited, err := parseMemoryLimit(tt.raw, tt.v2)
		if (err != nil) != tt.bad || value != tt.value || limited != tt.limited {
			t.Errorf("%q v2=%t: (%d,%t,%v), want (%d,%t), bad=%t", tt.raw, tt.v2, value, limited, err, tt.value, tt.limited, tt.bad)
		}
	}
	if strconv.IntSize == 32 {
		sentinel32 := int64(math.MaxInt32 - math.MaxInt32%int64(os.Getpagesize()))
		if _, _, err := parseMemoryLimit(strconv.FormatInt(sentinel32, 10), false); err == nil {
			t.Fatal("ambiguous 32-bit kernel sentinel became a known limit")
		}
	}
}

func TestRealityCPUListParsing(t *testing.T) {
	for raw, want := range map[string]int64{"0": 1, "0-11\n": 12, "0-2,4,7-8": 6, "3,0-4,2-6": 7, "0-2147483647": 2147483648} {
		got, err := parseCPUList(raw)
		if err != nil || got != want {
			t.Errorf("%q: (%d,%v), want %d", raw, got, err, want)
		}
	}
	for _, raw := range []string{"", "-1", "1-0", "1-", "1--2", "0,,1", "0-2,", "+1", "1 2", "9223372036854775808", "0-9223372036854775807"} {
		if _, err := parseCPUList(raw); err == nil {
			t.Errorf("accepted invalid CPU list %q", raw)
		}
	}
	for count := int64(1); count <= 128; count++ {
		raw := fmt.Sprintf("0-%d,%d-%d", count-1, count/2, count-1)
		if got, err := parseCPUList(raw); err != nil || got != count {
			t.Fatalf("generated overlapping list %s: (%d,%v), want %d", raw, got, err, count)
		}
	}
}

func TestRealityMountRootsAndControllers(t *testing.T) {
	const member = "/kubepods/burstable/pod123/container123"
	groups, err := parseCgroupMembership("4:cpu,cpuacct:" + member + "\n5:memory:" + member + "\n0::/unified/job\n")
	if err != nil {
		t.Fatal(err)
	}
	mounts, err := parseCgroupMounts("30 1 0:27 /kubepods/burstable /sys/fs/cgroup/cpu,cpuacct ro - cgroup cgroup rw,cpu,cpuacct\n" +
		"31 1 0:28 /kubepods/burstable/pod123 /sys/fs/cgroup/memory ro - cgroup cgroup rw,memory\n" +
		"32 1 0:29 / /sys/fs/cgroup/unified ro - cgroup2 cgroup rw\n")
	if err != nil {
		t.Fatal(err)
	}
	for controller, want := range map[string][]string{
		"cpu":    {"/sys/fs/cgroup/cpu,cpuacct/pod123/container123", "/sys/fs/cgroup/cpu,cpuacct/pod123", "/sys/fs/cgroup/cpu,cpuacct"},
		"memory": {"/sys/fs/cgroup/memory/container123", "/sys/fs/cgroup/memory"},
	} {
		view, err := resolveCgroup(groups, mounts, controller)
		if err != nil || view.v2 || !reflect.DeepEqual(view.ancestors, want) {
			t.Fatalf("%s resolution = %+v, %v; want %v", controller, view, err, want)
		}
		if sample := hierarchySample(view); sample.State != CapacityUnknown {
			t.Fatalf("hidden ancestors became %s", sample.State)
		}
	}
	// Root == membership maps to the mountpoint, without repeating the path.
	view, err := resolveCgroup(map[string]string{"memory": "/kubepods/burstable/pod123"}, mounts, "memory")
	if err != nil || !reflect.DeepEqual(view.ancestors, []string{"/sys/fs/cgroup/memory"}) {
		t.Fatalf("mount root membership: %+v, %v", view, err)
	}
	// A broader mount exposes ancestors that a subtree bind mount would hide.
	mounts = append(mounts, cgroupMount{root: "/", mountpoint: "/full", controllers: map[string]bool{"memory": true}})
	view, err = resolveCgroup(groups, mounts, "memory")
	if err != nil || view.root != "/" || view.ancestors[0] != "/full"+member {
		t.Fatalf("broadest mount: %+v, %v", view, err)
	}
}

func TestRealityEscapedMountsAndInvalidBoundaries(t *testing.T) {
	mounts, err := parseCgroupMounts("1 0 0:1 /team\\040x /cg\\040space rw - cgroup2 none rw\n")
	if err != nil {
		t.Fatal(err)
	}
	view, err := resolveCgroup(map[string]string{"": "/team x/job:one"}, mounts, "cpu")
	if err != nil || !reflect.DeepEqual(view.ancestors, []string{"/cg space/job:one", "/cg space"}) {
		t.Fatalf("escaped mount/colon path: %+v, %v", view, err)
	}
	for _, group := range []string{"/team xyz/job", "/"} {
		if _, err := resolveCgroup(map[string]string{"": group}, mounts, "cpu"); err == nil {
			t.Errorf("guessed an unresolved namespace/prefix mapping for %q", group)
		}
	}
	for _, raw := range []string{"", "bad", "0::relative", "0::/../escape", "0::/a\n0::/b", "2:cpu:/a\n3:cpu:/b", "1::/a", "0:cpu:/a", "0::/a\x00b"} {
		if _, err := parseCgroupMembership(raw); err == nil {
			t.Errorf("accepted invalid membership %q", raw)
		}
	}
	for _, raw := range []string{"", "1 0 0:1 / /cg rw", "1 0 - cgroup2 none rw", "1 0 0:1 / /cg\\999 rw - cgroup2 none rw", "1 0 0:1 /../bad /cg rw - cgroup2 none rw"} {
		if _, err := parseCgroupMounts(raw); err == nil {
			t.Errorf("accepted invalid mountinfo %q", raw)
		}
	}
	for _, leaf := range []string{"/cg-other/job", "/cg/../escape", "relative"} {
		if _, err := visibleAncestors(leaf, "/cg"); err == nil {
			t.Errorf("accepted out-of-mount ancestor %q", leaf)
		}
	}
}

func TestRealityV2AncestorCapacityAndHeadroom(t *testing.T) {
	files := realityV2Files()
	files["/sys/fs/cgroup/pool/cpu.max"] = "150000 100000"
	files["/sys/fs/cgroup/pool/job/memory.max"] = "2048"
	files["/sys/fs/cgroup/pool/job/memory.current"] = "1900"
	files["/sys/fs/cgroup/pool/memory.max"] = "1024"
	files["/sys/fs/cgroup/pool/memory.current"] = "896"
	r := realityRead(files)
	realityWantSample(t, r.CPUMillicores, CapacityMeasured, realityInt(1500))
	realityWantSample(t, r.MemoryTotalBytes, CapacityMeasured, realityInt(1024))
	realityWantSample(t, r.MemoryAvailableBytes, CapacityMeasured, realityInt(128))
	files["/sys/fs/cgroup/pool/memory.current"] = "1100"
	r = realityRead(files)
	realityWantSample(t, r.MemoryAvailableBytes, CapacityMeasured, realityInt(0))
	files["/sys/fs/cgroup/pool/job/cpu.max"] = "1 1000000"
	r = realityRead(files)
	realityWantSample(t, r.CPUMillicores, CapacityMeasured, realityInt(0))
	if measuredValue(r.CPUMillicores)/1000 != 0 {
		t.Fatal("sub-core quota was rounded up to a schedulable whole core")
	}
}

func TestRealityGeneratedAncestorMinima(t *testing.T) {
	for depth := 1; depth <= 8; depth++ {
		group := "/" + strings.TrimSuffix(strings.Repeat("level/", depth), "/")
		for tight := 0; tight < depth; tight++ {
			files := realityV2Files()
			files["/proc/self/cgroup"] = "0::" + group + "\n"
			ancestors, err := visibleAncestors("/sys/fs/cgroup"+group, "/sys/fs/cgroup")
			if err != nil || len(ancestors) != depth+1 {
				t.Fatalf("depth %d ancestors: %v, %v", depth, ancestors, err)
			}
			for i, dir := range ancestors[:depth] {
				files[path.Join(dir, "cpu.max")] = "max 100000"
				files[path.Join(dir, "memory.max")] = "max"
				if i == tight {
					files[path.Join(dir, "cpu.max")] = "75000 100000"
					files[path.Join(dir, "memory.max")] = "4096"
					files[path.Join(dir, "memory.current")] = "4000"
				}
			}
			r := realityRead(files)
			realityWantSample(t, r.CPUMillicores, CapacityMeasured, realityInt(750))
			realityWantSample(t, r.MemoryTotalBytes, CapacityMeasured, realityInt(4096))
			realityWantSample(t, r.MemoryAvailableBytes, CapacityMeasured, realityInt(96))
		}
	}
}

func TestRealityUnlimitedIsNotDedicated(t *testing.T) {
	r := realityRead(realityV2Files())
	realityWantSample(t, r.CPUQuotaMillicores, CapacityUnlimited, nil)
	realityWantSample(t, r.MemoryLimitBytes, CapacityUnlimited, nil)
	realityWantSample(t, r.CPUMillicores, CapacityMeasured, realityInt(12000))
	realityWantSample(t, r.MemoryTotalBytes, CapacityMeasured, realityInt(8<<30))
	realityWantSample(t, r.MemoryAvailableBytes, CapacityMeasured, realityInt(7<<30))
	if !strings.Contains(strings.Join(r.Limitations, " "), "do not establish dedicated ownership") {
		t.Fatal("missing ownership/detection limitation")
	}
	// Host observations are ceilings as well; never exceed them.
	r = readEffectiveResources("linux", realityV2Files().read, 2, measuredCapacity(4096, "host"), measuredCapacity(1024, "host"))
	realityWantSample(t, r.CPUMillicores, CapacityMeasured, realityInt(2000))
	realityWantSample(t, r.MemoryAvailableBytes, CapacityMeasured, realityInt(1024))
}

func realityV1Files(root string) realityFiles {
	group := root + "/pool/job"
	if root == "/" {
		group = "/pool/job"
	}
	return realityFiles{
		"/proc/self/status":                         "Cpus_allowed_list:\t0-3\n",
		"/proc/self/cgroup":                         "4:cpu,cpuacct:" + group + "\n5:memory:" + group + "\n",
		"/proc/self/mountinfo":                      "30 1 0:27 " + root + " /cg/cpu ro - cgroup cgroup rw,cpu,cpuacct\n31 1 0:28 " + root + " /cg/memory ro - cgroup cgroup rw,memory\n",
		"/cg/cpu/pool/job/cpu.cfs_quota_us":         "-1",
		"/cg/cpu/pool/job/cpu.cfs_period_us":        "100000",
		"/cg/cpu/pool/cpu.cfs_quota_us":             "75000",
		"/cg/cpu/pool/cpu.cfs_period_us":            "100000",
		"/cg/memory/pool/job/memory.limit_in_bytes": "4096",
		"/cg/memory/pool/job/memory.usage_in_bytes": "1024",
		"/cg/memory/pool/memory.use_hierarchy":      "1",
		"/cg/memory/pool/memory.limit_in_bytes":     "2048",
		"/cg/memory/pool/memory.usage_in_bytes":     "1800",
		"/cg/memory/memory.use_hierarchy":           "0",
	}
}

func TestRealityV1AncestorAccounting(t *testing.T) {
	files := realityV1Files("/")
	r := realityRead(files)
	realityWantSample(t, r.CPUMillicores, CapacityMeasured, realityInt(750))
	realityWantSample(t, r.MemoryTotalBytes, CapacityMeasured, realityInt(2048))
	realityWantSample(t, r.MemoryAvailableBytes, CapacityMeasured, realityInt(248))
	files["/cg/memory/pool/memory.use_hierarchy"] = "0"
	r = realityRead(files)
	realityWantSample(t, r.MemoryTotalBytes, CapacityMeasured, realityInt(4096))
	realityWantSample(t, r.MemoryAvailableBytes, CapacityMeasured, realityInt(3072))
	delete(files, "/cg/memory/pool/memory.use_hierarchy")
	r = realityRead(files)
	realityWantSample(t, r.MemoryTotalBytes, CapacityUnknown, realityInt(4096))
	if measuredValue(r.MemoryTotalBytes) != 0 {
		t.Fatal("partial v1 accounting advertised legacy scheduling capacity")
	}
}

func TestRealityV1UnlimitedAndMissingPeriod(t *testing.T) {
	files := realityV1Files("/")
	files["/cg/cpu/pool/cpu.cfs_quota_us"] = "-1"
	sentinel := strconv.FormatInt(math.MaxInt64-math.MaxInt64%int64(os.Getpagesize()), 10)
	files["/cg/memory/pool/job/memory.limit_in_bytes"] = sentinel
	files["/cg/memory/pool/memory.limit_in_bytes"] = sentinel
	r := realityRead(files)
	realityWantSample(t, r.CPUQuotaMillicores, CapacityUnlimited, nil)
	realityWantSample(t, r.MemoryLimitBytes, CapacityUnlimited, nil)
	realityWantSample(t, r.CPUMillicores, CapacityMeasured, realityInt(4000))
	realityWantSample(t, r.MemoryTotalBytes, CapacityMeasured, realityInt(8<<30))
	// Even an unlimited quota needs a readable, valid period to establish
	// that the visible CPU hierarchy was completely sampled.
	delete(files, "/cg/cpu/pool/job/cpu.cfs_period_us")
	r = realityRead(files)
	realityWantSample(t, r.CPUQuotaMillicores, CapacityUnknown, nil)
	realityWantSample(t, r.CPUMillicores, CapacityUnknown, realityInt(4000))
}

func TestRealityV1KubernetesHiddenAncestors(t *testing.T) {
	const membership = "/kubepods/burstable/pod123/container123"
	// The cluster probe resolves a container-root mount directly to its
	// mountpoint. A 16-GiB memory limit exceeds this peer's proc MemTotal.
	const hostTotal = int64(16096240 * 1024)
	const hostAvailable = int64(14343732 * 1024)
	const memoryLimit = int64(17179869184)
	const memoryUsage = int64(11260796928)
	files := realityFiles{
		"/proc/self/status":                            "Cpus_allowed_list:\t0-1\n",
		"/proc/self/cgroup":                            "4:cpu,cpuacct:" + membership + "\n5:memory:" + membership + "\n",
		"/proc/self/mountinfo":                         "30 1 0:27 " + membership + " /sys/fs/cgroup/cpu,cpuacct ro - cgroup cgroup rw,cpu,cpuacct\n31 1 0:28 " + membership + " /sys/fs/cgroup/memory ro - cgroup cgroup rw,memory\n",
		"/sys/fs/cgroup/cpu,cpuacct/cpu.cfs_quota_us":  "200000",
		"/sys/fs/cgroup/cpu,cpuacct/cpu.cfs_period_us": "100000",
		"/sys/fs/cgroup/memory/memory.limit_in_bytes":  "17179869184",
		"/sys/fs/cgroup/memory/memory.usage_in_bytes":  "11260796928",
	}
	var reads []string
	readFile := func(name string) ([]byte, error) {
		reads = append(reads, name)
		return files.read(name)
	}
	r := readEffectiveResources("linux", readFile, 24, measuredCapacity(hostTotal, "host"), measuredCapacity(hostAvailable, "host"))
	realityWantSample(t, r.CPUQuotaMillicores, CapacityUnknown, realityInt(2000))
	realityWantSample(t, r.CPUMillicores, CapacityUnknown, realityInt(2000))
	realityWantSample(t, r.MemoryLimitBytes, CapacityUnknown, realityInt(memoryLimit))
	realityWantSample(t, r.MemoryTotalBytes, CapacityUnknown, realityInt(hostTotal))
	realityWantSample(t, r.MemoryAvailableBytes, CapacityUnknown, realityInt(memoryLimit-memoryUsage))
	if !strings.Contains(strings.Join(r.CPUQuotaMillicores.Issues, " "), "hidden") {
		t.Fatal("hidden ancestor limitation missing")
	}
	if measuredValue(r.CPUMillicores) != 0 || measuredValue(r.MemoryTotalBytes) != 0 || measuredValue(r.MemoryAvailableBytes) != 0 {
		t.Fatal("partial hierarchy was advertised as measured scheduling capacity")
	}
	for _, name := range reads {
		if strings.HasPrefix(name, "/sys/fs/cgroup/") && strings.Contains(name, "/kubepods/") {
			t.Fatalf("used naive full membership path instead of mount root mapping: %s", name)
		}
	}
}

func TestRealityPartialSamplesRemainUnknown(t *testing.T) {
	for _, missing := range []string{"/proc/self/status", "/proc/self/cgroup", "/proc/self/mountinfo", "/sys/fs/cgroup/pool/job/cpu.max", "/sys/fs/cgroup/pool/cpu.max"} {
		t.Run(missing, func(t *testing.T) {
			files := realityV2Files()
			files["/sys/fs/cgroup/pool/job/cpu.max"] = "50000 100000"
			delete(files, missing)
			r := realityRead(files)
			if r.CPUMillicores.State != CapacityUnknown || measuredValue(r.CPUMillicores) != 0 || len(r.CPUMillicores.Issues) == 0 {
				t.Fatalf("partial CPU sample became scheduling capacity: %+v", r.CPUMillicores)
			}
		})
	}
	for _, invalid := range []string{"max 0", "max", "0 100000", "max 100000 extra"} {
		files := realityV2Files()
		files["/sys/fs/cgroup/pool/job/cpu.max"] = invalid
		if r := realityRead(files); r.CPUMillicores.State != CapacityUnknown {
			t.Errorf("invalid cpu.max %q became %+v", invalid, r.CPUMillicores)
		}
	}
	files := realityV2Files()
	files["/sys/fs/cgroup/pool/job/memory.max"] = "4096"
	// A readable limit with unreadable usage establishes total, not headroom.
	r := realityRead(files)
	realityWantSample(t, r.MemoryTotalBytes, CapacityMeasured, realityInt(4096))
	if r.MemoryAvailableBytes.State != CapacityUnknown {
		t.Fatalf("missing usage became measured availability: %+v", r.MemoryAvailableBytes)
	}
	files["/sys/fs/cgroup/pool/job/memory.current"] = "1000"
	delete(files, "/sys/fs/cgroup/pool/memory.max")
	r = realityRead(files)
	realityWantSample(t, r.MemoryTotalBytes, CapacityUnknown, realityInt(4096))
	// Permission failures at the root are not an absent root-only interface.
	readFile := func(name string) ([]byte, error) {
		if name == "/sys/fs/cgroup/cpu.max" || name == "/sys/fs/cgroup/memory.max" {
			return nil, &os.PathError{Op: "read", Path: name, Err: os.ErrPermission}
		}
		return realityV2Files().read(name)
	}
	r = readEffectiveResources("linux", readFile, 24, measuredCapacity(8<<30, "host"), measuredCapacity(7<<30, "host"))
	if r.CPUMillicores.State != CapacityUnknown || r.MemoryTotalBytes.State != CapacityUnknown {
		t.Fatalf("unreadable root became unlimited: %+v", r)
	}
}

func TestRealityUnknownHostAndUnsupportedPlatform(t *testing.T) {
	r := readEffectiveResources("linux", realityV2Files().read, 24, unknownCapacity("host", "failed"), measuredCapacity(4096, "host"))
	if r.MemoryTotalBytes.State != CapacityUnknown || r.MemoryAvailableBytes.State != CapacityUnknown {
		t.Fatalf("unknown host memory became measured: %+v", r)
	}
	r = readEffectiveResources("windows", func(string) ([]byte, error) {
		t.Fatal("unsupported platform attempted Linux proc reads")
		return nil, nil
	}, 8, measuredCapacity(8192, "host"), measuredCapacity(4096, "host"))
	if r.CPUMillicores.State != CapacityUnknown || r.MemoryTotalBytes.State != CapacityUnknown || r.MemoryAvailableBytes.State != CapacityUnknown {
		t.Fatalf("unsupported platform advertised measured effective capacity: %+v", r)
	}
	unsupportedEnvelope := (&Inventory{AtUnixMS: 1700000000000, Effective: r}).CapacityEnvelope()
	if _, ok := unsupportedEnvelope.BestEffortCPU(); ok {
		t.Fatal("unsupported observation became a usable visible bound")
	}
	if _, ok := unsupportedEnvelope.BestEffortMemoryAvailable(); ok {
		t.Fatal("unsupported observation became usable headroom")
	}
	if sample := memoryObservation(math.MaxUint64, "host"); sample.State != CapacityUnknown || sample.Value != nil {
		t.Fatalf("overflowing host memory observation: %+v", sample)
	}
}

func TestRealityMigrationInvalidatesSamples(t *testing.T) {
	for _, changed := range []string{"/proc/self/cgroup", "/proc/self/mountinfo"} {
		files := realityV2Files()
		reads := 0
		readFile := func(name string) ([]byte, error) {
			if name == changed {
				reads++
				if reads == 2 {
					return []byte("changed"), nil
				}
			}
			return files.read(name)
		}
		r := readEffectiveResources("linux", readFile, 24, measuredCapacity(8192, "host"), measuredCapacity(4096, "host"))
		if r.CPUMillicores.State != CapacityUnknown || r.MemoryTotalBytes.State != CapacityUnknown || r.CPUQuotaMillicores.Value != nil || r.MemoryLimitBytes.Value != nil {
			t.Fatalf("migration/remount %s did not invalidate samples: %+v", changed, r)
		}
		envelope := (&Inventory{AtUnixMS: 1700000000000, Effective: r}).CapacityEnvelope()
		if _, ok := envelope.BestEffortCPU(); ok {
			t.Fatal("changed hierarchy retained a usable CPU bound")
		}
		if _, ok := envelope.BestEffortMemoryAvailable(); ok {
			t.Fatal("changed hierarchy retained usable headroom")
		}
	}
}

func TestRealityInventorySnapshotIsolation(t *testing.T) {
	seed := &Inventory{
		CPUCount: 12, MemTotalBytes: 8192, MemAvailBytes: 4096,
		DiskTotal: map[string]int64{"/": 100}, DiskFree: map[string]int64{"/": 50}, DiskFSType: map[string]string{"/": "ext4"},
		Effective: realityRead(realityV2Files()),
	}
	seed.Effective.CPUMillicores.Issues = []string{"fixture"}
	want := cloneInventory(seed)
	ri := &ResourceInventory{cached: seed, lastRead: time.Now(), cacheTTL: time.Hour}
	first, err := ri.Discover(context.Background())
	if err != nil || first == seed {
		t.Fatalf("cache did not return an independent snapshot: %v", err)
	}
	first.CPUCount, first.MemTotalBytes, first.MemAvailBytes = 0, 0, 0
	first.DiskTotal["/"] = 0
	first.DiskFree["/"] = 0
	first.DiskFSType["/"] = "changed"
	*first.Effective.CPUMillicores.Value = 0
	first.Effective.CPUMillicores.Sources[0] = "changed"
	first.Effective.CPUMillicores.Issues[0] = "changed"
	first.Effective.Limitations[0] = "changed"
	second, err := ri.Discover(context.Background())
	if err != nil || first == second || !reflect.DeepEqual(second, want) || !reflect.DeepEqual(seed, want) {
		t.Fatalf("caller mutation escaped into cache: err=%v first=%p second=%p", err, first, second)
	}
	// All nested numeric pointers/slices must be detached, not only CPU.
	cloned := cloneInventory(seed)
	for _, sample := range []*CapacitySample{&cloned.Effective.MemoryTotalBytes, &cloned.Effective.MemoryAvailableBytes, &cloned.Effective.AffinityCPUCount, &cloned.Effective.CPUQuotaMillicores, &cloned.Effective.MemoryLimitBytes} {
		if sample.Value != nil {
			*sample.Value = -1
		}
		if len(sample.Sources) > 0 {
			sample.Sources[0] = "changed"
		}
	}
	if !reflect.DeepEqual(seed, want) {
		t.Fatal("nested effective-resource sample aliases cache")
	}
	var group sync.WaitGroup
	for i := 0; i < 16; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			inv, err := ri.Discover(context.Background())
			if err != nil {
				t.Error(err)
				return
			}
			inv.DiskTotal["/"] = -1
			*inv.Effective.CPUMillicores.Value = -1
		}()
	}
	group.Wait()
	if !reflect.DeepEqual(seed, want) {
		t.Fatal("concurrent callers mutated cached snapshot")
	}
}

// Opt in on an immutable Linux cluster snapshot. This hook only reads existing
// proc/cgroup state; it never writes limits, changes affinity, or starts a child
// process. Optional expected maxima must come from an independent cluster probe.
func TestRealityLiveResourceDiscovery(t *testing.T) {
	if os.Getenv("SENTRY_RESOURCE_LIVE_ACCEPTANCE") != "1" {
		t.Skip("set SENTRY_RESOURCE_LIVE_ACCEPTANCE=1 for read-only Linux acceptance")
	}
	if runtime.GOOS != "linux" {
		t.Skip("live proc/cgroup acceptance requires Linux")
	}
	ri := NewResourceInventory()
	inv, err := ri.Discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(inv)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("live resource inventory: %s", encoded)
	envelope := inv.CapacityEnvelope()
	capacityJSON, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("live visible capacity envelope: %s", capacityJSON)
	if envelope.AtUnixMS <= 0 || envelope.AtUnixMS != inv.AtUnixMS {
		t.Fatal("capacity envelope lost original collection time")
	}
	if raw := os.Getenv("SENTRY_RESOURCE_EXPECT_VISIBLE_MILLICORES"); raw != "" {
		expected, parseErr := strconv.ParseInt(raw, 10, 64)
		value, usable := envelope.BestEffortCPU()
		if parseErr != nil || expected < 0 || !usable || value != expected {
			t.Fatalf("visible best-effort CPU = (%d,%v), expected %q: %v", value, usable, raw, parseErr)
		}
	}
	for name, sample := range map[string]CapacitySample{
		"cpu": inv.Effective.CPUMillicores, "memory": inv.Effective.MemoryTotalBytes,
		"available": inv.Effective.MemoryAvailableBytes, "affinity": inv.Effective.AffinityCPUCount,
		"quota": inv.Effective.CPUQuotaMillicores, "limit": inv.Effective.MemoryLimitBytes,
	} {
		if sample.State != CapacityMeasured && sample.State != CapacityUnlimited && sample.State != CapacityUnknown {
			t.Errorf("%s has no explicit evidence state: %+v", name, sample)
		}
		if sample.State == CapacityMeasured && (sample.Value == nil || *sample.Value < 0) {
			t.Errorf("%s has an invalid measured value: %+v", name, sample)
		}
		if sample.State == CapacityUnknown && len(sample.Issues) == 0 {
			t.Errorf("%s is unknown without a detection reason", name)
		}
		if sample.State == CapacityUnlimited && sample.Value != nil {
			t.Errorf("%s is unlimited but has a numeric value: %+v", name, sample)
		}
	}
	if inv.CPUCount != int(measuredValue(inv.Effective.CPUMillicores)/1000) || inv.MemTotalBytes != measuredValue(inv.Effective.MemoryTotalBytes) || inv.MemAvailBytes != measuredValue(inv.Effective.MemoryAvailableBytes) {
		t.Fatal("legacy fields do not match measured effective capacity")
	}
	if inv.Effective.CPUMillicores.Value != nil && *inv.Effective.CPUMillicores.Value > int64(inv.ObservedCPUCount)*1000 {
		t.Error("effective CPU exceeds runtime observation")
	}
	if sample, affinity := inv.Effective.CPUMillicores, inv.Effective.AffinityCPUCount; sample.Value != nil && affinity.Value != nil && *sample.Value > *affinity.Value*1000 {
		t.Error("effective CPU exceeds affinity")
	}
	for env, sample := range map[string]CapacitySample{
		"SENTRY_RESOURCE_EXPECT_MAX_MILLICORES":   inv.Effective.CPUMillicores,
		"SENTRY_RESOURCE_EXPECT_MAX_MEMORY_BYTES": inv.Effective.MemoryTotalBytes,
	} {
		if raw := os.Getenv(env); raw != "" {
			maximum, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || maximum < 0 {
				t.Fatalf("invalid independent expected maximum %s=%q", env, raw)
			}
			if sample.Value == nil || *sample.Value > maximum {
				t.Errorf("%s: observed bound %+v exceeds/misses independent maximum %d", env, sample, maximum)
			}
		}
	}
	// Check actual cgroup reads, even when hidden ancestors make the final
	// evidence state unknown. A runtime/affinity fallback cannot satisfy these.
	for env, sample := range map[string]CapacitySample{
		"SENTRY_RESOURCE_EXPECT_QUOTA_MILLICORES":   inv.Effective.CPUQuotaMillicores,
		"SENTRY_RESOURCE_EXPECT_MEMORY_LIMIT_BYTES": inv.Effective.MemoryLimitBytes,
	} {
		if raw := os.Getenv(env); raw != "" {
			expected, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || expected < 0 {
				t.Fatalf("invalid independent expected cgroup bound %s=%q", env, raw)
			}
			if sample.Value == nil || *sample.Value != expected {
				t.Errorf("%s: sampled cgroup bound %+v does not match independent value %d", env, sample, expected)
			}
		}
	}
	if state := os.Getenv("SENTRY_RESOURCE_EXPECT_EFFECTIVE_STATE"); state != "" {
		if state != string(CapacityMeasured) && state != string(CapacityUnknown) {
			t.Fatalf("invalid expected effective state %q", state)
		}
		if inv.Effective.CPUMillicores.State != CapacityState(state) || inv.Effective.MemoryTotalBytes.State != CapacityState(state) || inv.Effective.MemoryAvailableBytes.State != CapacityState(state) {
			t.Errorf("expected effective CPU/memory state %s, got %+v", state, inv.Effective)
		}
	}
	if os.Getenv("SENTRY_RESOURCE_REQUIRE_MEASURED") == "1" {
		if inv.Effective.CPUMillicores.State != CapacityMeasured || inv.Effective.MemoryTotalBytes.State != CapacityMeasured || inv.Effective.MemoryAvailableBytes.State != CapacityMeasured {
			t.Errorf("cluster required measured capacity but discovery is incomplete: %+v", inv.Effective)
		}
	}
	// Cover the refresh return path as well as cache hits without changing the
	// sampled machine: mutating its returned maps/fields must not poison cache.
	before := cloneInventory(inv)
	inv.CPUCount = -1
	inv.DiskTotal["reality-test-only"] = -1
	if inv.Effective.CPUMillicores.Value != nil {
		*inv.Effective.CPUMillicores.Value = -1
	}
	after, err := ri.Discover(context.Background())
	if err != nil || !reflect.DeepEqual(after, before) {
		t.Fatalf("refresh result aliases cached inventory: %v", err)
	}
}

func realityContainerFiles() realityFiles {
	const group = "/kubepods/burstable/pod-safe/container-safe"
	return realityFiles{
		"/proc/self/status":                "Cpus_allowed_list:\t0-11\n",
		"/proc/self/cgroup":                "4:cpu,cpuacct:" + group + "\n5:memory:" + group + "\n",
		"/proc/self/mountinfo":             "30 1 0:27 " + group + " /cg/cpu ro - cgroup cgroup rw,cpu,cpuacct\n31 1 0:28 " + group + " /cg/memory ro - cgroup cgroup rw,memory\n",
		"/cg/cpu/cpu.cfs_quota_us":         "200000",
		"/cg/cpu/cpu.cfs_period_us":        "100000",
		"/cg/memory/memory.limit_in_bytes": strconv.FormatInt(16<<30, 10),
		"/cg/memory/memory.usage_in_bytes": strconv.FormatInt(12<<30, 10),
	}
}

func TestRealityVisibleCapacityEnvelope(t *testing.T) {
	r := readEffectiveResources("linux", realityContainerFiles().read, 24, measuredCapacity(14<<30, "host total"), measuredCapacity(10<<30, "host available"))
	inv := &Inventory{AtUnixMS: 1700000000000, Effective: r}
	c := inv.CapacityEnvelope()
	if got, ok := c.BestEffortCPU(); !ok || got != 2000 {
		t.Fatalf("valid visible quota was lost: %d %v %+v", got, ok, c)
	}
	if got, ok := c.BestEffortMemory(); !ok || got != 14<<30 {
		t.Fatalf("visible memory did not clamp to host: %d %v", got, ok)
	}
	if got, ok := c.BestEffortMemoryAvailable(); !ok || got != 4<<30 {
		t.Fatalf("visible headroom did not subtract usage: %d %v", got, ok)
	}
	if c.CPUMillicores.State != protocol.CapacityUnknown || c.MemoryTotalBytes.State != protocol.CapacityUnknown || inv.CPUCount != 0 || measuredValue(r.CPUMillicores) != 0 || measuredValue(r.MemoryTotalBytes) != 0 {
		t.Fatal("hidden ancestor ceiling was promoted to effective capacity")
	}
	for _, reason := range c.CPUMillicores.Uncertainty {
		if reason != protocol.CapacityHiddenAncestors {
			t.Fatalf("unexpected uncertainty for completely readable visible quota: %s", reason)
		}
	}
}

func TestRealityPartialVisibleBoundsNotUsable(t *testing.T) {
	for _, missing := range []string{"/proc/self/status", "/proc/self/cgroup", "/proc/self/mountinfo", "/cg/cpu/cpu.cfs_quota_us", "/cg/cpu/cpu.cfs_period_us"} {
		t.Run(missing, func(t *testing.T) {
			files := realityContainerFiles()
			delete(files, missing)
			inv := &Inventory{AtUnixMS: 1700000000000, Effective: realityRead(files)}
			if value, ok := inv.CapacityEnvelope().BestEffortCPU(); ok {
				t.Fatalf("incomplete CPU read became best-effort capacity: %d", value)
			}
		})
	}
	for _, missing := range []string{"/cg/memory/memory.limit_in_bytes", "/cg/memory/memory.usage_in_bytes"} {
		files := realityContainerFiles()
		delete(files, missing)
		inv := &Inventory{AtUnixMS: 1700000000000, Effective: realityRead(files)}
		if _, ok := inv.CapacityEnvelope().BestEffortMemoryAvailable(); ok {
			t.Fatalf("incomplete memory read became headroom: %s", missing)
		}
	}
	for _, quota := range []string{"0", "bad", "9223372036854775808"} {
		files := realityContainerFiles()
		files["/cg/cpu/cpu.cfs_quota_us"] = quota
		inv := &Inventory{AtUnixMS: 1700000000000, Effective: realityRead(files)}
		if _, ok := inv.CapacityEnvelope().BestEffortCPU(); ok {
			t.Fatalf("malformed visible quota %q became usable", quota)
		}
	}
}

func TestRealityEnvelopeZeroAndFractionalUnits(t *testing.T) {
	for _, hidden := range []bool{false, true} {
		for _, millicores := range []int64{0, 1, 500, 999, 1000, 2000, math.MaxInt64} {
			sample := measuredCapacity(millicores, "read-only fixture")
			if hidden {
				sample.uncertain(protocol.CapacityHiddenAncestors, "hidden ancestors")
			}
			inv := &Inventory{AtUnixMS: 1700000000000, Effective: EffectiveResources{CPUMillicores: sample}}
			if value, ok := inv.CapacityEnvelope().BestEffortCPU(); !ok || value != millicores {
				t.Fatalf("integer bound lost: hidden=%v got (%d,%v), want %d", hidden, value, ok, millicores)
			}
		}
	}
}

func TestRealityCapacitySnapshotTimestampAndIsolation(t *testing.T) {
	r := realityRead(realityContainerFiles())
	inv := &Inventory{AtUnixMS: 1700000000000, Effective: r}
	ri := &ResourceInventory{cached: cloneInventory(inv), lastRead: time.Now(), cacheTTL: time.Hour}
	c, err := ri.Capacity(context.Background())
	if err != nil || c.AtUnixMS != inv.AtUnixMS {
		t.Fatalf("cached snapshot was restamped: %+v %v", c, err)
	}
	*c.CPUMillicores.UpperBound = -1
	c.CPUMillicores.Sources[0] = "mutated"
	c.CPUMillicores.Uncertainty[0] = protocol.CapacityIncompleteSample
	c.Limitations[0] = "mutated"
	got, err := ri.Capacity(context.Background())
	if err != nil || !reflect.DeepEqual(got, inv.CapacityEnvelope()) {
		t.Fatalf("envelope aliases cached inventory: %+v %v", got, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if result, err := ri.Capacity(ctx); err != context.Canceled || result != nil {
		t.Fatalf("capacity lost cancellation: %+v %v", result, err)
	}
}
