package mount

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/omega-vps/protocol"
)

func storageTestOperatorConfig(t *testing.T, server *httptest.Server) (string, string) {
	t.Helper()
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "node.token")
	if err := os.WriteFile(tokenFile, []byte(storageTestBearer+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	caFile := filepath.Join(dir, "node-ca.pem")
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(caFile, cert, 0600); err != nil {
		t.Fatal(err)
	}
	config := struct {
		Nodes map[string]nodeStorageConfig `json:"nodes"`
	}{
		Nodes: map[string]nodeStorageConfig{"node-1": {BaseURL: server.URL, TokenFile: "node.token", CAFile: "node-ca.pem"}},
	}
	data, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(dir, "storage.json")
	if err := os.WriteFile(filename, data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NEXUS_NODE_STORAGE_CONFIG", filename)
	return filename, tokenFile
}

func storageTestAnnouncement() protocol.StorageMount {
	return protocol.StorageMount{ID: "storage-node-1", Driver: protocol.StorageWebDAV,
		Options: map[string]string{"tls": "true", "auth": "bearer", "port": "8081"}}
}

func TestNodeStorageMountUsesOnlyTrustedOperatorMapping(t *testing.T) {
	var probes atomic.Int32
	_, server := storageTestBackend(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+storageTestBearer || r.URL.Path != "/" || r.URL.Query().Get("format") != "json" {
			t.Error("probe did not use trusted authentication and root listing")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		probes.Add(1)
		_, _ = io.WriteString(w, "[]")
	})
	storageTestOperatorConfig(t, server)
	announcement := storageTestAnnouncement()
	announcement.ID = "storage-untrusted-node"
	announcement.Auth = map[string]string{"token": "advertised-untrusted-token", "ca": "advertised-untrusted-root"}
	announcement.Options["url"] = "http://attacker.invalid:1"
	announcement.Options["token"] = "advertised-untrusted-token"
	announcement.Options["ca"] = "advertised-untrusted-root"
	announcement.Options["port"] = "1"
	manager := NewNodeStorageManager()
	t.Cleanup(func() { manager.RemoveNode("node-1") })
	if err := manager.AddAdvertisedNode(context.Background(), "node-1", announcement); err != nil {
		t.Fatal(err)
	}
	nodes := manager.ListNodeStorage()
	if len(nodes) != 1 || nodes[0].BaseURL != server.URL || probes.Load() != 1 {
		t.Fatalf("registration=%v probes=%d", nodes, probes.Load())
	}
	serialized, err := json.Marshal(nodes)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(serialized), storageTestBearer) || strings.Contains(string(serialized), "advertised-untrusted") {
		t.Fatal("mount response serialized credentials or advertised trust")
	}
}

func TestNodeStorageMountRejectsInsecureAnnouncementsBeforeProbe(t *testing.T) {
	var probes atomic.Int32
	_, server := storageTestBackend(t, func(w http.ResponseWriter, r *http.Request) {
		probes.Add(1)
		_, _ = io.WriteString(w, "[]")
	})
	storageTestOperatorConfig(t, server)
	for _, change := range []func(*protocol.StorageMount){
		func(a *protocol.StorageMount) { a.Options["tls"] = "false" },
		func(a *protocol.StorageMount) { delete(a.Options, "auth") },
		func(a *protocol.StorageMount) { a.Driver = protocol.StorageDriver("untrusted") },
	} {
		announcement := storageTestAnnouncement()
		change(&announcement)
		manager := NewNodeStorageManager()
		if err := manager.AddAdvertisedNode(context.Background(), "node-1", announcement); err == nil {
			t.Fatal("insecure announcement accepted")
		}
		if len(manager.ListNodeStorage()) != 0 {
			t.Fatal("failed announcement registered storage")
		}
	}
	if probes.Load() != 0 {
		t.Fatal("insecure announcement reached probe")
	}
}

func TestNodeStorageMountFailsClosedWithoutValidOperatorConfig(t *testing.T) {
	_, server := storageTestBackend(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+storageTestBearer {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, "[]")
	})
	for _, tc := range []string{"unset", "relative", "malformed", "unknown_field", "trailing_json", "unknown_node", "wrong_token", "invalid_ca", "http_endpoint", "missing_token", "untrusted_system_roots"} {
		t.Run(tc, func(t *testing.T) {
			filename, tokenFile := storageTestOperatorConfig(t, server)
			var contents []byte
			switch tc {
			case "unset":
				t.Setenv("NEXUS_NODE_STORAGE_CONFIG", "")
			case "relative":
				t.Setenv("NEXUS_NODE_STORAGE_CONFIG", "relative.json")
			case "malformed":
				contents = []byte("{")
			case "unknown_field":
				contents = []byte(`{"nodes":{"node-1":{"base_url":"` + server.URL + `","token_file":"node.token","advertised_ca":"bad"}}}`)
			case "trailing_json":
				contents = []byte(`{"nodes":{"node-1":{"base_url":"` + server.URL + `","token_file":"node.token"}}} {}`)
			case "wrong_token":
				if err := os.WriteFile(tokenFile, []byte(strings.Repeat("x", 64)), 0600); err != nil {
					t.Fatal(err)
				}
			case "invalid_ca":
				if err := os.WriteFile(filepath.Join(filepath.Dir(filename), "node-ca.pem"), []byte("not PEM"), 0600); err != nil {
					t.Fatal(err)
				}
			case "http_endpoint":
				contents = []byte(`{"nodes":{"node-1":{"base_url":"http://127.0.0.1:8081","token_file":"node.token"}}}`)
			case "missing_token":
				contents = []byte(`{"nodes":{"node-1":{"base_url":"` + server.URL + `"}}}`)
			case "untrusted_system_roots":
				contents = []byte(`{"nodes":{"node-1":{"base_url":"` + server.URL + `","token_file":"node.token"}}}`)
			}
			if contents != nil {
				if err := os.WriteFile(filename, contents, 0600); err != nil {
					t.Fatal(err)
				}
			}
			nodeID := "node-1"
			if tc == "unknown_node" {
				nodeID = "not-configured"
			}
			manager := NewNodeStorageManager()
			if err := manager.AddNode(nodeID, ""); err == nil {
				t.Fatal("invalid operator configuration mounted")
			}
			if len(manager.ListNodeStorage()) != 0 {
				t.Fatal("failed configuration exposed storage")
			}
		})
	}
}

func TestNodeStorageEndpointAssertionCannotRedirectCredential(t *testing.T) {
	var probes atomic.Int32
	_, server := storageTestBackend(t, func(w http.ResponseWriter, r *http.Request) { probes.Add(1); _, _ = io.WriteString(w, "[]") })
	storageTestOperatorConfig(t, server)
	manager := NewNodeStorageManager()
	if err := manager.AddNode("node-1", "https://attacker.invalid"); err == nil {
		t.Fatal("untrusted endpoint override accepted")
	}
	if len(manager.ListNodeStorage()) != 0 || probes.Load() != 0 {
		t.Fatal("endpoint override contacted or registered storage")
	}
}

func TestNodeStorageFailedReplacementKeepsVerifiedBackend(t *testing.T) {
	_, server := storageTestBackend(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+storageTestBearer {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, "[]")
	})
	_, tokenFile := storageTestOperatorConfig(t, server)
	manager := NewNodeStorageManager()
	t.Cleanup(func() { manager.RemoveNode("node-1") })
	if err := manager.AddNode("node-1", server.URL); err != nil {
		t.Fatal(err)
	}
	original := manager.ListNodeStorage()[0].Backend
	if err := os.WriteFile(tokenFile, []byte(strings.Repeat("x", 64)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := manager.AddNode("node-1", server.URL); err == nil {
		t.Fatal("failed replacement accepted")
	}
	nodes := manager.ListNodeStorage()
	if len(nodes) != 1 || nodes[0].Backend != original {
		t.Fatal("failed replacement evicted verified backend")
	}
	if _, err := original.List("/"); err != nil {
		t.Fatalf("verified backend was closed: %v", err)
	}
}

func TestNodeStorageRemovedDuringProbeCannotResurrect(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	_, server := storageTestBackend(t, func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		_, _ = io.WriteString(w, "[]")
	})
	t.Cleanup(unblock)
	storageTestOperatorConfig(t, server)
	manager := NewNodeStorageManager()
	done := make(chan error, 1)
	go func() { done <- manager.AddNode("node-1", server.URL) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("probe did not start")
	}
	if len(manager.ListNodeStorage()) != 0 {
		t.Fatal("backend published before probe completed")
	}
	manager.RemoveNode("node-1")
	unblock()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("removed node resurrected")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("probe did not finish")
	}
	if len(manager.ListNodeStorage()) != 0 {
		t.Fatal("removed node reappeared")
	}
}

func TestNodeStorageCanceledProbeDoesNotPublish(t *testing.T) {
	_, server := storageTestBackend(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "[]") })
	storageTestOperatorConfig(t, server)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	manager := NewNodeStorageManager()
	if err := manager.AddNodeContext(ctx, "node-1", server.URL); err == nil {
		t.Fatal("canceled probe accepted")
	}
	if len(manager.ListNodeStorage()) != 0 {
		t.Fatal("canceled probe published a backend")
	}
}
