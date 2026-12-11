package dashboard

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/traceui"
	"github.com/omega-vps/protocol"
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
	ID                    string                    `json:"id"`
	Group                 string                    `json:"group"`
	Status                string                    `json:"status"`
	Platform              string                    `json:"platform"`
	Distro                string                    `json:"distro"`
	Arch                  string                    `json:"arch"`
	CPUUsage              float64                   `json:"cpu_usage"`
	RAMUsage              float64                   `json:"ram_usage"`
	RAMTotal              float64                   `json:"ram_total"`
	DiskFree              uint64                    `json:"disk_free"`
	DiskTotal             uint64                    `json:"disk_total"`
	NetSent               uint64                    `json:"net_sent"`
	NetRecv               uint64                    `json:"net_recv"`
	Uptime                uint64                    `json:"uptime"`
	Load1                 float64                   `json:"load_1"`
	Load5                 float64                   `json:"load_5"`
	LastSeen              string                    `json:"last_seen"`
	PeerID                string                    `json:"peer_id"`
	Sample                *protocol.HeartbeatSample `json:"sample,omitempty"`
	CPUAvailable          *bool                     `json:"cpu_available,omitempty"`
	RAMAvailable          *bool                     `json:"ram_available,omitempty"`
	DiskAvailable         *bool                     `json:"disk_available,omitempty"`
	TrafficAvailable      *bool                     `json:"traffic_available,omitempty"`
	LoadAvailable         *bool                     `json:"load_available,omitempty"`
	UptimeAvailable       *bool                     `json:"uptime_available,omitempty"`
	RAMUnit               string                    `json:"ram_unit,omitempty"`
	DiskUnit              string                    `json:"disk_unit,omitempty"`
	TrafficKind           string                    `json:"traffic_kind,omitempty"`
	ConfirmedDisconnectAt *time.Time                `json:"confirmed_disconnect_at,omitempty"`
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

// RegisterAPI adds dashboard-owned routes. The server owns /api/reservoir
// because its handler enforces the reservoir authorization contract.
func (h *Handler) RegisterAPI(mux *http.ServeMux) {
	mux.HandleFunc("/api/nodes", h.serveNodes)
	mux.HandleFunc("/api/node/", h.serveNodeDetail)
	mux.HandleFunc("/api/stats", h.serveStats)
	mux.HandleFunc("/api/groups", h.serveGroupDetails)
	mux.HandleFunc("/api/mesh", h.serveMesh)
	mux.Handle("/dashboard/api-client.js", traceui.BrowserClientHandler())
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
	ID                    string                    `json:"id"`
	Group                 string                    `json:"group"`
	Status                string                    `json:"status"`
	Platform              string                    `json:"platform"`
	Distro                string                    `json:"distro"`
	Arch                  string                    `json:"arch"`
	CPUUsage              float64                   `json:"cpu_usage"`
	RAMUsage              float64                   `json:"ram_usage"`
	RAMTotal              float64                   `json:"ram_total"`
	DiskFree              uint64                    `json:"disk_free"`
	DiskTotal             uint64                    `json:"disk_total"`
	NetSent               uint64                    `json:"net_sent"`
	NetRecv               uint64                    `json:"net_recv"`
	Uptime                uint64                    `json:"uptime"`
	Load1                 float64                   `json:"load_1"`
	Load5                 float64                   `json:"load_5"`
	LastSeen              string                    `json:"last_seen"`
	PeerID                string                    `json:"peer_id"`
	Offering              *offeringJSON             `json:"offering,omitempty"`
	Sample                *protocol.HeartbeatSample `json:"sample,omitempty"`
	LoadAvailable         bool                      `json:"load_available"`
	UptimeAvailable       bool                      `json:"uptime_available"`
	CPUAvailable          bool                      `json:"cpu_available"`
	RAMAvailable          bool                      `json:"ram_available"`
	DiskAvailable         bool                      `json:"disk_available"`
	TrafficAvailable      bool                      `json:"traffic_available"`
	RAMUnit               string                    `json:"ram_unit"`
	DiskUnit              string                    `json:"disk_unit"`
	TrafficKind           string                    `json:"traffic_kind"`
	ConfirmedDisconnectAt *time.Time                `json:"confirmed_disconnect_at,omitempty"`
	ConnectionState       string                    `json:"connection_state"`
	HeartbeatState        string                    `json:"heartbeat_state"`
	ObservationCount      int                       `json:"observation_count"`
	IdentityConflict      bool                      `json:"identity_conflict"`
}

type offeringJSON struct {
	Type             string                     `json:"type"`
	CPUCores         int                        `json:"cpu_cores,omitempty"`
	CPUGHz           float64                    `json:"cpu_ghz,omitempty"`
	RAMGB            float64                    `json:"ram_gb,omitempty"`
	GPUs             int                        `json:"gpus,omitempty"`
	GPUModel         string                     `json:"gpu_model,omitempty"`
	VRAMGB           float64                    `json:"vram_gb,omitempty"`
	DiskGB           uint64                     `json:"disk_gb,omitempty"`
	BWGB             uint64                     `json:"bw_gb,omitempty"`
	CapacityState    string                     `json:"capacity_state"`
	ReportedCapacity *protocol.CapacityEnvelope `json:"reported_capacity,omitempty"`
}

// serveNodes lists all nodes with optional group filtering.
// Query params: ?group=<name> for group filter, ?status=<status> for status filter
func (h *Handler) serveNodes(w http.ResponseWriter, r *http.Request) {
	groupFilter := r.URL.Query().Get("group")
	statusFilter := r.URL.Query().Get("status")

	items := make([]nodeJSON, 0)
	for _, n := range h.nodeSnapshot(time.Now()) {
		if groupFilter != "" && n.Group != groupFilter {
			continue
		}
		if statusFilter != "" && n.Status != statusFilter {
			continue
		}
		items = append(items, n)
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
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
		IP                   string   `json:"ip,omitempty"`
		Quarantined          bool     `json:"quarantined"`
		Integrity            float64  `json:"integrity_score"`
		TrafficSent          *float64 `json:"traffic_sent_rate"`
		TrafficRecv          *float64 `json:"traffic_recv_rate"`
		TrafficRateAvailable bool     `json:"traffic_rate_available"`
		TrafficRateUnit      string   `json:"traffic_rate_unit"`
		DesiredGroup         int      `json:"desired_replicas"`
	}

	d := detailJSON{
		nodeJSON: nodeJSON{
			ID: n.ID, Group: n.Group, Status: string(n.Status),
			Platform: n.Platform, Distro: n.Distro, Arch: n.Arch,
			CPUUsage: n.CPUUsage, RAMUsage: n.RAMUsage, RAMTotal: n.RAMTotal,
			DiskFree: n.DiskFree, DiskTotal: n.DiskTotal,
			NetSent: n.NetSent, NetRecv: n.NetRecv,
			Load1: n.Load1, Load5: n.Load5,
			Uptime:                n.Uptime,
			LastSeen:              n.LastSeen.Format(time.RFC3339),
			Sample:                protocol.CloneHeartbeatSample(n.Sample),
			PeerID:                h.NexusID,
			ConfirmedDisconnectAt: disconnectTime(n.ConfirmedDisconnectAt),
			ObservationCount:      1,
		},
		IP:              n.IP,
		Quarantined:     n.Status == fleet.StatusQuarantined,
		Integrity:       n.IntegrityScore,
		TrafficRateUnit: "bytes_per_second",
	}
	d.nodeJSON.Offering = reportedOffering(n.Offering)

	annotateNode(&d.nodeJSON, time.Now())

	if sent, recv, ok := n.NetworkRates(time.Now()); ok {
		d.TrafficSent, d.TrafficRecv, d.TrafficRateAvailable = &sent, &recv, true
	}

	// Add desired replicas for the group
	d.DesiredGroup = h.Manager.GetDesiredReplicas(n.Group)

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(d)
}

// ── Stats ──

func (h *Handler) serveStats(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(h.currentStats(time.Now()))
}

// ── Reservoir ──

func (h *Handler) serveReservoir(w http.ResponseWriter, r *http.Request) {
	rv := h.Manager.GetReservoir()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(rv)
}

// ── Group Details ──

func (h *Handler) serveGroupDetails(w http.ResponseWriter, r *http.Request) {
	type groupOut struct {
		Name            string   `json:"name"`
		DesiredReplicas int      `json:"desired_replicas"`
		AliveCount      int      `json:"alive_count"`
		CrashedCount    int      `json:"crashed_count"`
		TotalNodes      int      `json:"total_nodes"`
		Autoscale       bool     `json:"autoscale"`
		MinReplicas     int      `json:"min_replicas"`
		MaxReplicas     int      `json:"max_replicas"`
		AvgCPU          *float64 `json:"avg_cpu"`
		AvgRAM          *float64 `json:"avg_ram"`
		CPUSamples      int      `json:"cpu_samples"`
		RAMSamples      int      `json:"ram_samples"`
		RAMUnit         string   `json:"ram_unit"`
		RolloutStatus   string   `json:"rollout_status"`
		RolloutVersion  string   `json:"rollout_version"`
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
		metrics := h.Manager.GroupMetricsSnapshot(name, time.Now())

		g := groupOut{
			Name: name, DesiredReplicas: desired,
			AliveCount: alive, CrashedCount: crashed, TotalNodes: total,
			AvgCPU: metrics.CPUAvg, AvgRAM: metrics.RAMAvg,
			CPUSamples: metrics.CPUSamples, RAMSamples: metrics.RAMSamples, RAMUnit: "MiB",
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
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(out)
}

// ── Mesh Overview ──

type meshJSON struct {
	NexusID   string `json:"nexus_id"`
	IsPrimary bool   `json:"is_primary"`
	// No dashboard source establishes verified, currently available capacity.
	Reservoir              interface{}      `json:"reservoir"`
	ReservoirState         string           `json:"reservoir_state"`
	ReportedReservoir      *fleet.Reservoir `json:"reported_reservoir"`
	ReportedReservoirState string           `json:"reported_reservoir_state"`
	ReportedReservoirScope string           `json:"reported_reservoir_scope"`
	Stats                  statsJSON        `json:"stats"`
	Groups                 interface{}      `json:"groups"`
	ConnectedWS            *int             `json:"connected_ws"`
	PendingCmds            *int             `json:"pending_commands"`
	GroupsScope            string           `json:"groups_scope"`
	ReservoirScope         string           `json:"reservoir_scope"`
}

func (h *Handler) serveMesh(w http.ResponseWriter, r *http.Request) {
	s := h.currentStats(time.Now())

	rv, rvState := h.reportedReservoir()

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
		NexusID:                h.NexusID,
		IsPrimary:              h.IsPrimary,
		ReservoirState:         "unknown",
		ReportedReservoir:      rv,
		ReportedReservoirState: rvState,
		ReportedReservoirScope: "local_inventory_including_inactive",
		Stats:                  s,
		Groups:                 groups,
		GroupsScope:            "local",
		ReservoirScope:         "local",
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(m)
}
