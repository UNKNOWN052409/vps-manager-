package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/nexus/internal/bot"
	dash "github.com/omega-vps/nexus/internal/dashboard"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/provider"
	"github.com/omega-vps/nexus/internal/tunnel"
	"github.com/omega-vps/protocol"
)

var upgrader = websocket.Upgrader{
	CheckOrigin:     func(r *http.Request) bool { return true },
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
}

// ── Peer aggregation (horizontal scaling) ──
// Each Nexus instance is independent. A "primary" Nexus polls all peers
// and merges their node lists so the dashboard + bot see the full fleet.

type peerStatsData struct {
	Total        int     `json:"total"`
	Alive        int     `json:"alive"`
	Crashed      int     `json:"crashed"`
	Overloaded   int     `json:"overloaded"`
	UserShutdown int     `json:"user_shutdown"`
	Unknown      int     `json:"unknown"`
	CPUAvg       float64 `json:"cpu_avg"`
	TrafficTotal uint64  `json:"traffic_total"`
}

var (
	peerNodesMu   sync.RWMutex
	peerNodesList []dash.PeerNodeData
	peerStatsAgg  peerStatsData
)

func main() {
	authToken := os.Getenv("NEXUS_AUTH_TOKEN")
	botToken := os.Getenv("TELEGRAM_BOT_TOKEN")
	adminChatIDs := os.Getenv("ADMIN_CHAT_IDS")
	tlsCert := os.Getenv("TLS_CERT_PATH")
	tlsKey := os.Getenv("TLS_KEY_PATH")
	maxConns := int64(5000)
	port := findPort(os.Getenv("NEXUS_PORT"), 9090)
	nexusID := os.Getenv("NEXUS_ID")
	if nexusID == "" {
		nexusID = fmt.Sprintf("nexus-%d", port)
	}
	isPrimary := os.Getenv("NEXUS_IS_PRIMARY") == "true"
	peerURLs := parsePeers(os.Getenv("NEXUS_PEERS"))

	manager := fleet.NewManager(fmt.Sprintf("fleet_%s.db", nexusID))
	defer manager.Stop()

	connRegistry := fleet.NewConnRegistry(int(maxConns))
	rateLimiter := fleet.NewRateLimiter(10.0, 20)
	reviver := provider.NewAutoReviver()

	// Telegram bot (only on primary)
	var tgBot *bot.TelegramBot
	if isPrimary && botToken != "" && adminChatIDs != "" {
		var err error
		tgBot, err = bot.NewTelegramBot(botToken, adminChatIDs, manager, connRegistry, reviver)
		if err != nil {
			log.Printf("Telegram bot failed: %v", err)
		} else {
			go tgBot.Start()
			log.Println("Telegram bot started (primary)")
		}
	} else if isPrimary {
		log.Println("PRIMARY mode but TELEGRAM_BOT_TOKEN/ADMIN_CHAT_IDS not set — no alerts")
	}
	if authToken == "" {
		log.Println("WARNING: NEXUS_AUTH_TOKEN not set — nodes connect without auth")
	}

	// Reaper
	go manager.MonitorNodes(30*time.Second, func(id string) {
		log.Printf("NOTIFICATION: Node %s is down!", id)
		if tgBot != nil {
			tgBot.SendAlert(id, "CRASHED")
		}
		if reviver.HasProvider() {
			go func(nid string) {
				log.Printf("[Revive] Auto-reviving %s...", nid)
				if err := reviver.Revive(context.Background(), nid); err != nil {
					log.Printf("[Revive] Failed: %v", err)
				} else {
					log.Printf("[Revive] %s reboot initiated", nid)
				}
			}(id)
		}
	})

	// Tunnel (optional)
	tunType := tunnel.TunnelNone
	tunDomain := os.Getenv("TUNNEL_DOMAIN")
	tunToken := os.Getenv("TUNNEL_TOKEN")
	switch os.Getenv("TUNNEL_PROVIDER") {
	case "cloudflare", "cf":
		tunType = tunnel.TunnelCloudflare
	case "ngrok":
		tunType = tunnel.TunnelNgrok
	}
	tun := tunnel.New(tunType, port, tunDomain, tunToken)
	if tunType != tunnel.TunnelNone {
		go func() {
			if err := tun.Start(context.Background()); err != nil {
				log.Printf("[Tunnel] Failed: %v", err)
				return
			}
			if url, err := tun.WaitForURL(context.Background(), 30*time.Second); err == nil {
				log.Printf("[Tunnel] Public URL: %s", url)
				if tgBot != nil {
					tgBot.SendMessage(fmt.Sprintf("Nexus primary public at %s", url))
				}
			}
		}()
		defer tun.Stop()
	}

	// Peer polling (only primary aggregates peers)
	if isPrimary && len(peerURLs) > 0 {
		log.Printf("Primary Nexus %s — polling %d peer(s): %v", nexusID, len(peerURLs), peerURLs)
		go pollPeers(peerURLs, nexusID)
	} else if len(peerURLs) > 0 {
		log.Printf("Secondary Nexus %s — will be polled by primary", nexusID)
	}

	hdl := dash.NewHandler(manager, nexusID, isPrimary, &peerNodesMu, &peerNodesList)
	mux := http.NewServeMux()
	hdl.Register(mux)

	// WebSocket endpoint
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		ip := r.RemoteAddr
		if !rateLimiter.Allow(ip) {
			http.Error(w, "rate limit", http.StatusTooManyRequests)
			return
		}
		serveWS(w, r, manager, connRegistry, authToken)
	})

	// Internal peer API (every Nexus exposes this so primary can poll)
	mux.HandleFunc("/internal/nodes", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		local := manager.ListNodes()
		type nodeOut struct {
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
		out := make([]nodeOut, 0, len(local))
		for _, n := range local {
			out = append(out, nodeOut{
				ID: n.ID, Group: n.Group, Status: string(n.Status),
				Platform: n.Platform, Arch: n.Arch,
				CPUUsage: n.CPUUsage, RAMUsage: n.RAMUsage, RAMTotal: n.RAMTotal,
				DiskFree: n.DiskFree, DiskTotal: n.DiskTotal,
				NetSent: n.NetSent, NetRecv: n.NetRecv, Uptime: n.Uptime,
				LastSeen: n.LastSeen.Format(time.RFC3339),
				PeerID:   nexusID,
			})
		}
		json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("/internal/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		nodes := manager.ListNodes()
		var s peerStatsData
		var cpuSum float64
		for _, n := range nodes {
			s.Total++
			switch n.Status {
			case fleet.StatusAlive:
				s.Alive++
			case fleet.StatusCrashed:
				s.Crashed++
			case fleet.StatusOverloaded:
				s.Overloaded++
			case fleet.StatusUserShutdown:
				s.UserShutdown++
			default:
				s.Unknown++
			}
			cpuSum += n.CPUUsage
			s.TrafficTotal += n.NetSent + n.NetRecv
		}
		if s.Total > 0 {
			s.CPUAvg = cpuSum / float64(s.Total)
		}
		json.NewEncoder(w).Encode(s)
	})
	mux.HandleFunc("/internal/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"status": "ok", "nexus_id": nexusID,
			"nodes": connRegistry.Count(), "is_primary": isPrimary,
		})
	})

	// Health
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"status": "ok", "nexus_id": nexusID,
			"nodes": connRegistry.Count(), "node_max": connRegistry.Limit(),
			"groups": manager.GetGroups(), "peers": len(peerURLs), "is_primary": isPrimary,
		})
	})

	addr := fmt.Sprintf(":%d", port)
	srv := &http.Server{
		Addr:         addr,
		Handler:      mux,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
		<-sigCh
		log.Println("Shutting down...")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
	}()

	proto := "WS"
	if tlsCert != "" && tlsKey != "" {
		proto = "WSS"
	}
	log.Printf("Nexus %s on :%d (%s) primary=%v peers=%d", nexusID, port, proto, isPrimary, len(peerURLs))

	if proto == "WSS" {
		if err := srv.ListenAndServeTLS(tlsCert, tlsKey); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Server: %v", err)
		}
	} else {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Server: %v", err)
		}
	}
	log.Println("Stopped")
}

// ── Peer Polling ──

func parsePeers(raw string) []string {
	if raw == "" {
		return nil
	}
	var peers []string
	for _, s := range strings.Split(raw, ",") {
		s = strings.TrimSpace(s)
		if s != "" {
			peers = append(peers, strings.TrimRight(s, "/"))
		}
	}
	return peers
}

func pollPeers(peerURLs []string, nexusID string) {
	client := &http.Client{Timeout: 10 * time.Second}
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	for range ticker.C {
		var merged []dash.PeerNodeData
		var agg peerStatsData
		agg.Total = -1 // subtract 1 later for the -1 placeholder

		for _, base := range peerURLs {
			// Fetch nodes
			resp, err := client.Get(base + "/internal/nodes")
			if err != nil {
				log.Printf("[Peer] %s nodes failed: %v", base, err)
				continue
			}
			var nodes []dash.PeerNodeData
			if err := json.NewDecoder(resp.Body).Decode(&nodes); err == nil {
				for i := range nodes {
					nodes[i].PeerID = base // tag which peer
				}
				merged = append(merged, nodes...)
			}
			resp.Body.Close()

			// Fetch stats
			resp2, err := client.Get(base + "/internal/stats")
			if err != nil {
				continue
			}
			var ps peerStatsData
			if err := json.NewDecoder(resp2.Body).Decode(&ps); err == nil {
				agg.Total += ps.Total
				agg.Alive += ps.Alive
				agg.Crashed += ps.Crashed
				agg.Overloaded += ps.Overloaded
				agg.UserShutdown += ps.UserShutdown
				agg.Unknown += ps.Unknown
				agg.CPUAvg += ps.CPUAvg * float64(ps.Total)
				agg.TrafficTotal += ps.TrafficTotal
			}
			resp2.Body.Close()
		}

		// Average the CPU
		if agg.Total > 0 {
			agg.CPUAvg /= float64(agg.Total)
		}

		peerNodesMu.Lock()
		peerNodesList = merged
		peerStatsAgg = agg
		peerNodesMu.Unlock()

		log.Printf("[Peer] Aggregated %d nodes across %d peers", len(merged), len(peerURLs))
	}
}

// ── WebSocket ──

func serveWS(w http.ResponseWriter, r *http.Request, manager *fleet.Manager, reg *fleet.ConnRegistry, authToken string) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Println("Upgrade:", err)
		return
	}

	conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	conn.SetPongHandler(func(string) error {
		conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		return nil
	})

	pingTicker := time.NewTicker(25 * time.Second)
	defer pingTicker.Stop()
	go func() {
		for range pingTicker.C {
			if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}()

	var nodeID string
	registered := false
	defer func() {
		if registered {
			reg.Unregister(conn)
		}
		conn.Close()
	}()

	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			break
		}

		var env protocol.Envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			continue
		}

		switch env.Type {
		case protocol.TypeHeartbeat:
			msg, err := protocol.UnmarshalHeartbeat(env.Data)
			if err != nil {
				continue
			}
			if authToken != "" && msg.Token != authToken {
				log.Printf("Auth fail: %s", msg.NodeID)
				conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"error","data":"unauthorized"}`))
				continue
			}
			if nodeID == "" {
				nodeID = msg.NodeID
				if !reg.Register(nodeID, conn) {
					log.Printf("Capacity limit, rejecting %s", nodeID)
					conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"error","data":"at capacity"}`))
					return
				}
				registered = true
			}
			manager.UpdateHeartbeat(
				msg.NodeID, msg.NodeGroup, msg.Platform, msg.Distro, msg.Arch,
				msg.CPU, msg.RAM, msg.RAMTotal,
				msg.Disk, msg.DiskTotal,
				msg.NetSent, msg.NetRecv,
				msg.Load1, msg.Load5, msg.Uptime,
			)

		case protocol.TypeShutdown:
			msg, err := protocol.UnmarshalShutdown(env.Data)
			if err != nil {
				continue
			}
			if authToken != "" && msg.Token != authToken {
				continue
			}
			manager.MarkUserShutdown(msg.NodeID)
			log.Printf("Graceful shutdown: %s", msg.NodeID)

		case protocol.TypeResult:
			msg, err := protocol.UnmarshalResult(env.Data)
			if err != nil {
				continue
			}
			log.Printf("Cmd result %s: cmd=%s success=%v output=%s",
				nodeID, msg.CmdID, msg.Success, msg.Output)
		}
	}
}

// ── Port Finder ──

func findPort(preferred string, defaultPort int) int {
	start := defaultPort
	if preferred != "" {
		if p, err := strconv.Atoi(preferred); err == nil && p > 0 {
			start = p
		}
	}
	for i := 0; i < 100; i++ {
		port := start + i
		addr := fmt.Sprintf(":%d", port)
		ln, err := net.Listen("tcp", addr)
		if err == nil {
			ln.Close()
			return port
		}
		log.Printf("Port %d busy (%v), trying %d...", port, err, port+1)
	}
	log.Fatalf("No available port found after 100 attempts (starting from %d)", start)
	return 0
}
