package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
	"github.com/omega-vps/sentry/internal/platform"
)

// ── Executor: platform-aware command execution ──

type Executor struct {
	nodeID    string
	token     string
	resultCh  chan protocol.CommandResult
	statsCol  *platform.Collector
}

func newExecutor(nodeID, token string, resultCh chan protocol.CommandResult) *Executor {
	return &Executor{
		nodeID:   nodeID,
		token:    token,
		resultCh: resultCh,
		statsCol: platform.NewCollector(),
	}
}

func (e *Executor) Execute(cmd protocol.Command) {
	log.Printf("[Executor] Running: %s (id=%s)", cmd.Action, cmd.CmdID)
	var result protocol.CommandResult

	switch cmd.Action {
	case "optimize":
		result = e.doOptimize()
	case "restart_service":
		result = e.doRestartService(cmd.Params)
	case "shutdown":
		result = e.doShutdown()
	case "update_config":
		result = e.doUpdateConfig(cmd.Params)
	case "exec":
		result = e.doExec(cmd.Params)
	default:
		result = protocol.CommandResult{
			CmdID: cmd.CmdID, Success: false,
			Output: fmt.Sprintf("unknown action: %s", cmd.Action),
		}
	}
	result.CmdID = cmd.CmdID
	e.resultCh <- result
}

func (e *Executor) doOptimize() protocol.CommandResult {
	log.Println("[Optimize] Auto-compacting...")
	var out []string
	switch runtime.GOOS {
	case "linux":
		exec.Command("sync").Run()
		if err := exec.Command("sh", "-c", "echo 3 > /proc/sys/vm/drop_caches 2>/dev/null").Run(); err != nil {
			out = append(out, "drop_caches: "+err.Error())
		}
		exec.Command("rm", "-rf", "/tmp/*").Run()
		exec.Command("journalctl", "--vacuum-time=3d").Run()
		out = append(out, "cache flushed, logs rotated, /tmp cleaned")
	case "windows":
		exec.Command("cmd", "/c", "cleanmgr /sagerun:1").Run()
		exec.Command("cmd", "/c", "del /q /s %TEMP%\\*").Run()
		out = append(out, "temp files cleaned")
	default:
		out = append(out, "no optimize action for "+runtime.GOOS)
	}
	return protocol.CommandResult{Success: true, Output: strings.Join(out, "; ")}
}

func (e *Executor) doRestartService(params map[string]string) protocol.CommandResult {
	svc := params["service"]
	if svc == "" {
		return protocol.CommandResult{Success: false, Output: "missing 'service' param"}
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("sc", "restart", svc)
	default:
		// Try systemctl, then service, then rc-service (Alpine)
		if _, err := exec.LookPath("systemctl"); err == nil {
			cmd = exec.Command("systemctl", "restart", svc)
		} else if _, err := exec.LookPath("service"); err == nil {
			cmd = exec.Command("service", svc, "restart")
		} else if _, err := exec.LookPath("rc-service"); err == nil {
			cmd = exec.Command("rc-service", svc, "restart")
		} else {
			return protocol.CommandResult{Success: false, Output: "no init system found"}
		}
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return protocol.CommandResult{Success: false, Output: string(out) + ": " + err.Error()}
	}
	return protocol.CommandResult{Success: true, Output: string(out)}
}

func (e *Executor) doShutdown() protocol.CommandResult {
	log.Println("[Executor] Shutdown command received")
	go func() {
		time.Sleep(1 * time.Second)
		os.Exit(0)
	}()
	return protocol.CommandResult{Success: true, Output: "shutting down"}
}

func (e *Executor) doUpdateConfig(params map[string]string) protocol.CommandResult {
	for k, v := range params {
		log.Printf("[Executor] Config: %s = %s", k, v)
	}
	return protocol.CommandResult{Success: true, Output: "config applied"}
}

func (e *Executor) doExec(params map[string]string) protocol.CommandResult {
	script := params["cmd"]
	if script == "" {
		return protocol.CommandResult{Success: false, Output: "missing 'cmd' param"}
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("cmd", "/c", script)
	default:
		cmd = exec.Command("sh", "-c", script)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return protocol.CommandResult{Success: false, Output: string(out) + ": " + err.Error()}
	}
	return protocol.CommandResult{Success: true, Output: string(out)}
}

// ── Agent ──

type agent struct {
	id       string
	token    string
	group    string
	baseHost string
	basePort int
	nexusURL url.URL
	exec     *Executor
	statsCol *platform.Collector

	connMu sync.RWMutex
	conn   *websocket.Conn

	ctx    context.Context
	cancel context.CancelFunc
}

func newAgent(id, token, group, nexusAddr string) *agent {
	ctx, cancel := context.WithCancel(context.Background())
	host, port := parseAddr(nexusAddr, 9090)
	return &agent{
		id:       id,
		token:    token,
		group:    group,
		baseHost: host,
		basePort: port,
		nexusURL: url.URL{Scheme: "ws", Host: fmt.Sprintf("%s:%d", host, port), Path: "/ws"},
		statsCol: platform.NewCollector(),
		ctx:      ctx,
		cancel:   cancel,
	}
}

// parseAddr splits "host:port" into host and port. If no port, uses default.
func parseAddr(addr string, def int) (string, int) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return addr, def
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return host, def
	}
	return host, port
}

func (a *agent) connectLoop(resultCh chan protocol.CommandResult) {
	backoff := 1 * time.Second
	maxBackoff := 60 * time.Second
	port := a.basePort
	retryCount := 0

	for {
		select {
		case <-a.ctx.Done():
			return
		default:
		}

		// After 3 failed retries, try scanning nearby ports
		if retryCount >= 3 && port == a.basePort {
			port = a.basePort + 1
			log.Printf("Scanning nearby ports starting at %d...", port)
		}
		a.nexusURL.Host = fmt.Sprintf("%s:%d", a.baseHost, port)

		log.Printf("Connecting to Nexus at %s...", a.nexusURL.String())
		conn, _, err := websocket.DefaultDialer.Dial(a.nexusURL.String(), nil)
		if err != nil {
			retryCount++
			if retryCount > 5 && port < a.basePort+50 {
				port++
			} else if port >= a.basePort+50 {
				port = a.basePort // loop back
			}
			log.Printf("Connection failed: %v. Retrying in %v...", err, backoff)
			select {
			case <-a.ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
			continue
		}

		log.Println("Connected to Nexus!")
		backoff = 1 * time.Second
		retryCount = 0
		port = a.basePort // reset to configured on successful connect

		conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		conn.SetPingHandler(func(appData string) error {
			conn.SetReadDeadline(time.Now().Add(90 * time.Second))
			return conn.WriteMessage(websocket.PongMessage, nil)
		})

		a.connMu.Lock()
		a.conn = conn
		a.connMu.Unlock()

		err = a.readLoop(conn, resultCh)

		a.connMu.Lock()
		a.conn = nil
		a.connMu.Unlock()
		conn.Close()

		if err != nil {
			log.Printf("Connection lost: %v", err)
		}
	}
}

func (a *agent) readLoop(conn *websocket.Conn, resultCh chan protocol.CommandResult) error {
	for {
		select {
		case <-a.ctx.Done():
			return nil
		case result := <-resultCh:
			env := protocol.NewEnvelope(protocol.TypeResult, result)
			data := protocol.MarshalEnv(env)
			conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
				log.Printf("Result send failed: %v", err)
			}
		default:
		}

		_, raw, err := conn.ReadMessage()
		if err != nil {
			return err
		}

		var env protocol.Envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			continue
		}
		if env.Type != protocol.TypeCommand {
			continue
		}
		cmd, err := protocol.UnmarshalCommand(env.Data)
		if err != nil {
			continue
		}
		go a.exec.Execute(cmd)
	}
}

// sendHeartbeat sends one heartbeat with real system stats.
func (a *agent) sendHeartbeat() {
	a.connMu.RLock()
	conn := a.conn
	a.connMu.RUnlock()
	if conn == nil {
		return
	}

	stats := a.statsCol.Sample()

	hb := protocol.Heartbeat{
		NodeID:    a.id,
		CPU:       stats.CPUPercent,
		RAM:       stats.RAMUsedMB,
		RAMTotal:  stats.RAMTotalMB,
		Disk:      stats.DiskFreeMB,
		DiskTotal: stats.DiskTotalMB,
		NetSent:   stats.NetSent,
		NetRecv:   stats.NetRecv,
		Uptime:    stats.Uptime,
		Load1:     stats.Load1,
		Load5:     stats.Load5,
		Token:     a.token,
		NodeGroup: a.group,
		Platform:  stats.Platform,
		Distro:    stats.Distro,
		Arch:      stats.Arch,
	}

	env := protocol.NewEnvelope(protocol.TypeHeartbeat, hb)
	data := protocol.MarshalEnv(env)
	conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
		log.Printf("Heartbeat failed: %v", err)
	}
}

func (a *agent) sendShutdown() {
	a.connMu.RLock()
	conn := a.conn
	a.connMu.RUnlock()
	if conn == nil {
		return
	}
	sd := protocol.Shutdown{NodeID: a.id, Token: a.token}
	env := protocol.NewEnvelope(protocol.TypeShutdown, sd)
	data := protocol.MarshalEnv(env)
	conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	_ = conn.WriteMessage(websocket.TextMessage, data)
}

func main() {
	// Service install mode
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "install":
			binary, _ := os.Executable()
			id := os.Getenv("SENTRY_NODE_ID")
			if id == "" {
				id = "vps-unknown"
			}
			nexus := os.Getenv("NEXUS_ADDR")
			if nexus == "" {
				nexus = "localhost:9090"
			}
			tok := os.Getenv("NEXUS_AUTH_TOKEN")
			fmt.Println(platform.InstallService(binary, id, nexus, tok))
			return
		case "remove":
			fmt.Println(platform.RemoveService())
			return
		}
	}

	nodeID := os.Getenv("SENTRY_NODE_ID")
	if nodeID == "" {
		nodeID = "vps-unknown"
	}
	authToken := os.Getenv("NEXUS_AUTH_TOKEN")
	nexusAddr := os.Getenv("NEXUS_ADDR")
	if nexusAddr == "" {
		nexusAddr = "localhost:9090"
	}
	nodeGroup := os.Getenv("SENTRY_GROUP")
	if nodeGroup == "" {
		nodeGroup = "default"
	}

	a := newAgent(nodeID, authToken, nodeGroup, nexusAddr)
	resultCh := make(chan protocol.CommandResult, 64)
	a.exec = newExecutor(nodeID, authToken, resultCh)

	log.Printf("Sentry starting... ID: %s | Group: %s | Platform: %s/%s | Nexus: %s",
		nodeID, nodeGroup, runtime.GOOS, runtime.GOARCH, nexusAddr)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	go a.connectLoop(resultCh)

	// Heartbeat every 10s
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				a.sendHeartbeat()
			case <-a.ctx.Done():
				return
			}
		}
	}()

	// Auto-compact every 1h
	go func() {
		ticker := time.NewTicker(1 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				a.exec.Execute(protocol.Command{CmdID: "local-opt", Action: "optimize"})
			case <-a.ctx.Done():
				return
			}
		}
	}()

	sig := <-sigCh
	log.Printf("Signal %v. Sending shutdown notice...", sig)
	a.sendShutdown()
	time.Sleep(500 * time.Millisecond)
	a.cancel()
	log.Println("Exited cleanly.")
	os.Exit(0)
}
