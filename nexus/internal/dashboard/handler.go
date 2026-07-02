package dashboard

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
)

type Handler struct {
	Manager      *fleet.Manager
	NexusID      string
	IsPrimary    bool
	PeerNodesMu  *sync.RWMutex
	PeerNodesPtr *[]PeerNodeData
}

// peerNodeData mirrors the main.go type for aggregation.
// PeerNodeData holds a node snapshot from a peer Nexus instance.
type PeerNodeData struct {
	ID        string  `json:"id"`
	Group     string  `json:"group"`
	Status    string  `json:"status"`
	Platform  string  `json:"platform"`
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

func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("/", h.serveIndex)
	mux.HandleFunc("/api/nodes", h.serveNodes)
	mux.HandleFunc("/api/stats", h.serveStats)
}

func (h *Handler) serveIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(HTML))
}

type nodeJSON struct {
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

func (h *Handler) serveNodes(w http.ResponseWriter, r *http.Request) {
	local := h.Manager.ListNodes()
	total := len(local)

	// Add peer nodes if primary
	if h.IsPrimary && h.PeerNodesPtr != nil {
		h.PeerNodesMu.RLock()
		total += len(*h.PeerNodesPtr)
		h.PeerNodesMu.RUnlock()
	}

	items := make([]nodeJSON, 0, total)

	// Local nodes
	for _, n := range local {
		items = append(items, nodeJSON{
			ID: n.ID, Group: n.Group, Status: string(n.Status),
			Platform: n.Platform, Distro: n.Distro, Arch: n.Arch,
			CPUUsage: n.CPUUsage, RAMUsage: n.RAMUsage, RAMTotal: n.RAMTotal,
			DiskFree: n.DiskFree, DiskTotal: n.DiskTotal,
			NetSent: n.NetSent, NetRecv: n.NetRecv,
			Uptime: n.Uptime,
			LastSeen: n.LastSeen.Format(time.RFC3339),
			PeerID:   h.NexusID,
		})
	}

	// Peer nodes
	if h.IsPrimary && h.PeerNodesPtr != nil {
		h.PeerNodesMu.RLock()
		for _, p := range *h.PeerNodesPtr {
			items = append(items, nodeJSON{
				ID: p.ID, Group: p.Group, Status: p.Status,
				Platform: p.Platform, Arch: p.Arch,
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

type statsJSON struct {
	Total        int     `json:"total"`
	Alive        int     `json:"alive"`
	Crashed      int     `json:"crashed"`
	UserShutdown int     `json:"user_shutdown"`
	Overloaded   int     `json:"overloaded"`
	Unknown      int     `json:"unknown"`
	CPUAvg       float64 `json:"cpu_avg"`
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

	var cpuSum float64
	for _, n := range nodes {
		s.Total++
		switch n.Status {
		case fleet.StatusAlive:
			s.Alive++
		case fleet.StatusCrashed:
			s.Crashed++
		case fleet.StatusUserShutdown:
			s.UserShutdown++
		case fleet.StatusOverloaded:
			s.Overloaded++
		default:
			s.Unknown++
		}
		cpuSum += n.CPUUsage
		s.TrafficTotal += n.NetSent + n.NetRecv
	}
	if s.Total > 0 {
		s.CPUAvg = cpuSum / float64(s.Total)
	}

	// Merge peer stats if primary
	if h.IsPrimary && h.PeerNodesPtr != nil {
		h.PeerNodesMu.RLock()
		for _, p := range *h.PeerNodesPtr {
			s.Total++
			switch p.Status {
			case "ALIVE":
				s.Alive++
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
		if s.Total > 0 {
			s.CPUAvg = cpuSum / float64(s.Total)
		}
		s.Peers = len(*h.PeerNodesPtr)
		h.PeerNodesMu.RUnlock()
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(s)
}
