// Package overlay implements a virtual network switch for GPU-to-GPU
// communication across the wireless mesh. Each node gets a virtual IP in
// the 10.100.0.0/16 range. Data channels form the backplane — traffic
// flows through direct P2P TCP tunnels between nodes.
//
// This enables NCCL-style collective communication without RDMA or
// InfiniBand. Instead, it uses the mesh's existing data channel
// infrastructure for direct node-to-node connections.
//
// Architecture:
//
//	Node A (10.100.0.1) ←→ data channel ←→ Node B (10.100.0.2)
//	Node A (10.100.0.1) ←→ data channel ←→ Node C (10.100.0.3)
//	etc.
//
// Each node has a virtual Ethernet interface (userspace) that forwards
// packets through the data channel mesh. It
// creates real TCP tunnels between nodes.
package overlay

import (
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

// VirtualSwitch manages the mesh overlay network.
type VirtualSwitch struct {
	mu       sync.RWMutex
	nodes    map[string]*overlayNode // nodeID → virtual node
	registry *fleet.ConnRegistry
	subnet   *net.IPNet // e.g. 10.100.0.0/16
	nextIP   net.IP     // next virtual IP to assign
}

type overlayNode struct {
	NodeID     string    `json:"node_id"`
	VirtualIP  string    `json:"virtual_ip"`
	RealIP     string    `json:"real_ip"`
	GPUModel   string    `json:"gpu_model,omitempty"`
	VRAMGB     float64   `json:"vram_gb,omitempty"`
	Latency    int64     `json:"latency_ms"` // measured RTT to this node
	LastSeen   time.Time `json:"last_seen"`
	TunnelPort int       `json:"tunnel_port,omitempty"` // data channel port
}

// NewVirtualSwitch creates a mesh overlay network.
func NewVirtualSwitch(registry *fleet.ConnRegistry) *VirtualSwitch {
	_, subnet, _ := net.ParseCIDR("10.100.0.0/16")
	return &VirtualSwitch{
		nodes:    make(map[string]*overlayNode),
		registry: registry,
		subnet:   subnet,
		nextIP:   net.ParseIP("10.100.0.1"),
	}
}

// AssignIP assigns a virtual IP to a node and adds it to the mesh.
func (vs *VirtualSwitch) AssignIP(nodeID, realIP, gpuModel string, vramGB float64) string {
	vs.mu.Lock()
	defer vs.mu.Unlock()

	// Check if already assigned
	if existing, ok := vs.nodes[nodeID]; ok {
		return existing.VirtualIP
	}

	// Assign next IP
	ip := make(net.IP, len(vs.nextIP))
	copy(ip, vs.nextIP)
	vs.nextIP[3]++ // simple /24 per node range
	if vs.nextIP[3] == 0 {
		vs.nextIP[2]++
		vs.nextIP[3] = 1
	}

	vip := ip.String()
	vs.nodes[nodeID] = &overlayNode{
		NodeID:    nodeID,
		VirtualIP: vip,
		RealIP:    realIP,
		GPUModel:  gpuModel,
		VRAMGB:    vramGB,
		LastSeen:  time.Now(),
	}

	slog.Info("Assigned node to mesh", "node", nodeID, "vip", vip, "gpu", gpuModel, "vram_gb", vramGB)
	return vip
}

// RemoveNode removes a node from the overlay.
func (vs *VirtualSwitch) RemoveNode(nodeID string) {
	vs.mu.Lock()
	defer vs.mu.Unlock()
	delete(vs.nodes, nodeID)
	slog.Info("Removed node from mesh", "node", nodeID)
}

// GetPeerIPs returns the virtual IPs of all other nodes (for NCCL setup).
func (vs *VirtualSwitch) GetPeerIPs(nodeID string) []string {
	vs.mu.RLock()
	defer vs.mu.RUnlock()

	var peers []string
	for id, n := range vs.nodes {
		if id != nodeID {
			peers = append(peers, n.VirtualIP)
		}
	}
	return peers
}

// GetMeshStatus returns the full overlay state.
func (vs *VirtualSwitch) GetMeshStatus() []*overlayNode {
	vs.mu.RLock()
	defer vs.mu.RUnlock()

	out := make([]*overlayNode, 0, len(vs.nodes))
	for _, n := range vs.nodes {
		cp := *n
		out = append(out, &cp)
	}
	return out
}

// SetupNCCLEnv returns environment variables for NCCL to use the overlay.
// This configures NCCL to communicate through the mesh's P2P tunnels.
//
// Usage on each GPU node:
//
//	export $(nexus overlay nccl-env node-42)
//	torchrun --nnodes=3 --nproc-per-node=1 train.py
func (vs *VirtualSwitch) SetupNCCLEnv(nodeID string) map[string]string {
	vs.mu.RLock()
	defer vs.mu.RUnlock()

	peers := vs.GetPeerIPs(nodeID)
	node, ok := vs.nodes[nodeID]
	if !ok {
		return nil
	}

	// NCCL environment variables
	env := map[string]string{
		"NCCL_SOCKET_IFNAME":  "lo",           // use loopback for NCCL internal
		"NCCL_IB_DISABLE":     "1",            // disable InfiniBand (not available)
		"NCCL_P2P_DISABLE":    "1",            // disable GPU P2P (use TCP)
		"NCCL_DEBUG":          "INFO",         // verbose for diagnostics
		"NCCL_NET_PLUGIN":     "",             // no custom plugin
		"NCCL_TOPO_DUMP_FILE": "",             // no topology dump
		"MASTER_ADDR":         node.VirtualIP, // this node as master
		"MASTER_PORT":         "29500",        // default NCCL port
	}

	// Add peer list
	for i, peer := range peers {
		env[fmt.Sprintf("NCCL_PEER_%d", i)] = peer
	}

	return env
}

// ── Data Channel Tunnel Coordination ──
// These methods tell Nexus to open data channels between GPU nodes.

// MeshTopology returns the list of tunnels to establish for a full mesh.
// Each pair of GPU nodes needs a bidirectional data channel.
func (vs *VirtualSwitch) MeshTopology() []struct{ A, B string } {
	vs.mu.RLock()
	defer vs.mu.RUnlock()

	var pairs []struct{ A, B string }
	var gpuNodes []string
	for id, n := range vs.nodes {
		if n.GPUModel != "" {
			gpuNodes = append(gpuNodes, id)
		}
	}

	for i := 0; i < len(gpuNodes); i++ {
		for j := i + 1; j < len(gpuNodes); j++ {
			pairs = append(pairs, struct{ A, B string }{gpuNodes[i], gpuNodes[j]})
		}
	}
	return pairs
}

// RequestTunnel sends a command to open a data channel between two nodes.
func (vs *VirtualSwitch) RequestTunnel(fromNodeID, toNodeID, token string) (protocol.Command, error) {
	vs.mu.RLock()
	node, ok := vs.nodes[toNodeID]
	vs.mu.RUnlock()
	if !ok {
		return protocol.Command{}, fmt.Errorf("unknown target: %s", toNodeID)
	}

	cmd := protocol.Command{
		CmdID:  fmt.Sprintf("overlay-%s-%s-%d", fromNodeID, toNodeID, time.Now().UnixNano()),
		Action: "open_data_channel",
		Params: map[string]string{
			"direction":  "send",
			"peer_ip":    node.RealIP,
			"tunnel":     "gpu_mesh",
			"channel_id": fmt.Sprintf("overlay-%s-%s", fromNodeID, toNodeID),
			"token":      token,
		},
	}
	return cmd, nil
}

// String returns a human-readable mesh status.
func (vs *VirtualSwitch) String() string {
	vs.mu.RLock()
	defer vs.mu.RUnlock()

	out := fmt.Sprintf("Overlay Mesh (%d nodes):\n", len(vs.nodes))
	out += fmt.Sprintf("  %-20s %-16s %-10s %s\n", "Node", "Virtual IP", "Real IP", "GPU")
	for _, n := range vs.nodes {
		gpuInfo := n.GPUModel
		if gpuInfo == "" {
			gpuInfo = "(no GPU)"
		}
		out += fmt.Sprintf("  %-20s %-16s %-10s %s\n", n.NodeID, n.VirtualIP, n.RealIP, gpuInfo)
	}
	return out
}
