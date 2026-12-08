// Package main — see main.go for server entry point.
package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/nexus/internal/audit"
	"github.com/omega-vps/nexus/internal/auth"
	"github.com/omega-vps/nexus/internal/capability"
	"github.com/omega-vps/nexus/internal/digitaltwin"
	"github.com/omega-vps/nexus/internal/executor"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/lb"
	"github.com/omega-vps/nexus/internal/lifecycle"
	"github.com/omega-vps/nexus/internal/mount"
	"github.com/omega-vps/nexus/internal/reverse"
	"github.com/omega-vps/nexus/internal/workload"
	"github.com/omega-vps/protocol"
)

// wsAuthorization keeps administrator and device authentication distinct.
// Optional arguments preserve the existing serveWS call contract for fixtures.
type wsAuthorization struct {
	Admin       func(string) bool
	DeviceToken func(string) bool
	Device      func(token, nodeID, group string, bind bool) bool
}

func wsFrameAllowed(kind string, administrator, deviceReady, clientReady bool) bool {
	switch kind {
	case protocol.TypeHeartbeat:
		return !clientReady
	case protocol.TypeClientSession:
		return administrator && !deviceReady
	case protocol.TypeCommand:
		return administrator && !deviceReady
	case protocol.TypeClientResource:
		return administrator && clientReady
	default:
		return deviceReady
	}
}

func validWSDeviceID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// Pending owner and current connection must be checked together by the registry.
// Reject a result if that source-aware API is unavailable; never fall back to
// delivery by caller-supplied CmdID alone.
func deliverWSResult(reg interface{}, nodeID string, conn *websocket.Conn, result protocol.CommandResult) bool {
	source, ok := reg.(interface {
		DeliverResultFrom(string, *websocket.Conn, protocol.CommandResult) bool
	})
	return ok && source.DeliverResultFrom(nodeID, conn, result)
}

// Hold the binding lock through forwarding/removal so a late output frame cannot
// be delivered to, or remove, a replacement session owned by another node.
func (t *terminalSessions) deliverFromNode(nodeID, sessionID string, env protocol.Envelope, closed bool) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	conn := t.sessions[sessionID]
	if conn == nil || t.targetOf[sessionID] != nodeID {
		return false
	}
	err := sendJSON(conn, env)
	if err != nil || closed {
		delete(t.sessions, sessionID)
		delete(t.targetOf, sessionID)
	}
	return err == nil
}

func serveWS(w http.ResponseWriter, r *http.Request, manager *fleet.Manager, reg *fleet.ConnRegistry, reverseHub *reverse.Hub, authToken string, loadBalancer *lb.Balancer, wlMgr *workload.Manager, lifecycleMgr *lifecycle.Manager, nodeStorageMgr *mount.NodeStorageManager, auditLogger *audit.Logger, distExec *executor.DistributedExecutor, capGraph *capability.Graph, twin *digitaltwin.Twin, ts *terminalSessions, ps *terminalSessions, authorization ...wsAuthorization) {
	origin := r.Header.Get("Origin")
	if !checkWebSocketOrigin(r) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	options := wsAuthorization{}
	if len(authorization) > 0 {
		options = authorization[0]
	}
	legacyValid := func(token string) bool {
		return authToken != "" && subtle.ConstantTimeCompare([]byte(token), []byte(authToken)) == 1
	}
	adminValid := options.Admin
	if adminValid == nil {
		adminValid = legacyValid
	}
	deviceValid := options.Device
	if deviceValid == nil {
		deviceValid = func(token, id, group string, bind bool) bool { return id != "" && legacyValid(token) }
	}
	headerBearer := auth.BearerToken(r)
	if headerBearer != "" && !adminValid(headerBearer) && (options.DeviceToken == nil || !options.DeviceToken(headerBearer)) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		slog.Warn("WebSocket upgrade failed", "err", err)
		return
	}

	auditLogger.Info("ws", "connect", r.RemoteAddr, "", "WebSocket connected", map[string]interface{}{
		"origin": origin,
	})

	refreshDeadline := func() { _ = conn.SetReadDeadline(time.Now().Add(120 * time.Second)) }
	refreshDeadline()
	conn.SetPongHandler(func(string) error {
		refreshDeadline()
		return nil
	})
	conn.SetPingHandler(func(appData string) error {
		refreshDeadline()
		deadline := time.Now().Add(10 * time.Second)
		return conn.WriteControl(websocket.PongMessage, []byte(appData), deadline)
	})

	pingTicker := time.NewTicker(20 * time.Second)
	defer pingTicker.Stop()
	pingDone := make(chan struct{})
	defer close(pingDone)
	go func() {
		for {
			select {
			case <-pingDone:
				return
			case <-pingTicker.C:
				if err := conn.WriteControl(websocket.PingMessage, []byte("ka"), time.Now().Add(10*time.Second)); err != nil {
					return
				}
			}
		}
	}()

	var nodeID string
	registered := false
	isClient := false
	deviceToken := ""
	nodeTLS := make(map[string]bool)
	var mu sync.Mutex // for nodeTLS writes

	defer func() {
		if registered {
			departed := reg.UnregisterCurrent(conn, func(currentNodeID string) {
				if !isClient {
					manager.HandleDisconnect(currentNodeID)
					lifecycleMgr.UnregisterNode(currentNodeID)
					if capGraph != nil {
						capGraph.UnregisterNode(currentNodeID)
					}
					if twin != nil {
						twin.RemoveNode(currentNodeID)
					}
				}
				nodeStorageMgr.RemoveNode(currentNodeID)
			})
			if departed && !isClient {
				auditLogger.Info("fleet", "node_disconnect", nodeID, r.RemoteAddr, "Node WSS disconnected, awaiting reconnection", nil)
			}
		}
		conn.Close()
	}()

	for {
		msgType, raw, err := conn.ReadMessage()
		if err != nil {
			slog.Warn("WebSocket read error", "node", nodeID, "remote", r.RemoteAddr, "err", err)
			auditLogger.Warn("ws", "read_error", r.RemoteAddr, nodeID, "WebSocket read failed", map[string]interface{}{"error": err.Error()})
			break
		}
		refreshDeadline()

		var env protocol.Envelope
		if protocol.IsBinaryFrame(raw) {
			env, err = protocol.UnmarshalEnvBinary(raw)
			if err != nil {
				slog.Warn("WebSocket binary decode error", "err", err)
				continue
			}
			auditLogger.Debug("ws", "binary_frame", r.RemoteAddr, "", "Binary protocol frame received", map[string]interface{}{
				"type": env.Type,
				"size": len(raw),
			})
		} else {
			if err := json.Unmarshal(raw, &env); err != nil {
				slog.Warn("WebSocket JSON decode error", "remote", r.RemoteAddr, "err", err)
				continue
			}
			if msgType == websocket.BinaryMessage {
				auditLogger.Debug("ws", "binary_fallback", r.RemoteAddr, "",
					"Binary WebSocket message but JSON content — client may need upgrade", nil)
			}
		}

		deviceReady := registered && !isClient && deviceValid(deviceToken, nodeID, "", false)
		if !wsFrameAllowed(env.Type, adminValid(headerBearer), deviceReady, registered && isClient) {
			sendWS(conn, websocket.TextMessage, []byte(`{"type":"error","data":"unauthorized"}`))
			return
		}
		switch env.Type {
		case protocol.TypeHeartbeat:
			msg, err := protocol.UnmarshalHeartbeat(env.Data)
			if err != nil {
				continue
			}
			if isClient || !validWSDeviceID(msg.NodeID) || (registered && nodeID != msg.NodeID) {
				return
			}
			token := msg.Token
			if token == "" {
				token = headerBearer
			}
			if !deviceValid(token, msg.NodeID, msg.NodeGroup, true) {
				return
			}
			deviceToken = token

			if nodeID == "" {
				nodeID = msg.NodeID
				if !reg.Register(nodeID, conn) {
					slog.Warn("Capacity limit reached, rejecting node", "node", nodeID)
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
			remoteAddr := conn.RemoteAddr().String()
			clientIP, _, _ := net.SplitHostPort(remoteAddr)

			ingestHeartbeatMetrics(manager, twin, msg, clientIP)

			// ── Wire Pulse data into Capability Graph ──
			// Convert the heartbeat's resource data into a CapabilitySet
			// and register/update it in the semantic capability graph.
			cs := heartbeatToCapabilitySet(msg, clientIP)
			if nodeID == msg.NodeID {
				// First heartbeat after registration: use RegisterNode
				capGraph.RegisterNode(cs)
			} else {
				// Subsequent heartbeats: update existing caps
				capGraph.UpdateNode(cs)
			}

			cpuPct, ramPct, load, metricsOK := heartbeatBackendMetrics(msg, time.Now())
			if !metricsOK {
				loadBalancer.RemoveBackend(msg.NodeID)
			} else {
				host, _, _ := net.SplitHostPort(remoteAddr)
				for _, svc := range msg.Services {
					addr := net.JoinHostPort(host, strconv.Itoa(svc.Port))
					offeringType := "full"
					gpuCapable := false
					var bw uint64
					if msg.Offering != nil {
						offeringType = string(msg.Offering.Type)
						gpuCapable = msg.Offering.GPUs > 0
						bw = msg.Offering.BWGB
					}
					loadBalancer.UpdateBackend(msg.NodeID, addr, svc.Name, cpuPct, ramPct, load, offeringType, gpuCapable, bw)
				}

			}

		case protocol.TypeShutdown:
			msg, err := protocol.UnmarshalShutdown(env.Data)
			if err != nil {
				continue
			}
			if msg.NodeID != nodeID {
				return
			}
			manager.MarkUserShutdown(msg.NodeID)
			go loadBalancer.RemoveBackend(msg.NodeID)
			slog.Info("Graceful node shutdown", "node", msg.NodeID)

		case protocol.TypeTerminalOut:
			msg, err := decodeTerminalMsg(env.Data)
			if err != nil {
				continue
			}
			ts.deliverFromNode(nodeID, msg.SessionID, env, msg.Closed)

		case protocol.TypeProxyOut:
			pmsg, err := decodeProxyMsg(env.Data)
			if err != nil {
				continue
			}
			ps.deliverFromNode(nodeID, pmsg.SessionID, env, pmsg.EOF || pmsg.Err != "")

		case protocol.TypeResult:
			msg, err := protocol.UnmarshalResult(env.Data)
			if err != nil {
				continue
			}
			slog.Info("Command result",
				"node", nodeID, "cmd", msg.CmdID, "success", msg.Success)
			deliverWSResult(reg, nodeID, conn, msg)

		case protocol.TypeCommand:
			var cmd protocol.Command
			if err := json.Unmarshal(env.Data, &cmd); err != nil {
				continue
			}
			switch cmd.Action {
			case "terminal_open", "terminal_input", "terminal_resize", "terminal_close":
				// Clients use these with a 'target' node param; relay to the agent.
				if cmd.Params == nil {
					cmd.Params = map[string]string{}
				}
				relayTerminalCommand(ts, reg, cmd, conn)

			case "proxy_open", "proxy_input", "proxy_close", "kernel_tune":
				// Tunnel data plane + kernel tuning: same routing shape.
				if cmd.Params == nil {
					cmd.Params = map[string]string{}
				}
				relayProxyCommand(ps, reg, cmd, conn)

			case "list_mesh":
				type meshNode struct {
					ID       string  `json:"id"`
					IP       string  `json:"ip"`
					TLS      bool    `json:"tls"`
					CPUCores int     `json:"cpu_cores"`
					RAMGB    float64 `json:"ram_gb"`
					DiskGB   int64   `json:"disk_gb"`
					BWGB     int64   `json:"bandwidth_gb"`
					GPUs     int     `json:"gpus"`
					Country  string  `json:"country,omitempty"`
				}
				allNodes := manager.ListNodes()
				out := make([]meshNode, 0, len(allNodes))
				for _, n := range allNodes {
					if n.IP == "" {
						continue
					}
					mu.Lock()
					tlsOk := nodeTLS[n.ID]
					mu.Unlock()
					mn := meshNode{
						ID: n.ID, IP: n.IP, TLS: tlsOk,
						CPUCores: n.Offering.CPUCores, RAMGB: n.Offering.RAMGB,
						DiskGB: int64(n.Offering.DiskGB), BWGB: int64(n.Offering.BWGB),
						GPUs: n.Offering.GPUs,
					}
					out = append(out, mn)
				}
				nodeJSON, _ := json.Marshal(out)
				result := protocol.CommandResult{
					CmdID: cmd.CmdID, Success: true, Output: string(nodeJSON),
				}
				sendJSON(conn, protocol.NewEnvelope(protocol.TypeResult, result))
			case "distrib":
				nodeIDs := strings.Split(cmd.Params["nodes"], ",")
				if len(nodeIDs) == 0 || (len(nodeIDs) == 1 && nodeIDs[0] == "") {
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
					nodeIDs, cmd.Params["cmd"],
					strategy, reducer, timeout,
				)

				if err != nil {
					sendJSON(conn, protocol.NewEnvelope(protocol.TypeResult, protocol.CommandResult{
						CmdID: cmd.CmdID, Success: false, Output: err.Error(),
					}))
				} else {
					sendJSON(conn, protocol.NewEnvelope(protocol.TypeResult, protocol.CommandResult{
						CmdID: cmd.CmdID, Success: true, Output: output,
					}))
				}

			default:
				result := protocol.CommandResult{
					CmdID: cmd.CmdID, Success: false,
					Output: fmt.Sprintf("unknown action: %s", cmd.Action),
				}
				sendJSON(conn, protocol.NewEnvelope(protocol.TypeResult, result))
			}

		case protocol.TypeStateEvent:
			msg, err := protocol.UnmarshalStateEvent(env.Data)
			if err != nil {
				continue
			}
			if msg.NodeID != nodeID {
				return
			}
			slog.Info("State event", "node", msg.NodeID, "type", string(msg.Type))
			manager.HandleStateEvent(msg)

		case protocol.TypeStreamFrame:
			var frame protocol.StreamFrame
			if err := json.Unmarshal(env.Data, &frame); err != nil {
				continue
			}
			reverseHub.DeliverFrom(nodeID, conn, frame)

		case protocol.TypeStreamData:
			streamID, payload, err := protocol.UnmarshalStreamDataBinary(env.Data)
			if err != nil {
				slog.Warn("Stream bad binary payload", "node", nodeID, "err", err)
				continue
			}
			if !reverseHub.DeliverDataFrom(nodeID, conn, streamID, payload) {
				slog.Warn("Stream data for unknown stream", "stream", streamID, "node", nodeID)
			}

		case protocol.TypeClientSession:
			var session protocol.ClientSession
			if err := json.Unmarshal(env.Data, &session); err != nil {
				continue
			}
			if !adminValid(headerBearer) || !validWSDeviceID(session.ClientID) || (registered && (!isClient || session.ClientID != nodeID)) {
				return
			}
			if !registered && manager.GetNode(session.ClientID) != nil {
				return
			}
			isClient = true

			slog.Info("Client session",
				"client", session.ClientID, "type", string(session.Type), "name", session.Name)
			if !registered && !reg.Register(session.ClientID, conn) {
				slog.Warn("Capacity limit, rejecting client", "client", session.ClientID)
				continue
			}
			registered = true
			nodeID = session.ClientID
			slog.Info("Client registered", "client", session.ClientID, "capabilities", session.Capabilities)

		case protocol.TypeClientResource:
			var req protocol.ClientResourceRequest
			if err := json.Unmarshal(env.Data, &req); err != nil {
				continue
			}
			if req.ClientID != nodeID {
				return
			}
			slog.Info("Resource request",
				"client", req.ClientID,
				"gpu", req.Resources.GPUs, "cpu", req.Resources.CPUCores,
				"ram", req.Resources.RAMGB, "disk", req.Resources.DiskGB, "bw", req.Resources.BWGB)

			targetNode := wlMgr.PickBestNode(
				req.Resources.GPUs > 0, req.Resources.CPUCores > 0, nil,
			)
			if targetNode == "" {
				slog.Warn("No available node for resource request", "client", req.ClientID)
				continue
			}

			allocResp := map[string]interface{}{
				"request_id": req.ClientID + "-" + fmt.Sprintf("%d", time.Now().UnixNano()),
				"node_id":    targetNode,
				"resources":  req.Resources,
				"message":    fmt.Sprintf("allocated on %s", targetNode),
			}
			if err := sendJSON(conn, protocol.NewEnvelope("resource_allocated", allocResp)); err != nil {
				slog.Warn("Failed to send allocation response", "err", err)
			}

		case protocol.TypeStorageMount:
			var mountMsg protocol.StorageMount
			if err := json.Unmarshal(env.Data, &mountMsg); err != nil {
				continue
			}

			useTLS := mountMsg.Options["tls"] == "true"
			mu.Lock()
			nodeTLS[nodeID] = useTLS
			mu.Unlock()
			slog.Info("Storage mount", "node", nodeID, "driver", mountMsg.Driver, "port", mountMsg.Options["port"], "tls", useTLS)

			if nodeID != "" && mountMsg.Driver == protocol.StorageWebDAV {
				port := mountMsg.Options["port"]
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
					slog.Info("Storage auto-discovered and merged", "node", nodeID, "url", baseURL)
				}
			}

			mountResp := map[string]interface{}{
				"mount_id":    mountMsg.ID,
				"mount_point": mountMsg.MountPoint,
				"driver":      string(mountMsg.Driver),
				"status":      "mounted",
				"message":     "Node storage merged into unified mesh filesystem",
				"url":         nodeStorageMgr.ListNodeStorage(),
			}
			if err := sendJSON(conn, protocol.NewEnvelope(protocol.TypeStorageMount, mountResp)); err != nil {
				slog.Warn("Failed to send mount response", "err", err)
			}

		case protocol.TypeLifespan:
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

// heartbeatToCapabilitySet converts a protocol Heartbeat into a capability CapabilitySet.
// This is the bridge between raw Pulse data and the semantic Capability Graph.
func heartbeatToCapabilitySet(msg protocol.Heartbeat, clientIP string) *capability.CapabilitySet {
	cs := capability.NewCapabilitySet(msg.NodeID)

	// ── Compute Capabilities from Offering (declared resources) ──
	if msg.Offering != nil {
		if msg.Offering.Capacity != nil {
			cs.SetCapacityEnvelope(msg.Offering.Capacity)
		}
		if msg.Offering.Capacity == nil && msg.Offering.CPUCores > 0 {
			cs.Set(capability.CapCPUCores, capability.TypeCompute, float64(msg.Offering.CPUCores), "cores", "declared")
		}
		if msg.Offering.CPUGHz > 0 {
			cs.Set(capability.CapCPUGHz, capability.TypeCompute, msg.Offering.CPUGHz, "GHz", "declared")
		}
		if msg.Offering.Capacity == nil && msg.Offering.RAMGB > 0 {
			cs.Set(capability.CapRAMGB, capability.TypeMemory, msg.Offering.RAMGB, "GB", "declared")
		}
		if msg.Offering.GPUs > 0 {
			cs.Set(capability.CapGPUCount, capability.TypeCompute, float64(msg.Offering.GPUs), "count", "declared")
		}
		if msg.Offering.GPUModel != "" {
			cs.Set(capability.CapGPUModel, capability.TypeHardware, 1.0, "", "declared")
		}
		if msg.Offering.VRAMGB > 0 {
			cs.Set(capability.CapVRAMGB, capability.TypeMemory, msg.Offering.VRAMGB, "GB", "declared")
		}
		if msg.Offering.DiskGB > 0 {
			cs.Set(capability.CapDiskGB, capability.TypeStorage, float64(msg.Offering.DiskGB), "GB", "declared")
		}
		if msg.Offering.BWGB > 0 {
			cs.Set(capability.CapNetBandwidth, capability.TypeNetwork, float64(msg.Offering.BWGB), "GB/month", "declared")
		}
	}

	// ── Platform / Architecture ──
	if msg.Platform != "" {
		cs.Set("platform", capability.TypeSoftware, 1.0, "", msg.Platform)
	}
	if msg.Arch != "" {
		cs.Set("arch", capability.TypeArch, 1.0, "", msg.Arch)
	}
	if msg.Distro != "" {
		cs.Set("distro", capability.TypeSoftware, 1.0, "", msg.Distro)
	}

	// ── Locality / Group ──
	if msg.NodeGroup != "" {
		cs.Set(capability.CapRegion, capability.TypeLocation, 1.0, "", msg.NodeGroup)
	}

	// ── IP / Connectivity ──
	if clientIP != "" {
		cs.Set("ip_address", capability.TypeNetwork, 1.0, "", clientIP)
	}

	return cs
}

// max64 returns the larger of two float64 values (avoiding math import
// in a file that only needs it for division guards).
func max64(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}
