// Client — local laptop thin‑client for VPS Manager mesh.
//
// Connects to the Nexus server and lets you use remote VPS resources
// (CPU, RAM, GPU, SSD, bandwidth) as if they're on your local machine.
// Your laptop acts as a monitor — all heavy work runs on the mesh.
//
// File operations (get, ls, sync) talk DIRECTLY to each VPS node's WebDAV
// server, bypassing Nexus. This eliminates the 2-hop latency penalty on WAN.
// Your laptop ↔ Node, not Your laptop ↔ Nexus ↔ Node.
package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
)

// ── Node Storage Map ──
// Tracks every node's IP and storage port so the client can connect DIRECTLY,
// bypassing Nexus. Populated from `list` response.

type nodeInfo struct {
	ID          string  `json:"id"`
	IP          string  `json:"ip"`
	StoragePort int     `json:"storage_port,omitempty"`
	TLS         bool    `json:"tls,omitempty"` // node supports HTTPS
	CPU         int     `json:"cpu_cores"`
	RAM         float64 `json:"ram_gb"`
	GPU         int     `json:"gpus"`
	Disk        int64   `json:"disk_gb"`
	BW          uint64  `json:"bandwidth_gb"`
	Country     string  `json:"country,omitempty"`
}

type nodeRegistry struct {
	mu    sync.RWMutex
	nodes map[string]nodeInfo
}

func newRegistry() *nodeRegistry {
	return &nodeRegistry{nodes: make(map[string]nodeInfo)}
}

func (r *nodeRegistry) Add(n nodeInfo) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nodes[n.ID] = n
}

func (r *nodeRegistry) Get(id string) (nodeInfo, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	n, ok := r.nodes[id]
	return n, ok
}

func (r *nodeRegistry) All() []nodeInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]nodeInfo, 0, len(r.nodes))
	for _, n := range r.nodes {
		out = append(out, n)
	}
	return out
}

func (r *nodeRegistry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.nodes)
}

// ── Direct Node HTTP Client ──
// Connects to a node's WebDAV storage server DIRECTLY (not through Nexus).
// Cuts latency from 2 hops (Client→Nexus→Node) to 1 hop (Client→Node).
//
// HTTP transport is pooled globally — reuses TCP connections across commands.
// Without pooling, every `get`/`put` would create a new TLS handshake + TCP connect.

var globalHTTPTransport = createPooledTransport()

func createPooledTransport() *http.Transport {
	return &http.Transport{
		MaxIdleConns:        100,
		MaxIdleConnsPerHost: 10,
		IdleConnTimeout:     90 * time.Second,
		DisableCompression:  false,
	}
}

type directClient struct {
	node       nodeInfo
	httpClient *http.Client
	baseURL    string
}

func newDirectClient(node nodeInfo) *directClient {
	scheme := "http"
	if node.TLS {
		scheme = "https"
	}
	var baseURL string
	if strings.Contains(node.IP, ":") {
		baseURL = fmt.Sprintf("%s://[%s]:%d", scheme, node.IP, node.StoragePort)
	} else {
		baseURL = fmt.Sprintf("%s://%s:%d", scheme, node.IP, node.StoragePort)
	}

	// Clone transport from global pool to avoid sharing TLS config
	transport := globalHTTPTransport.Clone()
	if node.TLS {
		insecure := os.Getenv("SENTRY_TLS_INSECURE")
		if insecure == "" {
			insecure = os.Getenv("FABRIC_TLS_INSECURE")
		}
		transport.TLSClientConfig = &tls.Config{
			InsecureSkipVerify: insecure == "1",
			MinVersion:         tls.VersionTLS12,
		}
	}

	return &directClient{
		node: node,
		httpClient: &http.Client{
			Transport: transport,
			Timeout:   120 * time.Second,
		},
		baseURL: baseURL,
	}
}

// Get reads a file directly from a node's WebDAV server, streaming to local file.
// Returns bytes downloaded, elapsed, error.
func (dc *directClient) Get(remotePath, localPath string) (int64, time.Duration, error) {
	start := time.Now()
	u := dc.baseURL + "/" + strings.TrimPrefix(remotePath, "/")

	resp, err := dc.httpClient.Get(u)
	if err != nil {
		return 0, 0, fmt.Errorf("connect to %s: %w", dc.node.ID, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return 0, 0, fmt.Errorf("not found on %s: %s", dc.node.ID, remotePath)
	}
	if resp.StatusCode != http.StatusOK {
		return 0, 0, fmt.Errorf("HTTP %d from %s", resp.StatusCode, dc.node.ID)
	}

	// Create temp file for atomic write
	tmpPath := localPath + ".tmp." + strconv.FormatInt(time.Now().UnixNano(), 36)
	f, err := os.Create(tmpPath)
	if err != nil {
		return 0, 0, fmt.Errorf("create local: %w", err)
	}

	written, err := io.Copy(f, resp.Body)
	f.Close()

	if err != nil {
		os.Remove(tmpPath)
		return 0, 0, fmt.Errorf("download: %w", err)
	}

	// Atomic rename
	if err := os.Rename(tmpPath, localPath); err != nil {
		os.Remove(tmpPath)
		return 0, 0, fmt.Errorf("rename: %w", err)
	}

	elapsed := time.Since(start)
	return written, elapsed, nil
}

// List lists a directory directly from a node's WebDAV server.
func (dc *directClient) List(remotePath string) ([]directFileInfo, error) {
	u := dc.baseURL + "/" + strings.TrimPrefix(remotePath, "/")
	u += "?format=json"

	resp, err := dc.httpClient.Get(u)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", dc.node.ID, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, dc.node.ID)
	}

	var entries []directFileInfo
	if err := json.NewDecoder(resp.Body).Decode(&entries); err != nil {
		return nil, fmt.Errorf("decode from %s: %w", dc.node.ID, err)
	}
	return entries, nil
}

type directFileInfo struct {
	Name    string `json:"name"`
	IsDir   bool   `json:"is_dir"`
	Size    int64  `json:"size"`
	ModTime int64  `json:"mod_time"`
}

func (d directFileInfo) String() string {
	kind := "📄"
	if d.IsDir {
		kind = "📁"
	}
	sizeStr := formatSize(d.Size)
	t := time.Unix(d.ModTime, 0).Format("2006-01-02 15:04")
	return fmt.Sprintf("%s  %-8s  %s  %s", kind, sizeStr, t, d.Name)
}

func formatSize(b int64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.1fGB", float64(b)/float64(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.1fMB", float64(b)/float64(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.1fKB", float64(b)/float64(1<<10))
	default:
		return fmt.Sprintf("%dB", b)
	}
}

// ── Main ──

func main() {
	server := flag.String("server", "ws://localhost:8080/ws", "Nexus WebSocket URL")
	clientID := flag.String("id", "", "Client ID (default: auto-generated)")
	name := flag.String("name", "my-laptop", "Display name for this client")
	token := flag.String("token", "", "Auth token")
	storagePort := flag.Int("storage-port", 8081, "Default storage port on VPS nodes")
	flag.Parse()

	if *clientID == "" {
		hostname, _ := os.Hostname()
		*clientID = fmt.Sprintf("client-%s-%d", hostname, time.Now().UnixMilli()%100000)
	}

	u, err := url.Parse(*server)
	if err != nil {
		slog.Error("Invalid server URL", "error", err)
		os.Exit(1)
	}

	// Build connection URL with auth
	q := u.Query()
	if *token != "" {
		q.Set("token", *token)
	}
	q.Set("client_id", *clientID)
	q.Set("client_type", string(protocol.ClientLaptop))
	u.RawQuery = q.Encode()

	fmt.Printf(`
╔══════════════════════════════════════════════╗
║   🔗 VPS Manager — Local Laptop Client       ║
║   Direct-to-Node mode: file ops bypass Nexus  ║
║   Your laptop ←→ VPS nodes (1 hop, not 2)    ║
╚══════════════════════════════════════════════╝

  Client ID   : %s
  Name        : %s
  Server      : %s
  Storage port: %d
  Connected   : ...

`, *clientID, *name, u.Host, *storagePort)

	// Shared state
	nodes := newRegistry()
	defaultStoragePort = *storagePort

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Handle Ctrl+C gracefully
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		fmt.Println("\n\nDisconnecting...")
		cancel()
	}()

	// Main loop (with auto-reconnect)
	for ctx.Err() == nil {
		err := runClient(ctx, u.String(), *clientID, *name, nodes)
		if err != nil {
			slog.Warn("Connection error, reconnecting in 5s", "error", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
		}
	}
}

var defaultStoragePort int

func runClient(ctx context.Context, serverURL, clientID, name string, nodes *nodeRegistry) error {
	conn, _, err := websocket.DefaultDialer.Dial(serverURL, nil)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	defer conn.Close()

	fmt.Printf("  ✅ Connected! Your laptop is now part of the mesh.\n")
	fmt.Printf("  ℹ️  Type 'help' for commands or Ctrl+C to disconnect.\n\n")

	// Register as a client session
	session := protocol.ClientSession{
		ClientID: clientID,
		Type:     protocol.ClientLaptop,
		Name:     name,
		Capabilities: []string{
			"display",        // can receive remote display
			"input",          // can send keyboard/mouse input
			"direct_storage", // can talk directly to nodes (bypassing Nexus)
		},
		SupportedDrivers: []protocol.StorageDriver{
			protocol.StorageGoogleDrive,
			protocol.StorageWebDAV,
			protocol.StorageDB,
			protocol.StorageLocal,
		},
	}
	env := protocol.NewEnvelope(protocol.TypeClientSession, session)
	if err := conn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(env)); err != nil {
		return fmt.Errorf("register: %w", err)
	}
	slog.Info("Registered client session", "client_id", clientID)

	// Start read loop
	errCh := make(chan error, 2)
	go func() {
		errCh <- readLoop(ctx, conn, nodes)
	}()

	// Start command input
	go func() {
		errCh <- inputLoop(ctx, conn, clientID, nodes)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// readLoop handles incoming WebSocket messages.
// It also parses node info from `list_mesh` results.
func readLoop(ctx context.Context, conn *websocket.Conn, nodes *nodeRegistry) error {
	for ctx.Err() == nil {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return fmt.Errorf("read: %w", err)
		}

		var env protocol.Envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			continue
		}

		switch env.Type {
		case protocol.TypeResult:
			var result protocol.CommandResult
			if err := json.Unmarshal(env.Data, &result); err != nil {
				continue
			}

			// Parse node list from list_mesh response
			if strings.HasPrefix(result.CmdID, "list-") && result.Success {
				parseNodeList(result.Output, nodes)
			}

			fmt.Printf("\n[Result] cmd=%s success=%v\n", result.CmdID, result.Success)
			if result.Output != "" {
				fmt.Printf("  Output: %s\n", result.Output)
			}

		case protocol.TypeStateEvent:
			var evt protocol.StateEvent
			if err := json.Unmarshal(env.Data, &evt); err != nil {
				continue
			}
			fmt.Printf("\n[Event] %s on %s: %s\n", string(evt.Type), evt.NodeID, evt.Message)

		case "resource_allocated":
			var alloc struct {
				RequestID string                   `json:"request_id"`
				NodeID    string                   `json:"node_id"`
				Resources protocol.ResourceRequest `json:"resources"`
			}
			json.Unmarshal(env.Data, &alloc)
			fmt.Printf("\n✅ Resources allocated on %s!\n", alloc.NodeID)
			fmt.Printf("   CPU: %d cores, RAM: %.1f GB, GPU: %d\n",
				alloc.Resources.CPUCores, alloc.Resources.RAMGB, alloc.Resources.GPUs)

		case protocol.TypeStorageMount:
			var mount protocol.StorageMount
			json.Unmarshal(env.Data, &mount)
			fmt.Printf("\n💾 Storage mount: %s → %s (driver=%s)\n",
				mount.ID, mount.MountPoint, mount.Driver)

		default:
			fmt.Printf("\n[Message] type=%s\n", env.Type)
		}
	}
	return nil
}

// parseNodeList parses a JSON node list from a list_mesh command result.
func parseNodeList(output string, nodes *nodeRegistry) {
	// Try JSON array first
	var list []nodeInfo
	if err := json.Unmarshal([]byte(output), &list); err == nil {
		for _, n := range list {
			if n.StoragePort == 0 {
				n.StoragePort = defaultStoragePort
			}
			nodes.Add(n)
		}
		return
	}

	// Try line-by-line format (hostname:ip:country:cpu:ram:gpu:disk...)
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "[") || strings.HasPrefix(line, "{") {
			continue
		}
		parts := strings.Split(line, ":")
		if len(parts) >= 7 {
			id := parts[0]
			ip := parts[1]
			cpu, _ := strconv.Atoi(parts[3])
			ram, _ := strconv.ParseFloat(parts[4], 64)
			gpu, _ := strconv.Atoi(parts[5])
			disk, _ := strconv.ParseInt(parts[6], 10, 64)
			country := ""
			if len(parts) > 7 {
				country = parts[7]
			}
			nodes.Add(nodeInfo{
				ID:          id,
				IP:          ip,
				StoragePort: defaultStoragePort,
				CPU:         cpu,
				RAM:         ram,
				GPU:         gpu,
				Disk:        disk,
				Country:     country,
			})
		}
	}
}

func inputLoop(ctx context.Context, conn *websocket.Conn, clientID string, nodes *nodeRegistry) error {
	scanner := bufio.NewScanner(os.Stdin)
	fmt.Print("> ")
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			fmt.Print("> ")
			continue
		}

		parts := strings.Fields(line)
		cmd := parts[0]

		switch cmd {
		case "help":
			printHelp()

		case "exit", "quit":
			fmt.Println("Disconnecting...")
			return nil

		case "resources", "res":
			if len(parts) < 2 {
				fmt.Println("Usage: resources <gpu|cpu|storage|bandwidth> [count]")
				fmt.Print("> ")
				continue
			}
			resourceRequest(conn, clientID, parts[1:])

		case "mount":
			if len(parts) < 3 {
				fmt.Println("Usage: mount <drive|db|webdav> <mount-point> [options]")
				fmt.Print("> ")
				continue
			}
			mountRequest(conn, clientID, parts[1:])

		case "list", "nodes":
			if nodes.Len() > 0 {
				fmt.Println(formatNodeList(nodes.All()))
			}
			listRequest(conn, clientID)

		case "ssh":
			if len(parts) < 2 {
				fmt.Println("Usage: ssh <node-id>")
				fmt.Print("> ")
				continue
			}
			sshRequest(conn, clientID, parts[1])

		case "exec":
			if len(parts) < 3 {
				fmt.Println("Usage: exec <node-id> <command...>")
				fmt.Print("> ")
				continue
			}
			execRequest(conn, clientID, parts[1], strings.Join(parts[2:], " "))

		case "gpu":
			if len(parts) < 2 {
				fmt.Println("Usage: gpu <model> [count]")
				fmt.Print("> ")
				continue
			}
			gpuRequest(conn, clientID, parts[1:])

		case "lifecycle":
			lifecycleRequest(conn, clientID)

		case "distrib":
			// Distributed execution across multiple nodes
			// Usage: distrib <command> [nodes=n1,n2] [strategy=count|input|all] [reducer=concat|first|jsonlist]
			if len(parts) < 2 {
				fmt.Println("Usage: distrib <command> [nodes=n1,n2] [strategy=count|input|all] [reducer=concat|first|jsonlist]")
				fmt.Print("> ")
				continue
			}
			distribRequest(conn, clientID, parts[1:])

		case "storagesync":
			// Mount a node's storage by syncing to a local directory
			// Usage: storagesync <node-id> <remote-path> <local-dir> [interval=3s]
			if len(parts) < 3 {
				fmt.Println("Usage: storagesync <node-id> <remote-path> <local-dir> [interval=3s]")
				fmt.Print("> ")
				continue
			}
			storageSyncRequest(parts, nodes)

		// ── DIRECT-TO-NODE COMMANDS (bypass Nexus entirely) ──

		case "ls":
			// Direct directory listing from a node
			// Usage: ls <node-id> <path>
			//        ls <path>  (auto-pick any node)
			if len(parts) < 2 {
				fmt.Println("Usage: ls <node-id> <path>  or  ls <path> (any node)")
				fmt.Print("> ")
				continue
			}
			directList(parts, nodes)

		case "get":
			// Direct file download from a node
			// Usage: get <node-id> <remote-path> [local-path]
			//        get <remote-path> [local-path] (auto-pick any node)
			if len(parts) < 2 {
				fmt.Println("Usage: get <node-id> <remote-path> [local-path]")
				fmt.Print("> ")
				continue
			}
			directGet(parts, nodes)

		case "sync":
			if len(parts) < 3 {
				fmt.Println("Usage: sync <node-id> <remote-path> <local-path>")
				fmt.Print("> ")
				continue
			}
			directSync(parts, nodes)

		case "put":
			// Upload a file DIRECTLY to a node (bypasses Nexus)
			// Usage: put <node-id> <local-path> <remote-path>
			if len(parts) < 4 {
				fmt.Println("Usage: put <node-id> <local-path> <remote-path>")
				fmt.Print("> ")
				continue
			}
			directPut(parts, nodes)

		case "rm":
			// Delete a file on a node DIRECTLY
			// Usage: rm <node-id> <remote-path>
			//        rm <remote-path> (any node)
			if len(parts) < 2 {
				fmt.Println("Usage: rm <node-id> <remote-path>")
				fmt.Print("> ")
				continue
			}
			directRemove(parts, nodes)

		case "mkdir":
			// Create a directory on a node DIRECTLY
			// Usage: mkdir <node-id> <remote-path>
			if len(parts) < 3 {
				fmt.Println("Usage: mkdir <node-id> <remote-path>")
				fmt.Print("> ")
				continue
			}
			directMkdir(parts, nodes)

		default:
			fmt.Printf("Unknown command: %s (type 'help' for commands)\n", cmd)
		}
		fmt.Print("> ")
	}
	return scanner.Err()
}

func printHelp() {
	fmt.Print(`
VPS Manager — Client Commands
══════════════════════════════

RESOURCE MANAGEMENT (via Nexus):
  resources <type> [n]   Request remote resources (cpu/gpu/storage/bandwidth)
  mount <type> <point>   Mount remote storage or DB (drive/db/webdav)
  list                   List available nodes and resources
  ssh <node-id>          Get SSH access to a node
  exec <node-id> <cmd>   Execute command on remote node (via Nexus)
  gpu <model> [n]        Request GPU compute from mesh
  lifecycle              Show VPS lifecycle status
  distrib <cmd> [opts]   Run command across MULTIPLE nodes in parallel 🚀
                         opts: nodes=n1,n2 strategy=count|input|all reducer=concat|first|jsonlist
  exit/quit              Disconnect from mesh

CLIENT-SIDE MOUNT (sync node storage to local):
  storagesync <n> <r> <l> [interval=3s]
                         Sync remote path from a node to local directory
                         Continuously syncs at the given interval

DIRECT-TO-NODE (bypasses Nexus — 1 hop, not 2):
  ls <node-id> <path>    List directory on a node DIRECTLY
  ls <path>              List on any available node
  get <node-id> <r> [l]  Download file DIRECTLY from node
  get <path> [local]     Download from any node
  sync <n> <r> <l>       Sync file — downloads DIRECTLY to local
  put <n> <local> <r>    Upload file DIRECTLY to a node (1 hop)
  rm <n> <path>          Delete file DIRECTLY on a node
  mkdir <n> <path>       Create directory DIRECTLY on a node

  help                   This help text

⚡ ALL file operations go DIRECTLY to nodes, not through Nexus.
    Reads AND writes: Your laptop ←→ VPS node (1 hop).
`)
}

// ── Direct-to-Node Implementations ──

func pickNode(nodes *nodeRegistry, preferred string) (nodeInfo, bool) {
	if preferred != "" && preferred != "*" {
		return nodes.Get(preferred)
	}
	all := nodes.All()
	if len(all) == 0 {
		return nodeInfo{}, false
	}
	return all[0], true
}

func formatNodeList(nodes []nodeInfo) string {
	if len(nodes) == 0 {
		return "  (no nodes registered — run `list` to discover)"
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("  %d node(s) in mesh:\n\n", len(nodes)))
	b.WriteString(fmt.Sprintf("  %-20s %-16s %-8s %-6s %-6s %-8s %s\n",
		"ID", "IP", "CPU", "RAM", "GPU", "DISK", "COUNTRY"))
	b.WriteString(strings.Repeat("─", 80) + "\n")
	for _, n := range nodes {
		b.WriteString(fmt.Sprintf("  %-20s %-16s %-8d %-6.1f %-6d %-8s %s\n",
			n.ID, n.IP, n.CPU, n.RAM, n.GPU, formatSize(n.Disk), n.Country))
	}
	return b.String()
}

func directList(parts []string, nodes *nodeRegistry) {
	var nodeID, remotePath string
	if len(parts) >= 3 {
		nodeID = parts[1]
		remotePath = parts[2]
	} else {
		remotePath = parts[1]
		nodeID = "*"
	}

	node, ok := pickNode(nodes, nodeID)
	if !ok {
		fmt.Println("  ❌ No nodes available. Run `list` to discover mesh nodes.")
		return
	}

	dc := newDirectClient(node)
	entries, err := dc.List(remotePath)
	if err != nil {
		fmt.Printf("  ❌ %v\n", err)
		return
	}

	fmt.Printf("\n  📂 %s:%s  (%d entries)\n\n", node.ID, remotePath, len(entries))
	for _, e := range entries {
		fmt.Printf("  %s\n", e.String())
	}
	fmt.Println()
}

func directGet(parts []string, nodes *nodeRegistry) {
	var nodeID, remotePath, localPath string

	if len(parts) >= 4 {
		nodeID = parts[1]
		remotePath = parts[2]
		localPath = parts[3]
	} else if len(parts) == 3 {
		nodeID = parts[1]
		remotePath = parts[2]
		localPath = path.Base(remotePath)
	} else {
		remotePath = parts[1]
		localPath = path.Base(remotePath)
		nodeID = "*"
	}

	node, ok := pickNode(nodes, nodeID)
	if !ok {
		fmt.Println("  ❌ No nodes available. Run `list` to discover mesh nodes.")
		return
	}

	fmt.Printf("  ⬇️  Reading %s from %s DIRECTLY...\n", remotePath, node.ID)
	dc := newDirectClient(node)
	written, elapsed, err := dc.Get(remotePath, localPath)
	if err != nil {
		fmt.Printf("  ❌ %v\n", err)
		return
	}

	speed := float64(written) / elapsed.Seconds() / (1 << 20)
	fmt.Printf("  ✅ Downloaded %s in %v (%.1f MB/s)\n", formatSize(written), elapsed.Round(time.Millisecond), speed)
	fmt.Printf("     Saved to: %s\n", localPath)
}

func directSync(parts []string, nodes *nodeRegistry) {
	nodeID := parts[1]
	remotePath := parts[2]
	localPath := parts[3]

	node, ok := nodes.Get(nodeID)
	if !ok {
		fmt.Printf("  ❌ Unknown node: %s. Run `list` first.\n", nodeID)
		return
	}

	fmt.Printf("  ⬇️  Syncing %s from %s DIRECTLY → %s...\n", remotePath, node.ID, localPath)

	os.MkdirAll(path.Dir(localPath), 0755)
	dc := newDirectClient(node)
	written, elapsed, err := dc.Get(remotePath, localPath)
	if err != nil {
		fmt.Printf("  ❌ %v\n", err)
		return
	}

	speed := float64(written) / elapsed.Seconds() / (1 << 20)
	fmt.Printf("  ✅ Synced %s in %v (%.1f MB/s)\n", formatSize(written), elapsed.Round(time.Millisecond), speed)
}

// ── Direct-to-Node Writes ──
// PUT (upload), DELETE (remove), MKCOL (mkdir) — all bypass Nexus.
// Uses the same HTTP protocol as the sentry storage server.

func (dc *directClient) Put(localPath, remotePath string) (int64, time.Duration, error) {
	start := time.Now()
	u := dc.baseURL + "/" + strings.TrimPrefix(remotePath, "/")

	f, err := os.Open(localPath)
	if err != nil {
		return 0, 0, fmt.Errorf("open local: %w", err)
	}
	defer f.Close()

	req, err := http.NewRequest(http.MethodPut, u, f)
	if err != nil {
		return 0, 0, fmt.Errorf("create request: %w", err)
	}

	resp, err := dc.httpClient.Do(req)
	if err != nil {
		return 0, 0, fmt.Errorf("upload to %s: %w", dc.node.ID, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return 0, 0, fmt.Errorf("HTTP %d from %s", resp.StatusCode, dc.node.ID)
	}

	elapsed := time.Since(start)
	info, _ := f.Stat()
	return info.Size(), elapsed, nil
}

func (dc *directClient) Remove(remotePath string) error {
	u := dc.baseURL + "/" + strings.TrimPrefix(remotePath, "/")
	req, err := http.NewRequest(http.MethodDelete, u, nil)
	if err != nil {
		return err
	}
	resp, err := dc.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("delete on %s: %w", dc.node.ID, err)
	}
	resp.Body.Close()
	return nil
}

func (dc *directClient) Mkdir(remotePath string) error {
	u := dc.baseURL + "/" + strings.TrimPrefix(remotePath, "/")
	req, err := http.NewRequest("MKCOL", u, nil)
	if err != nil {
		return err
	}
	resp, err := dc.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("mkdir on %s: %w", dc.node.ID, err)
	}
	resp.Body.Close()
	return nil
}

func directPut(parts []string, nodes *nodeRegistry) {
	nodeID := parts[1]
	localPath := parts[2]
	remotePath := parts[3]

	node, ok := nodes.Get(nodeID)
	if !ok {
		fmt.Printf("  ❌ Unknown node: %s. Run `list` first.\n", nodeID)
		return
	}

	fmt.Printf("  ⬆️  Uploading %s to %s:%s DIRECTLY...\n", localPath, node.ID, remotePath)
	dc := newDirectClient(node)
	size, elapsed, err := dc.Put(localPath, remotePath)
	if err != nil {
		fmt.Printf("  ❌ %v\n", err)
		return
	}

	speed := float64(size) / elapsed.Seconds() / (1 << 20)
	fmt.Printf("  ✅ Uploaded %s in %v (%.1f MB/s)\n", formatSize(size), elapsed.Round(time.Millisecond), speed)
}

func directRemove(parts []string, nodes *nodeRegistry) {
	var nodeID, remotePath string
	if len(parts) >= 3 {
		nodeID = parts[1]
		remotePath = parts[2]
	} else {
		remotePath = parts[1]
		nodeID = "*"
	}

	node, ok := pickNode(nodes, nodeID)
	if !ok {
		fmt.Println("  ❌ No nodes available. Run `list` first.")
		return
	}

	fmt.Printf("  🗑️  Deleting %s:%s DIRECTLY...\n", node.ID, remotePath)
	dc := newDirectClient(node)
	if err := dc.Remove(remotePath); err != nil {
		fmt.Printf("  ❌ %v\n", err)
		return
	}
	fmt.Printf("  ✅ Deleted\n")
}

func directMkdir(parts []string, nodes *nodeRegistry) {
	nodeID := parts[1]
	remotePath := parts[2]

	node, ok := nodes.Get(nodeID)
	if !ok {
		fmt.Printf("  ❌ Unknown node: %s. Run `list` first.\n", nodeID)
		return
	}

	fmt.Printf("  📁 Creating %s:%s DIRECTLY...\n", node.ID, remotePath)
	dc := newDirectClient(node)
	if err := dc.Mkdir(remotePath); err != nil {
		fmt.Printf("  ❌ %v\n", err)
		return
	}
	fmt.Printf("  ✅ Created\n")
}

// ── Distributed + Client-Side Mount Commands ──

func distribRequest(conn *websocket.Conn, clientID string, args []string) {
	// Parse: distrib <command> [nodes=n1,n2] [strategy=...] [reducer=...]
	command := args[0]
	params := map[string]string{"cmd": command}

	for _, arg := range args[1:] {
		kv := strings.SplitN(arg, "=", 2)
		if len(kv) == 2 {
			params[kv[0]] = kv[1]
		}
	}

	// Show what we're doing
	nodeCount := "all"
	if params["nodes"] != "" {
		nodeCount = params["nodes"]
	}
	fmt.Printf("🚀 Distributing '%s' across %s nodes...\n", command, nodeCount)

	cmd := protocol.Command{
		CmdID:  fmt.Sprintf("distrib-%s-%d", clientID, time.Now().UnixNano()),
		Action: "distrib",
		Params: params,
	}

	env := protocol.NewEnvelope(protocol.TypeCommand, cmd)
	conn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(env))
}

func storageSyncRequest(parts []string, nodes *nodeRegistry) {
	nodeID := parts[1]
	remotePath := parts[2]
	localDir := parts[3]
	interval := 3 * time.Second
	if len(parts) > 4 {
		if d, err := time.ParseDuration(parts[4]); err == nil {
			interval = d
		}
	}

	node, ok := nodes.Get(nodeID)
	if !ok {
		fmt.Printf("  ❌ Unknown node: %s. Run `list` first.\n", nodeID)
		return
	}

	os.MkdirAll(localDir, 0755)
	dc := newDirectClient(node)

	fmt.Printf("📁 Syncing %s:%s → %s every %v...\n", node.ID, remotePath, localDir, interval)
	fmt.Printf("   Press Ctrl+C to stop\n")

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	// Run once immediately
	syncStorageDir(dc, remotePath, localDir, node.ID)

	for range ticker.C {
		syncStorageDir(dc, remotePath, localDir, node.ID)
	}
}

func syncStorageDir(dc *directClient, remotePath, localDir, nodeID string) {
	// List remote directory
	entries, err := dc.List(remotePath)
	if err != nil {
		fmt.Printf("  ⚠️  List %s: %v\n", remotePath, err)
		return
	}

	for _, e := range entries {
		localPath := filepath.Join(localDir, e.Name)
		remoteFilePath := strings.TrimSuffix(remotePath, "/") + "/" + e.Name

		if e.IsDir {
			os.MkdirAll(localPath, 0755)
			syncStorageDir(dc, remoteFilePath, localPath, nodeID)
			continue
		}

		// Check if file exists and is up to date
		if info, err := os.Stat(localPath); err == nil {
			if info.Size() == e.Size && info.ModTime().Unix() >= e.ModTime {
				continue // unchanged
			}
		}

		// Download directly
		_, _, err := dc.Get(remoteFilePath, localPath)
		if err != nil {
			fmt.Printf("  ⚠️  Sync %s: %v\n", e.Name, err)
		} else {
			fmt.Printf("  ✅ %s\n", e.Name)
		}
	}
}

// ── Nexus-mediated Commands ──

func resourceRequest(conn *websocket.Conn, clientID string, args []string) {
	resType := args[0]
	count := 1
	if len(args) > 1 {
		fmt.Sscanf(args[1], "%d", &count)
	}

	req := protocol.ClientResourceRequest{
		ClientID: clientID,
		Resources: protocol.ResourceRequest{
			CPUCores: 0,
			RAMGB:    0,
			GPUs:     0,
			BWGB:     0,
		},
	}

	switch resType {
	case "gpu", "g":
		req.Resources.GPUs = count
		fmt.Printf("🖥️  Requesting %d GPU(s) from mesh...\n", count)
	case "cpu", "c":
		req.Resources.CPUCores = count
		fmt.Printf("💻 Requesting %d CPU cores from mesh...\n", count)
	case "storage", "disk", "ssd", "s":
		req.Resources.DiskGB = uint64(count) * 100
		fmt.Printf("💾 Requesting %d GB storage from mesh...\n", count*100)
	case "bandwidth", "bw", "b":
		req.Resources.BWGB = uint64(count) * 100
		fmt.Printf("🌐 Requesting %d GB bandwidth from mesh...\n", count*100)
	default:
		fmt.Printf("Unknown resource type: %s (use: gpu, cpu, storage, bandwidth)\n", resType)
		return
	}

	env := protocol.NewEnvelope(protocol.TypeClientResource, req)
	conn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(env))
}

func mountRequest(conn *websocket.Conn, clientID string, args []string) {
	mountType := args[0]
	mountPoint := args[1]

	var driver protocol.StorageDriver
	switch mountType {
	case "drive", "gdrive", "google":
		driver = protocol.StorageGoogleDrive
		fmt.Println("🔗 Please auth with Google Drive in browser when prompted...")
	case "db", "database", "postgres", "mysql":
		driver = protocol.StorageDB
		fmt.Println("🗄️  Database mount — provide connection string via auth option...")
	case "webdav":
		driver = protocol.StorageWebDAV
		fmt.Println("🌐 WebDAV mount...")
	case "s3":
		driver = protocol.StorageS3
		fmt.Println("☁️ S3 mount...")
	default:
		fmt.Printf("Unknown mount type: %s (use: drive, db, webdav, s3)\n", mountType)
		return
	}

	mount := protocol.StorageMount{
		ID:         fmt.Sprintf("mount-%s-%d", clientID, time.Now().UnixMilli()),
		Driver:     driver,
		MountPoint: mountPoint,
		Auth: map[string]string{
			"client_id": clientID,
		},
	}

	env := protocol.NewEnvelope(protocol.TypeStorageMount, mount)
	conn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(env))
	fmt.Printf("📎 Mount request sent: %s → %s\n", driver, mountPoint)
}

func listRequest(conn *websocket.Conn, clientID string) {
	cmd := protocol.Command{
		CmdID:  fmt.Sprintf("list-%s-%d", clientID, time.Now().UnixNano()),
		Action: "list_mesh",
		Params: map[string]string{},
	}
	env := protocol.NewEnvelope(protocol.TypeCommand, cmd)
	conn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(env))
	fmt.Println("📋 Requesting mesh status...")
}

func sshRequest(conn *websocket.Conn, clientID, nodeID string) {
	cmd := protocol.Command{
		CmdID:  fmt.Sprintf("ssh-%s-%d", clientID, time.Now().UnixNano()),
		Action: "get_ssh",
		Params: map[string]string{"node_id": nodeID},
	}
	env := protocol.NewEnvelope(protocol.TypeCommand, cmd)
	conn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(env))
	fmt.Printf("🔑 Requesting SSH access to %s...\n", nodeID)
}

func execRequest(conn *websocket.Conn, clientID, nodeID, command string) {
	cmd := protocol.Command{
		CmdID:  fmt.Sprintf("exec-%s-%d", clientID, time.Now().UnixNano()),
		Action: "exec",
		Params: map[string]string{
			"cmd": command,
		},
	}
	env := protocol.NewEnvelope(protocol.TypeCommand, cmd)
	conn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(env))
	fmt.Printf("⚡ Executing on %s: %s\n", nodeID, command)
}

func gpuRequest(conn *websocket.Conn, clientID string, args []string) {
	model := args[0]
	count := 1
	if len(args) > 1 {
		fmt.Sscanf(args[1], "%d", &count)
	}

	req := protocol.ClientResourceRequest{
		ClientID: clientID,
		Resources: protocol.ResourceRequest{
			GPUs: count,
		},
	}
	req.Resources.Mounts = append(req.Resources.Mounts, "gpu:"+model)

	env := protocol.NewEnvelope(protocol.TypeClientResource, req)
	conn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(env))
	fmt.Printf("🖥️  Requesting %d× %s GPU from mesh...\n", count, model)
}

func lifecycleRequest(conn *websocket.Conn, clientID string) {
	cmd := protocol.Command{
		CmdID:  fmt.Sprintf("lifecycle-%s-%d", clientID, time.Now().UnixNano()),
		Action: "lifecycle_status",
		Params: map[string]string{},
	}
	env := protocol.NewEnvelope(protocol.TypeCommand, cmd)
	conn.WriteMessage(websocket.TextMessage, protocol.MarshalEnv(env))
	fmt.Println("🔄 Requesting VPS lifecycle status...")
}
