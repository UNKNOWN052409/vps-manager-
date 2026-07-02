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
	"syscall"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/nexus/internal/bot"
	"github.com/omega-vps/nexus/internal/dashboard"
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

func main() {
	authToken := os.Getenv("NEXUS_AUTH_TOKEN")
	botToken := os.Getenv("TELEGRAM_BOT_TOKEN")
	adminChatIDs := os.Getenv("ADMIN_CHAT_IDS")
	tlsCert := os.Getenv("TLS_CERT_PATH")
	tlsKey := os.Getenv("TLS_KEY_PATH")
	maxConns := int64(5000)
	port := findPort(os.Getenv("NEXUS_PORT"), 9090)

	manager := fleet.NewManager("fleet.db")
	defer manager.Stop()

	connRegistry := fleet.NewConnRegistry(int(maxConns))
	rateLimiter := fleet.NewRateLimiter(10.0, 20)
	reviver := provider.NewAutoReviver()

	// Telegram bot
	var tgBot *bot.TelegramBot
	if botToken != "" && adminChatIDs != "" {
		var err error
		tgBot, err = bot.NewTelegramBot(botToken, adminChatIDs, manager, connRegistry, reviver)
		if err != nil {
			log.Printf("Telegram bot failed: %v", err)
		} else {
			go tgBot.Start()
			log.Println("Telegram bot started")
		}
	} else {
		log.Println("TELEGRAM_BOT_TOKEN/ADMIN_CHAT_IDS not set — no alerts")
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
		// Attempt auto-revival if provider configured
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

	// Tunnel (optional — ngrok or Cloudflare for global access)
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
				log.Printf("[Tunnel] Public URL: %s (global access)", url)
				if tgBot != nil {
					tgBot.SendMessage(fmt.Sprintf("Nexus public at %s", url))
				}
			}
		}()
		defer tun.Stop()
	}

	// Dashboard
	dash := dashboard.NewHandler(manager)
	mux := http.NewServeMux()
	dash.Register(mux)

	// WebSocket endpoint
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		ip := r.RemoteAddr
		if !rateLimiter.Allow(ip) {
			http.Error(w, "rate limit", http.StatusTooManyRequests)
			return
		}
		serveWS(w, r, manager, connRegistry, authToken)
	})

	// Health
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"status":   "ok",
			"nodes":    connRegistry.Count(),
			"node_max": connRegistry.Limit(),
			"groups":   manager.GetGroups(),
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
	log.Printf("Nexus on :%d (%s)", port, proto)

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

			// Use full extended heartbeat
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

// findPort picks the first available port starting from the preferred one.
// If preferred is 0 or "", defaults to 9090. If the port is busy, it tries
// subsequent ports up to +100 before giving up.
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
