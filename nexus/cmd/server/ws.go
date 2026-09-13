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
	"github.com/omega-vps/nexus/internal/capability"
	"github.com/omega-vps/nexus/internal/executor"
	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/nexus/internal/lb"
	"github.com/omega-vps/nexus/internal/lifecycle"
	"github.com/omega-vps/nexus/internal/mount"
	"github.com/omega-vps/nexus/internal/digitaltwin"
	"github.com/omega-vps/nexus/internal/reverse"
	"github.com/omega-vps/nexus/internal/workload"
	"github.com/omega-vps/protocol"
)

func serveWS(w http.ResponseWriter, r *http.Request, manager *fleet.Manager, reg *fleet.ConnRegistry, reverseHub *reverse.Hub, authToken string, loadBalancer *lb.Balancer, wlMgr *workload.Manager, lifecycleMgr *lifecycle.Manager, nodeStorageMgr *mount.NodeStorageManager, auditLogger *audit.Logger, distExec *executor.DistributedExecutor, capGraph *capability.Graph, twin *digitaltwin.Twin, ts *terminalSessions, ps *terminalSessions) {
	origin := r.Header.Get("Origin")
	if origin == "" {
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

	// Prefer Authorization bearer for mesh/client auth. Query ?token= is intentionally ignored
	// so credentials do not land in proxy logs or browser history.
	headerBearer := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if headerBearer == "" {
		headerBearer = strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "bearer "))
	}
	headerAuthed := false
	if authToken != "" && headerBearer != "" {
		if subtle.ConstantTimeCompare([]byte(headerBearer), []byte(authToken)) == 1 {
			headerAuthed = true
		} else {
			auditLogger.Warn("ws", "auth_fail", r.RemoteAddr, "", "WebSocket Authorization bearer rejected", nil)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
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
	go func() {
		for range pingTicker.C {
			deadline := time.Now().Add(10 * time.Second)
			if err := conn.WriteControl(websocket.PingMessage, []byte("ka"), deadline); err != nil {
				return
			}
		}
	}()

	var nodeID string
	registered := false
	nodeTLS := make(map[string]bool)
	var mu sync.Mutex // for nodeTLS writes

	defer func() {
		if registered {
			reg.Unregister(conn)
			if nodeID != "" {
				if !strings.HasPrefix(nodeID, "client-") {
					manager.HandleDisconnect(nodeID)
					lifecycleMgr.UnregisterNode(nodeID)
					auditLogger.Info("fleet", "node_disconnect", nodeID, r.RemoteAddr, "Node WSS disconnected, awaiting reconnection", nil)
				}
				nodeStorageMgr.RemoveNode(nodeID)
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

		switch env.Type {
		case protocol.TypeHeartbeat:
			msg, err := protocol.UnmarshalHeartbeat(env.Data)
			if err != nil {
				continue
			}
			if authToken != "" {
				tokenOK := subtle.ConstantTimeCompare([]byte(msg.Token), []byte(authToken)) == 1
				if !tokenOK && !headerAuthed {
					slog.Warn("WebSocket auth failure", "node", msg.NodeID)
					sendWS(conn, websocket.TextMessage, []byte(`{"type":"error","data":"unauthorized"}`))
					auditLogger.Warn("ws", "auth_fail", r.RemoteAddr, msg.NodeID, "Node auth token rejected", nil)
					// Per audit P1-5: close WS on auth failure to prevent brute-force probing
					conn.Close()
					return
				}
			}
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

			manager.UpdateHeartbeat(
				msg.NodeID, msg.NodeGroup, msg.Platform, msg.Distro, msg.Arch,
				msg.CPU, msg.RAM, msg.RAMTotal,
				msg.Disk, msg.DiskTotal,
				msg.NetSent, msg.NetRecv,
				msg.Load1, msg.Load5, msg.Uptime,
				clientIP,
			)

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

			// ── Mirror the live node into the digital twin ──
			// The twin's simulations are only meaningful over synced real
			// state; every heartbeat refreshes the node's measured reality.
			if twin != nil {
				offeringCores := 1
				ramTotalMB := int(msg.RAMTotal)
				diskTotalMB := int(msg.DiskTotal)
				if msg.Offering != nil && msg.Offering.CPUCores > 0 {
					offeringCores = msg.Offering.CPUCores
				}
				cpuLoad := msg.CPU / 100
				if cpuLoad < 0 {
					cpuLoad = 0
				} else if cpuLoad > 1 {
					cpuLoad = 1
				}
				twin.UpdateNodeFromReal(digitaltwin.TwinNode{
					ID:       msg.NodeID,
					CPUCores: offeringCores,
					RAMMB:    ramTotalMB,
					DiskMB:   diskTotalMB,
					CPULoad:  cpuLoad,
					RAMUsed:  msg.RAM / max64(msg.RAMTotal, 1),
					// Disk heartbeat reports MB free; convert to used fraction.
					DiskUsed: 1 - float64(msg.Disk)/max64(float64(msg.DiskTotal), 1),
				})
			}

			ramPct := 0.0
			if msg.RAMTotal > 0 {
				ramPct = (msg.RAM / msg.RAMTotal) * 100
			}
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
			go loadBalancer.RemoveBackend(msg.NodeID)
			slog.Info("Graceful node shutdown", "node", msg.NodeID)

		case protocol.TypeTerminalOut:
			msg, err := decodeTerminalMsg(env.Data)
			if err != nil {
				continue
			}
			// Agent shell output → the client that owns this session.
			if !ts.deliver(msg.SessionID, env) {
				slog.Debug("[Terminal] output for unowned session", "session", msg.SessionID, "node", nodeID)
				if msg.Closed {
					ts.detach(msg.SessionID)
				}
			}
			if msg.Closed {
				ts.detach(msg.SessionID)
			}

		case protocol.TypeProxyOut:
			pmsg, err := decodeProxyMsg(env.Data)
			if err != nil {
				continue
			}
			// Tunnel data → the client that owns this proxy session.
			if !ps.deliver(pmsg.SessionID, env) {
				slog.Debug("[Proxy] data for unowned session", "session", pmsg.SessionID, "node", nodeID)
			}
			if pmsg.EOF || pmsg.Err != "" {
				ps.detach(pmsg.SessionID)
			}

		case protocol.TypeResult:
			msg, err := protocol.UnmarshalResult(env.Data)
			if err != nil {
				continue
			}
			slog.Info("Command result",
				"node", nodeID, "cmd", msg.CmdID, "success", msg.Success, "output", msg.Output)
			reg.DeliverResult(msg)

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
			slog.Info("State event", "node", msg.NodeID, "type", string(msg.Type))
			manager.HandleStateEvent(msg)

		case protocol.TypeStreamFrame:
			var frame protocol.StreamFrame
			if err := json.Unmarshal(env.Data, &frame); err != nil {
				continue
			}
			reverseHub.Deliver(frame)

		case protocol.TypeStreamData:
			streamID, payload, err := protocol.UnmarshalStreamDataBinary(env.Data)
			if err != nil {
				slog.Warn("Stream bad binary payload", "node", nodeID, "err", err)
				continue
			}
			if !reverseHub.DeliverData(streamID, payload) {
				slog.Warn("Stream data for unknown stream", "stream", streamID, "node", nodeID)
			}

		case protocol.TypeClientSession:
			var session protocol.ClientSession
			if err := json.Unmarshal(env.Data, &session); err != nil {
				continue
			}
			if authToken != "" && !headerAuthed {
				sendWS(conn, websocket.TextMessage, []byte(`{"type":"error","data":"unauthorized"}`))
				auditLogger.Warn("ws", "auth_fail", r.RemoteAddr, session.ClientID, "Client session missing valid Authorization bearer", nil)
				conn.Close()
				return
			}
			slog.Info("Client session",
				"client", session.ClientID, "type", string(session.Type), "name", session.Name)
			if !reg.Register(session.ClientID, conn) {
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
		if msg.Offering.CPUCores > 0 {
			cs.Set(capability.CapCPUCores, capability.TypeCompute, float64(msg.Offering.CPUCores), "cores", "declared")
		}
		if msg.Offering.CPUGHz > 0 {
			cs.Set(capability.CapCPUGHz, capability.TypeCompute, msg.Offering.CPUGHz, "GHz", "declared")
		}
		if msg.Offering.RAMGB > 0 {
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
	} else {
		// No Offering: derive capabilities from heartbeat usage fields
		if msg.RAMTotal > 0 {
			cs.Set(capability.CapRAMGB, capability.TypeMemory, msg.RAMTotal/1024.0, "GB", "inferred")
		}
		if msg.DiskTotal > 0 {
			cs.Set(capability.CapDiskGB, capability.TypeStorage, float64(msg.DiskTotal/1024), "GB", "inferred")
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
