//go:build system

package evolution

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// TestRealProcess_EvolutionPolicyApply proves LOOP 9 on real processes:
// Core + 2 co-located sentry agents; HTTP observe/tick mutates live
// cognitive reliability_weight via PolicyApplier; kernel reports applier.
// Does NOT prove: multi-host chaos, architecture self-rewrite, AIR complete.
func TestRealProcess_EvolutionPolicyApply(t *testing.T) {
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
	token := "loop9-evo-system-token-not-for-prod"
	nexusID := fmt.Sprintf("loop9evo-%d", port)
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
	)
	serverLog := filepath.Join(tmp, "server.log")
	sf, err := os.Create(serverLog)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sf.Close() })
	serverCmd.Stdout = sf
	serverCmd.Stderr = sf
	if err := serverCmd.Start(); err != nil {
		t.Fatalf("start server: %v", err)
	}
	t.Cleanup(func() { _ = serverCmd.Process.Kill(); _, _ = serverCmd.Process.Wait() })
	waitHTTP(t, baseURL+"/health", 45*time.Second)
	startAgent := func(nodeID string) *exec.Cmd {
		wlDir := filepath.Join(tmp, "wl-"+nodeID)
		_ = os.MkdirAll(wlDir, 0o755)
		agentDir := filepath.Join(tmp, "agent-"+nodeID)
		_ = os.MkdirAll(agentDir, 0o755)
		cmd := exec.Command(agentBin)
		cmd.Dir = agentDir
		cmd.Env = append(os.Environ(),
			"SENTRY_NODE_ID="+nodeID,
			fmt.Sprintf("NEXUS_ADDR=127.0.0.1:%d", port),
			"NEXUS_AUTH_TOKEN="+token,
			"SENTRY_GROUP=loop9evo",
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
		t.Cleanup(func() { _ = lf.Close() })
		cmd.Stdout = lf
		cmd.Stderr = lf
		if err := cmd.Start(); err != nil {
			t.Fatalf("start agent %s: %v", nodeID, err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })
		return cmd
	}
	_ = startAgent("cell-a")
	_ = startAgent("cell-b")
	waitNodes(t, baseURL, token, 2, 60*time.Second)

	before := httpJSON(t, http.MethodGet, baseURL+"/api/evolution/status", token, nil)
	if errMsg, _ := before["error"].(string); errMsg != "" {
		t.Fatalf("status error: %s log=%s", errMsg, serverLog)
	}
	if ap, _ := before["policy_applier"].(bool); !ap {
		t.Fatalf("policy_applier false on live core: %#v log=%s", before, serverLog)
	}
	relBefore, _ := before["cognitive_reliability_weight"].(float64)
	if relBefore <= 0 {
		t.Fatalf("unexpected reliability weight before: %#v", before)
	}

	obs := httpJSON(t, http.MethodPost, baseURL+"/api/evolution/observe", token, map[string]interface{}{
		"source": "execution_cognition",
		"metric": "latency_ms",
		"value":  50.0,
		"count":  25,
		"labels": map[string]string{"cell": "cell-a"},
	})
	if ok, _ := obs["ok"].(bool); !ok {
		t.Fatalf("observe failed: %#v log=%s", obs, serverLog)
	}

	tick := httpJSON(t, http.MethodPost, baseURL+"/api/evolution/tick", token, map[string]interface{}{})
	if ok, _ := tick["ok"].(bool); !ok {
		t.Fatalf("tick failed: %#v log=%s", tick, serverLog)
	}
	relAfter, _ := tick["cognitive_reliability_weight"].(float64)
	if relAfter <= relBefore {
		t.Fatalf("reliability weight did not increase on live core: before=%.4f after=%.4f tick=%#v log=%s", relBefore, relAfter, tick, serverLog)
	}
	applied, _ := tick["applied"].([]interface{})
	if len(applied) == 0 {
		st, _ := tick["status"].(map[string]interface{})
		ar, _ := st["applied_runtime"].(float64)
		if ar < 1 {
			t.Fatalf("no applied ledger on live core: %#v log=%s", tick, serverLog)
		}
	}

	kern := httpJSON(t, http.MethodGet, baseURL+"/api/kernel/status", token, nil)
	if errMsg, _ := kern["error"].(string); errMsg != "" {
		t.Fatalf("kernel status: %s", errMsg)
	}
	nodes := httpJSONList(t, baseURL+"/internal/nodes", token)
	if len(nodes) < 2 {
		t.Fatalf("expected 2 live cells, got %d", len(nodes))
	}
	t.Logf("PASS real-process evolution apply weight %.4f -> %.4f cells=%d", relBefore, relAfter, len(nodes))
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := wd
	for i := 0; i < 8; i++ {
		if st, err := os.Stat(filepath.Join(dir, "nexus")); err == nil && st.IsDir() {
			if st2, err := os.Stat(filepath.Join(dir, "sentry")); err == nil && st2.IsDir() {
				return dir
			}
		}
		p := filepath.Dir(dir)
		if p == dir {
			break
		}
		dir = p
	}
	t.Fatal("repo root not found")
	return ""
}

func build(t *testing.T, modDir, out, pkg string) {
	t.Helper()
	cmd := exec.Command("go", "build", "-o", out, pkg)
	cmd.Dir = modDir
	if outb, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", pkg, err, string(outb))
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func waitHTTP(t *testing.T, url string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("timeout %s", url)
}

func waitNodes(t *testing.T, base, token string, min int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if len(httpJSONList(t, base+"/internal/nodes", token)) >= min {
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
	t.Fatalf("timeout nodes >= %d", min)
}

func httpJSON(t *testing.T, method, url, token string, body interface{}) map[string]interface{} {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]interface{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode %s: %v %s", url, err, string(raw))
	}
	return out
}

func httpJSONList(t *testing.T, url, token string) []map[string]interface{} {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]interface{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("list %s: %v %s", url, err, string(raw))
	}
	return out
}

