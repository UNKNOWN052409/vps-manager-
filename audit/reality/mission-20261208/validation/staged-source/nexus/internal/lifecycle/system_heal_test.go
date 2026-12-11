//go:build system

package lifecycle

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

func TestRealProcessKillHealsWorkload(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	root := findRepoRoot(t)
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	dataDir := filepath.Join(tmp, "data")
	os.MkdirAll(binDir, 0o755)
	os.MkdirAll(dataDir, 0o755)
	serverBin := filepath.Join(binDir, "fabric-server")
	agentBin := filepath.Join(binDir, "sentry-agent")
	if runtime.GOOS == "windows" {
		serverBin += ".exe"
		agentBin += ".exe"
	}
	build(t, filepath.Join(root, "nexus"), serverBin, "./cmd/server")
	build(t, filepath.Join(root, "sentry"), agentBin, "./cmd/agent")
	port := freePort(t)
	token := "loop5-system-token-not-for-prod"
	nexusID := fmt.Sprintf("loop5sys-%d", port)
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	serverCmd := exec.Command(serverBin)
	serverCmd.Dir = dataDir
	serverCmd.Env = append(os.Environ(), "NEXUS_AUTH_TOKEN="+token, fmt.Sprintf("NEXUS_PORT=%d", port), "NEXUS_ID="+nexusID, "NEXUS_DISABLE_TLS=true", "FABRIC_ALLOW_INSECURE_CORE=true", "BIND_HOST=127.0.0.1")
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
		cmd.Env = append(os.Environ(), "SENTRY_NODE_ID="+nodeID, fmt.Sprintf("NEXUS_ADDR=127.0.0.1:%d", port), "NEXUS_AUTH_TOKEN="+token, "SENTRY_GROUP=loop5", "SENTRY_OFFERING=type=full,cpu=2:2.0,ram=4,disk=20,bw=100", "SENTRY_WORKLOAD_DIR="+wlDir, "SENTRY_DISABLE_PROXY=true", "SENTRY_DISABLE_STORAGE=true", "SENTRY_TLS_INSECURE=true", "FABRIC_TLS_INSECURE=true")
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
	deployResp := httpJSON(t, http.MethodPost, baseURL+"/api/workloads", token, map[string]interface{}{"node_id": "cell-a", "type": "custom", "account": "loop5", "gpu_index": -1})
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
	if err := agentA.Process.Kill(); err != nil {
		t.Fatalf("kill: %v", err)
	}
	_, _ = agentA.Process.Wait()
	start := time.Now()
	_ = httpJSON(t, http.MethodPost, baseURL+"/api/fleet/crash", token, map[string]string{"node_id": "cell-a"})
	deadline := time.Now().Add(30 * time.Second)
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
		time.Sleep(200 * time.Millisecond)
	}
	if !healed {
		t.Fatalf("heal failed; log=%s workloads=%v", serverLog, httpJSONList(t, baseURL+"/api/workloads", token))
	}
	t.Logf("PASS system heal latency=%s wl=%s", time.Since(start), wlID)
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
