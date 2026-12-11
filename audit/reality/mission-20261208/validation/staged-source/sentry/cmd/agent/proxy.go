// Proxy tunnel sessions — the ssh -D / full-tunnel data plane of the
// agent. Each session is a REAL TCP stream dialed from this VPS with
// net.Dial: the client sends target host/port via proxy_open, keystroke
// bytes flow as base64 proxy_input commands, and the target's responses
// stream back as proxy_output envelopes over the existing outbound WS.
//
// Security model (mirrors terminal.go): an unrestricted egress proxy
// would bypass SENTRY_EXEC_WHITELIST entirely, so proxy_open is refused
// whenever a whitelist is active. No whitelist (admin mode) → full
// tunneling capability.
package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/omega-vps/protocol"
)

// proxySession is one live proxied TCP stream.
type proxySession struct {
	coreID string
	conn   net.Conn
	done   chan struct{}
	mu     sync.Mutex
	closed bool
}

// agentProxies owns all proxy sessions of this agent.
type agentProxies struct {
	mu       sync.Mutex
	sessions map[string]*proxySession
	push     func(protocol.ProxySessionMsg) // wired to the WS by the agent
	nextID   int
}

func newAgentProxies(push func(protocol.ProxySessionMsg)) *agentProxies {
	return &agentProxies{
		sessions: make(map[string]*proxySession),
		push:     push,
	}
}

func (p *agentProxies) lookup(sid string) *proxySession {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sessions[sid]
}

func (p *agentProxies) remove(sid string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.sessions, sid)
}

// emit safely pushes one envelope (nil-push and post-close safe).
func (p *agentProxies) emit(msg protocol.ProxySessionMsg) {
	if p.push != nil {
		p.push(msg)
	}
}

// doProxyOpen dials the requested target with the VPS's own network stack
// — this is the honest egress point of the tunnel.
// Params: session_id (required), host (required), port (required),
// timeout_ms (optional, default 10s).
func (e *Executor) doProxyOpen(params map[string]string) protocol.CommandResult {
	if e.execWhitelist != nil {
		return protocol.CommandResult{
			Success: false,
			Output:  "proxy_open refused: SENTRY_EXEC_WHITELIST is active and an egress proxy would bypass it",
		}
	}
	if e.proxies == nil {
		e.proxies = newAgentProxies(e.proxyPush)
	}

	sid := params["session_id"]
	host := params["host"]
	portStr := params["port"]
	if sid == "" || host == "" || portStr == "" {
		return protocol.CommandResult{Success: false, Output: "proxy_open requires session_id, host, port"}
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("invalid port %q", portStr)}
	}

	e.proxies.mu.Lock()
	if _, exists := e.proxies.sessions[sid]; exists {
		e.proxies.mu.Unlock()
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("proxy session %s already open", sid)}
	}
	e.proxies.nextID++
	e.proxies.mu.Unlock()

	timeout := 10 * time.Second
	if ms := atoiDefault(params["timeout_ms"], 0); ms > 0 {
		timeout = time.Duration(ms) * time.Millisecond
	}

	// REAL dial: the VPS's IP, bandwidth, and TCP stack carry the stream.
	// The kernel_tune profile applied at boot tunes exactly this stack.
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, portStr), timeout)
	if err != nil {
		// Surface the dial failure to the client honestly (SOCKS5 maps it
		// to a general failure; the message carries the reason).
		e.proxies.emit(protocol.ProxySessionMsg{SessionID: sid, Err: fmt.Sprintf("dial %s:%d: %v", host, port, err)})
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("dial %s:%d: %v", host, port, err)}
	}

	ps := &proxySession{
		coreID: sid,
		conn:   conn,
		done:   make(chan struct{}),
	}
	e.proxies.mu.Lock()
	e.proxies.sessions[sid] = ps
	e.proxies.mu.Unlock()

	// Read pump: target → client as proxy_output envelopes.
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("[Proxy] panic in read pump", "session", sid, "panic", r)
			}
		}()
		buf := make([]byte, 32*1024)
		for {
			n, rerr := conn.Read(buf)
			if n > 0 {
				e.proxies.emit(protocol.ProxySessionMsg{
					SessionID: sid,
					Data:      base64.StdEncoding.EncodeToString(buf[:n]),
				})
			}
			ps.mu.Lock()
			closed := ps.closed
			ps.mu.Unlock()
			if closed {
				return
			}
			if rerr != nil {
				if rerr != io.EOF {
					e.proxies.emit(protocol.ProxySessionMsg{SessionID: sid, Err: rerr.Error()})
				}
				e.proxies.emit(protocol.ProxySessionMsg{SessionID: sid, EOF: true})
				e.doProxyCloseQuiet(sid)
				return
			}
		}
	}()

	slog.Info("[Proxy] session opened", "session", sid, "target", net.JoinHostPort(host, portStr))
	return protocol.CommandResult{Success: true, Output: fmt.Sprintf("proxy %s -> %s", sid, net.JoinHostPort(host, portStr))}
}

// doProxyInput writes base64 client bytes into the proxied stream.
func (e *Executor) doProxyInput(params map[string]string) protocol.CommandResult {
	if e.proxies == nil {
		return protocol.CommandResult{Success: false, Output: "unknown proxy session"}
	}
	ps := e.proxies.lookup(params["session_id"])
	if ps == nil {
		return protocol.CommandResult{Success: false, Output: "unknown proxy session"}
	}
	raw, err := base64.StdEncoding.DecodeString(params["data"])
	if err != nil {
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("bad base64 data: %v", err)}
	}
	// A stalled target must not wedge the executor's dispatch goroutine.
	ps.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if _, err := ps.conn.Write(raw); err != nil {
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("write: %v", err)}
	}
	ps.conn.SetWriteDeadline(time.Time{})
	return protocol.CommandResult{Success: true}
}

// doProxyClose tears down one session.
func (e *Executor) doProxyClose(params map[string]string) protocol.CommandResult {
	if e.proxies == nil {
		return protocol.CommandResult{Success: false, Output: "unknown proxy session"}
	}
	sid := params["session_id"]
	ok := e.doProxyCloseQuiet(sid)
	if !ok {
		return protocol.CommandResult{Success: false, Output: "unknown proxy session"}
	}
	return protocol.CommandResult{Success: true}
}

// doProxyCloseQuiet closes and reaps; reports whether the session existed.
func (e *Executor) doProxyCloseQuiet(sid string) bool {
	e.proxies.mu.Lock()
	ps, ok := e.proxies.sessions[sid]
	delete(e.proxies.sessions, sid)
	e.proxies.mu.Unlock()
	if !ok {
		return false
	}
	ps.mu.Lock()
	ps.closed = true
	ps.mu.Unlock()
	ps.conn.Close() // unblocks the read pump
	close(ps.done)
	slog.Info("[Proxy] session closed", "session", sid)
	return true
}

// doKernelTune applies the tunnel-optimization sysctl profile with REAL
// /proc/sys writes and per-item honest results. Permission failures carry
// the exact sudo line so a root operator can apply them in one paste.
func (e *Executor) doKernelTune(params map[string]string) protocol.CommandResult {
	profile := params["profile"]
	if profile == "" {
		profile = "tunnel"
	}
	items := kernelTuneProfile(profile)
	report := protocol.KernelTuneReport{Profile: profile, Items: make([]protocol.KernelTuneItem, 0, len(items))}
	for _, it := range items {
		item := protocol.KernelTuneItem{Key: it.key, Value: it.value}
		cur, err := readSysctl(it.key)
		if err == nil && cur == it.value {
			item.Applied = true
			item.SudoLine = "" // already correct
		} else if err := writeSysctl(it.key, it.value); err != nil {
			item.Applied = false
			item.Error = err.Error()
			item.SudoLine = fmt.Sprintf("sudo sysctl -w %s=%s", it.key, it.value)
			report.Failed++
		} else {
			item.Applied = true
			slog.Info("[KernelTune] applied", "key", it.key, "value", it.value)
			report.Applied++
		}
		report.Items = append(report.Items, item)
	}
	out, err := json.Marshal(report)
	if err != nil {
		return protocol.CommandResult{Success: false, Output: fmt.Sprintf("marshal report: %v", err)}
	}
	return protocol.CommandResult{Success: report.Failed == 0, Output: string(out)}
}

// kernelTuneItem is one sysctl knob with its target value.
type kernelTuneItem struct {
	key   string
	value string
}

// kernelTuneProfile returns the knob set for a named profile. The tunnel
// profile maximizes BDP for long mesh paths (BBR + fq, fat buffers,
// fastopen, MTU probing) — the exact knobs a relay VPS needs for max
// tunnel throughput.
func kernelTuneProfile(profile string) []kernelTuneItem {
	switch profile {
	case "tunnel", "":
		return []kernelTuneItem{
			{"net.ipv4.tcp_congestion_control", "bbr"},
			{"net.core.default_qdisc", "fq"},
			{"net.core.rmem_max", "16777216"},
			{"net.core.wmem_max", "16777216"},
			{"net.ipv4.tcp_rmem", "4096 87380 16777216"},
			{"net.ipv4.tcp_wmem", "4096 65536 16777216"},
			{"net.ipv4.tcp_fastopen", "3"},
			{"net.ipv4.tcp_mtu_probing", "1"},
			{"net.ipv4.tcp_notsent_lowat", "131072"},
			{"net.core.netdev_max_backlog", "16384"},
			{"net.core.somaxconn", "4096"},
		}
	default:
		return nil
	}
}

// readSysctl reads the current value of a /proc/sys key ("net.ipv4.tcp_fastopen"
// → /proc/sys/net/ipv4/tcp_fastopen).
func readSysctl(key string) (string, error) {
	b, err := os.ReadFile(sysctlPath(key))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// writeSysctl performs a real write; every failure mode is surfaced.
func writeSysctl(key, value string) error {
	return os.WriteFile(sysctlPath(key), []byte(value), 0o644)
}

func sysctlPath(key string) string {
	return "/proc/sys/" + strings.ReplaceAll(key, ".", "/")
}
