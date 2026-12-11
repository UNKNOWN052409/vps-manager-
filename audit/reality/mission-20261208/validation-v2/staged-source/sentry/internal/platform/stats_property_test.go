package platform

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/host"
	"github.com/shirou/gopsutil/v3/load"
	"github.com/shirou/gopsutil/v3/mem"
)

type networkPropertyRead struct {
	sent, recv uint64
	at         time.Time
	err        error
}

// The collector serializes both callbacks, including concurrent sampleNetwork calls.
func networkPropertyCollector(t *testing.T, reads []networkPropertyRead) *Collector {
	t.Helper()
	next := 0
	return newCollectorWithNetwork(func() (uint64, uint64, error) {
		if next >= len(reads) {
			t.Fatalf("unexpected counter read %d (only %d scripted)", next, len(reads))
		}
		read := reads[next]
		next++
		return read.sent, read.recv, read.err
	}, func() time.Time { return reads[next-1].at })
}

func assertNetworkProperty(t *testing.T, s *Stats, sent, recv uint64, window time.Duration, valid bool, category string) {
	t.Helper()
	if s.NetSent != sent || s.NetRecv != recv || s.NetWindow != window || s.NetValid != valid || s.NetError != category {
		t.Fatalf("network snapshot: sent=%d recv=%d window=%v valid=%v error=%q; want %d/%d/%v/%v/%q", s.NetSent, s.NetRecv, s.NetWindow, s.NetValid, s.NetError, sent, recv, window, valid, category)
	}
}

func TestNetworkReadFailureRecoveryProperty(t *testing.T) {
	base := time.Unix(1700000000, 0)
	for _, tc := range []struct {
		name     string
		err      error
		category string
	}{
		{"probe", errors.New("fixture probe failed"), "probe_failed"},
		{"empty", errNoNetworkCounters, "empty_result"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := networkPropertyCollector(t, []networkPropertyRead{
				{1000, 2000, base, nil},
				{1100, 2200, base.Add(time.Second), nil},
				{0, 0, base.Add(2 * time.Second), tc.err},
				{1200, 2400, base.Add(3 * time.Second), nil},
				{1200, 2400, base.Add(4 * time.Second), nil},
			})
			s := &Stats{}
			c.sampleNetwork(s)
			assertNetworkProperty(t, s, 100, 200, time.Second, true, "")
			c.sampleNetwork(s)
			assertNetworkProperty(t, s, 0, 0, 0, false, tc.category)
			if !s.NetSampleAt.Equal(base.Add(2 * time.Second)) {
				t.Fatal("failed read lost its attempt timestamp")
			}
			c.sampleNetwork(s)
			assertNetworkProperty(t, s, 100, 200, 2*time.Second, true, "")
			c.sampleNetwork(s)
			assertNetworkProperty(t, s, 0, 0, time.Second, true, "")
		})
	}
}

func TestNetworkStartupAndResetProperty(t *testing.T) {
	base := time.Unix(1700000000, 0)
	c := networkPropertyCollector(t, []networkPropertyRead{
		{0, 0, base, errors.New("startup probe failed")},
		{9000, 8000, base.Add(time.Second), nil},
		{9010, 8020, base.Add(2 * time.Second), nil},
	})
	s := &Stats{}
	c.sampleNetwork(s)
	assertNetworkProperty(t, s, 0, 0, 0, false, "baseline_unavailable")
	c.sampleNetwork(s)
	assertNetworkProperty(t, s, 10, 20, time.Second, true, "")

	for _, reset := range []struct{ sent, recv uint64 }{{10, 2100}, {1100, 20}, {10, 20}} {
		t.Run(fmt.Sprintf("%d-%d", reset.sent, reset.recv), func(t *testing.T) {
			c := networkPropertyCollector(t, []networkPropertyRead{
				{1000, 2000, base, nil},
				{reset.sent, reset.recv, base.Add(time.Second), nil},
				{reset.sent + 7, reset.recv + 11, base.Add(2 * time.Second), nil},
			})
			s := &Stats{}
			c.sampleNetwork(s)
			assertNetworkProperty(t, s, 0, 0, 0, false, "counter_reset")
			c.sampleNetwork(s)
			assertNetworkProperty(t, s, 7, 11, time.Second, true, "")
		})
	}
}

func TestNetworkInvalidWindowProperty(t *testing.T) {
	base := time.Unix(1700000000, 0)
	c := networkPropertyCollector(t, []networkPropertyRead{
		{1000, 2000, base, nil},
		{1100, 2200, base, nil},
		{1200, 2400, base.Add(-time.Second), nil},
		{1300, 2600, base.Add(3 * time.Second), nil},
	})
	s := &Stats{}
	for i := 0; i < 2; i++ {
		c.sampleNetwork(s)
		assertNetworkProperty(t, s, 0, 0, 0, false, "invalid_window")
	}
	c.sampleNetwork(s)
	assertNetworkProperty(t, s, 300, 600, 3*time.Second, true, "")
}

// Dropping any subset of intermediate counter reads must change neither the
// final accounted byte total nor the total measured duration of valid windows.
func TestNetworkFailurePartitionProperty(t *testing.T) {
	base := time.Unix(1700000000, 0)
	for mask := 0; mask < 64; mask++ {
		reads := []networkPropertyRead{{10000, 20000, base, nil}}
		for i := 1; i <= 7; i++ {
			read := networkPropertyRead{10000 + uint64(i)*11, 20000 + uint64(i)*17, base.Add(time.Duration(i) * time.Second), nil}
			if i <= 6 && mask&(1<<(i-1)) != 0 {
				read.err = errors.New("missing counter read")
			}
			reads = append(reads, read)
		}
		c := networkPropertyCollector(t, reads)
		var sent, recv uint64
		var duration time.Duration
		for i := 1; i <= 7; i++ {
			s := &Stats{}
			c.sampleNetwork(s)
			if reads[i].err != nil {
				assertNetworkProperty(t, s, 0, 0, 0, false, "probe_failed")
				continue
			}
			if !s.NetValid || s.NetWindow <= 0 || s.NetError != "" {
				t.Fatalf("mask=%06b: valid read has no measured window: %+v", mask, s)
			}
			sent += s.NetSent
			recv += s.NetRecv
			duration += s.NetWindow
		}
		if sent != 77 || recv != 119 || duration != 7*time.Second {
			t.Fatalf("mask=%06b: dropped reads invented/lost traffic or time: %d/%d/%v", mask, sent, recv, duration)
		}
	}
}

func TestNetworkConcurrentSnapshotsProperty(t *testing.T) {
	base := time.Unix(1700000000, 0)
	reads := uint64(0)
	c := newCollectorWithNetwork(func() (uint64, uint64, error) {
		reads++
		return 1000 + reads*7, 2000 + reads*11, nil
	}, func() time.Time { return base.Add(time.Duration(reads) * time.Millisecond) })
	const workers = 64
	start := make(chan struct{})
	results := make(chan *Stats, workers)
	joined := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			s := &Stats{}
			c.sampleNetwork(s)
			results <- s
		}()
	}
	go func() { wg.Wait(); close(joined) }()
	close(start)
	select {
	case <-joined:
	case <-time.After(5 * time.Second):
		t.Fatal("concurrent network samples did not join")
	}
	close(results)
	seen := make(map[time.Time]bool)
	var sent, recv uint64
	for s := range results {
		assertNetworkProperty(t, s, 7, 11, time.Millisecond, true, "")
		if seen[s.NetSampleAt] {
			t.Fatal("concurrent samples consumed the same network interval")
		}
		seen[s.NetSampleAt] = true
		sent += s.NetSent
		recv += s.NetRecv
	}
	if len(seen) != workers || sent != workers*7 || recv != workers*11 {
		t.Fatalf("concurrent reads lost or duplicated traffic: snapshots=%d sent=%d recv=%d", len(seen), sent, recv)
	}
}

func samplePropertyProbes() statsProbes {
	return statsProbes{
		cpu:    func(time.Duration, bool) ([]float64, error) { return []float64{0}, nil },
		ram:    func() (*mem.VirtualMemoryStat, error) { return &mem.VirtualMemoryStat{Total: 16 * 1024 * 1024}, nil },
		disk:   func(string) (*disk.UsageStat, error) { return &disk.UsageStat{Total: 32 * 1024 * 1024}, nil },
		load:   func() (*load.AvgStat, error) { return &load.AvgStat{}, nil },
		uptime: func() (uint64, error) { return 0, nil },
		info:   func() (*host.InfoStat, error) { return &host.InfoStat{OS: "fixture-os"}, nil },
	}
}

func TestStatsMetricValidityProperty(t *testing.T) {
	base := time.Unix(1700000000, 0)
	keys := []string{"cpu", "ram", "disk", "load", "uptime"}
	privateErr := errors.New("private fixture diagnostic must not be transmitted")
	for mask := 0; mask < 32; mask++ {
		c := networkPropertyCollector(t, []networkPropertyRead{
			{1000, 2000, base, nil},
			{1000, 2000, base.Add(2250 * time.Millisecond), nil},
			{1000, 2000, base.Add(4800 * time.Millisecond), nil},
		})
		p := samplePropertyProbes()
		if mask&1 != 0 {
			p.cpu = func(time.Duration, bool) ([]float64, error) { return []float64{50}, privateErr }
		}
		if mask&2 != 0 {
			p.ram = func() (*mem.VirtualMemoryStat, error) { return &mem.VirtualMemoryStat{Used: 1, Total: 2}, privateErr }
		}
		if mask&4 != 0 {
			p.disk = func(string) (*disk.UsageStat, error) { return &disk.UsageStat{Free: 1, Total: 2}, privateErr }
		}
		if mask&8 != 0 {
			p.load = func() (*load.AvgStat, error) { return &load.AvgStat{Load1: 1, Load5: 2}, privateErr }
		}
		if mask&16 != 0 {
			p.uptime = func() (uint64, error) { return 42, privateErr }
		}
		c.probes = &p
		s := c.Sample()
		if s.Sample == nil || s.Sample.Source != "host_os" || len(s.Sample.Valid) != 6 || s.Sample.AtUnixMS != base.Add(2250*time.Millisecond).UnixMilli() {
			t.Fatalf("mask=%05b: lost provenance/time/keys: %+v", mask, s.Sample)
		}
		for i, key := range keys {
			valid, known := s.Sample.Valid[key]
			wantValid := mask&(1<<i) == 0
			if !known || valid != wantValid {
				t.Fatalf("mask=%05b key=%s: got %v/%v want %v/true", mask, key, valid, known, wantValid)
			}
			category := s.Sample.Errors[key]
			if (wantValid && category != "") || (!wantValid && category != "probe_failed") {
				t.Fatalf("mask=%05b key=%s error=%q", mask, key, category)
			}
		}
		if !s.Sample.Valid["network"] || s.NetSent != 0 || s.NetRecv != 0 || s.Sample.NetworkWindowMS != 2250 {
			t.Fatal("valid zero network interval became unavailable")
		}
		if s.CPUPercent != 0 || s.RAMUsedMB != 0 || s.DiskFreeMB != 0 || s.Load1 != 0 || s.Load5 != 0 || s.Uptime != 0 {
			t.Fatal("failed partial result was treated as measured data")
		}
		if mask&2 == 0 && s.RAMTotalMB != 16 {
			t.Fatal("RAM units changed")
		}
		if mask&4 == 0 && s.DiskTotalMB != 32 {
			t.Fatal("disk units changed")
		}
		encoded, err := json.Marshal(s.Sample)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(encoded), "private fixture") {
			t.Fatal("raw probe diagnostic leaked")
		}
		// A later sample must have independent maps and retain its own measured time.
		later := c.Sample()
		s.Sample.Valid["network"] = false
		// Errors may be nil when every probe succeeded.
		if s.Sample.Errors == nil {
			s.Sample.Errors = make(map[string]string)
		}
		s.Sample.Errors["network"] = "unsupported"
		if !later.Sample.Valid["network"] || later.Sample.Errors["network"] != "" || later.Sample.NetworkWindowMS != 2550 || later.Sample.AtUnixMS != base.Add(4800*time.Millisecond).UnixMilli() {
			t.Fatal("successive samples share metadata or lose elapsed time")
		}
	}
}

func TestStatsEmptyAndNonFiniteProbeProperty(t *testing.T) {
	for _, tc := range []struct {
		name, key, category string
		alter               func(*statsProbes)
	}{
		{"empty CPU", "cpu", "empty_result", func(p *statsProbes) { p.cpu = func(time.Duration, bool) ([]float64, error) { return nil, nil } }},
		{"NaN CPU", "cpu", "probe_failed", func(p *statsProbes) {
			p.cpu = func(time.Duration, bool) ([]float64, error) { return []float64{math.NaN()}, nil }
		}},
		{"infinite CPU", "cpu", "probe_failed", func(p *statsProbes) {
			p.cpu = func(time.Duration, bool) ([]float64, error) { return []float64{math.Inf(1)}, nil }
		}},
		{"negative CPU", "cpu", "probe_failed", func(p *statsProbes) {
			p.cpu = func(time.Duration, bool) ([]float64, error) { return []float64{-1}, nil }
		}},
		{"CPU over 100", "cpu", "probe_failed", func(p *statsProbes) {
			p.cpu = func(time.Duration, bool) ([]float64, error) { return []float64{101}, nil }
		}},
		{"nil RAM", "ram", "empty_result", func(p *statsProbes) { p.ram = func() (*mem.VirtualMemoryStat, error) { return nil, nil } }},
		{"RAM inconsistent", "ram", "probe_failed", func(p *statsProbes) {
			p.ram = func() (*mem.VirtualMemoryStat, error) { return &mem.VirtualMemoryStat{Used: 2, Total: 1}, nil }
		}},
		{"nil disk", "disk", "empty_result", func(p *statsProbes) { p.disk = func(string) (*disk.UsageStat, error) { return nil, nil } }},
		{"disk inconsistent", "disk", "probe_failed", func(p *statsProbes) {
			p.disk = func(string) (*disk.UsageStat, error) { return &disk.UsageStat{Free: 2, Total: 1}, nil }
		}},
		{"nil load", "load", "empty_result", func(p *statsProbes) { p.load = func() (*load.AvgStat, error) { return nil, nil } }},
		{"NaN load", "load", "probe_failed", func(p *statsProbes) {
			p.load = func() (*load.AvgStat, error) { return &load.AvgStat{Load1: math.NaN()}, nil }
		}},
		{"infinite load", "load", "probe_failed", func(p *statsProbes) {
			p.load = func() (*load.AvgStat, error) { return &load.AvgStat{Load5: math.Inf(1)}, nil }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := time.Unix(1700000000, 0)
			c := networkPropertyCollector(t, []networkPropertyRead{{100, 200, base, nil}, {100, 200, base.Add(time.Second), nil}})
			p := samplePropertyProbes()
			tc.alter(&p)
			c.probes = &p
			s := c.Sample()
			valid, known := s.Sample.Valid[tc.key]
			if !known || valid || s.Sample.Errors[tc.key] != tc.category {
				t.Fatalf("bad probe became usable: %+v", s.Sample)
			}
			if _, err := json.Marshal(s); err != nil {
				t.Fatalf("invalid numeric probe poisoned JSON: %v", err)
			}
			if !s.Sample.Valid["network"] {
				t.Fatal("one failed probe invalidated an independent measured zero")
			}
		})
	}
}

func TestStatsNetworkMetadataRecoveryProperty(t *testing.T) {
	base := time.Unix(1700000000, 0)
	reads := []networkPropertyRead{
		{1000, 2000, base, nil},
		{1000, 2000, base.Add(2 * time.Second), nil},
		{0, 0, base.Add(3 * time.Second), errors.New("fixture failed read")},
		{1300, 2600, base.Add(5 * time.Second), nil},
		{30, 60, base.Add(7 * time.Second), nil},
		{31, 62, base.Add(10 * time.Second), nil},
		{31, 62, base.Add(10*time.Second + 500*time.Microsecond), nil},
		{35, 70, base.Add(12 * time.Second), nil},
	}
	c := networkPropertyCollector(t, reads)
	p := samplePropertyProbes()
	c.probes = &p
	for i, want := range []struct {
		sent, recv uint64
		window     int64
		valid      bool
		category   string
	}{
		{0, 0, 2000, true, ""},
		{0, 0, 0, false, "probe_failed"},
		{300, 600, 3000, true, ""},
		{0, 0, 0, false, "counter_reset"},
		{1, 2, 3000, true, ""},
		{0, 0, 0, false, "invalid_window"},
		{4, 8, 2000, true, ""},
	} {
		s := c.Sample()
		if s.Sample.Valid["network"] != want.valid || s.Sample.NetworkWindowMS != want.window || s.Sample.Errors["network"] != want.category || s.NetSent != want.sent || s.NetRecv != want.recv {
			t.Fatalf("read=%d: wrong network metadata/delta: %+v, metadata=%+v", i+1, s, s.Sample)
		}
		if s.Sample.AtUnixMS != reads[i+1].at.UnixMilli() {
			t.Fatal("network read timestamp was replaced")
		}
		if !s.Sample.Valid["cpu"] || !s.Sample.Valid["uptime"] {
			t.Fatal("network failure contaminated independent zero probes")
		}
	}
}
