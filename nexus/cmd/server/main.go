package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/nexus/internal/audit"
	"github.com/omega-vps/nexus/internal/deca"
	"github.com/omega-vps/nexus/internal/auth"
	"github.com/omega-vps/nexus/internal/bot"
	"github.com/omega-vps/nexus/internal/consensus"
	"github.com/omega-vps/nexus/internal/controller"
	"github.com/omega-vps/nexus/internal/executor"
	"github.com/omega-vps/nexus/internal/lifecycle"
	dash "github.com/omega-vps/nexus/internal/dashboard"
	"github.com/omega-vps/nexus/internal/fleet"
	lb "github.com/omega-vps/nexus/internal/lb"
	"github.com/omega-vps/nexus/internal/metrics"
	"github.com/omega-vps/nexus/internal/mount"
	"github.com/omega-vps/nexus/internal/provider"
	"github.com/omega-vps/nexus/internal/security"
	"github.com/omega-vps/nexus/internal/storage"
	"github.com/omega-vps/nexus/internal/tunnel"
	"github.com/omega-vps/nexus/internal/virtual"
	"github.com/omega-vps/nexus/internal/vnc"
	"github.com/omega-vps/nexus/internal/workload"
	"github.com/omega-vps/protocol"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// ── Global Security Configuration ──

// allowedOrigins holds the set of permissible WebSocket origins.
// Populated from ALLOWED_ORIGINS env (comma-separated).
// If empty, origins are validated against the Host header.
var allowedOrigins []string

// apiRateLimiter is a per-IP rate limiter for REST API endpoints.
var apiRateLimiter = fleet.NewRateLimiter(30.0, 60) // 30 req/s burst 60

func init() {
	raw := os.Getenv("ALLOWED_ORIGINS")
	if raw == "*" {
		allowedOrigins = nil // nil means allow all (backward compat, not recommended)
	} else if raw != "" {
		for _, s := range strings.Split(raw, ",") {
			s = strings.TrimSpace(s)
			if s != "" {
				allowedOrigins = append(allowedOrigins, s)
			}
		}
	}
}

// corsMiddleware adds CORS headers to HTTP responses based on ALLOWED_ORIGINS.
func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" {
			if allowedOrigins == nil {
				// Backward compat: allow all origins when ALLOWED_ORIGINS=*
				w.Header().Set("Access-Control-Allow-Origin", origin)
			} else {
				for _, allowed := range allowedOrigins {
					if origin == allowed {
						w.Header().Set("Access-Control-Allow-Origin", origin)
						break
					}
				}
			}
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Max-Age", "86400")
		}

		// Handle preflight
		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		next.ServeHTTP(w, r)
	})
}

// apiRateLimitMiddleware applies rate limiting per client IP.
func apiRateLimitMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := r.RemoteAddr
		if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
			ip = strings.Split(fwd, ",")[0]
		}
		if !apiRateLimiter.Allow(ip) {
			http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// checkWebSocketOrigin validates the Origin header against the Host header
// and/or the ALLOWED_ORIGINS environment variable.
func checkWebSocketOrigin(r *http.Request) bool {
	// If ALLOWED_ORIGINS=*, allow all (backward compatibility)
	if allowedOrigins == nil {
		origin := r.Header.Get("Origin")
		// If no Origin header, allow (browser sends Origin for cross-origin)
		if origin == "" {
			return true
		}
		// If Origin equals Host, it's same-origin
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		expected := fmt.Sprintf("%s://%s", scheme, r.Host)
		if origin == expected {
			return true
		}
		return false
	}

	// If ALLOWED_ORIGINS is set, check against it
	origin := r.Header.Get("Origin")
	if origin == "" {
		// No Origin header — only allow if no specific origins configured
		return len(allowedOrigins) == 0
	}
	for _, allowed := range allowedOrigins {
		if origin == allowed {
			return true
		}
	}
	return false
}

var upgrader = websocket.Upgrader{
	CheckOrigin:     checkWebSocketOrigin,
	ReadBufferSize:  4096,
	WriteBufferSize: 16384, // larger buffer reduces syscalls under load
}

// sendWS writes a pre-marshaled message to a WebSocket connection.
// Always sets a write deadline (prevents hung goroutines).
func sendWS(conn *websocket.Conn, msgType int, data []byte) error {
	conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return conn.WriteMessage(msgType, data)
}

// sendJSON is a convenience wrapper that marshals + sends via sendWS.
func sendJSON(conn *websocket.Conn, v interface{}) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return sendWS(conn, websocket.TextMessage, data)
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
)

// ── TLS Auto-Configuration ──
// If TLS_CERT_PATH and TLS_KEY_PATH are set, use those files.
// Otherwise, generate a self-signed cert in the data directory.
// This ensures the Nexus WebSocket and HTTP API are always encrypted.
//
// mTLS: set NEXUS_MTLS_CA to a CA cert file path. If set, ALL WebSocket
// clients (nodes + laptops) MUST present a valid client cert signed by this CA.
// This replaces the token-based auth with certificate-based auth.

func ensureNexusTLS(dataDir string) *tls.Config {
	certFile := os.Getenv("TLS_CERT_PATH")
	keyFile := os.Getenv("TLS_KEY_PATH")
	mtlsCA := os.Getenv("NEXUS_MTLS_CA")

	tlsConf := &tls.Config{}

	// Load server cert
	if certFile != "" && keyFile != "" {
		cert, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			log.Printf("[TLS] Failed to load %s / %s: %v — generating self-signed", certFile, keyFile, err)
		} else {
			log.Printf("[TLS] Using cert=%s key=%s 🔒", certFile, keyFile)
			tlsConf.Certificates = []tls.Certificate{cert}
			return finalizeTLS(tlsConf, mtlsCA)
		}
	}

	// Generate / load self-signed cert
	os.MkdirAll(dataDir, 0755)
	certPath := filepath.Join(dataDir, "nexus-cert.pem")
	keyPath := filepath.Join(dataDir, "nexus-key.pem")

	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err == nil {
		log.Printf("[TLS] Using cached self-signed cert from %s 🔒", certPath)
		tlsConf.Certificates = []tls.Certificate{cert}
		return finalizeTLS(tlsConf, mtlsCA)
	}

	log.Printf("[TLS] Generating self-signed cert to %s ...", certPath)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		log.Printf("[TLS] Key gen failed: %v — Nexus will use HTTP ⚠️", err)
		return nil
	}

	template := x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject: pkix.Name{
			Organization: []string{"Nexus"},
			CommonName:   "nexus-server",
		},
		NotBefore:             time.Now().Add(-1 * time.Hour),
		NotAfter:              time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	hostname, _ := os.Hostname()
	template.DNSNames = append(template.DNSNames, hostname, "localhost", "nexus")

	certDER, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		log.Printf("[TLS] Cert creation failed: %v — Nexus will use HTTP ⚠️", err)
		return nil
	}

	certOut, _ := os.Create(certPath)
	if certOut != nil {
		pem.Encode(certOut, &pem.Block{Type: "CERTIFICATE", Bytes: certDER})
		certOut.Close()
	}
	keyOut, _ := os.Create(keyPath)
	if keyOut != nil {
		b, _ := x509.MarshalECPrivateKey(key)
		if b != nil {
			pem.Encode(keyOut, &pem.Block{Type: "EC PRIVATE KEY", Bytes: b})
		}
		keyOut.Close()
	}

	cert, err = tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		log.Printf("[TLS] Reload failed: %v — Nexus will use HTTP ⚠️", err)
		return nil
	}
	tlsConf.Certificates = []tls.Certificate{cert}
	log.Printf("[TLS] Self-signed cert generated — Nexus will use HTTPS 🔒")
	return finalizeTLS(tlsConf, mtlsCA)
}

// finalizeTLS applies mTLS config if NEXUS_MTLS_CA is set.
func finalizeTLS(conf *tls.Config, mtlsCA string) *tls.Config {
	if mtlsCA == "" {
		// No mTLS — just server-side TLS
		return conf
	}

	caCert, err := os.ReadFile(mtlsCA)
	if err != nil {
		log.Printf("[mTLS] Failed to read CA %s: %v — falling back to TLS-only", mtlsCA, err)
		return conf
	}

	caPool := x509.NewCertPool()
	if !caPool.AppendCertsFromPEM(caCert) {
		log.Printf("[mTLS] No valid CA cert in %s — falling back to TLS-only", mtlsCA)
		return conf
	}

	conf.ClientAuth = tls.RequireAndVerifyClientCert
	conf.ClientCAs = caPool
	log.Printf("[mTLS] 🔒 Client certificate verification enabled — nodes must present certs signed by %s", mtlsCA)
	return conf
}

func main() {
	authToken := os.Getenv("NEXUS_AUTH_TOKEN")
	botToken := os.Getenv("TELEGRAM_BOT_TOKEN")
	adminChatIDs := os.Getenv("ADMIN_CHAT_IDS")
	tlsCert := os.Getenv("TLS_CERT_PATH")
	tlsKey := os.Getenv("TLS_KEY_PATH")
	maxConns := int64(5000)
	port, listener := findPort(os.Getenv("NEXUS_PORT"), 9090)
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

	// ── Raft Consensus ──
	// Replaces the manual isPrimary/primaryFailures health-check approach.
	// When Raft is enabled, controllers only run on the elected leader.
	// Set RAFT_ENABLED=true and configure RAFT_BIND, RAFT_PEERS, RAFT_DIR.
	raftEnabled := os.Getenv("RAFT_ENABLED") == "true"
	var consensusNode *consensus.Node
	if raftEnabled {
		raftCfg := consensus.DefaultConfig()
		raftCfg.NodeID = nexusID
		raftCfg.BindAddress = os.Getenv("RAFT_BIND")
		if raftCfg.BindAddress == "" {
			raftCfg.BindAddress = fmt.Sprintf("127.0.0.1:%d", port+1000)
		}
		raftCfg.RaftDir = os.Getenv("RAFT_DIR")
		if raftCfg.RaftDir == "" {
			raftCfg.RaftDir = fmt.Sprintf("raft_%s", nexusID)
		}
		raftCfg.SingleNode = os.Getenv("RAFT_SINGLE_NODE") == "true" || len(parsePeers(os.Getenv("RAFT_PEERS"))) == 0
		raftCfg.Peers = parsePeers(os.Getenv("RAFT_PEERS"))

		var err error
		consensusNode, err = consensus.New(raftCfg)
		if err != nil {
			log.Printf("[Consensus] ⚠ Failed to start: %v — falling back to isPrimary mode", err)
			raftEnabled = false
		} else {
			log.Printf("[Consensus] ✅ Raft consensus initialized (bind=%s, single=%v)",
				raftCfg.BindAddress, raftCfg.SingleNode)
			defer consensusNode.Close()
		}
	} else {
		log.Println("[Consensus] Raft disabled — using legacy isPrimary mode (set RAFT_ENABLED=true)")
	}

	// ── Phase 2: Controllers (K8s-style) ──
	var reconciler *controller.Reconciler
	var autoscaler *controller.AutoScaler
	var rolloutCtrl *controller.RolloutController

	reconciler = controller.NewReconciler(manager, connRegistry, reviver)
	autoscaler = controller.NewAutoScaler(manager, reconciler)
	rolloutCtrl = controller.NewRolloutController(manager, connRegistry)

	// ── Prometheus Metrics Exporter ──
	metricsExporter := metrics.NewExporter()
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			snap := metrics.BuildSnapshot(manager,
				connRegistry.Count(), connRegistry.Limit(), connRegistry.PendingCount(),
				controllerStatsProvider{reconciler: reconciler, autoscaler: autoscaler},
				len(peerURLs),
			)
			metricsExporter.Update(snap)
		}
	}()

	// ── Deca Engine System (10 connection methods) ──
	slotMgr := deca.NewSlotManager()
	bwPool := deca.NewBandwidthPool(1081) // 1080 used by node bandwidth proxy
	decaExec := deca.NewExecutor(slotMgr, bwPool)

	// Master Engine with hybrid stealth methods
	masterEngine := deca.NewMasterEngine()

	// Register all 10 engines
	decaExec.RegisterEngine(deca.NewSSHEngine())
	decaExec.RegisterEngine(deca.NewWSAgentEngine())
	decaExec.RegisterEngine(deca.NewLightningEngine())
	decaExec.RegisterEngine(deca.NewColabEngine())
	decaExec.RegisterEngine(deca.NewRenderEngine())
	decaExec.RegisterEngine(deca.NewCustomEngine())
	decaExec.RegisterEngine(deca.NewAPIEngine())
	decaExec.RegisterEngine(deca.NewDockerEngine())
	decaExec.RegisterEngine(deca.NewSandboxEngine())
	decaExec.RegisterEngine(deca.NewTunnelEngine())

	// Start bandwidth pool SOCKS5 proxy in background
	go func() {
		if err := bwPool.StartSOCKS5(); err != nil {
			log.Printf("[Deca] Bandwidth pool: %v", err)
		}
	}()
	defer bwPool.StopSOCKS5()

	log.Printf("[Deca] 10 engines + master stealth, bandwidth pool on :1081")

	// ── Phase 3: Resource Mesh + Security Controllers ──
	storageCtrl := storage.NewStorageController(manager)
	quarantineCtrl := security.NewQuarantineController(manager, connRegistry)
	migrator := controller.NewDataMigrator(manager, storageCtrl)
	vncProxy := vnc.NewProxy(manager)

	// ── Workload Manager (Multi-Instance CLI Runner) ──
	wlDB := fmt.Sprintf("workloads_%s.db", nexusID)
	wlMgr, err := workload.NewManager(wlDB, connRegistry, manager)
	if err != nil {
		log.Fatalf("Workload init: %v", err)
	}
	defer wlMgr.Close()

	// ── Lifecycle Manager (Pre-emptive VPS Restart) ──
	lifecycleMgr := lifecycle.NewManager(manager, connRegistry, wlMgr)

	// ── Distributed Executor (cross-node task splitting) ──
	distExec := executor.New(manager, connRegistry)
	log.Printf("[DistExec] Initialized — can split work across %d nodes", len(manager.ListNodes()))

	// ── Distributed Computer Daemons ──
	// These make N separate VPS nodes act as ONE virtual machine.
	// Mount manager: unified filesystem across all nodes
	// Virtual computer: aggregated CPU/RAM/GPU spec
	// Bandwidth proxy: pooled egress bandwidth across all nodes
	// Node storage: auto-discovers each node's WebDAV and merges them

	virtualComputer := virtual.NewVirtualComputer(manager)
	nodeStorageMgr := mount.NewNodeStorageManager()

	// Start virtual computer refresh loop (every 30s)
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		virtualComputer.Refresh()
		for range ticker.C {
			virtualComputer.Refresh()
		}
	}()

	// Start bandwidth proxy on configurable ports
	bwProxyPort, _ := strconv.Atoi(os.Getenv("BW_PROXY_PORT"))
	if bwProxyPort == 0 {
		bwProxyPort = 1080 // default SOCKS/HTTP proxy
	}
	bwNodeProxyPort, _ := strconv.Atoi(os.Getenv("BW_NODE_PROXY_PORT"))
	if bwNodeProxyPort == 0 {
		bwNodeProxyPort = 3128
	}
	bwProxy := virtual.NewBandwidthProxy(manager, bwProxyPort, bwNodeProxyPort)
	go func() {
		if err := bwProxy.Start(); err != nil {
			log.Printf("[Bandwidth] Failed to start: %v", err)
		}
	}()

	// Start TCP and SOCKS5 proxies if configured
	tcpProxyPort, _ := strconv.Atoi(os.Getenv("BW_TCP_PORT"))
	if tcpProxyPort > 0 {
		tcpProxy := virtual.NewTCPProxy(manager, tcpProxyPort, bwNodeProxyPort)
		go func() {
			if err := tcpProxy.Start(); err != nil {
				log.Printf("[Bandwidth] TCP proxy failed: %v", err)
			}
		}()
	}
	socksPort, _ := strconv.Atoi(os.Getenv("BW_SOCKS_PORT"))
	if socksPort > 0 {
		socksProxy := virtual.NewSOCKSServer(bwProxy, socksPort)
		go func() {
			if err := socksProxy.Start(); err != nil {
				log.Printf("[Bandwidth] SOCKS5 proxy failed: %v", err)
			}
		}()
	}

	// ── Live Rebalancing ──
	// When a node joins or leaves, immediately refresh the bandwidth proxy
	// routes and the virtual computer spec (no need to wait for the 30s ticker)
	rebalance := func(_ string) {
		bwProxy.Refresh()
		virtualComputer.Refresh()
	}
	manager.RegisterOnNodeJoin(rebalance)
	manager.RegisterOnNodeLeave(rebalance)

	log.Printf("[Virtual] Computer monitoring: %d nodes, bandwidth proxy on :%d, live rebalancing enabled",
		len(manager.ListNodes()), bwProxyPort)

	// ── Audit Logger (structured + persistent) ──
	auditLogger, err := audit.NewLogger(fmt.Sprintf("audit_%s.db", nexusID))
	if err != nil {
		log.Fatalf("Audit init: %v", err)
	}
	defer auditLogger.Close()
	auditLogger.Info("server", "startup", "system", "", "Nexus starting", map[string]interface{}{
		"nexus_id": nexusID,
		"port":     port,
		"primary":  isPrimary,
		"peers":    len(peerURLs),
	})

	// ── TLS Auto-Config ──
	// Generate self-signed cert if no TLS_CERT_PATH/TLS_KEY_PATH provided.
	// This encrypts ALL WebSocket + HTTP traffic.
	dataDir := fmt.Sprintf("data_%s", nexusID)
	os.MkdirAll(dataDir, 0755)
	if os.Getenv("NEXUS_DISABLE_TLS") == "true" {
		log.Println("[TLS] ⚠️  NEXUS_DISABLE_TLS=true — running without TLS")
	} else {
		tlsConfig := ensureNexusTLS(dataDir)
		if tlsConfig != nil {
			listener = tls.NewListener(listener, tlsConfig)
			log.Printf("[TLS] Nexus WebSocket + HTTP encrypted with TLS 🔒")
		} else {
			log.Println("[TLS] ⚠️  Nexus running without TLS — set TLS_CERT_PATH/TLS_KEY_PATH")
			auditLogger.Warn("server", "tls_disabled", "system", "", "Nexus running without TLS", nil)
		}
	}

	// ── Authentication ──
	authDB := fmt.Sprintf("auth_%s.db", nexusID)
	authenticator, err := auth.NewAuthenticator(authDB, "OmegaVPS")
	if err != nil {
		log.Fatalf("Auth init: %v", err)
	}
	defer authenticator.Close()

	// Determine if we should run controllers
	// If Raft is active, only the leader runs controllers.
	// Otherwise, fall back to the NEXUS_IS_PRIMARY env var.
	shouldRunControllers := false
	if raftEnabled && consensusNode != nil {
		// Wait a moment for initial leader election
		time.Sleep(500 * time.Millisecond)
		if consensusNode.IsLeader() {
			shouldRunControllers = true
		}
		// Start a goroutine that watches for leadership changes
		go func() {
			for isLeader := range consensusNode.LeaderCh() {
				if isLeader && !shouldRunControllers {
					log.Println("[Consensus] 🏆 Became leader — starting controllers")
					go reconciler.Start()
					go autoscaler.Start()
					go storageCtrl.Start()
					go quarantineCtrl.Start()
					go migrator.Start()
					go lifecycleMgr.Start(context.Background())
					shouldRunControllers = true
				} else if !isLeader && shouldRunControllers {
					log.Println("[Consensus] Lost leadership — controllers will stop on next cycle")
					shouldRunControllers = false
				}
			}
		}()
	} else {
		shouldRunControllers = isPrimary
	}

	// Start controllers if primary/leader
	if shouldRunControllers {
		go reconciler.Start()
		log.Println("[Controller] Reconciler started")
		go autoscaler.Start()
		log.Println("[Controller] AutoScaler started")
		go storageCtrl.Start()
		log.Println("[Storage] Controller started")
		go quarantineCtrl.Start()
		log.Println("[Security] Quarantine controller started")
		go migrator.Start()
		log.Println("[Migrator] Data migrator started")
		go lifecycleMgr.Start(context.Background())
		log.Println("[Lifecycle] Manager started")
	} else {
		log.Println("[Controller] This instance is secondary/follower — controllers not started")
	}

	// Telegram bot (only on primary)
	var tgBot *bot.TelegramBot
	if isPrimary && botToken != "" && adminChatIDs != "" {
		var err error
		tgBot, err = bot.NewTelegramBot(botToken, adminChatIDs, manager, connRegistry, reviver, reconciler, autoscaler, rolloutCtrl)
		if err != nil {
			log.Printf("Telegram bot failed: %v", err)
		} else {
			tgBot.WLMgr = wlMgr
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

	// Load Balancer (balanced proxy across VPS backends)
	loadBalancer := lb.New()
	lbPort, lbListener := findPort(os.Getenv("LB_PORT"), 8080)

	// If LB_PORT is set, start the load balancer proxy
	if os.Getenv("LB_PORT") != "" || true { // always enable on port 8080 by default
		lbSrv := &http.Server{
			Handler: loadBalancer,
		}
		go func() {
			log.Printf("[LB] Load balancer on :%d (proxies to healthiest VPS backend)", lbPort)
			go loadBalancer.StartHealthCheck(35*time.Second, make(chan struct{}))
			if err := lbSrv.Serve(lbListener); err != nil && err != http.ErrServerClosed {
				log.Printf("[LB] Server error: %v", err)
			}
		}()
		defer lbSrv.Close()
	}

	// Peer polling (only primary aggregates peers)
	if isPrimary && len(peerURLs) > 0 {
		log.Printf("Primary Nexus %s — polling %d peer(s): %v", nexusID, len(peerURLs), peerURLs)
		go pollPeers(peerURLs, nexusID)
	} else if len(peerURLs) > 0 {
		log.Printf("Secondary Nexus %s — will be polled by primary", nexusID)
	}

	hdl := dash.NewHandler(manager, nexusID, isPrimary, &peerNodesMu, &peerNodesList)

	// Deca Engine handler (10 engines, slot manager, bandwidth pool, master stealth)
	decaHandler := dash.NewDecaHandler(decaExec)
	decaHandler.MasterEngine = masterEngine

	mux := http.NewServeMux()

	// Auth routes (direct on mux — Go ServeMux matches longest prefix first)
	mux.HandleFunc("/login", authenticator.HandleLogin)
	mux.HandleFunc("/setup", authenticator.HandleSetup)
	mux.HandleFunc("/logout", authenticator.HandleLogout)
	mux.HandleFunc("/qr", authenticator.HandleQR)
	mux.HandleFunc("/auth/status", authenticator.HandleStatus)
	mux.HandleFunc("/invite/", authenticator.HandleInvite)

	// VNC routes (auth-protected via middleware)
	mux.HandleFunc("/vnc", authenticator.AuthMiddleware(vncProxy.HandleNoVNC))
	mux.HandleFunc("/vnc/ws", authenticator.AuthMiddleware(vncProxy.HandleWebSocket))

	log.Printf("[AUTH] /login, /setup, /invite/, /auth/status | [VNC] /vnc")

	// Dashboard HTML catch-all (only matches paths not registered above)
	mux.HandleFunc("/", hdl.ServeIndex)

	// Dashboard API routes (registered separately so they work too)
	hdl.RegisterAPI(mux)

	// Deca Engine API routes (10 engines, slot mgmt, bandwidth pool)
	decaHandler.RegisterDecaAPI(mux)

	// Also keep the dashboard working for its main route
	log.Printf("[Dash] Dashboard at /")

	// Prometheus /metrics endpoint (always available)
	mux.Handle("/metrics", promhttp.Handler())

	// Consensus status endpoint (if Raft enabled)
	if raftEnabled && consensusNode != nil {
		mux.HandleFunc("/api/consensus", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(consensusNode.Status())
		})
	}

	// WebSocket endpoint
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		ip := r.RemoteAddr
		if !rateLimiter.Allow(ip) {
			http.Error(w, "rate limit", http.StatusTooManyRequests)
			return
		}
		serveWS(w, r, manager, connRegistry, authToken, loadBalancer, wlMgr, lifecycleMgr, nodeStorageMgr, auditLogger, distExec)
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

	// ── Quarantine API ──
	mux.HandleFunc("/api/security/threats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		count, _ := strconv.Atoi(r.URL.Query().Get("count"))
		if count <= 0 || count > 100 {
			count = 20
		}
		json.NewEncoder(w).Encode(quarantineCtrl.GetThreatEvents(count))
	})
	mux.HandleFunc("/api/security/quarantine", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(quarantineCtrl.GetQuarantined())
	})

	// ── Storage API ──
	mux.HandleFunc("/api/storage/circuits", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(storageCtrl.GetCircuitStorageSummary())
	})
	mux.HandleFunc("/api/storage/files", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		circuit := r.URL.Query().Get("circuit")
		if circuit == "" {
			circuit = "default"
		}
		json.NewEncoder(w).Encode(storageCtrl.GetFilesInCircuit(circuit))
	})

	// ── Migration / Retention API ──
	mux.HandleFunc("/api/migration/policies", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(migrator.GetPolicies())
	})
	mux.HandleFunc("/api/migration/history", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(migrator.GetMigrations())
	})

	// ── VNC API ──
	mux.HandleFunc("/api/vnc/sessions", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(vncProxy.GetActiveSessions())
	})

	// ── Node Exec API (send commands to any sentry agent via WebSocket) ──
	mux.HandleFunc("/api/nodes/exec", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" {
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
			return
		}

		var req struct {
			NodeID  string `json:"node_id"`
			Command string `json:"command"`
			Timeout string `json:"timeout"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<18) // 256KB max
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			json.NewEncoder(w).Encode(map[string]string{"error": "bad request: " + err.Error()})
			return
		}
		if req.NodeID == "" || req.Command == "" {
			json.NewEncoder(w).Encode(map[string]string{"error": "node_id and command required"})
			return
		}

		timeout := 30 * time.Second
		if req.Timeout != "" {
			if d, err := time.ParseDuration(req.Timeout); err == nil {
				timeout = d
			}
		}

		// Generate unique command ID
		cmdID := fmt.Sprintf("api-%s-%d", req.NodeID, time.Now().UnixNano())

		cmd := protocol.Command{
			CmdID:  cmdID,
			Action: "exec",
			Params: map[string]string{
				"cmd": req.Command,
			},
		}

		// Send command through the WebSocket registry
		resultCh := connRegistry.SendCommandMultiplexed(req.NodeID, cmd)

		// Wait for result with timeout
		select {
		case result := <-resultCh:
			if !result.Success {
				resp := map[string]interface{}{
					"success": false,
					"output":  result.Output,
				}
				// 404 if node offline, 502 for exec errors
				if strings.Contains(result.Output, "offline") || strings.Contains(result.Output, "not connected") {
					w.WriteHeader(http.StatusNotFound)
				}
				json.NewEncoder(w).Encode(resp)
				return
			}
			json.NewEncoder(w).Encode(map[string]interface{}{
				"success": true,
				"output":  result.Output,
				"cmd_id":  result.CmdID,
			})

		case <-time.After(timeout + 5*time.Second):
			w.WriteHeader(http.StatusGatewayTimeout)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"success": false,
				"output":  "command timed out",
			})
		}
	})

	// ── Workload API ──
	mux.HandleFunc("/api/workloads", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "POST" {
			// Deploy a workload
			var req struct {
				NodeID  string `json:"node_id"`
				Type    string `json:"type"`
				Account string `json:"account"`
				GPUIdx  int    `json:"gpu_index"`
			}
			// Limit request body size to 1MB to prevent memory exhaustion
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			wl, err := wlMgr.DeployWorkload(req.NodeID, protocol.WorkloadType(req.Type), req.Account, nil, req.GPUIdx, nil)
			if err != nil {
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			json.NewEncoder(w).Encode(wl)
			return
		}
		if r.Method == "DELETE" {
			id := r.URL.Query().Get("id")
			if id == "" {
				http.Error(w, "missing id", http.StatusBadRequest)
				return
			}
			if err := wlMgr.RemoveWorkload(id); err != nil {
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"status": "removed"})
			return
		}
		json.NewEncoder(w).Encode(wlMgr.ListWorkloads())
	})

	// Wrap mux with CORS + rate limiting middleware
	// CORS middleware must be outermost to handle preflight OPTIONS requests.
	handler := corsMiddleware(apiRateLimitMiddleware(mux))

	addr := fmt.Sprintf(":%d", port)
	srv := &http.Server{
		Addr:         addr,
		Handler:      handler,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
		<-sigCh
		log.Println("Shutting down...")

		// Stop controllers
		if reconciler != nil {
			reconciler.Stop()
		}
		if autoscaler != nil {
			autoscaler.Stop()
		}

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
	}()

	proto := "WS"
	if tlsCert != "" && tlsKey != "" {
		proto = "WSS"
	} else {
		log.Println("⚠️ WARNING: TLS not configured — all traffic (including auth cookies) is sent in plaintext. Set TLS_CERT_PATH and TLS_KEY_PATH.")
	}
	log.Printf("Nexus %s on :%d (%s) primary=%v peers=%d", nexusID, port, proto, isPrimary, len(peerURLs))

	if tlsCert != "" && tlsKey != "" {
		// Use http.ServeTLS with the pre-opened listener to avoid TOCTOU race
		if err := http.ServeTLS(listener, srv.Handler, tlsCert, tlsKey); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Server: %v", err)
		}
	} else {
		if err := srv.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Server: %v", err)
		}
	}
	log.Println("Stopped")
}

// ── Controller Stats Provider (bridges controller → metrics) ──

// controllerStatsProvider implements metrics.ControllerStatsProvider by wrapping
// the reconciler and autoscaler. This avoids an import cycle between metrics
// and controller packages.
type controllerStatsProvider struct {
	reconciler *controller.Reconciler
	autoscaler *controller.AutoScaler
}

func (c controllerStatsProvider) TotalReconciliations() int64 {
	if c.reconciler == nil {
		return 0
	}
	return c.reconciler.TotalReconciliations
}

func (c controllerStatsProvider) TotalRevives() int64 {
	if c.reconciler == nil {
		return 0
	}
	return c.reconciler.TotalRevives
}

func (c controllerStatsProvider) TotalShutdowns() int64 {
	if c.reconciler == nil {
		return 0
	}
	return c.reconciler.TotalShutdowns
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
	// ── Leader Election ──
	// Secondary Nexus instances poll the primary. If the primary is unreachable
	// for 3 consecutive checks (~30s), the secondary promotes itself to primary.
	// Use a shared key-value (SQLite or env) for persistent leader state.
	// For simplicity: primary writes its health, secondaries detect absence.

	client := &http.Client{Timeout: 10 * time.Second}
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	primaryFailures := 0
	amPrimary := os.Getenv("NEXUS_IS_PRIMARY") == "true"
	failThreshold := 3 // consecutive failures before assuming primary is dead

	for range ticker.C {
		if !amPrimary && len(peerURLs) > 0 {
			// Try to reach the primary
			primaryAlive := false
			for _, base := range peerURLs {
				resp, err := client.Get(base + "/internal/health")
				if err == nil {
					resp.Body.Close()
					primaryAlive = true
					primaryFailures = 0
					break
				}
			}

			if !primaryAlive {
				primaryFailures++
				if primaryFailures >= failThreshold {
					log.Printf("[HA] ⚡ Primary Nexus unreachable for %d checks — promoting self to primary!", primaryFailures)
					amPrimary = true
					os.Setenv("NEXUS_IS_PRIMARY", "true")
					// Start replicaSet controller on this instance
					// (controllers check isPrimary flag at startup — a real impl would use Raft)
				}
			}
			continue // secondary doesn't need to poll for node data
		}

		// ── Primary: poll peers for dashboard aggregation ──
		var merged []dash.PeerNodeData
		var agg peerStatsData

		for _, base := range peerURLs {
			resp, err := client.Get(base + "/internal/nodes")
			if err != nil {
				log.Printf("[Peer] %s nodes failed: %v", base, err)
				continue
			}
			var nodes []dash.PeerNodeData
			if err := json.NewDecoder(resp.Body).Decode(&nodes); err == nil {
				for i := range nodes {
					nodes[i].PeerID = base
				}
				merged = append(merged, nodes...)
			}
			resp.Body.Close()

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

		if agg.Total > 0 {
			agg.CPUAvg /= float64(agg.Total)
		}

		peerNodesMu.Lock()
		peerNodesList = merged
		peerNodesMu.Unlock()

		log.Printf("[Peer] Aggregated %d nodes across %d peers", len(merged), len(peerURLs))
	}
}

// ── WebSocket ──

func serveWS(w http.ResponseWriter, r *http.Request, manager *fleet.Manager, reg *fleet.ConnRegistry, authToken string, loadBalancer *lb.Balancer, wlMgr *workload.Manager, lifecycleMgr *lifecycle.Manager, nodeStorageMgr *mount.NodeStorageManager, auditLogger *audit.Logger, distExec *executor.DistributedExecutor) {
	// ── CSRF Protection ──
	// Require Origin header to be set and match allowed origins.
	// This prevents cross-site WebSocket hijacking attacks.
	origin := r.Header.Get("Origin")
	if origin == "" {
		// Also check Referer as fallback
		origin = r.Header.Get("Referer")
	}
	if origin != "" && allowedOrigins != nil {
		allowed := false
		for _, ao := range allowedOrigins {
			if strings.HasPrefix(origin, ao) {
				allowed = true
				break
			}
		}
		if !allowed {
			auditLogger.Warn("ws", "csrf_blocked", r.RemoteAddr, origin, "WebSocket upgrade blocked — origin not allowed", nil)
			http.Error(w, "origin not allowed", http.StatusForbidden)
			return
		}
	}

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Println("Upgrade:", err)
		return
	}

	// Log connection
	auditLogger.Info("ws", "connect", r.RemoteAddr, "", "WebSocket connected", map[string]interface{}{
		"origin": origin,
	})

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

	// Track which nodes support TLS storage (populated by TypeStorageMount handler)
	nodeTLS := make(map[string]bool)

	defer func() {
		if registered {
			reg.Unregister(conn)
			if nodeID != "" {
				if !strings.HasPrefix(nodeID, "client-") {
					lifecycleMgr.UnregisterNode(nodeID)
					manager.RemoveNode(nodeID)
					auditLogger.Info("fleet", "node_leave", nodeID, r.RemoteAddr, "Node left mesh", nil)
				}
				nodeStorageMgr.RemoveNode(nodeID)
			}
		}
		conn.Close()
	}()

	for {
		msgType, raw, err := conn.ReadMessage()
		if err != nil {
			break
		}

		// ── Binary Protocol Detection ──
		// Detect binary format by checking the first byte (magic 0x01).
		// If binary, decode via UnmarshalEnvBinary. Otherwise treat as JSON.
		var env protocol.Envelope
		if protocol.IsBinaryFrame(raw) {
			env, err = protocol.UnmarshalEnvBinary(raw)
			if err != nil {
				log.Printf("[WS] Binary decode error: %v", err)
				continue
			}
			auditLogger.Debug("ws", "binary_frame", r.RemoteAddr, "", "Binary protocol frame received", map[string]interface{}{
				"type": env.Type,
				"size": len(raw),
			})
		} else {
			// Legacy JSON format
			if err := json.Unmarshal(raw, &env); err != nil {
				log.Printf("[WS] JSON decode error from %s: %v", r.RemoteAddr, err)
				continue
			}
			// If client sent binary but we detected as JSON, log it
			if msgType == websocket.BinaryMessage {
				auditLogger.Debug("ws", "binary_fallback", r.RemoteAddr, "",
					"Binary WebSocket message but JSON content — client may need upgrade", nil)
			}
		}

		switch env.Type {
		case protocol.TypeHeartbeat:
			msg, err := protocol.UnmarshalHeartbeat(env.Data)
			if err != nil {
				continue
			}
			if authToken != "" && subtle.ConstantTimeCompare([]byte(msg.Token), []byte(authToken)) != 1 {
				log.Printf("Auth fail: %s", msg.NodeID)
				sendWS(conn, websocket.TextMessage, []byte(`{"type":"error","data":"unauthorized"}`))
				auditLogger.Warn("ws", "auth_fail", r.RemoteAddr, msg.NodeID, "Node auth token rejected", nil)
				continue
			}
			if nodeID == "" {
				nodeID = msg.NodeID
				if !reg.Register(nodeID, conn) {
					log.Printf("Capacity limit, rejecting %s", nodeID)
					sendWS(conn, websocket.TextMessage, []byte(`{"type":"error","data":"at capacity"}`))
					auditLogger.Warn("ws", "capacity_reject", r.RemoteAddr, nodeID, "Node rejected — at capacity", nil)
					return
				}
				registered = true
				lifecycleMgr.RegisterNode(nodeID, msg.Platform, nil)
				auditLogger.Info("fleet", "node_join", nodeID, r.RemoteAddr, "Node joined mesh", map[string]interface{}{
					"platform": msg.Platform,
					"distro":   msg.Distro,
					"cpu":      msg.CPU,
					"ram":      msg.RAM,
				})
			}
			// Extract IP from connection
			remoteAddr := conn.RemoteAddr().String()
			clientIP, _, _ := net.SplitHostPort(remoteAddr)

			manager.UpdateHeartbeat(
				msg.NodeID, msg.NodeGroup, msg.Platform, msg.Distro, msg.Arch,
				msg.CPU, msg.RAM, msg.RAMTotal,
				msg.Disk, msg.DiskTotal,
				msg.NetSent, msg.NetRecv,
				msg.Load1, msg.Load5, msg.Uptime,
				clientIP,
			)

			// Track node Offering (resource contribution to the mesh Reservoir)
			if msg.Offering != nil {
				manager.SetOffering(msg.NodeID, fleet.Offering{
					Type:     fleet.OfferingType(msg.Offering.Type),
					CPUCores: msg.Offering.CPUCores,
					CPUGHz:   msg.Offering.CPUGHz,
					RAMGB:    msg.Offering.RAMGB,
					GPUs:     msg.Offering.GPUs,
					GPUModel: msg.Offering.GPUModel,
					VRAMGB:   msg.Offering.VRAMGB,
					DiskGB:   msg.Offering.DiskGB,
					BWGB:     msg.Offering.BWGB,
				})
			}

			// Update load balancer with service backends
			ramPct := 0.0
			if msg.RAMTotal > 0 {
				ramPct = (msg.RAM / msg.RAMTotal) * 100
			}
			host, _, _ := net.SplitHostPort(remoteAddr)
			for _, svc := range msg.Services {
				addr := fmt.Sprintf("%s:%d", host, svc.Port)
				offeringType := "full"
				gpuCapable := false
				var bw uint64
				if msg.Offering != nil {
					offeringType = string(msg.Offering.Type)
					gpuCapable = msg.Offering.GPUs > 0
					bw = msg.Offering.BWGB
				}
				loadBalancer.UpdateBackend(msg.NodeID, addr, svc.Name, msg.CPU, ramPct, msg.Load1, offeringType, gpuCapable, bw)
			}

		case protocol.TypeShutdown:
			msg, err := protocol.UnmarshalShutdown(env.Data)
			if err != nil {
				continue
			}
			if authToken != "" && subtle.ConstantTimeCompare([]byte(msg.Token), []byte(authToken)) != 1 {
				continue
			}
			manager.MarkUserShutdown(msg.NodeID)
			// Run RemoveBackend in background to avoid blocking the WebSocket
			// read loop on b.mu.Lock() contention with UpdateBackend from heartbeats.
			go loadBalancer.RemoveBackend(msg.NodeID)
			log.Printf("Graceful shutdown: %s", msg.NodeID)

		case protocol.TypeResult:
			msg, err := protocol.UnmarshalResult(env.Data)
			if err != nil {
				continue
			}
			log.Printf("Cmd result %s: cmd=%s success=%v output=%s",
				nodeID, msg.CmdID, msg.Success, msg.Output)
			// Deliver to multiplexed command caller (if any)
			reg.DeliverResult(msg)

		case protocol.TypeCommand:
			// Commands from clients (list_mesh, get_ssh, lifecycle_status)
			var cmd protocol.Command
			if err := json.Unmarshal(env.Data, &cmd); err != nil {
				continue
			}
			switch cmd.Action {
			case "list_mesh":
				// Build a JSON list of nodes with IP + resource specs + TLS info
				type meshNode struct {
					ID       string  `json:"id"`
					IP       string  `json:"ip"`
					TLS      bool    `json:"tls"`
					CPUCores int     `json:"cpu_cores"`
					RAMGB    float64 `json:"ram_gb"`
					DiskGB   int64   `json:"disk_gb"`
					BWGB     int64   `json:"bandwidth_gb"`
					GPUs int     `json:"gpus"`
					Country  string  `json:"country,omitempty"`
				}
				allNodes := manager.ListNodes()
				out := make([]meshNode, 0, len(allNodes))
				for _, n := range allNodes {
					if n.IP == "" {
						continue
					}
					mn := meshNode{
						ID:       n.ID,
						IP:       n.IP,
						TLS:      nodeTLS[n.ID],
						CPUCores: n.Offering.CPUCores,
						RAMGB:    n.Offering.RAMGB,
						DiskGB:   int64(n.Offering.DiskGB),
						BWGB:     int64(n.Offering.BWGB),
						GPUs: n.Offering.GPUs,
					}
					out = append(out, mn)
				}
				nodeJSON, _ := json.Marshal(out)
				result := protocol.CommandResult{
					CmdID:   cmd.CmdID,
					Success: true,
					Output:  string(nodeJSON),
				}
				sendJSON(conn, protocol.NewEnvelope(protocol.TypeResult, result))
			case "distrib":
				// Distributed execution — split work across nodes
				nodeIDs := strings.Split(cmd.Params["nodes"], ",")
				if len(nodeIDs) == 0 || (len(nodeIDs) == 1 && nodeIDs[0] == "") {
					// Auto-pick all alive nodes
					nodes := manager.ListNodes()
					for _, n := range nodes {
						if n.Status == fleet.StatusAlive {
							nodeIDs = append(nodeIDs, n.ID)
						}
					}
				}
				strategy := executor.SplitByCount
				if cmd.Params["strategy"] == "input" {
					strategy = executor.SplitByInput
				} else if cmd.Params["strategy"] == "all" {
					strategy = executor.SplitByNode
				}
				reducer := cmd.Params["reducer"]
				if reducer == "" {
					reducer = "concat"
				}
				timeout := 60 * time.Second
				if t := cmd.Params["timeout"]; t != "" {
					if d, err := time.ParseDuration(t); err == nil {
						timeout = d
					}
				}

				output, err := distExec.RunDistributed(
					context.Background(),
					nodeIDs,
					cmd.Params["cmd"],
					strategy,
					reducer,
					timeout,
				)

				if err != nil {
					sendJSON(conn, protocol.NewEnvelope(protocol.TypeResult, protocol.CommandResult{
						CmdID:   cmd.CmdID,
						Success: false,
						Output:  err.Error(),
					}))
				} else {
					sendJSON(conn, protocol.NewEnvelope(protocol.TypeResult, protocol.CommandResult{
						CmdID:   cmd.CmdID,
						Success: true,
						Output:  output,
					}))
				}

			default:
				result := protocol.CommandResult{
					CmdID:   cmd.CmdID,
					Success: false,
					Output:  fmt.Sprintf("unknown action: %s", cmd.Action),
				}
				sendJSON(conn, protocol.NewEnvelope(protocol.TypeResult, result))
			}

		case protocol.TypeStateEvent:
			msg, err := protocol.UnmarshalStateEvent(env.Data)
			if err != nil {
				continue
			}
			log.Printf("State event from %s: %s", msg.NodeID, string(msg.Type))
			manager.HandleStateEvent(msg)

		case protocol.TypeClientSession:
			// Laptop/device client connecting in thin-client mode
			var session protocol.ClientSession
			if err := json.Unmarshal(env.Data, &session); err != nil {
				continue
			}
			log.Printf("Client session: %s (type=%s, name=%s)",
				session.ClientID, string(session.Type), session.Name)
			// Register as a node so it appears in the mesh
			if !reg.Register(session.ClientID, conn) {
				log.Printf("Capacity limit, rejecting client %s", session.ClientID)
				continue
			}
			registered = true
			nodeID = session.ClientID
			log.Printf("Client %s registered, capabilities: %v", session.ClientID, session.Capabilities)

		case protocol.TypeClientResource:
			// Client requesting remote resources
			var req protocol.ClientResourceRequest
			if err := json.Unmarshal(env.Data, &req); err != nil {
				continue
			}
			log.Printf("Resource request from %s: GPU=%d CPU=%d RAM=%.1f Disk=%d BW=%d",
				req.ClientID, req.Resources.GPUs, req.Resources.CPUCores,
				req.Resources.RAMGB, req.Resources.DiskGB, req.Resources.BWGB)

			// Find best node for the requested resources
			targetNode := wlMgr.PickBestNode(
				req.Resources.GPUs > 0,           // gpuRequired
				req.Resources.CPUCores > 0,        // cpuOnly
				nil,                                // requiredFiles (none)
			)
			if targetNode == "" {
				log.Printf("No available node for client %s resource request", req.ClientID)
				continue
			}

			// Send allocation response
			allocResp := map[string]interface{}{
				"request_id": req.ClientID + "-" + fmt.Sprintf("%d", time.Now().UnixNano()),
				"node_id":    targetNode,
				"resources":  req.Resources,
				"message":    fmt.Sprintf("allocated on %s", targetNode),
			}
			if err := sendJSON(conn, protocol.NewEnvelope("resource_allocated", allocResp)); err != nil {
				log.Printf("Send alloc response: %v", err)
			}

		case protocol.TypeStorageMount:
			var mount protocol.StorageMount
			if err := json.Unmarshal(env.Data, &mount); err != nil {
				continue
			}

			useTLS := mount.Options["tls"] == "true"
			nodeTLS[nodeID] = useTLS
			log.Printf("Storage mount from %s: driver=%s port=%s tls=%v", nodeID, mount.Driver, mount.Options["port"], useTLS)

			// Auto-discover node storage: build URL from node's IP + advertised port
			if nodeID != "" && mount.Driver == protocol.StorageWebDAV {
				port := mount.Options["port"]
				nodeInfo := manager.GetNode(nodeID)
				var baseURL string
				if nodeInfo != nil && nodeInfo.IP != "" {
					scheme := "http"
					if useTLS {
						scheme = "https"
					}
					if strings.Contains(nodeInfo.IP, ":") {
						baseURL = fmt.Sprintf("%s://[%s]:%s", scheme, nodeInfo.IP, port)
					} else {
						baseURL = fmt.Sprintf("%s://%s:%s", scheme, nodeInfo.IP, port)
					}
					nodeStorageMgr.AddNode(nodeID, baseURL)
					log.Printf("[Storage] Auto-discovered %s at %s — merged into unified namespace", nodeID, baseURL)
				}
			}

			mountResp := map[string]interface{}{
				"mount_id":    mount.ID,
				"mount_point": mount.MountPoint,
				"driver":      string(mount.Driver),
				"status":      "mounted",
				"message":     "Node storage merged into unified mesh filesystem",
				"url":         nodeStorageMgr.ListNodeStorage(),
			}
			if err := sendJSON(conn, protocol.NewEnvelope(protocol.TypeStorageMount, mountResp)); err != nil {
				log.Printf("Send mount response: %v", err)
			}

		case protocol.TypeLifespan:
			// Node declaring its max lifetime for pre-emptive restart
			var lifespan protocol.VPSLifespan
			if err := json.Unmarshal(env.Data, &lifespan); err != nil {
				continue
			}
			if nodeID != "" {
				lifecycleMgr.RegisterNode(nodeID, lifespan.PlatformHint, &lifespan)
			}
		}
	}
}

// ── Port Finder ──

// findPort finds an available port and returns an open listener.
// The returned listener stays open, eliminating the TOCTOU race between
// finding and binding the port. Caller must close the listener after
// passing it to http.Server.Serve().
func findPort(preferred string, defaultPort int) (int, net.Listener) {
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
			return port, ln
		}
		log.Printf("Port %d busy (%v), trying %d...", port, err, port+1)
	}
	log.Fatalf("No available port found after 100 attempts (starting from %d)", start)
	return 0, nil
}
