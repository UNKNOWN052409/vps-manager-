//go:build system

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRealProcess_DataDirUsesNEXUS_DATA_DIR(t *testing.T) {
	if testing.Short() { t.Skip("short") }
	root := findRepoRootStep01(t)
	tmp := t.TempDir()
	cwd := filepath.Join(tmp, "cwd")
	data := filepath.Join(tmp, "nexus-data")
	binDir := filepath.Join(tmp, "bin")
	for _, d := range []string{cwd, data, binDir} {
		if err := os.MkdirAll(d, 0o755); err != nil { t.Fatal(err) }
	}
	serverBin := filepath.Join(binDir, "fabric-server")
	if runtime.GOOS == "windows" { serverBin += ".exe" }
	buildStep01(t, filepath.Join(root, "nexus"), serverBin, "./cmd/server")
	port := freePortStep01(t)
	token := "step01-datadir-token-not-for-prod"
	nexusID := fmt.Sprintf("step01data-%d", port)
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	cmd := exec.Command(serverBin)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(),
		"NEXUS_AUTH_TOKEN="+token,
		fmt.Sprintf("NEXUS_PORT=%d", port),
		"NEXUS_ID="+nexusID,
		"NEXUS_DATA_DIR="+data,
		"NEXUS_DISABLE_TLS=true",
		"FABRIC_ALLOW_INSECURE_CORE=true",
		"BIND_HOST=127.0.0.1",
	)
	logPath := filepath.Join(tmp, "server-datadir.log")
	lf, err := os.Create(logPath)
	if err != nil { t.Fatal(err) }
	t.Cleanup(func() { _ = lf.Close() })
	cmd.Stdout, cmd.Stderr = lf, lf
	if err := cmd.Start(); err != nil { t.Fatalf("start: %v", err) }
	t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })
	waitHTTPStep01(t, baseURL+"/health", 45*time.Second)
	deadline := time.Now().Add(10 * time.Second)
	var dbs []string
	for time.Now().Before(deadline) {
		dbs = nil
		_ = filepath.Walk(data, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() { return nil }
			if strings.HasSuffix(info.Name(), ".db") { dbs = append(dbs, path) }
			return nil
		})
		if len(dbs) >= 1 { break }
		time.Sleep(200 * time.Millisecond)
	}
	if len(dbs) == 0 { t.Fatalf("expected sqlite under %s log=%s", data, readFileStep01(logPath)) }
	cwdEntries, _ := os.ReadDir(cwd)
	for _, e := range cwdEntries {
		name := e.Name()
		if strings.HasPrefix(name, "data_") || strings.HasSuffix(name, ".db") {
			t.Fatalf("CWD polluted with %s", name)
		}
	}
}

func TestRealProcess_WSAuthRejectsBadToken(t *testing.T) {
	if testing.Short() { t.Skip("short") }
	root := findRepoRootStep01(t)
	tmp := t.TempDir()
	data := filepath.Join(tmp, "data")
	binDir := filepath.Join(tmp, "bin")
	_ = os.MkdirAll(data, 0o755)
	_ = os.MkdirAll(binDir, 0o755)
	serverBin := filepath.Join(binDir, "fabric-server")
	agentBin := filepath.Join(binDir, "sentry-agent")
	if runtime.GOOS == "windows" { serverBin += ".exe"; agentBin += ".exe" }
	buildStep01(t, filepath.Join(root, "nexus"), serverBin, "./cmd/server")
	buildStep01(t, filepath.Join(root, "sentry"), agentBin, "./cmd/agent")
	port := freePortStep01(t)
	token := "step01-ws-token-not-for-prod"
	nexusID := fmt.Sprintf("step01ws-%d", port)
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	serverCmd := exec.Command(serverBin)
	serverCmd.Dir = data
	serverCmd.Env = append(os.Environ(),
		"NEXUS_AUTH_TOKEN="+token, fmt.Sprintf("NEXUS_PORT=%d", port), "NEXUS_ID="+nexusID,
		"NEXUS_DATA_DIR="+data, "NEXUS_DISABLE_TLS=true", "FABRIC_ALLOW_INSECURE_CORE=true", "BIND_HOST=127.0.0.1",
	)
	sf, err := os.Create(filepath.Join(tmp, "server-ws.log"))
	if err != nil { t.Fatal(err) }
	t.Cleanup(func() { _ = sf.Close() })
	serverCmd.Stdout, serverCmd.Stderr = sf, sf
	if err := serverCmd.Start(); err != nil { t.Fatal(err) }
	t.Cleanup(func() { _ = serverCmd.Process.Kill(); _, _ = serverCmd.Process.Wait() })
	waitHTTPStep01(t, baseURL+"/health", 45*time.Second)
	badDir := filepath.Join(tmp, "agent-bad")
	_ = os.MkdirAll(badDir, 0o755)
	bad := exec.Command(agentBin)
	bad.Dir = badDir
	bad.Env = append(os.Environ(),
		"SENTRY_NODE_ID=cell-bad", fmt.Sprintf("NEXUS_ADDR=127.0.0.1:%d", port),
		"NEXUS_AUTH_TOKEN=definitely-wrong-token", "SENTRY_GROUP=step01",
		"SENTRY_OFFERING=type=full,cpu=2:2.0,ram=4,disk=20,bw=100",
		"SENTRY_WORKLOAD_DIR="+filepath.Join(tmp, "wl-bad"),
		"SENTRY_DISABLE_PROXY=true", "SENTRY_DISABLE_STORAGE=true",
		"SENTRY_TLS_INSECURE=true", "FABRIC_TLS_INSECURE=true",
	)
	bf, _ := os.Create(filepath.Join(tmp, "agent-bad.log"))
	t.Cleanup(func() { _ = bf.Close() })
	bad.Stdout, bad.Stderr = bf, bf
	if err := bad.Start(); err != nil { t.Fatal(err) }
	t.Cleanup(func() { _ = bad.Process.Kill(); _, _ = bad.Process.Wait() })
	time.Sleep(4 * time.Second)
	if n := len(httpJSONListStep01(t, baseURL+"/internal/nodes", token)); n != 0 {
		t.Fatalf("expected 0 nodes with bad token, got %d", n)
	}
	goodDir := filepath.Join(tmp, "agent-good")
	_ = os.MkdirAll(goodDir, 0o755)
	good := exec.Command(agentBin)
	good.Dir = goodDir
	good.Env = append(os.Environ(),
		"SENTRY_NODE_ID=cell-good", fmt.Sprintf("NEXUS_ADDR=127.0.0.1:%d", port),
		"NEXUS_AUTH_TOKEN="+token, "SENTRY_GROUP=step01",
		"SENTRY_OFFERING=type=full,cpu=2:2.0,ram=4,disk=20,bw=100",
		"SENTRY_WORKLOAD_DIR="+filepath.Join(tmp, "wl-good"),
		"SENTRY_DISABLE_PROXY=true", "SENTRY_DISABLE_STORAGE=true",
		"SENTRY_TLS_INSECURE=true", "FABRIC_TLS_INSECURE=true",
	)
	gf, _ := os.Create(filepath.Join(tmp, "agent-good.log"))
	t.Cleanup(func() { _ = gf.Close() })
	good.Stdout, good.Stderr = gf, gf
	if err := good.Start(); err != nil { t.Fatal(err) }
	t.Cleanup(func() { _ = good.Process.Kill(); _, _ = good.Process.Wait() })
	waitNodesStep01(t, baseURL, token, 1, 45*time.Second)
}

func TestRealProcess_APIAuthzBearerRequired(t *testing.T) {
	if testing.Short() { t.Skip("short") }
	root := findRepoRootStep01(t)
	tmp := t.TempDir()
	data := filepath.Join(tmp, "data")
	binDir := filepath.Join(tmp, "bin")
	_ = os.MkdirAll(data, 0o755); _ = os.MkdirAll(binDir, 0o755)
	serverBin := filepath.Join(binDir, "fabric-server")
	if runtime.GOOS == "windows" { serverBin += ".exe" }
	buildStep01(t, filepath.Join(root, "nexus"), serverBin, "./cmd/server")
	port := freePortStep01(t)
	token := "step01-api-token-not-for-prod"
	nexusID := fmt.Sprintf("step01api-%d", port)
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	cmd := exec.Command(serverBin)
	cmd.Dir = data
	cmd.Env = append(os.Environ(),
		"NEXUS_AUTH_TOKEN="+token, fmt.Sprintf("NEXUS_PORT=%d", port), "NEXUS_ID="+nexusID,
		"NEXUS_DATA_DIR="+data, "NEXUS_DISABLE_TLS=true", "FABRIC_ALLOW_INSECURE_CORE=true", "BIND_HOST=127.0.0.1",
	)
	lf, err := os.Create(filepath.Join(tmp, "server-api.log"))
	if err != nil { t.Fatal(err) }
	t.Cleanup(func() { _ = lf.Close() })
	cmd.Stdout, cmd.Stderr = lf, lf
	if err := cmd.Start(); err != nil { t.Fatal(err) }
	t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })
	waitHTTPStep01(t, baseURL+"/health", 45*time.Second)
	resp, err := http.Get(baseURL + "/health")
	if err != nil { t.Fatal(err) }
	resp.Body.Close()
	if resp.StatusCode != 200 { t.Fatalf("health=%d", resp.StatusCode) }
	resp, err = http.Get(baseURL + "/api/stats")
	if err != nil { t.Fatal(err) }
	body, _ := io.ReadAll(resp.Body); resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth /api/stats status=%d body=%s", resp.StatusCode, body)
	}
	req, _ := http.NewRequest(http.MethodGet, baseURL+"/api/stats", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err = http.DefaultClient.Do(req)
	if err != nil { t.Fatal(err) }
	body, _ = io.ReadAll(resp.Body); resp.Body.Close()
	if resp.StatusCode != 200 {
		req2, _ := http.NewRequest(http.MethodGet, baseURL+"/internal/nodes", nil)
		req2.Header.Set("Authorization", "Bearer "+token)
		resp2, err2 := http.DefaultClient.Do(req2)
		if err2 != nil { t.Fatal(err2) }
		b2, _ := io.ReadAll(resp2.Body); resp2.Body.Close()
		if resp2.StatusCode != 200 {
			t.Fatalf("/api/stats=%d %s; /internal/nodes=%d %s", resp.StatusCode, body, resp2.StatusCode, b2)
		}
	}
}

func TestClientSource_NoAuthTokenInQuery(t *testing.T) {
	root := findRepoRootStep01(t)
	src, err := os.ReadFile(filepath.Join(root, "sentry", "cmd", "client", "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	// Build the forbidden snippet without nested quote hell in generators.
	forbidden := "q.Set(" + string([]byte{34}) + "token" + string([]byte{34})
	if strings.Contains(string(src), forbidden) {
		t.Fatal("client still sets token in URL query")
	}
}


func TestRealProcess_StatePathsUnderDataDir(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	root := findRepoRootStep01(t)
	tmp := t.TempDir()
	cwd := filepath.Join(tmp, "cwd")
	data := filepath.Join(tmp, "nexus-data")
	binDir := filepath.Join(tmp, "bin")
	for _, d := range []string{cwd, data, binDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	serverBin := filepath.Join(binDir, "fabric-server")
	if runtime.GOOS == "windows" {
		serverBin += ".exe"
	}
	buildStep01(t, filepath.Join(root, "nexus"), serverBin, "./cmd/server")
	port := freePortStep01(t)
	token := "step01-state-token-not-for-prod"
	nexusID := fmt.Sprintf("step01state-%d", port)
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	cmd := exec.Command(serverBin)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(),
		"NEXUS_AUTH_TOKEN="+token,
		fmt.Sprintf("NEXUS_PORT=%d", port),
		"NEXUS_ID="+nexusID,
		"NEXUS_DATA_DIR="+data,
		"NEXUS_DISABLE_TLS=true",
		"FABRIC_ALLOW_INSECURE_CORE=true",
		"BIND_HOST=127.0.0.1",
	)
	logPath := filepath.Join(tmp, "server-state.log")
	lf, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lf.Close() })
	cmd.Stdout, cmd.Stderr = lf, lf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })
	waitHTTPStep01(t, baseURL+"/health", 45*time.Second)

	kernelDir := filepath.Join(data, "core", nexusID, "kernel")
	deadline := time.Now().Add(15 * time.Second)
	var foundKernel bool
	for time.Now().Before(deadline) {
		if st, err := os.Stat(kernelDir); err == nil && st.IsDir() {
			foundKernel = true
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if !foundKernel {
		t.Fatalf("kernel state dir missing under data root: %s log=%s", kernelDir, readFileStep01(logPath))
	}

	var dbs int
	_ = filepath.Walk(data, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && strings.HasSuffix(info.Name(), ".db") {
			dbs++
		}
		return nil
	})
	if dbs == 0 {
		t.Fatalf("expected sqlite under %s log=%s", data, readFileStep01(logPath))
	}

	_ = filepath.Walk(cwd, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		base := filepath.Base(path)
		rel, _ := filepath.Rel(cwd, path)
		if strings.HasPrefix(base, "data_") || strings.HasSuffix(base, ".db") {
			t.Fatalf("CWD polluted with %s", path)
		}
		if strings.Contains(rel, string(filepath.Separator)+"core"+string(filepath.Separator)) || strings.HasPrefix(rel, "core"+string(filepath.Separator)) {
			t.Fatalf("state leaked into CWD: %s", path)
		}
		return nil
	})
}

func TestRealProcess_DefaultDataRootNotCWD(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	root := findRepoRootStep01(t)
	tmp := t.TempDir()
	cwd := filepath.Join(tmp, "cwd")
	home := filepath.Join(tmp, "home")
	binDir := filepath.Join(tmp, "bin")
	for _, d := range []string{cwd, home, binDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	serverBin := filepath.Join(binDir, "fabric-server")
	if runtime.GOOS == "windows" {
		serverBin += ".exe"
	}
	buildStep01(t, filepath.Join(root, "nexus"), serverBin, "./cmd/server")
	port := freePortStep01(t)
	token := "step01-defaultdir-token-not-for-prod"
	nexusID := fmt.Sprintf("step01def-%d", port)
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	cmd := exec.Command(serverBin)
	cmd.Dir = cwd
	env := []string{}
	for _, e := range os.Environ() {
		up := strings.ToUpper(e)
		if strings.HasPrefix(up, "NEXUS_DATA_DIR=") || strings.HasPrefix(up, "HOME=") || strings.HasPrefix(up, "USERPROFILE=") || strings.HasPrefix(up, "HOMEDRIVE=") || strings.HasPrefix(up, "HOMEPATH=") {
			continue
		}
		env = append(env, e)
	}
	env = append(env,
		"HOME="+home,
		"USERPROFILE="+home,
		"NEXUS_AUTH_TOKEN="+token,
		fmt.Sprintf("NEXUS_PORT=%d", port),
		"NEXUS_ID="+nexusID,
		"NEXUS_DISABLE_TLS=true",
		"FABRIC_ALLOW_INSECURE_CORE=true",
		"BIND_HOST=127.0.0.1",
	)
	logPath := filepath.Join(tmp, "server-default-data.log")
	lf, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lf.Close() })
	cmd.Stdout, cmd.Stderr = lf, lf
	cmd.Env = env
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })
	waitHTTPStep01(t, baseURL+"/health", 45*time.Second)

	entries, _ := os.ReadDir(cwd)
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, "data_") || strings.HasSuffix(name, ".db") {
			t.Fatalf("CWD polluted with %s (default data root must not be process cwd)", name)
		}
	}

	expectRoot := filepath.Join(home, ".fabric", "data")
	deadline := time.Now().Add(12 * time.Second)
	var dbs []string
	for time.Now().Before(deadline) {
		dbs = nil
		_ = filepath.Walk(expectRoot, func(path string, info os.FileInfo, err error) error {
			if err != nil || info == nil || info.IsDir() {
				return nil
			}
			if strings.HasSuffix(info.Name(), ".db") {
				dbs = append(dbs, path)
			}
			return nil
		})
		if len(dbs) >= 1 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if len(dbs) == 0 {
		t.Fatalf("expected sqlite under default home data root %s log=%s", expectRoot, readFileStep01(logPath))
	}
}

func TestRealProcess_TwoCoresIsolatedDataDirs(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	root := findRepoRootStep01(t)
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	dataA := filepath.Join(tmp, "a")
	dataB := filepath.Join(tmp, "b")
	cwdA := filepath.Join(tmp, "cwd-a")
	cwdB := filepath.Join(tmp, "cwd-b")
	for _, d := range []string{binDir, dataA, dataB, cwdA, cwdB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	serverBin := filepath.Join(binDir, "fabric-server")
	if runtime.GOOS == "windows" {
		serverBin += ".exe"
	}
	buildStep01(t, filepath.Join(root, "nexus"), serverBin, "./cmd/server")

	startCore := func(port int, id, token, data, cwd, logName string) *exec.Cmd {
		cmd := exec.Command(serverBin)
		cmd.Dir = cwd
		cmd.Env = append(os.Environ(),
			"NEXUS_AUTH_TOKEN="+token,
			fmt.Sprintf("NEXUS_PORT=%d", port),
			"NEXUS_ID="+id,
			"NEXUS_DATA_DIR="+data,
			"NEXUS_DISABLE_TLS=true",
			"FABRIC_ALLOW_INSECURE_CORE=true",
			"BIND_HOST=127.0.0.1",
		)
		lf, err := os.Create(filepath.Join(tmp, logName))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = lf.Close() })
		cmd.Stdout, cmd.Stderr = lf, lf
		if err := cmd.Start(); err != nil {
			t.Fatalf("start %s: %v", id, err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })
		return cmd
	}

	portA := freePortStep01(t)
	portB := freePortStep01(t)
	idA := fmt.Sprintf("core-a-%d", portA)
	idB := fmt.Sprintf("core-b-%d", portB)
	tokenA := "step01-dual-a-token-not-for-prod"
	tokenB := "step01-dual-b-token-not-for-prod"
	cmdA := startCore(portA, idA, tokenA, dataA, cwdA, "core-a.log")
	cmdB := startCore(portB, idB, tokenB, dataB, cwdB, "core-b.log")

	baseA := fmt.Sprintf("http://127.0.0.1:%d", portA)
	baseB := fmt.Sprintf("http://127.0.0.1:%d", portB)
	waitHTTPStep01(t, baseA+"/health", 45*time.Second)
	waitHTTPStep01(t, baseB+"/health", 45*time.Second)

	collectDBs := func(root string) []string {
		var out []string
		_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil || info == nil || info.IsDir() {
				return nil
			}
			if strings.HasSuffix(info.Name(), ".db") {
				out = append(out, path)
			}
			return nil
		})
		return out
	}

	deadline := time.Now().Add(12 * time.Second)
	var dbsA, dbsB []string
	for time.Now().Before(deadline) {
		dbsA, dbsB = collectDBs(dataA), collectDBs(dataB)
		if len(dbsA) >= 1 && len(dbsB) >= 1 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if len(dbsA) == 0 {
		t.Fatalf("core A: no sqlite under %s log=%s", dataA, readFileStep01(filepath.Join(tmp, "core-a.log")))
	}
	if len(dbsB) == 0 {
		t.Fatalf("core B: no sqlite under %s log=%s", dataB, readFileStep01(filepath.Join(tmp, "core-b.log")))
	}

	for _, pth := range dbsA {
		if strings.HasPrefix(pth, dataB+string(filepath.Separator)) || pth == dataB {
			t.Fatalf("core A db leaked into B: %s", pth)
		}
	}
	for _, pth := range dbsB {
		if strings.HasPrefix(pth, dataA+string(filepath.Separator)) || pth == dataA {
			t.Fatalf("core B db leaked into A: %s", pth)
		}
	}
	for _, cwd := range []string{cwdA, cwdB} {
		entries, _ := os.ReadDir(cwd)
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, "data_") || strings.HasSuffix(name, ".db") {
				t.Fatalf("cwd %s polluted with %s", cwd, name)
			}
		}
	}

	errCh := make(chan error, 2)
	for _, base := range []string{baseA, baseB} {
		base := base
		go func() {
			var last error
			for i := 0; i < 40; i++ {
				resp, err := http.Get(base + "/health")
				if err != nil {
					last = err
					time.Sleep(50 * time.Millisecond)
					continue
				}
				resp.Body.Close()
				if resp.StatusCode != 200 {
					last = fmt.Errorf("%s status %d", base, resp.StatusCode)
				} else {
					last = nil
				}
				time.Sleep(50 * time.Millisecond)
			}
			errCh <- last
		}()
	}
	for i := 0; i < 2; i++ {
		if err := <-errCh; err != nil {
			t.Fatalf("concurrent health: %v", err)
		}
	}
	for _, name := range []string{"core-a.log", "core-b.log"} {
		logBody := strings.ToLower(readFileStep01(filepath.Join(tmp, name)))
		if strings.Contains(logBody, "sqlite_busy") || strings.Contains(logBody, "database is locked") {
			t.Fatalf("sqlite lock seen in %s: %s", name, logBody)
		}
	}
	if cmdA.ProcessState != nil && cmdA.ProcessState.Exited() {
		t.Fatal("core A exited early")
	}
	if cmdB.ProcessState != nil && cmdB.ProcessState.Exited() {
		t.Fatal("core B exited early")
	}
}

func TestRealProcess_GuestCommandPolicyCheck(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	root := findRepoRootStep01(t)
	tmp := t.TempDir()
	data := filepath.Join(tmp, "data")
	binDir := filepath.Join(tmp, "bin")
	_ = os.MkdirAll(data, 0o755)
	_ = os.MkdirAll(binDir, 0o755)
	serverBin := filepath.Join(binDir, "fabric-server")
	if runtime.GOOS == "windows" {
		serverBin += ".exe"
	}
	buildStep01(t, filepath.Join(root, "nexus"), serverBin, "./cmd/server")
	port := freePortStep01(t)
	token := "step01-guest-token-not-for-prod"
	nexusID := fmt.Sprintf("step01guest-%d", port)
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	cmd := exec.Command(serverBin)
	cmd.Dir = data
	cmd.Env = append(os.Environ(),
		"NEXUS_AUTH_TOKEN="+token,
		fmt.Sprintf("NEXUS_PORT=%d", port),
		"NEXUS_ID="+nexusID,
		"NEXUS_DATA_DIR="+data,
		"NEXUS_DISABLE_TLS=true",
		"FABRIC_ALLOW_INSECURE_CORE=true",
		"BIND_HOST=127.0.0.1",
	)
	lf, err := os.Create(filepath.Join(tmp, "server-guest.log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lf.Close() })
	cmd.Stdout, cmd.Stderr = lf, lf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })
	waitHTTPStep01(t, baseURL+"/health", 45*time.Second)

	// Guest may run whoami; guest may not run rm -rf /
	allowBody := map[string]string{"role": "guest", "cell_id": "cell-1", "command": "whoami"}
	denyBody := map[string]string{"role": "guest", "cell_id": "cell-1", "command": "rm -rf /"}

	allow := postJSONAuthStep01(t, baseURL+"/api/policies/commands/check", token, allowBody)
	if allowed, _ := allow["allowed"].(bool); !allowed {
		t.Fatalf("guest whoami should be allowed: %#v", allow)
	}
	deny := postJSONAuthStep01(t, baseURL+"/api/policies/commands/check", token, denyBody)
	if allowed, _ := deny["allowed"].(bool); allowed {
		t.Fatalf("guest rm -rf / should be denied: %#v", deny)
	}

	// No bearer on policy check should 401 (protected API).
	raw, _ := json.Marshal(denyBody)
	resp, err := http.Post(baseURL+"/api/policies/commands/check", "application/json", strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth policy check status=%d", resp.StatusCode)
	}
}

func postJSONAuthStep01(t *testing.T, url, token string, body interface{}) map[string]interface{} {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil { t.Fatal(err) }
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(string(b)))
	if err != nil { t.Fatal(err) }
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil { t.Fatal(err) }
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil { t.Fatal(err) }
	if resp.StatusCode != 200 { t.Fatalf("POST %s status=%d body=%s", url, resp.StatusCode, string(raw)) }
	var out map[string]interface{}
	if err := json.Unmarshal(raw, &out); err != nil { t.Fatalf("decode %s: %v %s", url, err, string(raw)) }
	return out
}

func TestRealProcess_GuestSessionExecDenied(t *testing.T) {
	if testing.Short() { t.Skip("short") }
	root := findRepoRootStep01(t)
	tmp := t.TempDir()
	data := filepath.Join(tmp, "data")
	binDir := filepath.Join(tmp, "bin")
	_ = os.MkdirAll(data, 0o755)
	_ = os.MkdirAll(binDir, 0o755)
	serverBin := filepath.Join(binDir, "fabric-server")
	if runtime.GOOS == "windows" { serverBin += ".exe" }
	buildStep01(t, filepath.Join(root, "nexus"), serverBin, "./cmd/server")
	port := freePortStep01(t)
	adminTok := "step01-guestexec-admin-token-not-for-prod"
	nexusID := fmt.Sprintf("step01gexec-%d", port)
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	cmd := exec.Command(serverBin)
	cmd.Dir = data
	cmd.Env = append(os.Environ(),
		"NEXUS_AUTH_TOKEN="+adminTok,
		fmt.Sprintf("NEXUS_PORT=%d", port),
		"NEXUS_ID="+nexusID,
		"NEXUS_DATA_DIR="+data,
		"NEXUS_DISABLE_TLS=true",
		"FABRIC_ALLOW_INSECURE_CORE=true",
		"BIND_HOST=127.0.0.1",
	)
	lf, err := os.Create(filepath.Join(tmp, "server-gexec.log"))
	if err != nil { t.Fatal(err) }
	t.Cleanup(func() { _ = lf.Close() })
	cmd.Stdout, cmd.Stderr = lf, lf
	if err := cmd.Start(); err != nil { t.Fatal(err) }
	t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })
	waitHTTPStep01(t, baseURL+"/health", 45*time.Second)
	mint := postJSONAuthStep01(t, baseURL+"/api/auth/session", adminTok, map[string]string{
		"label": "guest-step01",
		"role":  "guest",
		"ttl":   "1h",
	})
	guestTok, _ := mint["token"].(string)
	if guestTok == "" { t.Fatalf("no guest token: %#v", mint) }
	body := map[string]string{"node_id": "cell-missing", "command": "rm -rf /"}
	b, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, baseURL+"/api/nodes/exec", strings.NewReader(string(b)))
	if err != nil { t.Fatal(err) }
	req.Header.Set("Authorization", "Bearer "+guestTok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil { t.Fatal(err) }
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("guest dangerous exec status=%d body=%s", resp.StatusCode, raw)
	}
	if !strings.Contains(string(raw), "denied") && !strings.Contains(string(raw), "policy") {
		t.Fatalf("expected policy denial body, got %s", raw)
	}
	mintBody, _ := json.Marshal(map[string]string{"label": "x", "role": "admin"})
	req2, _ := http.NewRequest(http.MethodPost, baseURL+"/api/auth/session", strings.NewReader(string(mintBody)))
	req2.Header.Set("Authorization", "Bearer "+guestTok)
	req2.Header.Set("Content-Type", "application/json")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil { t.Fatal(err) }
	raw2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusForbidden {
		t.Fatalf("guest mint session status=%d body=%s", resp2.StatusCode, raw2)
	}
}

func TestRealProcess_GuestSessionExecAllowWhoami(t *testing.T) {
	if testing.Short() { t.Skip("short") }
	root := findRepoRootStep01(t)
	tmp := t.TempDir()
	data := filepath.Join(tmp, "data")
	binDir := filepath.Join(tmp, "bin")
	_ = os.MkdirAll(data, 0o755)
	_ = os.MkdirAll(binDir, 0o755)
	serverBin := filepath.Join(binDir, "fabric-server")
	agentBin := filepath.Join(binDir, "sentry-agent")
	if runtime.GOOS == "windows" {
		serverBin += ".exe"
		agentBin += ".exe"
	}
	buildStep01(t, filepath.Join(root, "nexus"), serverBin, "./cmd/server")
	buildStep01(t, filepath.Join(root, "sentry"), agentBin, "./cmd/agent")
	port := freePortStep01(t)
	adminTok := "step01-guest-live-admin-token-not-for-prod"
	nexusID := fmt.Sprintf("step01glive-%d", port)
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	cellID := "cell-guest-live"
	serverCmd := exec.Command(serverBin)
	serverCmd.Dir = data
	serverCmd.Env = append(os.Environ(),
		"NEXUS_AUTH_TOKEN="+adminTok,
		fmt.Sprintf("NEXUS_PORT=%d", port),
		"NEXUS_ID="+nexusID,
		"NEXUS_DATA_DIR="+data,
		"NEXUS_DISABLE_TLS=true",
		"FABRIC_ALLOW_INSECURE_CORE=true",
		"BIND_HOST=127.0.0.1",
	)
	sf, err := os.Create(filepath.Join(tmp, "server-glive.log"))
	if err != nil { t.Fatal(err) }
	t.Cleanup(func() { _ = sf.Close() })
	serverCmd.Stdout, serverCmd.Stderr = sf, sf
	if err := serverCmd.Start(); err != nil { t.Fatal(err) }
	t.Cleanup(func() { _ = serverCmd.Process.Kill(); _, _ = serverCmd.Process.Wait() })
	waitHTTPStep01(t, baseURL+"/health", 45*time.Second)
	agentDir := filepath.Join(tmp, "agent-live")
	_ = os.MkdirAll(agentDir, 0o755)
	agent := exec.Command(agentBin)
	agent.Dir = agentDir
	agent.Env = append(os.Environ(),
		"SENTRY_NODE_ID="+cellID,
		fmt.Sprintf("NEXUS_ADDR=127.0.0.1:%d", port),
		"NEXUS_AUTH_TOKEN="+adminTok,
		"SENTRY_GROUP=step01",
		"SENTRY_OFFERING=type=full,cpu=2:2.0,ram=4,disk=20,bw=100",
		"SENTRY_WORKLOAD_DIR="+filepath.Join(tmp, "wl-live"),
		"SENTRY_DISABLE_PROXY=true",
		"SENTRY_DISABLE_STORAGE=true",
		"SENTRY_TLS_INSECURE=true",
		"FABRIC_TLS_INSECURE=true",
	)
	af, err := os.Create(filepath.Join(tmp, "agent-glive.log"))
	if err != nil { t.Fatal(err) }
	t.Cleanup(func() { _ = af.Close() })
	agent.Stdout, agent.Stderr = af, af
	if err := agent.Start(); err != nil { t.Fatal(err) }
	t.Cleanup(func() { _ = agent.Process.Kill(); _, _ = agent.Process.Wait() })
	waitNodesStep01(t, baseURL, adminTok, 1, 45*time.Second)
	mint := postJSONAuthStep01(t, baseURL+"/api/auth/session", adminTok, map[string]string{
		"label": "guest-live-step01",
		"role":  "guest",
		"ttl":   "1h",
	})
	guestTok, _ := mint["token"].(string)
	if guestTok == "" { t.Fatalf("no guest token: %#v", mint) }
	// Dangerous command still denied before offline/exec.
	denyBody, _ := json.Marshal(map[string]string{"node_id": cellID, "command": "rm -rf /"})
	denyReq, err := http.NewRequest(http.MethodPost, baseURL+"/api/nodes/exec", strings.NewReader(string(denyBody)))
	if err != nil { t.Fatal(err) }
	denyReq.Header.Set("Authorization", "Bearer "+guestTok)
	denyReq.Header.Set("Content-Type", "application/json")
	denyResp, err := http.DefaultClient.Do(denyReq)
	if err != nil { t.Fatal(err) }
	denyRaw, _ := io.ReadAll(denyResp.Body)
	denyResp.Body.Close()
	if denyResp.StatusCode != http.StatusForbidden {
		t.Fatalf("guest dangerous exec status=%d body=%s", denyResp.StatusCode, denyRaw)
	}
	// Allowlisted whoami on live cell.
	allowBody, _ := json.Marshal(map[string]string{"node_id": cellID, "command": "whoami", "timeout": "20s"})
	allowReq, err := http.NewRequest(http.MethodPost, baseURL+"/api/nodes/exec", strings.NewReader(string(allowBody)))
	if err != nil { t.Fatal(err) }
	allowReq.Header.Set("Authorization", "Bearer "+guestTok)
	allowReq.Header.Set("Content-Type", "application/json")
	allowResp, err := http.DefaultClient.Do(allowReq)
	if err != nil { t.Fatal(err) }
	allowRaw, _ := io.ReadAll(allowResp.Body)
	allowResp.Body.Close()
	if allowResp.StatusCode != http.StatusOK {
		t.Fatalf("guest whoami status=%d body=%s agent_log=%s", allowResp.StatusCode, allowRaw, readFileStep01(filepath.Join(tmp, "agent-glive.log")))
	}
	var allowOut map[string]interface{}
	if err := json.Unmarshal(allowRaw, &allowOut); err != nil {
		t.Fatalf("decode whoami: %v body=%s", err, allowRaw)
	}
	if ok, _ := allowOut["success"].(bool); !ok {
		t.Fatalf("guest whoami not success: %#v log=%s", allowOut, readFileStep01(filepath.Join(tmp, "agent-glive.log")))
	}
	outStr, _ := allowOut["output"].(string)
	if strings.TrimSpace(outStr) == "" {
		t.Fatalf("empty whoami output: %#v", allowOut)
	}
}

func TestRealProcess_MemberSessionMatrix(t *testing.T) {
	if testing.Short() { t.Skip("short") }
	root := findRepoRootStep01(t)
	tmp := t.TempDir()
	data := filepath.Join(tmp, "data")
	binDir := filepath.Join(tmp, "bin")
	_ = os.MkdirAll(data, 0o755)
	_ = os.MkdirAll(binDir, 0o755)
	serverBin := filepath.Join(binDir, "fabric-server")
	if runtime.GOOS == "windows" { serverBin += ".exe" }
	buildStep01(t, filepath.Join(root, "nexus"), serverBin, "./cmd/server")
	port := freePortStep01(t)
	adminTok := "step01-member-admin-token-not-for-prod"
	nexusID := fmt.Sprintf("step01member-%d", port)
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	cmd := exec.Command(serverBin)
	cmd.Dir = data
	cmd.Env = append(os.Environ(),
		"NEXUS_AUTH_TOKEN="+adminTok,
		fmt.Sprintf("NEXUS_PORT=%d", port),
		"NEXUS_ID="+nexusID,
		"NEXUS_DATA_DIR="+data,
		"NEXUS_DISABLE_TLS=true",
		"FABRIC_ALLOW_INSECURE_CORE=true",
		"BIND_HOST=127.0.0.1",
	)
	lf, err := os.Create(filepath.Join(tmp, "server-member.log"))
	if err != nil { t.Fatal(err) }
	t.Cleanup(func() { _ = lf.Close() })
	cmd.Stdout, cmd.Stderr = lf, lf
	if err := cmd.Start(); err != nil { t.Fatal(err) }
	t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })
	waitHTTPStep01(t, baseURL+"/health", 45*time.Second)
	mint := postJSONAuthStep01(t, baseURL+"/api/auth/session", adminTok, map[string]string{
		"label": "member-step01",
		"role":  "member",
		"ttl":   "1h",
	})
	memberTok, _ := mint["token"].(string)
	if memberTok == "" { t.Fatalf("no member token: %#v", mint) }
	if role, _ := mint["role"].(string); role != "member" {
		t.Fatalf("mint role=%v want member full=%#v", mint["role"], mint)
	}
	req, err := http.NewRequest(http.MethodGet, baseURL+"/api/stats", nil)
	if err != nil { t.Fatal(err) }
	req.Header.Set("Authorization", "Bearer "+memberTok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil { t.Fatal(err) }
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("member /api/stats status=%d body=%s", resp.StatusCode, raw)
	}
	mintBody, _ := json.Marshal(map[string]string{"label": "evil", "role": "admin"})
	req2, err := http.NewRequest(http.MethodPost, baseURL+"/api/auth/session", strings.NewReader(string(mintBody)))
	if err != nil { t.Fatal(err) }
	req2.Header.Set("Authorization", "Bearer "+memberTok)
	req2.Header.Set("Content-Type", "application/json")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil { t.Fatal(err) }
	raw2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusForbidden {
		t.Fatalf("member mint admin session status=%d body=%s", resp2.StatusCode, raw2)
	}
	body := map[string]string{"node_id": "cell-missing", "command": "rm -rf /"}
	b, _ := json.Marshal(body)
	req3, err := http.NewRequest(http.MethodPost, baseURL+"/api/nodes/exec", strings.NewReader(string(b)))
	if err != nil { t.Fatal(err) }
	req3.Header.Set("Authorization", "Bearer "+memberTok)
	req3.Header.Set("Content-Type", "application/json")
	resp3, err := http.DefaultClient.Do(req3)
	if err != nil { t.Fatal(err) }
	raw3, _ := io.ReadAll(resp3.Body)
	resp3.Body.Close()
	if resp3.StatusCode != http.StatusForbidden {
		t.Fatalf("member dangerous exec status=%d body=%s", resp3.StatusCode, raw3)
	}
}

func findRepoRootStep01(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil { t.Fatal(err) }
	dir := wd
	for i := 0; i < 10; i++ {
		if st, err := os.Stat(filepath.Join(dir, "nexus")); err == nil && st.IsDir() {
			if st2, err := os.Stat(filepath.Join(dir, "sentry")); err == nil && st2.IsDir() { return dir }
		}
		parent := filepath.Dir(dir)
		if parent == dir { break }
		dir = parent
	}
	t.Fatal("repo root not found")
	return ""
}

func buildStep01(t *testing.T, modDir, out, pkg string) {
	t.Helper()
	cmd := exec.Command("go", "build", "-o", out, pkg)
	cmd.Dir = modDir
	if outb, err := cmd.CombinedOutput(); err != nil { t.Fatalf("build %s: %v | %s", pkg, err, string(outb)) }
}

func freePortStep01(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil { t.Fatal(err) }
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func waitHTTPStep01(t *testing.T, url string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err == nil { resp.Body.Close(); if resp.StatusCode == 200 { return } }
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("timeout %s", url)
}

func waitNodesStep01(t *testing.T, base, token string, min int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if len(httpJSONListStep01(t, base+"/internal/nodes", token)) >= min { return }
		time.Sleep(300 * time.Millisecond)
	}
	t.Fatalf("timeout nodes >= %d", min)
}

func httpJSONListStep01(t *testing.T, url, token string) []map[string]interface{} {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil { t.Fatal(err) }
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil { t.Fatal(err) }
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil { t.Fatal(err) }
	if resp.StatusCode != 200 { t.Fatalf("GET %s status=%d body=%s", url, resp.StatusCode, string(raw)) }
	var out []map[string]interface{}
	if err := json.Unmarshal(raw, &out); err != nil { t.Fatalf("decode list %s: %v %s", url, err, string(raw)) }
	return out
}

func readFileStep01(path string) string {
	b, err := os.ReadFile(path)
	if err != nil { return err.Error() }
	if len(b) > 4000 { return string(b[len(b)-4000:]) }
	return string(b)
}

