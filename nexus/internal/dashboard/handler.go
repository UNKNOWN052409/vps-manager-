package dashboard

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
)

// Handler serves the dashboard HTML and JSON APIs.
type Handler struct {
	Manager      *fleet.Manager
	NexusID      string
	IsPrimary    bool
	PeerNodesMu  *sync.RWMutex
	PeerNodesPtr *[]PeerNodeData
}

// PeerNodeData holds a node snapshot from a peer Nexus instance.
type PeerNodeData struct {
	ID        string  `json:"id"`
	Group     string  `json:"group"`
	Status    string  `json:"status"`
	Platform  string  `json:"platform"`
	Distro    string  `json:"distro"`
	Arch      string  `json:"arch"`
	CPUUsage  float64 `json:"cpu_usage"`
	RAMUsage  float64 `json:"ram_usage"`
	RAMTotal  float64 `json:"ram_total"`
	DiskFree  uint64  `json:"disk_free"`
	DiskTotal uint64  `json:"disk_total"`
	NetSent   uint64  `json:"net_sent"`
	NetRecv   uint64  `json:"net_recv"`
	Uptime    uint64  `json:"uptime"`
	LastSeen  string  `json:"last_seen"`
	PeerID    string  `json:"peer_id"`
}

func NewHandler(manager *fleet.Manager, nexusID string, isPrimary bool, peerMu *sync.RWMutex, peerList *[]PeerNodeData) *Handler {
	return &Handler{
		Manager: manager, NexusID: nexusID, IsPrimary: isPrimary,
		PeerNodesMu: peerMu, PeerNodesPtr: peerList,
	}
}

// Register adds all handler routes to a mux.
func (h *Handler) Register(mux *http.ServeMux) {
	h.RegisterAPI(mux)
	mux.HandleFunc("/", h.ServeIndex)
}

// RegisterAPI adds all JSON API routes to a mux.
func (h *Handler) RegisterAPI(mux *http.ServeMux) {
	mux.HandleFunc("/api/nodes", h.serveNodes)
	mux.HandleFunc("/api/node/", h.serveNodeDetail)
	mux.HandleFunc("/api/stats", h.serveStats)
	mux.HandleFunc("/api/reservoir", h.serveReservoir)
	mux.HandleFunc("/api/groups", h.serveGroupDetails)
	mux.HandleFunc("/api/mesh", h.serveMesh)
}

func (h *Handler) ServeIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(HTML))
}

// ── Node Types ──

type nodeJSON struct {
	ID        string        `json:"id"`
	Group     string        `json:"group"`
	Status    string        `json:"status"`
	Platform  string        `json:"platform"`
	Distro    string        `json:"distro"`
	Arch      string        `json:"arch"`
	CPUUsage  float64       `json:"cpu_usage"`
	RAMUsage  float64       `json:"ram_usage"`
	RAMTotal  float64       `json:"ram_total"`
	DiskFree  uint64        `json:"disk_free"`
	DiskTotal uint64        `json:"disk_total"`
	NetSent   uint64        `json:"net_sent"`
	NetRecv   uint64        `json:"net_recv"`
	Uptime    uint64        `json:"uptime"`
	Load1     float64       `json:"load_1"`
	Load5     float64       `json:"load_5"`
	LastSeen  string        `json:"last_seen"`
	PeerID    string        `json:"peer_id"`
	Offering  *offeringJSON `json:"offering,omitempty"`
}

type offeringJSON struct {
	Type     string  `json:"type"`
	CPUCores int     `json:"cpu_cores,omitempty"`
	CPUGHz   float64 `json:"cpu_ghz,omitempty"`
	RAMGB    float64 `json:"ram_gb,omitempty"`
	GPUs     int     `json:"gpus,omitempty"`
	GPUModel string  `json:"gpu_model,omitempty"`
	VRAMGB   float64 `json:"vram_gb,omitempty"`
	DiskGB   uint64  `json:"disk_gb,omitempty"`
	BWGB     uint64  `json:"bw_gb,omitempty"`
}

// serveNodes lists all nodes with optional group filtering.
// Query params: ?group=<name> for group filter, ?status=<status> for status filter
func (h *Handler) serveNodes(w http.ResponseWriter, r *http.Request) {
	groupFilter := r.URL.Query().Get("group")
	statusFilter := r.URL.Query().Get("status")

	local := h.Manager.ListNodes()

	// Estimate total
	total := len(local)
	if h.IsPrimary && h.PeerNodesPtr != nil {
		h.PeerNodesMu.RLock()
		total += len(*h.PeerNodesPtr)
		h.PeerNodesMu.RUnlock()
	}

	items := make([]nodeJSON, 0, total)

	// Local nodes
	for _, n := range local {
		if groupFilter != "" && n.Group != groupFilter {
			continue
		}
		if statusFilter != "" && string(n.Status) != statusFilter {
			continue
		}

		nj := nodeJSON{
			ID: n.ID, Group: n.Group, Status: string(n.Status),
			Platform: n.Platform, Distro: n.Distro, Arch: n.Arch,
			CPUUsage: n.CPUUsage, RAMUsage: n.RAMUsage, RAMTotal: n.RAMTotal,
			DiskFree: n.DiskFree, DiskTotal: n.DiskTotal,
			NetSent: n.NetSent, NetRecv: n.NetRecv,
			Load1: n.Load1, Load5: n.Load5,
			Uptime:   n.Uptime,
			LastSeen: n.LastSeen.Format(time.RFC3339),
			PeerID:   h.NexusID,
		}
		if n.Offering.Type != "" {
			nj.Offering = &offeringJSON{
				Type:     string(n.Offering.Type),
				CPUCores: n.Offering.CPUCores,
				CPUGHz:   n.Offering.CPUGHz,
				RAMGB:    n.Offering.RAMGB,
				GPUs:     n.Offering.GPUs,
				GPUModel: n.Offering.GPUModel,
				VRAMGB:   n.Offering.VRAMGB,
				DiskGB:   n.Offering.DiskGB,
				BWGB:     n.Offering.BWGB,
			}
		}
		items = append(items, nj)
	}

	// Peer nodes
	if h.IsPrimary && h.PeerNodesPtr != nil {
		h.PeerNodesMu.RLock()
		for _, p := range *h.PeerNodesPtr {
			if groupFilter != "" && p.Group != groupFilter {
				continue
			}
			if statusFilter != "" && p.Status != statusFilter {
				continue
			}
			items = append(items, nodeJSON{
				ID: p.ID, Group: p.Group, Status: p.Status,
				Platform: p.Platform, Distro: p.Distro, Arch: p.Arch,
				CPUUsage: p.CPUUsage, RAMUsage: p.RAMUsage, RAMTotal: p.RAMTotal,
				DiskFree: p.DiskFree, DiskTotal: p.DiskTotal,
				NetSent: p.NetSent, NetRecv: p.NetRecv,
				Uptime: p.Uptime, LastSeen: p.LastSeen,
				PeerID: p.PeerID,
			})
		}
		h.PeerNodesMu.RUnlock()
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(items)
}

// serveNodeDetail returns detailed info for a single node.
// URL: /api/node/<node-id>
func (h *Handler) serveNodeDetail(w http.ResponseWriter, r *http.Request) {
	nodeID := r.URL.Path[len("/api/node/"):]
	if nodeID == "" {
		http.Error(w, "node id required", http.StatusBadRequest)
		return
	}

	n := h.Manager.GetNode(nodeID)
	if n == nil {
		http.Error(w, "node not found", http.StatusNotFound)
		return
	}

	type detailJSON struct {
		nodeJSON
		IP           string  `json:"ip,omitempty"`
		Quarantined  bool    `json:"quarantined"`
		Integrity    float64 `json:"integrity_score"`
		TrafficSent  uint64  `json:"traffic_sent_rate"`
		TrafficRecv  uint64  `json:"traffic_recv_rate"`
		DesiredGroup int     `json:"desired_replicas"`
	}

	d := detailJSON{
		nodeJSON: nodeJSON{
			ID: n.ID, Group: n.Group, Status: string(n.Status),
			Platform: n.Platform, Distro: n.Distro, Arch: n.Arch,
			CPUUsage: n.CPUUsage, RAMUsage: n.RAMUsage, RAMTotal: n.RAMTotal,
			DiskFree: n.DiskFree, DiskTotal: n.DiskTotal,
			NetSent: n.NetSent, NetRecv: n.NetRecv,
			Load1: n.Load1, Load5: n.Load5,
			Uptime:   n.Uptime,
			LastSeen: n.LastSeen.Format(time.RFC3339),
			PeerID:   h.NexusID,
		},
		IP:          n.IP,
		Quarantined: n.Status == fleet.StatusQuarantined,
		Integrity:   n.IntegrityScore,
	}
	if n.Offering.Type != "" {
		d.nodeJSON.Offering = &offeringJSON{
			Type:     string(n.Offering.Type),
			CPUCores: n.Offering.CPUCores,
			CPUGHz:   n.Offering.CPUGHz,
			RAMGB:    n.Offering.RAMGB,
			GPUs:     n.Offering.GPUs,
			GPUModel: n.Offering.GPUModel,
		}
	}

	// Add traffic info
	if traffic := h.Manager.GetTrafficByNode(nodeID); traffic != nil {
		d.TrafficSent = uint64(traffic.SentRate)
		d.TrafficRecv = uint64(traffic.RecvRate)
	}

	// Add desired replicas for the group
	d.DesiredGroup = h.Manager.GetDesiredReplicas(n.Group)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(d)
}

// ── Stats ──

type statsJSON struct {
	Total        int     `json:"total"`
	Alive        int     `json:"alive"`
	Recovering   int     `json:"recovering"`
	Crashed      int     `json:"crashed"`
	UserShutdown int     `json:"user_shutdown"`
	Overloaded   int     `json:"overloaded"`
	Unknown      int     `json:"unknown"`
	Quarantined  int     `json:"quarantined"`
	CPUAvg       float64 `json:"cpu_avg"`
	RAMAvg       float64 `json:"ram_avg"`
	TrafficTotal uint64  `json:"traffic_total"`
	Peers        int     `json:"peers"`
	IsPrimary    bool    `json:"is_primary"`
	NexusID      string  `json:"nexus_id"`
}

func (h *Handler) serveStats(w http.ResponseWriter, r *http.Request) {
	nodes := h.Manager.ListNodes()
	var s statsJSON
	s.IsPrimary = h.IsPrimary
	s.NexusID = h.NexusID

	var cpuSum, ramSum float64
	for _, n := range nodes {
		s.Total++
		switch n.Status {
		case fleet.StatusAlive:
			s.Alive++
			cpuSum += n.CPUUsage
			ramSum += n.RAMUsage
		case fleet.StatusRecovering:
			s.Recovering++
		case fleet.StatusCrashed:
			s.Crashed++
		case fleet.StatusUserShutdown:
			s.UserShutdown++
		case fleet.StatusOverloaded:
			s.Overloaded++
		case fleet.StatusQuarantined:
			s.Quarantined++
		default:
			s.Unknown++
		}
		s.TrafficTotal += n.NetSent + n.NetRecv
	}
	if s.Alive > 0 {
		s.CPUAvg = cpuSum / float64(s.Alive)
		s.RAMAvg = ramSum / float64(s.Alive)
	}

	// Merge peer stats if primary
	if h.IsPrimary && h.PeerNodesPtr != nil {
		h.PeerNodesMu.RLock()
		for _, p := range *h.PeerNodesPtr {
			s.Total++
			switch p.Status {
			case "ALIVE":
				s.Alive++
			case "RECOVERING":
				s.Recovering++
			case "CRASHED":
				s.Crashed++
			case "OVERLOADED":
				s.Overloaded++
			case "USER_SHUTDOWN":
				s.UserShutdown++
			default:
				s.Unknown++
			}
			cpuSum += p.CPUUsage
			s.TrafficTotal += p.NetSent + p.NetRecv
		}
		if s.Alive > 0 {
			s.CPUAvg = cpuSum / float64(s.Alive)
		}
		s.Peers = len(*h.PeerNodesPtr)
		h.PeerNodesMu.RUnlock()
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(s)
}

// ── Reservoir ──

func (h *Handler) serveReservoir(w http.ResponseWriter, r *http.Request) {
	rv := h.Manager.GetReservoir()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(rv)
}

// ── Group Details ──

func (h *Handler) serveGroupDetails(w http.ResponseWriter, r *http.Request) {
	type groupOut struct {
		Name            string  `json:"name"`
		DesiredReplicas int     `json:"desired_replicas"`
		AliveCount      int     `json:"alive_count"`
		CrashedCount    int     `json:"crashed_count"`
		TotalNodes      int     `json:"total_nodes"`
		Autoscale       bool    `json:"autoscale"`
		MinReplicas     int     `json:"min_replicas"`
		MaxReplicas     int     `json:"max_replicas"`
		AvgCPU          float64 `json:"avg_cpu"`
		AvgRAM          float64 `json:"avg_ram"`
		RolloutStatus   string  `json:"rollout_status"`
		RolloutVersion  string  `json:"rollout_version"`
	}

	groups := h.Manager.GetGroups()
	out := make([]groupOut, 0, len(groups))

	for name := range groups {
		gs := h.Manager.GetGroupState(name)
		desired := 0
		if gs != nil {
			desired = gs.DesiredReplicas
		}
		alive := h.Manager.CountAliveInGroup(name)
		crashed := h.Manager.CountCrashedInGroup(name)
		total := len(h.Manager.GetGroupNodes(name))
		avgCPU, avgRAM, _ := h.Manager.GetGroupMetrics(name)

		g := groupOut{
			Name: name, DesiredReplicas: desired,
			AliveCount: alive, CrashedCount: crashed, TotalNodes: total,
			AvgCPU: avgCPU, AvgRAM: avgRAM,
		}
		if gs != nil {
			g.Autoscale = gs.Autoscale
			g.MinReplicas = gs.MinReplicas
			g.MaxReplicas = gs.MaxReplicas
			g.RolloutStatus = gs.RolloutStatus
			g.RolloutVersion = gs.RolloutVersion
		}
		out = append(out, g)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

// ── Mesh Overview ──

type meshJSON struct {
	NexusID     string          `json:"nexus_id"`
	IsPrimary   bool            `json:"is_primary"`
	Reservoir   fleet.Reservoir `json:"reservoir"`
	Stats       statsJSON       `json:"stats"`
	Groups      interface{}     `json:"groups"`
	ConnectedWS int             `json:"connected_ws"`
	PendingCmds int             `json:"pending_commands"`
}

func (h *Handler) serveMesh(w http.ResponseWriter, r *http.Request) {
	// Build combined mesh overview in one request
	nodes := h.Manager.ListNodes()
	var s statsJSON
	s.IsPrimary = h.IsPrimary
	s.NexusID = h.NexusID

	var cpuSum, ramSum float64
	for _, n := range nodes {
		s.Total++
		switch n.Status {
		case fleet.StatusAlive:
			s.Alive++
			cpuSum += n.CPUUsage
			ramSum += n.RAMUsage
		case fleet.StatusRecovering:
			s.Recovering++
		case fleet.StatusCrashed:
			s.Crashed++
		case fleet.StatusUserShutdown:
			s.UserShutdown++
		case fleet.StatusOverloaded:
			s.Overloaded++
		case fleet.StatusQuarantined:
			s.Quarantined++
		default:
			s.Unknown++
		}
		s.TrafficTotal += n.NetSent + n.NetRecv
	}
	if s.Alive > 0 {
		s.CPUAvg = cpuSum / float64(s.Alive)
		s.RAMAvg = ramSum / float64(s.Alive)
	}

	rv := h.Manager.GetReservoir()

	// Groups summary
	type gs struct {
		Desired int `json:"desired"`
		Alive   int `json:"alive"`
	}
	groups := make(map[string]gs)
	for name := range h.Manager.GetGroups() {
		desired := h.Manager.GetDesiredReplicas(name)
		alive := h.Manager.CountAliveInGroup(name)
		groups[name] = gs{Desired: desired, Alive: alive}
	}

	m := meshJSON{
		NexusID:   h.NexusID,
		IsPrimary: h.IsPrimary,
		Reservoir: rv,
		Stats:     s,
		Groups:    groups,
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(m)
}
