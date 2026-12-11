package hypervisor

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/quick"
	"time"
)

const realityVPSID = "vps-0123456789abcdef0123456789abcdef"
const realityVPSName = "fabric-" + realityVPSID

func realityManagedVPS() *VPSProvider {
	p := NewVPSProvider("vps")
	p.instances[realityVPSID] = vpsInstance{host: "owned.example", key: "/owned/key"}
	return p
}

func realityStatusJSON(name, status string) []byte {
	return []byte(fmt.Sprintf(`[{"name":%q,"status":%q}]`, name, status))
}

func realityLaunchName(script string) string {
	fields := strings.Fields(script)
	return strings.Trim(fields[len(fields)-1], "'")
}

func TestRealityVPSProvisionFailureNotRegisteredByHypervisor(t *testing.T) {
	t.Setenv("VPS_SSH_HOST", "owned.example")
	p := NewVPSProvider("vps")
	transportErr := errors.New("SSH transport unavailable")
	p.runSSH = func(context.Context, string, string, string) ([]byte, error) {
		return []byte("permission denied"), transportErr
	}
	h := NewHypervisor()
	h.RegisterProvider(p)
	inst, err := h.Provision(context.Background(), ProvisionRequest{Provider: "vps"})
	if inst != nil || !errors.Is(err, transportErr) || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("failed SSH provision = (%v, %v), want nil instance and original error/output", inst, err)
	}
	if got := h.ListInstances(); len(got) != 0 {
		t.Fatalf("failed provision registered running instances: %v", got)
	}
	if len(p.instances) != 1 {
		t.Fatalf("uncertain provision ownership entries = %d, want 1", len(p.instances))
	}
	for id := range p.instances {
		if !strings.Contains(err.Error(), id) {
			t.Fatalf("error omitted recovery ID %q: %v", id, err)
		}
		p.runSSH = func(_ context.Context, host, key, script string) ([]byte, error) {
			if script != "sudo -n lxc delete -f -- "+shellEscape("fabric-"+id) {
				t.Fatalf("recovery destroy targeted wrong container: %s", script)
			}
			return nil, nil
		}
		if err := p.Destroy(context.Background(), id); err != nil {
			t.Fatalf("destroy uncertain provision: %v", err)
		}
	}
	if len(p.instances) != 0 {
		t.Fatal("successful recovery destroy retained ownership")
	}
}

func TestRealityVPSProvisionRequiresObservedRunningState(t *testing.T) {
	t.Setenv("VPS_SSH_HOST", "owned.example")
	for _, state := range []string{"RUNNING", "STOPPED", "FROZEN", "missing", "malformed", "transport-error"} {
		t.Run(state, func(t *testing.T) {
			p := NewVPSProvider("vps")
			name := ""
			calls := 0
			p.runSSH = func(_ context.Context, host, key, script string) ([]byte, error) {
				calls++
				if strings.HasPrefix(script, "sudo -n lxc launch") {
					name = realityLaunchName(script)
					if strings.Contains(script, "||") || strings.Contains(script, "2>/dev/null") {
						t.Fatalf("launch masks errors: %s", script)
					}
					return []byte("launch accepted"), nil
				}
				want := "sudo -n lxc list --format=json -- " + shellEscape("^"+name+"$")
				if script != want {
					t.Fatalf("status command = %q, want exact container query %q", script, want)
				}
				switch state {
				case "missing":
					return []byte("[]"), nil
				case "malformed":
					return []byte("host uptime: 200 days"), nil
				case "transport-error":
					return nil, errors.New("status transport failed")
				default:
					return realityStatusJSON(name, state), nil
				}
			}
			inst, err := p.Provision(context.Background(), ProvisionRequest{Image: "images:debian/12", CPUCores: 2, RAMMB: 1024, DiskMB: 8192})
			if calls != 2 {
				t.Fatalf("provision SSH calls = %d, want launch then status", calls)
			}
			if state == "RUNNING" {
				if err != nil || inst == nil || inst.Status != "running" {
					t.Fatalf("observed running provision = (%v, %v)", inst, err)
				}
				if name != "fabric-"+inst.ID || inst.IP != "" {
					t.Fatalf("name/IP = (%q, %q), want full ID and no invented container IP", name, inst.IP)
				}
				return
			}
			if err == nil || inst != nil {
				t.Fatalf("unverified provision = (%v, %v), want explicit failure", inst, err)
			}
			if len(p.instances) != 1 {
				t.Fatal("unverified remote container lost cleanup scope")
			}
		})
	}
}

func TestRealityVPSProvisionLaunchArgumentsAndValidation(t *testing.T) {
	t.Setenv("VPS_SSH_HOST", "owned.example")
	p := NewVPSProvider("vps")
	image := "images:custom'; echo injected; '"
	name := ""
	p.runSSH = func(_ context.Context, host, key, script string) ([]byte, error) {
		if strings.HasPrefix(script, "sudo -n lxc launch") {
			name = realityLaunchName(script)
			want := "sudo -n lxc launch -c limits.cpu=2 -c limits.memory=1024MiB -d root,size=8192MiB -- " + shellEscape(image) + " " + shellEscape(name)
			if script != want {
				t.Fatalf("launch = %q, want quoted image and resource limits %q", script, want)
			}
			return nil, nil
		}
		return realityStatusJSON(name, "RUNNING"), nil
	}
	if _, err := p.Provision(context.Background(), ProvisionRequest{Image: image, CPUCores: 2, RAMMB: 1024, DiskMB: 8192}); err != nil {
		t.Fatal(err)
	}
	for _, req := range []ProvisionRequest{{CPUCores: -1}, {RAMMB: -1}, {DiskMB: -1}} {
		p := NewVPSProvider("vps")
		p.runSSH = func(context.Context, string, string, string) ([]byte, error) {
			t.Fatal("invalid request invoked SSH")
			return nil, nil
		}
		if inst, err := p.Provision(context.Background(), req); inst != nil || err == nil || len(p.instances) != 0 {
			t.Fatalf("invalid request provision = (%v, %v), ownership = %d", inst, err, len(p.instances))
		}
	}
}

func TestRealityVPSGetStatusChecksExactInstance(t *testing.T) {
	transportErr := errors.New("SSH failed")
	cases := []struct {
		name   string
		out    []byte
		err    error
		status string
		failed bool
	}{
		{"running", realityStatusJSON(realityVPSName, "RUNNING"), nil, "running", false},
		{"stopped", realityStatusJSON(realityVPSName, "STOPPED"), nil, "stopped", false},
		{"transport", nil, transportErr, "unknown", true},
		{"host-uptime", []byte("up 999 days"), nil, "unknown", true},
		{"absent", []byte("[]"), nil, "unknown", true},
		{"null", []byte("null"), nil, "unknown", true},
		{"other-instance", realityStatusJSON("fabric-vps-other", "RUNNING"), nil, "unknown", true},
		{"duplicate", []byte(fmt.Sprintf(`[{"name":%q,"status":"RUNNING"},{"name":%q,"status":"STOPPED"}]`, realityVPSName, realityVPSName)), nil, "unknown", true},
		{"unsupported-state", realityStatusJSON(realityVPSName, "FROZEN"), nil, "unknown", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := realityManagedVPS()
			p.runSSH = func(_ context.Context, host, key, script string) ([]byte, error) {
				want := "sudo -n lxc list --format=json -- '^" + realityVPSName + "$'"
				if script != want {
					t.Fatalf("status query = %q, want %q", script, want)
				}
				return tc.out, tc.err
			}
			status, err := p.GetStatus(context.Background(), realityVPSID)
			if status != tc.status || (err != nil) != tc.failed {
				t.Fatalf("GetStatus = (%q, %v), want (%q, error=%v)", status, err, tc.status, tc.failed)
			}
			if tc.err != nil && !errors.Is(err, tc.err) {
				t.Fatalf("lost transport error: %v", err)
			}
		})
	}
}

func TestRealityVPSDestroyPropagatesFailureAndRetainsOwnership(t *testing.T) {
	p := realityManagedVPS()
	transportErr := errors.New("delete denied")
	calls := 0
	p.runSSH = func(_ context.Context, host, key, script string) ([]byte, error) {
		calls++
		if script != "sudo -n lxc delete -f -- '"+realityVPSName+"'" {
			t.Fatalf("unexpected destroy script: %s", script)
		}
		if calls == 1 {
			return []byte("container busy"), transportErr
		}
		return nil, nil
	}
	if err := p.Destroy(context.Background(), realityVPSID); !errors.Is(err, transportErr) || !strings.Contains(err.Error(), "container busy") {
		t.Fatalf("Destroy error = %v, want original error and remote diagnostic", err)
	}
	if len(p.instances) != 1 {
		t.Fatal("failed delete discarded ownership")
	}
	if err := p.Destroy(context.Background(), realityVPSID); err != nil {
		t.Fatalf("retry destroy: %v", err)
	}
	if len(p.instances) != 0 {
		t.Fatal("successful delete retained ownership")
	}
	if err := p.Destroy(context.Background(), realityVPSID); err == nil || calls != 2 {
		t.Fatalf("unknown instance destroy = %v, SSH calls = %d", err, calls)
	}
}

func TestRealityVPSOwnershipPinsHostKeyAndContainer(t *testing.T) {
	t.Setenv("VPS_SSH_HOST", "first.example")
	t.Setenv("VPS_SSH_KEY", "/first/key")
	p := NewVPSProvider("vps")
	name := ""
	command := "printf '%s' \"a'b; $(touch /tmp/unwanted)\""
	p.runSSH = func(_ context.Context, host, key, script string) ([]byte, error) {
		if host != "first.example" || key != "/first/key" {
			t.Fatalf("operation escaped provisioned host/key: (%q, %q)", host, key)
		}
		switch {
		case strings.HasPrefix(script, "sudo -n lxc launch"):
			name = realityLaunchName(script)
			return nil, nil
		case strings.HasPrefix(script, "sudo -n lxc list"):
			return realityStatusJSON(name, "RUNNING"), nil
		case strings.HasPrefix(script, "sudo -n lxc exec"):
			want := "sudo -n lxc exec " + shellEscape(name) + " -- /bin/sh -c " + shellEscape(command)
			if script != want {
				t.Fatalf("exec escaped instance or command scope: %q", script)
			}
			return []byte("container output"), nil
		case script == "sudo -n lxc delete -f -- "+shellEscape(name):
			return nil, nil
		default:
			t.Fatalf("unexpected SSH script: %s", script)
			return nil, nil
		}
	}
	inst, err := p.Provision(context.Background(), ProvisionRequest{})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VPS_SSH_HOST", "other.example")
	t.Setenv("VPS_SSH_KEY", "/other/key")
	if out, err := p.Exec(context.Background(), inst.ID, command); err != nil || out != "container output" {
		t.Fatalf("Exec = (%q, %v)", out, err)
	}
	if status, err := p.GetStatus(context.Background(), inst.ID); err != nil || status != "running" {
		t.Fatalf("GetStatus = (%q, %v)", status, err)
	}
	other := NewVPSProvider("vps")
	other.runSSH = func(context.Context, string, string, string) ([]byte, error) {
		t.Fatal("another provider accessed an unowned instance")
		return nil, nil
	}
	if _, err := other.Exec(context.Background(), inst.ID, "true"); err == nil {
		t.Fatal("another provider accepted an unowned instance")
	}
	if err := p.Destroy(context.Background(), inst.ID); err != nil {
		t.Fatal(err)
	}
}

func TestRealityVPSMetricsAreExplicitlyUnsupported(t *testing.T) {
	p := realityManagedVPS()
	p.runSSH = func(context.Context, string, string, string) ([]byte, error) {
		t.Fatal("instance metrics queried the SSH host")
		return nil, nil
	}
	metrics, err := p.GetMetrics(context.Background(), realityVPSID)
	if metrics != nil || err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("GetMetrics = (%v, %v), want no invented telemetry and unsupported error", metrics, err)
	}
}

func TestRealityVPSExecPreservesOutputAndFailure(t *testing.T) {
	p := realityManagedVPS()
	commandErr := errors.New("container command failed")
	p.runSSH = func(context.Context, string, string, string) ([]byte, error) {
		return []byte("partial output and diagnostic"), commandErr
	}
	out, err := p.Exec(context.Background(), realityVPSID, "exit 7")
	if out != "partial output and diagnostic" || !errors.Is(err, commandErr) {
		t.Fatalf("Exec = (%q, %v), want original output and error", out, err)
	}
}

func TestRealityVPSInstanceNamesUseEntireID(t *testing.T) {
	property := func(a, b [16]byte) bool {
		idA, idB := fmt.Sprintf("vps-%x", a), fmt.Sprintf("vps-%x", b)
		nameA, errA := vpsInstanceName(idA)
		nameB, errB := vpsInstanceName(idB)
		return errA == nil && errB == nil && nameA == "fabric-"+idA && nameB == "fabric-"+idB && (a == b || nameA != nameB)
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 1000}); err != nil {
		t.Fatal(err)
	}
	first := "vps-01230000000000000000000000000000"
	second := "vps-01230000000000000000000000000001"
	nameA, _ := vpsInstanceName(first)
	nameB, _ := vpsInstanceName(second)
	if first[:8] != second[:8] || nameA == nameB {
		t.Fatal("IDs sharing the old truncated prefix collided")
	}
}

func TestRealityVPSConcurrentProvisionHasDistinctOwnership(t *testing.T) {
	t.Setenv("VPS_SSH_HOST", "owned.example")
	p := NewVPSProvider("vps")
	var remoteMu sync.Mutex
	names := make(map[string]bool)
	p.runSSH = func(_ context.Context, host, key, script string) ([]byte, error) {
		if strings.HasPrefix(script, "sudo -n lxc launch") {
			name := realityLaunchName(script)
			remoteMu.Lock()
			defer remoteMu.Unlock()
			if names[name] {
				return nil, fmt.Errorf("container name collision: %s", name)
			}
			names[name] = true
			return nil, nil
		}
		fields := strings.Fields(script)
		name := strings.Trim(strings.Trim(fields[len(fields)-1], "'"), "^$")
		return realityStatusJSON(name, "RUNNING"), nil
	}
	const count = 64
	type result struct {
		inst *Instance
		err  error
	}
	results := make(chan result, count)
	for i := 0; i < count; i++ {
		go func() {
			inst, err := p.Provision(context.Background(), ProvisionRequest{})
			results <- result{inst: inst, err: err}
		}()
	}
	ids := make(map[string]bool)
	for i := 0; i < count; i++ {
		r := <-results
		if r.err != nil || r.inst == nil {
			t.Fatalf("concurrent provision = (%v, %v)", r.inst, r.err)
		}
		if ids[r.inst.ID] {
			t.Fatalf("duplicate provisioned ID: %s", r.inst.ID)
		}
		ids[r.inst.ID] = true
	}
	if len(p.instances) != count || len(names) != count {
		t.Fatalf("ownership/container counts = %d/%d, want %d", len(p.instances), len(names), count)
	}
}

func TestRealityVPSOwnershipRegistryIsBounded(t *testing.T) {
	t.Setenv("VPS_SSH_HOST", "owned.example")
	p := NewVPSProvider("vps")
	for i := 0; i < maxVPSInstances; i++ {
		p.instances[fmt.Sprintf("vps-%032x", i)] = vpsInstance{host: "owned.example"}
	}
	p.runSSH = func(context.Context, string, string, string) ([]byte, error) {
		t.Fatal("full ownership registry invoked SSH")
		return nil, nil
	}
	if inst, err := p.Provision(context.Background(), ProvisionRequest{}); inst != nil || err == nil || len(p.instances) != maxVPSInstances {
		t.Fatalf("full registry provision = (%v, %v), entries = %d", inst, err, len(p.instances))
	}
}

func TestRealityProvidersRejectCanceledContexts(t *testing.T) {
	p := realityManagedVPS()
	p.runSSH = func(context.Context, string, string, string) ([]byte, error) {
		t.Fatal("canceled request invoked SSH")
		return nil, nil
	}
	local := NewLocalProvider("local")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	checks := map[string]func() error{
		"vps-provision":   func() error { _, err := p.Provision(ctx, ProvisionRequest{}); return err },
		"vps-destroy":     func() error { return p.Destroy(ctx, realityVPSID) },
		"vps-status":      func() error { _, err := p.GetStatus(ctx, realityVPSID); return err },
		"vps-exec":        func() error { _, err := p.Exec(ctx, realityVPSID, "echo unwanted"); return err },
		"vps-metrics":     func() error { _, err := p.GetMetrics(ctx, realityVPSID); return err },
		"local-provision": func() error { _, err := local.Provision(ctx, ProvisionRequest{}); return err },
		"local-destroy":   func() error { return local.Destroy(ctx, "local-host") },
		"local-status":    func() error { _, err := local.GetStatus(ctx, "local-host"); return err },
		"local-exec":      func() error { _, err := local.Exec(ctx, "local-host", "echo unwanted"); return err },
		"local-metrics":   func() error { _, err := local.GetMetrics(ctx, "local-host"); return err },
	}
	for name, check := range checks {
		t.Run(name, func(t *testing.T) {
			if err := check(); !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled operation returned %v", err)
			}
		})
	}
}

func TestRealityVPSCommandsCancelInFlight(t *testing.T) {
	t.Setenv("VPS_SSH_HOST", "owned.example")
	checks := map[string]func(context.Context, *VPSProvider) error{
		"provision": func(ctx context.Context, p *VPSProvider) error {
			_, err := p.Provision(ctx, ProvisionRequest{})
			return err
		},
		"destroy": func(ctx context.Context, p *VPSProvider) error { return p.Destroy(ctx, realityVPSID) },
		"status":  func(ctx context.Context, p *VPSProvider) error { _, err := p.GetStatus(ctx, realityVPSID); return err },
		"exec": func(ctx context.Context, p *VPSProvider) error {
			_, err := p.Exec(ctx, realityVPSID, "sleep 60")
			return err
		},
	}
	for name, check := range checks {
		t.Run(name, func(t *testing.T) {
			p := realityManagedVPS()
			started := make(chan struct{})
			p.runSSH = func(ctx context.Context, host, key, script string) ([]byte, error) {
				close(started)
				<-ctx.Done()
				return nil, errors.New("process killed")
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			result := make(chan error, 1)
			go func() { result <- check(ctx, p) }()
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("command never started")
			}
			cancel()
			select {
			case err := <-result:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("in-flight cancellation = %v, want context.Canceled", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("command ignored cancellation")
			}
		})
	}
}

func TestRealitySSHCommandContextCancelsBeforeStart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cmd := buildSSHCommandContext(ctx, "owned.example", "/owned/key", "true")
	// Point at the test executable so this assertion needs neither SSH nor a shell.
	cmd.Path = os.Args[0]
	cmd.Args = []string{os.Args[0], "-test.run=^$"}
	cmd.Err = nil
	if _, err := cmd.CombinedOutput(); !errors.Is(err, context.Canceled) {
		t.Fatalf("CommandContext canceled before start = %v", err)
	}
	if cmd.WaitDelay <= 0 {
		t.Fatal("SSH command has no bound for inherited output pipes")
	}
}

func TestRealitySSHCommandContextCancelsRunningProcess(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "process-started")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := buildSSHCommandContext(ctx, "owned.example", "", "unused")
	// Exercise the real exec.Cmd cancellation path with a harmless Go child.
	cmd.Path = os.Args[0]
	cmd.Args = []string{os.Args[0], "-test.run=^TestRealitySSHCommandProcessHelper$"}
	cmd.Env = append(os.Environ(), "OMEGAVPS_HYPER_CANCEL_HELPER=1", "OMEGAVPS_HYPER_CANCEL_READY="+ready)
	cmd.Err = nil
	result := make(chan error, 1)
	go func() {
		_, err := cmd.CombinedOutput()
		result <- err
	}()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	waiting := true
	for waiting {
		select {
		case err := <-result:
			t.Fatalf("helper exited before cancellation: %v", err)
		case <-deadline.C:
			t.Fatal("helper never reported startup")
		case <-ticker.C:
			if _, err := os.Stat(ready); err == nil {
				waiting = false
			} else if !os.IsNotExist(err) {
				t.Fatalf("read helper startup marker: %v", err)
			}
		}
	}
	cancel()
	select {
	case err := <-result:
		if err == nil || cmd.ProcessState == nil || cmd.ProcessState.Success() {
			t.Fatalf("canceled running process was not terminated: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("running process ignored CommandContext cancellation")
	}
}

func TestRealitySSHCommandProcessHelper(t *testing.T) {
	ready := os.Getenv("OMEGAVPS_HYPER_CANCEL_READY")
	if os.Getenv("OMEGAVPS_HYPER_CANCEL_HELPER") != "1" || ready == "" {
		return
	}
	if err := os.WriteFile(ready, []byte("ready"), 0600); err != nil {
		t.Fatal(err)
	}
	for {
		time.Sleep(time.Second)
	}
}

func TestRealitySSHCommandDelimitsHostAndDisablesPrompts(t *testing.T) {
	cmd := buildSSHCommandContext(context.Background(), "-unexpected-option", "/key with spaces", "echo 'literal'")
	args := cmd.Args
	if len(args) < 4 || args[len(args)-3] != "--" || args[len(args)-2] != "-unexpected-option" || args[len(args)-1] != "echo 'literal'" {
		t.Fatalf("SSH host/script are not delimited arguments: %q", args)
	}
	if !strings.Contains(strings.Join(args, " "), "BatchMode=yes") {
		t.Fatalf("SSH can prompt indefinitely: %q", args)
	}
}

func TestRealityLocalProviderRejectsUnknownScopeAndDestroy(t *testing.T) {
	p := NewLocalProvider("local")
	for _, id := range []string{"", "x", "other-host", "local-host; echo unsafe", realityVPSID} {
		if status, err := p.GetStatus(context.Background(), id); status != "unknown" || err == nil {
			t.Fatalf("unknown local status for %q = (%q, %v)", id, status, err)
		}
		if out, err := p.Exec(context.Background(), id, "echo unwanted"); out != "" || err == nil {
			t.Fatalf("unknown local exec for %q = (%q, %v)", id, out, err)
		}
		if metrics, err := p.GetMetrics(context.Background(), id); metrics != nil || err == nil {
			t.Fatalf("unknown local metrics for %q = (%v, %v)", id, metrics, err)
		}
		if err := p.Destroy(context.Background(), id); err == nil {
			t.Fatalf("unknown local destroy for %q succeeded", id)
		}
	}
	if err := p.Destroy(context.Background(), "local-host"); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("destroying the host claimed success: %v", err)
	}
	if status, err := p.GetStatus(context.Background(), "local-host"); status != "running" || err != nil {
		t.Fatalf("local host status = (%q, %v)", status, err)
	}
}

func TestRealityLocalMetricsReportOnlyObservedMemory(t *testing.T) {
	p := NewLocalProvider("local")
	metrics, err := p.GetMetrics(context.Background(), "local-host")
	if err != nil {
		if metrics != nil {
			t.Fatalf("unavailable metrics included values: %v", metrics)
		}
		want := "unavailable"
		if runtime.GOOS != "linux" {
			want = "unsupported"
		}
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("GetMetrics error = %v, want explicit %s error", err, want)
		}
		return
	}
	if runtime.GOOS != "linux" {
		t.Fatalf("unsupported platform reported metrics: %v", metrics)
	}
	if len(metrics) != 2 || metrics["ram_mb"] <= 0 || metrics["ram_percent"] < 0 || metrics["ram_percent"] > 100 {
		t.Fatalf("invalid measured RAM metrics: %v", metrics)
	}
	if _, ok := metrics["cpu_percent"]; ok {
		t.Fatalf("CPU percent was fabricated from a default or load average: %v", metrics)
	}
}

func TestRealityLocalMemoryMetricsParseWithoutRoundingOrOrderAssumptions(t *testing.T) {
	for _, data := range []string{
		"MemTotal: 1537 kB\nMemAvailable: 513 kB\n",
		"MemAvailable: 513 kB\nOther: 123 kB\nMemTotal: 1537 kB\n",
	} {
		metrics, err := parseLocalMemoryMetrics([]byte(data))
		if err != nil {
			t.Fatal(err)
		}
		wantPercent := float64(1024) / 1537 * 100
		if metrics["ram_mb"] != float64(1537)/1024 || math.Abs(metrics["ram_percent"]-wantPercent) > 1e-10 || len(metrics) != 2 {
			t.Fatalf("RAM metrics = %v, want precise total and usage %v", metrics, wantPercent)
		}
	}
}

func TestRealityLocalMemoryMetricsRejectUnavailableOrMalformedData(t *testing.T) {
	for _, data := range []string{
		"", "MemTotal: 1024 kB\n", "MemAvailable: 10 kB\n",
		"MemTotal: 0 kB\nMemAvailable: 0 kB\n",
		"MemTotal: 100 kB\nMemAvailable: 101 kB\n",
		"MemTotal: -1 kB\nMemAvailable: 0 kB\n",
		"MemTotal: 100x kB\nMemAvailable: 50 kB\n",
		"MemTotal: 100 MB\nMemAvailable: 50 kB\n",
		"MemTotal: 100 kB extra\nMemAvailable: 50 kB\n",
		"MemTotal: 18446744073709551616 kB\nMemAvailable: 0 kB\n",
		"MemTotal: 100 kB\nMemAvailable: NaN kB\n",
		"MemTotal: 100 kB\nMemAvailable: 50 kB\nMemTotal: 200 kB\n",
	} {
		if metrics, err := parseLocalMemoryMetrics([]byte(data)); metrics != nil || err == nil {
			t.Fatalf("invalid RAM input %q = (%v, %v), want unavailable error and no defaults", data, metrics, err)
		}
	}
}

func TestRealityLocalMemoryMetricsProperties(t *testing.T) {
	property := func(totalSeed, availableSeed uint32) bool {
		total := uint64(totalSeed) + 1
		available := uint64(availableSeed) % (total + 1)
		data := []byte(fmt.Sprintf("MemAvailable: %d kB\nMemTotal: %d kB\n", available, total))
		metrics, err := parseLocalMemoryMetrics(data)
		if err != nil || len(metrics) != 2 {
			return false
		}
		percent := metrics["ram_percent"]
		return !math.IsNaN(percent) && !math.IsInf(percent, 0) && percent >= 0 && percent <= 100 && metrics["ram_mb"] == float64(total)/1024 && math.Abs(percent-float64(total-available)/float64(total)*100) < 1e-10
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 1000}); err != nil {
		t.Fatal(err)
	}
}

func TestRealityLocalExecCancellationPreventsSideEffect(t *testing.T) {
	p := NewLocalProvider("local")
	marker := filepath.Join(t.TempDir(), "must-not-exist")
	command := "printf unwanted > " + shellEscape(marker)
	if runtime.GOOS == "windows" {
		command = "echo unwanted > \"" + marker + "\""
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.Exec(ctx, "local-host", command); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled local exec = %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("canceled command created a file or stat failed unexpectedly: %v", err)
	}
}

func FuzzRealityVPSRejectsUnmanagedIDs(f *testing.F) {
	for _, id := range []string{"", "x", "vps-", "nonexistent-instance", "vps-0123456789abcdef0123456789abcdee", realityVPSID, "vps-0123456789abcdef0123456789abcde;", strings.Repeat("a", 256)} {
		f.Add(id)
	}
	f.Fuzz(func(t *testing.T, id string) {
		p := realityManagedVPS()
		calls := 0
		p.runSSH = func(context.Context, string, string, string) ([]byte, error) {
			calls++
			return nil, errors.New("test transport failure")
		}
		if id == realityVPSID {
			name, err := vpsInstanceName(id)
			if err != nil || name != realityVPSName {
				t.Fatalf("known ID mapping = (%q, %v)", name, err)
			}
			return
		}
		if err := p.Destroy(context.Background(), id); err == nil {
			t.Fatalf("unmanaged destroy %q succeeded", id)
		}
		if status, err := p.GetStatus(context.Background(), id); err == nil || status != "unknown" {
			t.Fatalf("unmanaged status %q = (%q, %v)", id, status, err)
		}
		if out, err := p.Exec(context.Background(), id, "echo unwanted"); err == nil || out != "" {
			t.Fatalf("unmanaged exec %q = (%q, %v)", id, out, err)
		}
		if metrics, err := p.GetMetrics(context.Background(), id); err == nil || metrics != nil {
			t.Fatalf("unmanaged metrics %q = (%v, %v)", id, metrics, err)
		}
		if calls != 0 {
			t.Fatalf("unmanaged ID %q invoked SSH %d times", id, calls)
		}
	})
}
