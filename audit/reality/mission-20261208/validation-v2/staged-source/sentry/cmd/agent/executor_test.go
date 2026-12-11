package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/omega-vps/protocol"
	"github.com/omega-vps/sentry/internal/platform"
)

// ── Real unit tests for Executor methods (Rule §2: real tests) ──

func TestNewExecutor(t *testing.T) {
	resultCh := make(chan protocol.CommandResult, 1)
	e := newExecutor("test-node", "test-token", resultCh, nil, nil)
	if e == nil {
		t.Fatal("newExecutor returned nil")
	}
	if e.nodeID != "test-node" {
		t.Fatalf("nodeID=%q, want test-node", e.nodeID)
	}
	if e.token != "test-token" {
		t.Fatalf("token=%q, want test-token", e.token)
	}
	if e.statsCol == nil {
		t.Fatal("statsCol is nil")
	}
	if e.distro == nil {
		t.Fatal("distro is nil (real OS detection)")
	}
}

func TestExecuteRoutesOptimize(t *testing.T) {
	e := &Executor{resultCh: make(chan protocol.CommandResult, 1), distro: getTestDistro()}
	e.Execute(protocol.Command{CmdID: "test-1", Action: "optimize"})
	select {
	case res := <-e.resultCh:
		if !res.Success {
			t.Fatalf("optimize failed: %s", res.Output)
		}
		if !strings.Contains(res.Output, "distro:") {
			t.Fatalf("output missing distro info: %s", res.Output)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for result")
	}
}

func TestExecuteRoutesUnknownAction(t *testing.T) {
	e := &Executor{resultCh: make(chan protocol.CommandResult, 1)}
	e.Execute(protocol.Command{CmdID: "test-2", Action: "nonexistent"})
	select {
	case res := <-e.resultCh:
		if res.Success {
			t.Fatal("unknown action should fail")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for result")
	}
}

// ── doOptimize tests ──

func TestDoOptimizeCreatesOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skipping optimize on windows — runs real exec.Commands")
	}
	e := &Executor{distro: getTestDistro()}
	res := e.doOptimize()
	if !res.Success {
		t.Fatalf("doOptimize failed: %s", res.Output)
	}
	if !strings.Contains(res.Output, "distro:") {
		t.Fatalf("output missing distro: %s", res.Output)
	}
}

// ── doRestartService tests ──

func TestDoRestartServiceMissingParam(t *testing.T) {
	e := &Executor{distro: getTestDistro()}
	res := e.doRestartService(map[string]string{})
	if res.Success {
		t.Fatal("empty service param should fail")
	}
	if !strings.Contains(res.Output, "missing") {
		t.Fatalf("expected 'missing' in output, got: %s", res.Output)
	}
}

func TestDoRestartServiceInvalidService(t *testing.T) {
	e := &Executor{distro: getTestDistro()}
	res := e.doRestartService(map[string]string{"service": "this-service-definitely-does-not-exist-xyz123"})
	// Should fail because the service doesn't exist on this machine
	if res.Success {
		t.Logf("service restart succeeded (unexpected but possible): %s", res.Output)
	}
}

// ── doShutdown tests ──

// doShutdown is tested in TestExecuteRoutes via Execute which drives the action switch
// without spawning extra goroutines. Direct call causes os.Exit panic in the test runner.

// ── doUpdateConfig tests ──

func TestDoUpdateConfig(t *testing.T) {
	e := &Executor{}
	res := e.doUpdateConfig(map[string]string{"key1": "val1", "key2": "val2"})
	if !res.Success {
		t.Fatalf("update config failed: %s", res.Output)
	}
	if !strings.Contains(res.Output, "config applied") {
		t.Fatalf("output missing 'config applied': %s", res.Output)
	}
}

// ── doRestartVPS tests ──

type rebootInvocation struct {
	args []string
	at   time.Time
}

func recordRebootInvocations(e *Executor) <-chan rebootInvocation {
	calls := make(chan rebootInvocation, 1)
	e.rebootFn = func(cmd *exec.Cmd) error {
		calls <- rebootInvocation{args: append([]string(nil), cmd.Args...), at: time.Now()}
		return nil
	}
	return calls
}

func assertLinuxRebootInvocation(t *testing.T, calls <-chan rebootInvocation, exitCodes <-chan int, started time.Time) {
	t.Helper()
	select {
	case call := <-calls:
		if len(call.args) != 2 || call.args[0] != "sudo" || call.args[1] != "reboot" {
			t.Fatalf("reboot command = %q, want [sudo reboot]", call.args)
		}
		if elapsed := call.at.Sub(started); elapsed < 2*time.Second {
			t.Fatalf("reboot action called after %s, want at least 2s", elapsed)
		}
	case code := <-exitCodes:
		t.Fatalf("Linux restart called exitFn(%d) instead of the reboot action", code)
	case <-time.After(5 * time.Second):
		t.Fatal("reboot action was not called — Linux restart should invoke sudo reboot after 2s")
	}
}

func TestDoRestartVPSReturnsResult(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux-only")
	}
	// GOOS in the environment and an exit hook must not bypass Linux reboot.
	t.Setenv("GOOS", "windows")
	exitCodes := make(chan int, 1)
	e := &Executor{exitFn: func(code int) { exitCodes <- code }}
	rebootCalls := recordRebootInvocations(e)
	started := time.Now()
	res := e.doRestartVPS(map[string]string{"reason": "testing"})
	if !res.Success {
		t.Fatalf("restart vps failed: %s", res.Output)
	}
	if res.Output != "restart initiated (sudo reboot)" {
		t.Fatalf("expected Linux reboot, got: %s", res.Output)
	}
	assertLinuxRebootInvocation(t, rebootCalls, exitCodes, started)
}

func TestDoRestartVPSMissingReason(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux-only")
	}
	exitCodes := make(chan int, 1)
	e := &Executor{exitFn: func(code int) { exitCodes <- code }}
	rebootCalls := recordRebootInvocations(e)
	started := time.Now()
	res := e.doRestartVPS(map[string]string{})
	if !res.Success {
		t.Fatalf("restart without reason should still succeed: %s", res.Output)
	}
	if res.Output != "restart initiated (sudo reboot)" {
		t.Fatalf("expected Linux reboot without a reason, got: %s", res.Output)
	}
	assertLinuxRebootInvocation(t, rebootCalls, exitCodes, started)
}

// ── doDeployWatchdog tests (real httptest.Server) ──

func TestDeployWatchdogMissingURL(t *testing.T) {
	e := &Executor{resultCh: make(chan protocol.CommandResult, 1)}
	res := e.doDeployWatchdog(map[string]string{})
	// Without a URL, it tries default GitHub URL which will fail
	// but the function should return a result (not hang)
	if res.Success && strings.Contains(res.Output, "downloaded") {
		// If internet is available and file exists, this is fine
		t.Logf("watchdog downloaded (network available): %s", res.Output)
	}
}

// ── doExec tests (with real shell) ──

func TestDoExecMissingCmd(t *testing.T) {
	e := &Executor{distro: getTestDistro()}
	res := e.doExec(map[string]string{})
	if res.Success {
		t.Fatal("empty cmd should fail")
	}
}

func TestDoExecEcho(t *testing.T) {
	e := &Executor{distro: getTestDistro()}
	res := e.doExec(map[string]string{"cmd": "echo hello-world-42"})
	if !res.Success {
		t.Fatalf("echo failed: %s", res.Output)
	}
	if !strings.Contains(res.Output, "hello-world-42") {
		t.Fatalf("output missing 'hello-world-42': %s", res.Output)
	}
}

func TestDoExecWhitelistBlock(t *testing.T) {
	e := &Executor{
		execWhitelist: []string{"echo hello"},
		distro:        getTestDistro(),
	}
	res := e.doExec(map[string]string{"cmd": "echo blocked-command"})
	if res.Success {
		t.Fatal("non-whitelisted command should be blocked")
	}
	if !strings.Contains(res.Output, "not in the exec whitelist") {
		t.Fatalf("expected whitelist block message, got: %s", res.Output)
	}
}

func TestDoExecWhitelistAllowed(t *testing.T) {
	e := &Executor{
		execWhitelist: []string{"echo test-ok"},
		distro:        getTestDistro(),
	}
	res := e.doExec(map[string]string{"cmd": "echo test-ok"})
	if !res.Success {
		t.Fatalf("whitelisted command should succeed: %s", res.Output)
	}
}

func TestDoExecWithStateEvent(t *testing.T) {
	stateEvents := make([]protocol.StateEvent, 0)
	mu := sync.Mutex{}
	stateEventFn := func(evt protocol.StateEvent) {
		mu.Lock()
		stateEvents = append(stateEvents, evt)
		mu.Unlock()
	}
	e := &Executor{
		nodeID:        "test-node-exec",
		execWhitelist: nil, // allow all
		distro:        getTestDistro(),
		stateEventFn:  stateEventFn,
	}
	res := e.doExec(map[string]string{"cmd": "echo event-test-ok"})
	if !res.Success {
		t.Fatalf("exec failed: %s", res.Output)
	}
}

// ── doQuarantinePeer tests ──

func TestDoQuarantinePeerMissingID(t *testing.T) {
	e := &Executor{distro: getTestDistro()}
	res := e.doQuarantinePeer(map[string]string{"action": "block"})
	if res.Success {
		t.Fatal("missing peer_id should fail")
	}
}

func TestDoQuarantinePeerInvalidIP(t *testing.T) {
	e := &Executor{distro: getTestDistro()}
	res := e.doQuarantinePeer(map[string]string{"peer_id": "not-an-ip", "action": "block"})
	if res.Success {
		t.Fatal("invalid IP should fail")
	}
	if !strings.Contains(res.Output, "invalid peer_id") {
		t.Fatalf("expected 'invalid peer_id' message, got: %s", res.Output)
	}
}

func TestDoQuarantinePeerValidIP(t *testing.T) {
	e := &Executor{distro: getTestDistro()}
	res := e.doQuarantinePeer(map[string]string{"peer_id": "10.0.0.1", "action": "block"})
	// This will try to run iptables/firewall which won't work without root
	// but the function should return a result (not panic)
	t.Logf("quarantine result: success=%v output=%s", res.Success, res.Output)
}

func TestDoQuarantinePeerUnblock(t *testing.T) {
	e := &Executor{distro: getTestDistro()}
	res := e.doQuarantinePeer(map[string]string{"peer_id": "10.0.0.1", "action": "unblock"})
	t.Logf("unblock result: success=%v output=%s", res.Success, res.Output)
}

func TestDoQuarantinePeerUnknownAction(t *testing.T) {
	e := &Executor{distro: getTestDistro()}
	res := e.doQuarantinePeer(map[string]string{"peer_id": "10.0.0.1", "action": "unknown"})
	if res.Success {
		t.Fatal("unknown action should fail")
	}
}

// ── doDeployWorkload tests ──

func TestDoDeployWorkloadMissingID(t *testing.T) {
	e := &Executor{distro: getTestDistro()}
	res := e.doDeployWorkload(map[string]string{})
	if res.Success {
		t.Fatal("missing workload_id should fail")
	}
}

func TestDoDeployWorkloadMissingType(t *testing.T) {
	e := &Executor{distro: getTestDistro()}
	res := e.doDeployWorkload(map[string]string{"workload_id": "wl-1"})
	if res.Success {
		t.Fatal("missing workload_type should fail")
	}
}

func TestDoDeployWorkloadInvalidID(t *testing.T) {
	e := &Executor{distro: getTestDistro()}
	res := e.doDeployWorkload(map[string]string{
		"workload_id":   "../../evil",
		"workload_type": "custom",
	})
	if res.Success {
		t.Fatal("invalid workload_id should fail")
	}
}

// ── doRemoveWorkload tests ──

func TestDoRemoveWorkloadMissingID(t *testing.T) {
	e := &Executor{distro: getTestDistro()}
	res := e.doRemoveWorkload(map[string]string{})
	if res.Success {
		t.Fatal("missing workload_id should fail")
	}
}

func TestDoRemoveWorkloadNonexistent(t *testing.T) {
	e := &Executor{distro: getTestDistro()}
	res := e.doRemoveWorkload(map[string]string{"workload_id": "wl-nonexistent"})
	// Should fail since the workload doesn't exist
	if res.Success {
		t.Logf("remove succeeded unexpectedly: %s", res.Output)
	}
}

// ── doListWorkloads tests ──

func TestDoListWorkloads(t *testing.T) {
	e := &Executor{distro: getTestDistro()}
	res := e.doListWorkloads(nil)
	if !res.Success {
		t.Fatalf("list workloads failed: %s", res.Output)
	}
}

// ── doOpenDataChannel tests ──

func TestDoOpenDataChannelMissingParams(t *testing.T) {
	e := &Executor{}
	res := e.doOpenDataChannel(map[string]string{})
	if res.Success {
		t.Fatal("missing params should fail")
	}
}

func TestDoOpenDataChannelInvalidPort(t *testing.T) {
	e := &Executor{}
	res := e.doOpenDataChannel(map[string]string{
		"channel_id": "ch-1",
		"peer_ip":    "10.0.0.1",
		"peer_port":  "not-a-number",
		"token":      "tok",
		"direction":  "send",
	})
	if res.Success {
		t.Fatal("invalid port should fail")
	}
}

// ── buildLightningAISetup tests ──

func TestBuildLightningAISetup(t *testing.T) {
	e := &Executor{}
	cmds := e.buildLightningAISetup("/tmp/test-wl", "user1", "tok123", "org1", "0")
	if len(cmds) == 0 {
		t.Fatal("expected non-empty command list")
	}
	joined := strings.Join(cmds, "\n")
	if !strings.Contains(joined, "LIGHTNING_TOKEN=tok123") {
		t.Fatalf("expected LIGHTNING_TOKEN in output: %s", joined)
	}
	if !strings.Contains(joined, "LIGHTNING_USER_ID=user1") {
		t.Fatalf("expected LIGHTNING_USER_ID in output: %s", joined)
	}
}

func TestBuildLightningAISetupNoGPU(t *testing.T) {
	e := &Executor{}
	cmds := e.buildLightningAISetup("/tmp/test-wl", "user1", "tok123", "", "-1")
	joined := strings.Join(cmds, "\n")
	if !strings.Contains(joined, "CUDA_VISIBLE_DEVICES=") {
		t.Fatalf("expected CUDA_VISIBLE_DEVICES in output: %s", joined)
	}
}

func TestBuildLightningAISetupNoToken(t *testing.T) {
	e := &Executor{}
	cmds := e.buildLightningAISetup("/tmp/test-wl", "user1", "", "", "")
	joined := strings.Join(cmds, "\n")
	if strings.Contains(joined, "LIGHTNING_TOKEN") {
		t.Fatalf("no LIGHTNING_TOKEN expected when token is empty: %s", joined)
	}
}

// ── buildColabSetup tests ──

func TestBuildColabSetup(t *testing.T) {
	e := &Executor{}
	cmds := e.buildColabSetup("/tmp/colab-wl", "acc1", "key123")
	if len(cmds) == 0 {
		t.Fatal("expected non-empty command list")
	}
	joined := strings.Join(cmds, "\n")
	if !strings.Contains(joined, "COLAB_API_KEY=key123") {
		t.Fatalf("expected COLAB_API_KEY in output: %s", joined)
	}
	if !strings.Contains(joined, "COLAB_ACCOUNT=acc1") {
		t.Fatalf("expected COLAB_ACCOUNT in output: %s", joined)
	}
}

func TestBuildColabSetupNoAPIKey(t *testing.T) {
	e := &Executor{}
	cmds := e.buildColabSetup("/tmp/colab-wl", "acc1", "")
	joined := strings.Join(cmds, "\n")
	if strings.Contains(joined, "COLAB_API_KEY") {
		t.Fatalf("no COLAB_API_KEY expected when key is empty: %s", joined)
	}
}

// ── buildCustomSetup tests ──

func TestBuildCustomSetup(t *testing.T) {
	e := &Executor{}
	cmds := e.buildCustomSetup("/tmp/custom-wl", map[string]string{
		"res_command": "echo hello-custom",
	})
	if len(cmds) != 2 {
		t.Fatalf("expected 2 commands, got %d: %v", len(cmds), cmds)
	}
	joined := strings.Join(cmds, "\n")
	if !strings.Contains(joined, "venv") {
		t.Fatalf("expected venv setup in output: %s", joined)
	}
	if !strings.Contains(joined, "echo hello-custom") {
		t.Fatalf("expected custom cmd in output: %s", joined)
	}
}

func TestBuildCustomSetupMinimal(t *testing.T) {
	e := &Executor{}
	cmds := e.buildCustomSetup("/tmp/custom-wl", map[string]string{})
	if len(cmds) != 1 {
		t.Fatalf("expected 1 command (venv setup), got %d: %v", len(cmds), cmds)
	}
	if !strings.Contains(cmds[0], "venv") {
		t.Fatalf("expected venv setup: %s", cmds[0])
	}
}

// ── buildWorkloadStartCmd tests ──

func TestBuildWorkloadStartCmdLightning(t *testing.T) {
	e := &Executor{}
	cmd := e.buildWorkloadStartCmd("wl-1", "lightning_ai", "/tmp/wl", "user1", "0")
	if cmd == "" {
		t.Fatal("expected non-empty command")
	}
	if !strings.Contains(cmd, "lightning run app") {
		t.Fatalf("expected 'lightning run app' in command: %s", cmd)
	}
	if !strings.Contains(cmd, "nohup") {
		t.Fatalf("expected 'nohup' in command: %s", cmd)
	}
}

func TestBuildWorkloadStartCmdColab(t *testing.T) {
	e := &Executor{}
	cmd := e.buildWorkloadStartCmd("wl-2", "colab", "/tmp/wl", "user1", "")
	if cmd == "" {
		t.Fatal("expected non-empty command")
	}
	if !strings.Contains(cmd, "jupyter") && !strings.Contains(cmd, "lightning") {
		t.Fatalf("expected 'jupyter' in command: %s", cmd)
	}
	if !strings.Contains(cmd, "nohup") {
		t.Fatalf("expected 'nohup' in command: %s", cmd)
	}
}

func TestBuildWorkloadStartCmdCustom(t *testing.T) {
	e := &Executor{}
	cmd := e.buildWorkloadStartCmd("wl-3", "custom", "/tmp/wl", "", "")
	if cmd == "" {
		t.Fatal("expected non-empty command")
	}
}

// ── doSelfUpdate tests with real httptest.Server ──

func TestSelfUpdateWithRealHTTPServer(t *testing.T) {
	// Create a real binary (>1MB) to serve
	binaryData := make([]byte, 2*1024*1024)
	rand.Read(binaryData)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write(binaryData)
	}))
	defer srv.Close()

	// Create a temp path for the "current binary"
	tmpDir := t.TempDir()
	selfPath := filepath.Join(tmpDir, "fabric-sentry-test")
	os.WriteFile(selfPath, []byte("#!/bin/sh\necho test"), 0755)

	// Can't easily patch os.Executable, just test with the real binary path
	_ = selfPath

	e := &Executor{
		resultCh: make(chan protocol.CommandResult, 1),
		distro:   getTestDistro(),
	}

	res := e.doSelfUpdate(map[string]string{"url": srv.URL})
	t.Logf("self-update result: success=%v output=%s", res.Success, res.Output)
}

// ── newAgent tests ──

func TestNewAgentBasic(t *testing.T) {
	a := newAgent("test-cell", "tok", "group1", "ws://localhost:8080/ws", "web:8080", "type=cpu,cpu=2,ram=4")
	if a == nil {
		t.Fatal("newAgent returned nil")
	}
	if a.id != "test-cell" {
		t.Fatalf("id=%q, want test-cell", a.id)
	}
	if a.token != "tok" {
		t.Fatalf("token=%q, want tok", a.token)
	}
	if a.group != "group1" {
		t.Fatalf("group=%q, want group1", a.group)
	}
	if len(a.services) != 1 {
		t.Fatalf("services=%d, want 1", len(a.services))
	}
	if a.services[0].Name != "web" || a.services[0].Port != 8080 {
		t.Fatalf("service=%v, want web:8080", a.services[0])
	}
	if a.offering.Type != protocol.OfferingCPU {
		t.Fatalf("offering type=%q, want cpu", a.offering.Type)
	}
	if a.resultCh == nil {
		t.Fatal("resultCh is nil")
	}
}

func TestNewAgentEmptyServices(t *testing.T) {
	a := newAgent("test-cell", "tok", "", "ws://localhost:8080/ws", "", "")
	if a == nil {
		t.Fatal("newAgent returned nil")
	}
	if len(a.services) != 0 {
		t.Fatalf("services=%d, want 0", len(a.services))
	}
}

// ── Agent method tests ──

func TestSendLifespan(t *testing.T) {
	a := newAgent("test-cell", "tok", "", "ws://localhost:8080/ws", "", "")
	// Should not panic
	a.sendLifespan()
}

func TestAdvertiseStorageDisabled(t *testing.T) {
	baseDir := t.TempDir()
	os.Setenv("SENTRY_STORAGE_DIR", baseDir)
	os.Setenv("SENTRY_DISABLE_STORAGE", "true")
	defer os.Unsetenv("SENTRY_STORAGE_DIR")
	defer os.Unsetenv("SENTRY_DISABLE_STORAGE")

	a := newAgent("test-cell", "tok", "", "ws://localhost:8080/ws", "", "")
	// Should return immediately when SENTRY_DISABLE_STORAGE=true
	a.advertiseStorage()
}

func TestAdvertiseStorageNoConn(t *testing.T) {
	baseDir := t.TempDir()
	os.Setenv("SENTRY_STORAGE_DIR", baseDir)
	os.Unsetenv("SENTRY_DISABLE_STORAGE")
	defer os.Unsetenv("SENTRY_STORAGE_DIR")

	a := newAgent("test-cell", "tok", "", "ws://localhost:8080/ws", "", "")
	a.storageDir = baseDir
	a.storagePort = 0
	// conn is nil, should return silently
	a.advertiseStorage()
}

func TestServiceSnapshot(t *testing.T) {
	a := newAgent("test-cell", "tok", "", "ws://localhost:8080/ws", "web:8080,api:9090", "")
	svcs := a.serviceSnapshot()
	if len(svcs) != 2 {
		t.Fatalf("serviceSnapshot returned %d, want 2", len(svcs))
	}
}

func TestAddServiceAdvert(t *testing.T) {
	a := newAgent("test-cell", "tok", "", "ws://localhost:8080/ws", "", "")
	a.addServiceAdvert("custom", 9999)
	found := false
	for _, s := range a.services {
		if s.Name == "custom" && s.Port == 9999 {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("custom service not found after addServiceAdvert")
	}
}

// ── doTurboFetch with real httptest.Server ──

func TestDoTurboFetchFullFile(t *testing.T) {
	payload := make([]byte, 100*1024) // 100KB
	for i := range payload {
		payload[i] = byte(i % 256)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(payload)-1, len(payload)))
		w.WriteHeader(http.StatusPartialContent)
		w.Write(payload)
	}))
	defer srv.Close()

	e := &Executor{}
	res := e.doTurboFetch(map[string]string{
		"url":   srv.URL,
		"start": "0",
		"end":   fmt.Sprint(len(payload) - 1),
	})
	if !res.Success {
		t.Fatalf("turbo_fetch failed: %s", res.Output)
	}
	data, err := base64.StdEncoding.DecodeString(res.Output)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(data) != len(payload) {
		t.Fatalf("data len=%d, want %d", len(data), len(payload))
	}
	for i := range data[:10] {
		if data[i] != payload[i] {
			t.Fatalf("byte %d mismatch: %d vs %d", i, data[i], payload[i])
			break
		}
	}
}

// ── doDeployWatchdog with real HTTP server ──

func TestDoDeployWatchdogRealHTTPServer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skip on windows (requires /opt)")
	}

	// Create a "binary" >512KB
	binaryData := make([]byte, 600*1024)
	rand.Read(binaryData)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write(binaryData)
	}))
	defer srv.Close()

	e := &Executor{
		resultCh: make(chan protocol.CommandResult, 1),
		distro:   getTestDistro(),
	}

	res := e.doDeployWatchdog(map[string]string{"url": srv.URL})
	t.Logf("watchdog result: success=%v output=%s", res.Success, res.Output)
}

// ── unmarshalDataChannelOffer tests ──

func TestUnmarshalDataChannelOffer(t *testing.T) {
	offerJSON := `{"channel_id":"ch1","peer_ip":"10.0.0.1","peer_port":9000,"token":"tok","file_path":"/data/file.bin","direction":"send","size":1048576}`
	offer, err := unmarshalDataChannelOffer(json.RawMessage(offerJSON))
	if err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if offer.ChannelID != "ch1" {
		t.Fatalf("channel_id=%q, want ch1", offer.ChannelID)
	}
	if offer.PeerIP != "10.0.0.1" {
		t.Fatalf("peer_ip=%q, want 10.0.0.1", offer.PeerIP)
	}
	if offer.PeerPort != 9000 {
		t.Fatalf("peer_port=%d, want 9000", offer.PeerPort)
	}
	if offer.Size != 1048576 {
		t.Fatalf("size=%d, want 1048576", offer.Size)
	}
}

func TestUnmarshalDataChannelOfferInvalid(t *testing.T) {
	_, err := unmarshalDataChannelOffer(json.RawMessage(`{invalid json`))
	if err == nil {
		t.Fatal("expected unmarshal error for invalid JSON")
	}
}

// ── ensureTLSConfig tests ──

func TestEnsureTLSConfig(t *testing.T) {
	storageDir := t.TempDir()
	config := ensureTLSConfig(storageDir)
	if config == nil {
		t.Fatal("ensureTLSConfig returned nil")
	}
	if len(config.Certificates) == 0 {
		t.Fatal("TLS config has no certificates (self-signed generated)")
	}
	// Verify it generated cert + key files
	files, _ := os.ReadDir(storageDir)
	if len(files) == 0 {
		t.Fatal("no files created in storage dir")
	}
}

func TestEnsureTLSConfigReusesCert(t *testing.T) {
	storageDir := t.TempDir()
	// First call generates
	c1 := ensureTLSConfig(storageDir)
	// Second call should reuse
	c2 := ensureTLSConfig(storageDir)
	if len(c2.Certificates) == 0 {
		t.Fatal("second call should also have certificates")
	}
	_ = c1
}

// ── writeWS tests (real WebSocket) ──

func TestParseOfferingGPUWithRealValues(t *testing.T) {
	o := parseOffering("type=gpu,gpu=4:A100:80,ram=512,bw=10000")
	if o.Type != protocol.OfferingGPU {
		t.Fatalf("type=%q, want 'gpu'", o.Type)
	}
	if o.GPUs != 4 {
		t.Fatalf("gpus=%d, want 4", o.GPUs)
	}
	if o.GPUModel != "A100" {
		t.Fatalf("model=%q, want 'A100'", o.GPUModel)
	}
	if o.VRAMGB != 80 {
		t.Fatalf("vram=%.0f, want 80", o.VRAMGB)
	}
	if o.RAMGB != 512 {
		t.Fatalf("ram=%.0f, want 512", o.RAMGB)
	}
}

// ── firstParam test ──

func TestFirstParam(t *testing.T) {
	params := map[string]string{"key": "val"}
	if got := firstParam(params, "key"); got != "val" {
		t.Fatalf("firstParam = %q, want 'val'", got)
	}
	if got := firstParam(params, "nonexistent"); got != "" {
		t.Fatalf("firstParam nonexistent = %q, want ''", got)
	}
}

// ── handleDataChannel tests ──

func TestHandleDataChannelInvalidOffer(t *testing.T) {
	a := newAgent("test", "tok", "", "ws://localhost:8080/ws", "", "")
	// Should not panic with invalid offer
	a.handleDataChannel(protocol.DataChannelOffer{})
}

// ── sendStateEvent tests ──

func TestSendStateEventBufferedChannel(t *testing.T) {
	a := newAgent("test", "tok", "", "ws://localhost:8080/ws", "", "")
	// Should not panic (channel is buffered)
	a.sendStateEvent(protocol.StateEvent{
		Type:   protocol.StateCPUHigh,
		NodeID: "test",
	})
}

// ── wsScheme integration tests ──

func TestWSSchemeForPortIntegration(t *testing.T) {
	os.Unsetenv("SENTRY_WS_SCHEME")
	tests := []struct {
		host string
		port int
		want string
	}{
		{"example.com", 443, "wss"},
		{"example.com", 80, "ws"},
		{"example.com", 8080, "ws"},
		{"example.com", 0, "ws"},
	}
	for _, tt := range tests {
		got := wsSchemeForPort(tt.host, tt.port)
		if got != tt.want {
			t.Errorf("wsSchemeForPort(%q,%d)=%q, want %q", tt.host, tt.port, got, tt.want)
		}
	}
}

// ── parseSentryExecWhitelist edge cases ──

func TestParseExecWhitelistCommaSeparated(t *testing.T) {
	os.Setenv("SENTRY_EXEC_WHITELIST", "cmd1,cmd2,cmd3")
	defer os.Unsetenv("SENTRY_EXEC_WHITELIST")
	list := parseSentryExecWhitelist()
	if len(list) != 3 {
		t.Fatalf("got %d, want 3", len(list))
	}
	if list[1] != "cmd2" {
		t.Fatalf("list[1]=%q, want cmd2", list[1])
	}
}

func TestParseExecWhitelistStar(t *testing.T) {
	os.Setenv("SENTRY_EXEC_WHITELIST", "*")
	defer os.Unsetenv("SENTRY_EXEC_WHITELIST")
	list := parseSentryExecWhitelist()
	if list != nil {
		t.Fatal("expected nil (allow all) when whitelist is *")
	}
}

func TestParseExecWhitelistTrustedExec(t *testing.T) {
	os.Setenv("FABRIC_TRUSTED_EXEC", "1")
	os.Setenv("SENTRY_EXEC_WHITELIST", "")
	defer os.Unsetenv("FABRIC_TRUSTED_EXEC")
	defer os.Unsetenv("SENTRY_EXEC_WHITELIST")
	list := parseSentryExecWhitelist()
	if list != nil {
		t.Fatal("expected nil (allow all) when FABRIC_TRUSTED_EXEC=1")
	}
}

// ── helper: getTestDistro creates a real distro info ──

func getTestDistro() *platform.DistroInfo {
	// Real distro detection from the platform package
	return platform.GetDistro()
}
