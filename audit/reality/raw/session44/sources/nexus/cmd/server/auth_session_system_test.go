//go:build system

package main

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Exercises the public interface against a fresh TLS Core, including reopening
// its durable auth state. No source substitution or in-process handler shortcut.
func TestRealProcess_Session25TLSLifecycle(t *testing.T) {
	if testing.Short() {
		t.Skip("real process")
	}
	root := findRepoRootStep01(t)
	tmp := t.TempDir()
	data := filepath.Join(tmp, "state")
	cwd := filepath.Join(tmp, "cwd")
	for _, dir := range []string{data, cwd} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	server := filepath.Join(tmp, "nexus")
	buildStep01(t, filepath.Join(root, "nexus"), server, "./cmd/server")
	port := freePortStep01(t)
	base := fmt.Sprintf("https://127.0.0.1:%d", port)
	bootstrap := "session25-disposable-bootstrap"
	// The Core generates its own certificate. Only this isolated test client trusts
	// the self-signed endpoint; the product's TLS configuration is not changed.
	transport := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	logs := []string{}
	start := func(index int) func() {
		logPath := filepath.Join(tmp, fmt.Sprintf("core-%d.log", index))
		logs = append(logs, logPath)
		lf, err := os.Create(logPath)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(server)
		cmd.Dir = cwd
		cmd.Env = append(os.Environ(), "NEXUS_AUTH_TOKEN="+bootstrap, fmt.Sprintf("NEXUS_PORT=%d", port), "NEXUS_ID=session25-tls", "NEXUS_DATA_DIR="+data, "NEXUS_DISABLE_TLS=false", "BIND_HOST=127.0.0.1")
		cmd.Stdout, cmd.Stderr = lf, lf
		if err := cmd.Start(); err != nil {
			lf.Close()
			t.Fatal(err)
		}
		stopped := false
		stop := func() {
			if !stopped {
				stopped = true
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				_ = lf.Close()
			}
		}
		t.Cleanup(stop)
		deadline := time.Now().Add(45 * time.Second)
		for time.Now().Before(deadline) {
			resp, err := client.Get(base + "/health")
			if err == nil {
				resp.Body.Close()
				if resp.StatusCode == 200 && resp.TLS != nil && resp.TLS.Version >= tls.VersionTLS12 {
					return stop
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("TLS core not healthy: %s", readFileStep01(logPath))
		return stop
	}
	sourceAddress := 0
	request := func(method, route, token, body string) (int, []byte, http.Header) {
		t.Helper()
		req, err := http.NewRequest(method, base+route, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		req.Header.Set("Content-Type", "application/json")
		// Auth denials may trigger the enabled DDoS engine. Give each assertion
		// a fresh private loopback source so it measures its own auth decision.
		sourceAddress++
		dialer := &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 1, byte(sourceAddress))}, Timeout: 10 * time.Second}
		requestTransport := transport.Clone()
		requestTransport.DialContext = dialer.DialContext
		defer requestTransport.CloseIdleConnections()
		requestClient := *client
		requestClient.Transport = requestTransport
		resp, err := requestClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, raw, resp.Header
	}
	mint := func(label, role, ttl string) string {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"label": label, "role": role, "ttl": ttl})
		status, raw, headers := request(http.MethodPost, "/api/auth/session", bootstrap, string(body))
		if status != http.StatusOK {
			t.Fatalf("SESSION25_MINT status=%d body=%s", status, raw)
		}
		if headers.Get("Cache-Control") != "no-store" {
			t.Fatal("credential response cacheable")
		}
		var out struct {
			Token string
			Role  string
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Token) != 64 || out.Role != role {
			t.Fatalf("bad session result role=%s token_bytes=%d", out.Role, len(out.Token))
		}
		return out.Token
	}
	stop := start(1)
	if status, _, _ := request(http.MethodPost, "/api/auth/session", "", `{"label":"intruder"}`); status != http.StatusUnauthorized {
		t.Fatalf("anonymous mint=%d", status)
	}
	member := mint("persistent-member", "member", "1h")
	guest := mint("short-guest", "guest", "3s")
	for _, token := range []string{member, guest} {
		if status, _, _ := request(http.MethodPost, "/api/auth/session", token, `{"label":"escalation","role":"admin"}`); status != http.StatusForbidden {
			t.Fatalf("non-admin mint=%d", status)
		}
		if status, raw, _ := request(http.MethodGet, "/ws", token, ""); status != http.StatusUnauthorized {
			t.Fatalf("browser session admitted as device: %d %s", status, raw)
		}
	}
	if status, _, _ := request(http.MethodPost, "/api/auth/session", bootstrap, `{"label":"persistent-member","role":"admin"}`); status != http.StatusConflict {
		t.Fatalf("stored role mismatch=%d", status)
	}
	if status, _, _ := request(http.MethodGet, "/api/stats", member, ""); status != http.StatusOK {
		t.Fatalf("member stats=%d", status)
	}
	time.Sleep(3100 * time.Millisecond)
	if status, _, _ := request(http.MethodGet, "/api/stats", guest, ""); status != http.StatusUnauthorized {
		t.Fatalf("expired guest=%d", status)
	}
	stop()
	transport.CloseIdleConnections()
	_ = start(2)
	if status, _, _ := request(http.MethodGet, "/api/stats", member, ""); status != http.StatusOK {
		t.Fatalf("session lost on Core restart=%d", status)
	}
	status, raw, _ := request(http.MethodGet, "/api/users", bootstrap, "")
	if status != http.StatusOK {
		t.Fatalf("list users=%d", status)
	}
	var users []struct {
		ID    string
		Label string
	}
	if err := json.Unmarshal(raw, &users); err != nil {
		t.Fatal(err)
	}
	id := ""
	for _, u := range users {
		if u.Label == "persistent-member" {
			id = u.ID
		}
	}
	if id == "" {
		t.Fatal("minted user missing after restart")
	}
	if status, _, _ := request(http.MethodDelete, "/api/users/"+id, bootstrap, ""); status != http.StatusOK {
		t.Fatalf("revoke user=%d", status)
	}
	if status, _, _ := request(http.MethodGet, "/api/stats", member, ""); status != http.StatusUnauthorized {
		t.Fatalf("deleted member still authorized=%d", status)
	}
	if status, _, _ := request(http.MethodPost, "/api/auth/session", bootstrap, `{"label":"persistent-member","role":"member"}`); status != http.StatusConflict {
		t.Fatalf("deleted user reminted=%d", status)
	}
	for _, p := range logs {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), member) || strings.Contains(string(b), guest) {
			t.Fatal("minted credential in Core logs")
		}
	}
	t.Log("TLS mint, role boundaries, device separation, expiry, restart, revocation and credential redaction verified")
}
