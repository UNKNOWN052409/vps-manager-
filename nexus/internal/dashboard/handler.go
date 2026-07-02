package dashboard

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
)

type Handler struct {
	Manager *fleet.Manager
}

func NewHandler(manager *fleet.Manager) *Handler {
	return &Handler{Manager: manager}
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

// nodeJSON is the API response shape for a node.
type nodeJSON struct {
	ID       string  `json:"id"`
	Group    string  `json:"group"`
	Status   string  `json:"status"`
	Platform string  `json:"platform"`
	Distro   string  `json:"distro"`
	Arch     string  `json:"arch"`
	CPUUsage float64 `json:"cpu_usage"`
	RAMUsage float64 `json:"ram_usage"`
	RAMTotal float64 `json:"ram_total"`
	DiskFree uint64  `json:"disk_free"`
	DiskTotal uint64 `json:"disk_total"`
	NetSent  uint64  `json:"net_sent"`
	NetRecv  uint64  `json:"net_recv"`
	Uptime   uint64  `json:"uptime"`
	LastSeen string  `json:"last_seen"`
}

func (h *Handler) serveNodes(w http.ResponseWriter, r *http.Request) {
	nodes := h.Manager.ListNodes()
	items := make([]nodeJSON, 0, len(nodes))
	for _, n := range nodes {
		items = append(items, nodeJSON{
			ID:        n.ID,
			Group:     n.Group,
			Status:    string(n.Status),
			Platform:  n.Platform,
			Distro:    n.Distro,
			Arch:      n.Arch,
			CPUUsage:  n.CPUUsage,
			RAMUsage:  n.RAMUsage,
			RAMTotal:  n.RAMTotal,
			DiskFree:  n.DiskFree,
			DiskTotal: n.DiskTotal,
			NetSent:   n.NetSent,
			NetRecv:   n.NetRecv,
			Uptime:    n.Uptime,
			LastSeen:  n.LastSeen.Format(time.RFC3339),
		})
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
}

func (h *Handler) serveStats(w http.ResponseWriter, r *http.Request) {
	nodes := h.Manager.ListNodes()
	var s statsJSON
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
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(s)
}
