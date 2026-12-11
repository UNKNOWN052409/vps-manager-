//go:build system

package objectfabric

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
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

// TestRealProcess_ObjectPutGetDelete proves LOOP 7 system path:
// real Core + 2 co-located sentries, per-cell subdirs under FABRIC_OBJECT_ROOT,
// cell Store/Load/Delete with memory backend disabled.
// Does NOT prove: multi-host isolation, ring, RS, production object store, AIR.
func TestRealProcess_ObjectPutGetDelete(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	root := findRepoRoot(t)
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	dataDir := filepath.Join(tmp, "data")
	objRoot := filepath.Join(tmp, "objects")
	_ = os.MkdirAll(binDir, 0o755)
	_ = os.MkdirAll(dataDir, 0o755)
	_ = os.MkdirAll(objRoot, 0o755)
	serverBin := filepath.Join(binDir, "fabric-server")
	agentBin := filepath.Join(binDir, "sentry-agent")
	if runtime.GOOS == "windows" {
		serverBin += ".exe"
		agentBin += ".exe"
	}
	build(t, filepath.Join(root, "nexus"), serverBin, "./cmd/server")
	build(t, filepath.Join(root, "sentry"), agentBin, "./cmd/agent")
	port := freePort(t)
	token := "loop7-object-system-token-not-for-prod"
	nexusID := fmt.Sprintf("loop7obj-%d", port)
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
		"FABRIC_OBJECT_ROOT="+objRoot,
		"FABRIC_OBJECT_DISABLE_MEMORY=true",
	)
	serverLog := filepath.Join(tmp, "server.log")
	sf, err := os.Create(serverLog)
	if err != nil { t.Fatal(err) }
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
			"SENTRY_GROUP=loop7obj",
			"SENTRY_OFFERING=type=full,cpu=2:2.0,ram=4,disk=20,bw=100",
			"SENTRY_WORKLOAD_DIR="+wlDir,
			"SENTRY_DISABLE_PROXY=true",
			"SENTRY_DISABLE_STORAGE=true",
			"SENTRY_TLS_INSECURE=true",
			"FABRIC_TLS_INSECURE=true",
		)
		lf, err := os.Create(filepath.Join(tmp, nodeID+".log"))
		if err != nil { t.Fatal(err) }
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

	payload := "loop7-system-object-bytes-v1"
	key := "sys/model-weights"
	put := httpJSON(t, http.MethodPost, baseURL+"/api/objects", token, map[string]string{
		"key":  key,
		"data": payload,
	})
	if errMsg, _ := put["error"].(string); errMsg != "" {
		t.Fatalf("PUT failed: %s serverLog=%s", errMsg, serverLog)
	}
	locations, _ := put["locations"].([]interface{})
	wantCells := map[string]bool{"cell:cell-a": false, "cell:cell-b": false}
	for _, loc := range locations {
		s, _ := loc.(string)
		if s == "memory" {
			t.Fatalf("memory location present despite FABRIC_OBJECT_DISABLE_MEMORY: %#v", put)
		}
		if _, ok := wantCells[s]; ok {
			wantCells[s] = true
		}
	}
	for name, ok := range wantCells {
		if !ok {
			t.Fatalf("missing location %s in %#v log=%s", name, put, serverLog)
		}
	}

	keyHash := sha256.Sum256([]byte(key))
	objName := hex.EncodeToString(keyHash[:])
	pathA := filepath.Join(objRoot, "cell-a", objName)
	pathB := filepath.Join(objRoot, "cell-b", objName)
	waitFile := func(p string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			b, err := os.ReadFile(p)
			if err == nil && string(b) == payload {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("object file missing or wrong content path=%s log=%s put=%#v", p, serverLog, put)
	}
	waitFile(pathA)
	waitFile(pathB)

	getURL := baseURL + "/api/objects?key=sys/model-weights"
	get := httpJSON(t, http.MethodGet, getURL, token, nil)
	if errMsg, _ := get["error"].(string); errMsg != "" {
		t.Fatalf("GET failed (memory disabled; must use cell Load): %s", errMsg)
	}
	if data, _ := get["data"].(string); data != payload {
		t.Fatalf("GET data=%q want %q", data, payload)
	}

	del := httpJSON(t, http.MethodDelete, getURL, token, nil)
	if errMsg, _ := del["error"].(string); errMsg != "" {
		t.Fatalf("DELETE failed: %s log=%s", errMsg, serverLog)
	}

	for _, pth := range []string{pathA, pathB} {
		deadline := time.Now().Add(5 * time.Second)
		gone := false
		for time.Now().Before(deadline) {
			_, err := os.Stat(pth)
			if os.IsNotExist(err) {
				gone = true
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if !gone {
			t.Fatalf("file still present after DELETE: %s", pth)
		}
	}

	status, body := httpRaw(t, http.MethodGet, getURL, token, nil)
	if status == http.StatusOK {
		t.Fatalf("GET after DELETE returned 200: %s", string(body))
	}

	t.Logf("PASS cell-only put/get/delete locations=%v pathA=%s pathB=%s", locations, pathA, pathB)
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil { t.Fatal(err) }
	dir := wd
	for i := 0; i < 8; i++ {
		if st, err := os.Stat(filepath.Join(dir, "nexus")); err == nil && st.IsDir() {
			if st2, err := os.Stat(filepath.Join(dir, "sentry")); err == nil && st2.IsDir() { return dir }
		}
		p := filepath.Dir(dir)
		if p == dir { break }
		dir = p
	}
	t.Fatal("repo root not found")
	return ""
}

func build(t *testing.T, modDir, outPath, pkg string) {
	t.Helper()
	cmd := exec.Command("go", "build", "-o", outPath, pkg)
	cmd.Dir = modDir
	outb, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build failed pkg=%s err=%v out=%s", pkg, err, string(outb))
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil { t.Fatal(err) }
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
			if resp.StatusCode == 200 { return }
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", url)
}

func waitNodes(t *testing.T, base, token string, min int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if len(httpJSONList(t, base+"/internal/nodes", token)) >= min { return }
		time.Sleep(300 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %d nodes", min)
}

func httpJSON(t *testing.T, method, url, token string, body interface{}) map[string]interface{} {
	t.Helper()
	status, raw := httpRaw(t, method, url, token, body)
	var out map[string]interface{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode %s status=%d: %v body=%s", url, status, err, string(raw))
	}
	return out
}

func httpRaw(t *testing.T, method, url, token string, body interface{}) (int, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil { t.Fatal(err) }
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil { t.Fatal(err) }
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil { req.Header.Set("Content-Type", "application/json") }
	resp, err := http.DefaultClient.Do(req)
	if err != nil { t.Fatal(err) }
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil { t.Fatal(err) }
	return resp.StatusCode, raw
}

func httpJSONList(t *testing.T, url, token string) []map[string]interface{} {
	t.Helper()
	_, raw := httpRaw(t, http.MethodGet, url, token, nil)
	var out []map[string]interface{}
	if err := json.Unmarshal(raw, &out); err != nil { return nil }
	return out
}

