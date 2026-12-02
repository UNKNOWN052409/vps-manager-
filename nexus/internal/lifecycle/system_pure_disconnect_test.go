//go:build system

package lifecycle

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// TestRealProcessPureDisconnectHealsWorkload proves LOOP 5 residual at system level:
// kill real sentry process (WS close) WITHOUT /api/fleet/crash → Core escalates
// confirmed disconnect → lifecycle migrates workload to survivor cell.
func TestRealProcessPureDisconnectHealsWorkload(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	root := findRepoRoot(t)
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	dataDir := filepath.Join(tmp, "data")
	_ = os.MkdirAll(binDir, 0o755)
	_ = os.MkdirAll(dataDir, 0o755)
	serverBin := filepath.Join(binDir, "fabric-server")
	agentBin := filepath.Join(binDir, "sentry-agent")
	if runtime.GOOS == "windows" {
		serverBin += ".exe"
		agentBin += ".exe"
	}
	build(t, filepath.Join(root, "nexus"), serverBin, "./cmd/server")
	build(t, filepath.Join(root, "sentry"), agentBin, "./cmd/agent")

	port := freePort(t)
	token := "loop5-pure-disc-token-not-for-prod"
	nexusID := fmt.Sprintf("loop5pure-%d", port)
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)

	serverCmd := exec.Command(serverBin)
	serverCmd.Dir = dataDir
	serverCmd.Env = append(os.Environ(),
		"NEXUS_AUTH_TOKEN="+token,
		fmt.Sprintf("NEXUS_PORT=%d", port),
		"NEXUS_ID="+nexusID,
		"NEXUS_DISABLE_TLS=true",
		"FABRIC_ALLOW_INSECURE_CORE=true",
		"BIND_HOST=127.0.0.1",
		// Short confirmed-disconnect grace for system proof (still >0 reconnect window).
		"FABRIC_CONFIRMED_DISCONNECT_GRACE_SEC=2",
	)
	serverLog := filepath.Join(tmp, "server.log")
	sf, err := os.Create(serverLog)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sf.Close() })
	serverCmd.Stdout = sf
	serverCmd.Stderr = sf
	if err := serverCmd.Start(); err != nil {
		t.Fatalf("start server: %v", err)
	}
	t.Cleanup(func() { _ = serverCmd.Process.Kill(); _, _ = serverCmd.Process.Wait() })
	waitHTTP(t, baseURL+"/health", 30*time.Second)

	startAgent := func(nodeID string) *exec.Cmd {
		wlDir := filepath.Join(tmp, "wl-"+nodeID)
		_ = os.MkdirAll(wlDir, 0o755)
		cmd := exec.Command(agentBin)
		cmd.Dir = filepath.Join(tmp, "agent-"+nodeID)
		_ = os.MkdirAll(cmd.Dir, 0o755)
		cmd.Env = append(os.Environ(),
			"SENTRY_NODE_ID="+nodeID,
			fmt.Sprintf("NEXUS_ADDR=127.0.0.1:%d", port),
			"NEXUS_AUTH_TOKEN="+token,
			"SENTRY_GROUP=loop5pure",
			"SENTRY_OFFERING=type=full,cpu=2:2.0,ram=4,disk=20,bw=100",
			"SENTRY_WORKLOAD_DIR="+wlDir,
			"SENTRY_DISABLE_PROXY=true",
			"SENTRY_DISABLE_STORAGE=true",
			"SENTRY_TLS_INSECURE=true",
			"FABRIC_TLS_INSECURE=true",
		)
		lf, err := os.Create(filepath.Join(tmp, nodeID+".log"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { lf.Close() })
		cmd.Stdout = lf
		cmd.Stderr = lf
		if err := cmd.Start(); err != nil {
			t.Fatalf("start agent %s: %v", nodeID, err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })
		return cmd
	}

	agentA := startAgent("cell-a")
	_ = startAgent("cell-b")
	waitNodes(t, baseURL, token, 2, 45*time.Second)

	deployResp := httpJSON(t, http.MethodPost, baseURL+"/api/workloads", token, map[string]interface{}{
		"node_id": "cell-a", "type": "custom", "account": "loop5pure", "gpu_index": -1,
	})
	if errMsg, _ := deployResp["error"].(string); errMsg != "" {
		t.Fatalf("deploy failed: %s log=%s", errMsg, serverLog)
	}
	wlID, _ := deployResp["id"].(string)
	if wlID == "" {
		list := httpJSONList(t, baseURL+"/api/workloads", token)
		if len(list) == 0 {
			t.Fatalf("no workload after deploy: %#v", deployResp)
		}
		wlID, _ = list[0]["id"].(string)
	}

	// Pure disconnect: kill process only — NO /api/fleet/crash.
	if err := agentA.Process.Kill(); err != nil {
		t.Fatalf("kill cell-a: %v", err)
	}
	_, _ = agentA.Process.Wait()
	start := time.Now()

	// Grace 2s + MonitorNodes ticker 5s + heal work → allow up to 45s.
	deadline := time.Now().Add(45 * time.Second)
	healed := false
	for time.Now().Before(deadline) {
		list := httpJSONList(t, baseURL+"/api/workloads", token)
		a, b := 0, 0
		for _, wload := range list {
			node, _ := wload["node_id"].(string)
			status, _ := wload["status"].(string)
			if status == "removed" || status == "stopped" || status == "error" {
				continue
			}
			if node == "cell-a" {
				a++
			}
			if node == "cell-b" {
				b++
			}
		}
		if a == 0 && b > 0 {
			healed = true
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if !healed {
		// Dump fleet status for diagnosis
		nodes := httpJSONList(t, baseURL+"/internal/nodes", token)
		t.Fatalf("pure-disconnect heal failed latency>%s log=%s workloads=%v nodes=%v",
			time.Since(start), serverLog, httpJSONList(t, baseURL+"/api/workloads", token), nodes)
	}
	t.Logf("PASS pure-disconnect system heal latency=%s wl=%s", time.Since(start), wlID)
}
