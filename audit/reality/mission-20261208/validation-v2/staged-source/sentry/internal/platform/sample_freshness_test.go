package platform

import (
	"errors"
	"testing"
	"time"

	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/host"
)

func sampleFreshnessCollector(t *testing.T, reads []networkPropertyRead, clock *time.Time) *Collector {
	t.Helper()
	c := networkPropertyCollector(t, reads)
	// The property helper's now returns reads[next-1].at, not advancing time.
	// Keep its scripted baseline, but let later probes advance the sample clock
	// so a network read moved back to the end would observe the entire delay.
	c.now = func() time.Time { return *clock }
	return c
}

func TestSampleDelayedProbesPreserveSharedTimestamp(t *testing.T) {
	base := time.Unix(1700000000, 0)
	at := base.Add(2250 * time.Millisecond)
	for _, tc := range []struct {
		name, delayedProbe string
		delay              time.Duration
	}{
		{"prompt", "", 0},
		{"delayed_disk", "disk", 2 * time.Minute},
		{"delayed_host_info", "info", 2 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := at
			c := sampleFreshnessCollector(t, []networkPropertyRead{
				{100, 200, base, nil},
				{100, 200, at, nil},
			}, &clock)
			p := samplePropertyProbes()
			readDisk, readInfo := p.disk, p.info
			p.disk = func(path string) (*disk.UsageStat, error) {
				if tc.delayedProbe == "disk" {
					clock = clock.Add(tc.delay)
				}
				return readDisk(path)
			}
			p.info = func() (*host.InfoStat, error) {
				if tc.delayedProbe == "info" {
					clock = clock.Add(tc.delay)
				}
				return readInfo()
			}
			c.probes = &p

			s := c.Sample()
			if s.Sample == nil || s.Sample.AtUnixMS != at.UnixMilli() || !s.NetSampleAt.Equal(at) {
				t.Fatalf("later probes moved the collection/network timestamp: sample=%+v network=%v", s.Sample, s.NetSampleAt)
			}
			if age := clock.Sub(time.UnixMilli(s.Sample.AtUnixMS)); age != tc.delay {
				t.Fatalf("shared age=%v, want the full probe delay %v", age, tc.delay)
			}
			assertNetworkProperty(t, s, 0, 0, 2250*time.Millisecond, true, "")
			if s.Sample.NetworkWindowMS != 2250 || len(s.Sample.Errors) != 0 {
				t.Fatalf("valid zero window lost its provenance: %+v", s.Sample)
			}
			for _, key := range []string{"cpu", "ram", "disk", "load", "uptime", "network"} {
				if !s.Sample.Valid[key] {
					t.Fatalf("valid probe %q became unavailable: %+v", key, s.Sample)
				}
			}
			if s.CPUPercent != 0 || s.RAMUsedMB != 0 || s.DiskFreeMB != 0 {
				t.Fatalf("measured zero values changed: cpu=%v ram=%v disk=%d", s.CPUPercent, s.RAMUsedMB, s.DiskFreeMB)
			}
		})
	}
}

func TestSampleDelayedProbeFailurePreservesSharedTimestamp(t *testing.T) {
	base := time.Unix(1700000000, 0)
	at := base.Add(2250 * time.Millisecond)
	const delay = 2 * time.Minute
	for _, tc := range []struct {
		name, category string
		err            error
	}{
		{"failed_disk", "probe_failed", errors.New("private disk diagnostic")},
		{"empty_disk", "empty_result", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := at
			c := sampleFreshnessCollector(t, []networkPropertyRead{
				{100, 200, base, nil},
				{100, 200, at, nil},
			}, &clock)
			p := samplePropertyProbes()
			p.disk = func(string) (*disk.UsageStat, error) {
				clock = clock.Add(delay)
				return nil, tc.err
			}
			c.probes = &p

			s := c.Sample()
			if s.Sample == nil || s.Sample.AtUnixMS != at.UnixMilli() || !s.NetSampleAt.Equal(at) {
				t.Fatalf("failed later probe rejuvenated earlier readings: sample=%+v network=%v", s.Sample, s.NetSampleAt)
			}
			if age := clock.Sub(time.UnixMilli(s.Sample.AtUnixMS)); age != delay {
				t.Fatalf("shared age=%v, want %v", age, delay)
			}
			if s.Sample.Valid["disk"] || s.Sample.Errors["disk"] != tc.category || len(s.Sample.Errors) != 1 {
				t.Fatalf("delayed failure lost its individual category: %+v", s.Sample)
			}
			for _, key := range []string{"cpu", "ram", "load", "uptime", "network"} {
				if !s.Sample.Valid[key] {
					t.Fatalf("disk failure invalidated %q: %+v", key, s.Sample)
				}
			}
			assertNetworkProperty(t, s, 0, 0, 2250*time.Millisecond, true, "")
			if s.Sample.NetworkWindowMS != 2250 || s.CPUPercent != 0 || s.RAMUsedMB != 0 {
				t.Fatalf("delayed failure changed valid zero evidence: %+v", s)
			}
		})
	}
}

func TestSampleDelayedNetworkFailureRetainsBaseline(t *testing.T) {
	base := time.Unix(1700000000, 0)
	at := base.Add(2250 * time.Millisecond)
	const delay = 3 * time.Second
	const gap = 2550 * time.Millisecond
	for _, tc := range []struct {
		name, category string
		err            error
	}{
		{"failed_network", "probe_failed", errors.New("private network diagnostic")},
		{"empty_network", "empty_result", errNoNetworkCounters},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := at
			recoveryAt := at.Add(delay + gap)
			c := sampleFreshnessCollector(t, []networkPropertyRead{
				{100, 200, base, nil},
				{0, 0, at, tc.err},
				{107, 211, recoveryAt, nil},
			}, &clock)
			p := samplePropertyProbes()
			readInfo := p.info
			p.info = func() (*host.InfoStat, error) {
				clock = clock.Add(delay)
				return readInfo()
			}
			c.probes = &p

			s := c.Sample()
			if s.Sample == nil || s.Sample.AtUnixMS != at.UnixMilli() || !s.NetSampleAt.Equal(at) {
				t.Fatalf("network failure lost its pre-delay attempt time: sample=%+v network=%v", s.Sample, s.NetSampleAt)
			}
			assertNetworkProperty(t, s, 0, 0, 0, false, tc.category)
			if s.Sample.Valid["network"] || s.Sample.Errors["network"] != tc.category || s.Sample.NetworkWindowMS != 0 || len(s.Sample.Errors) != 1 {
				t.Fatalf("failed network read became measured traffic: %+v", s.Sample)
			}
			for _, key := range []string{"cpu", "ram", "disk", "load", "uptime"} {
				if !s.Sample.Valid[key] {
					t.Fatalf("network failure invalidated %q: %+v", key, s.Sample)
				}
			}

			// A normal collection after the delay must span from the last good
			// baseline, not from the failed attempt or collection completion.
			clock = clock.Add(gap)
			p = samplePropertyProbes()
			recovered := c.Sample()
			window := recoveryAt.Sub(base)
			assertNetworkProperty(t, recovered, 7, 11, window, true, "")
			if recovered.Sample == nil || recovered.Sample.AtUnixMS != recoveryAt.UnixMilli() || !recovered.NetSampleAt.Equal(recoveryAt) {
				t.Fatalf("normal recovery lost its network endpoint: %+v", recovered)
			}
			if !recovered.Sample.Valid["network"] || recovered.Sample.NetworkWindowMS != window.Milliseconds() || len(recovered.Sample.Errors) != 0 {
				t.Fatalf("recovery changed the measured window or retained a failure: %+v", recovered.Sample)
			}
			if s.Sample.AtUnixMS != at.UnixMilli() || s.Sample.Errors["network"] != tc.category {
				t.Fatal("normal recovery mutated the earlier sample provenance")
			}
		})
	}
}
