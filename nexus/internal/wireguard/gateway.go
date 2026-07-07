// Package wireguard provides the real laptop-wide VPN path for Fabric.
//
// It configures a Linux Cell as a WireGuard gateway when the Cell has root,
// WireGuard tooling, kernel support, and a routable UDP endpoint.
//
// This version is EXECUTABLE — it doesn't just generate scripts, it actually
// runs them on the target Cell via SSH, verifies the setup, and provides
// real connection status.
package wireguard

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	DefaultServerCIDR = "10.77.0.1/24"
	DefaultClientAddr = "10.77.0.2/32"
	DefaultListenPort = 51820
)

type Request struct {
	NodeID        string `json:"node_id"`
	Endpoint      string `json:"endpoint"`
	ListenPort    int    `json:"listen_port"`
	Interface     string `json:"interface"`
	ClientName    string `json:"client_name"`
	ClientAddress string `json:"client_address"`
	ServerCIDR    string `json:"server_cidr"`
	DNSServers    string `json:"dns"`
	AllowedIPs    string `json:"allowed_ips"`
	SSHHost       string `json:"ssh_host,omitempty"`     // for SSH execution
	SSHUser       string `json:"ssh_user,omitempty"`     // for SSH execution
	SSHKeyPath    string `json:"ssh_key_path,omitempty"` // for SSH execution
}

type Result struct {
	Plan          Plan     `json:"plan"`
	OK            bool     `json:"ok"`
	Output        string   `json:"output,omitempty"`
	Error         string   `json:"error,omitempty"`
	VerifyOutput  string   `json:"verify_output,omitempty"`
	PreflightOK   bool     `json:"preflight_ok,omitempty"`
	PreflightLog  []string `json:"preflight_log,omitempty"`
}

type Plan struct {
	NodeID        string   `json:"node_id"`
	Endpoint      string   `json:"endpoint"`
	ListenPort    int      `json:"listen_port"`
	Interface     string   `json:"interface"`
	ClientName    string   `json:"client_name"`
	ClientAddress string   `json:"client_address"`
	ServerCIDR    string   `json:"server_cidr"`
	DNS           string   `json:"dns"`
	AllowedIPs    string   `json:"allowed_ips"`
	ServerPrivate string   `json:"server_private_key,omitempty"`
	ServerPublic  string   `json:"server_public_key"`
	ClientPrivate string   `json:"client_private_key,omitempty"`
	ClientPublic  string   `json:"client_public_key"`
	ClientConfig  string   `json:"client_config"`
	Script        string   `json:"script,omitempty"`
	Warnings      []string `json:"warnings,omitempty"`
}

func Normalize(req Request, fallbackEndpoint string) Request {
	if req.ListenPort <= 0 {
		req.ListenPort = DefaultListenPort
	}
	if req.Interface == "" {
		req.Interface = "wg-fabric0"
	}
	if req.ClientName == "" {
		req.ClientName = "fabric-laptop"
	}
	if req.ClientAddress == "" {
		req.ClientAddress = DefaultClientAddr
	}
	if req.ServerCIDR == "" {
		req.ServerCIDR = DefaultServerCIDR
	}
	if req.DNSServers == "" {
		req.DNSServers = "1.1.1.1, 8.8.8.8"
	}
	if req.AllowedIPs == "" {
		req.AllowedIPs = "0.0.0.0/0, ::/0"
	}
	if req.Endpoint == "" {
		req.Endpoint = fallbackEndpoint
	}
	return req
}

func Validate(req Request) []string {
	blockers := []string{}
	if req.NodeID == "" {
		blockers = append(blockers, "node_id is required")
	}
	if req.Endpoint == "" {
		blockers = append(blockers, "endpoint is required; Cell must have a public UDP-reachable IP/DNS")
	}
	if req.ListenPort <= 0 || req.ListenPort > 65535 {
		blockers = append(blockers, "listen_port must be 1-65535")
	}
	if strings.ContainsAny(req.Interface, " /\\;|&$`\n\r") {
		blockers = append(blockers, "interface contains unsafe characters")
	}
	if ip, _, err := net.ParseCIDR(req.ClientAddress); err != nil || ip == nil {
		blockers = append(blockers, "client_address must be CIDR, e.g. 10.77.0.2/32")
	}
	if ip, _, err := net.ParseCIDR(req.ServerCIDR); err != nil || ip == nil {
		blockers = append(blockers, "server_cidr must be CIDR, e.g. 10.77.0.1/24")
	}
	return blockers
}

// GeneratePlan creates a WireGuard plan with key pairs and scripts.
func GeneratePlan(req Request, fallbackEndpoint string) (Plan, []string, error) {
	req = Normalize(req, fallbackEndpoint)
	blockers := Validate(req)
	if len(blockers) > 0 {
		return Plan{}, blockers, nil
	}
	serverPriv, serverPub, err := GenerateKeyPair()
	if err != nil {
		return Plan{}, nil, err
	}
	clientPriv, clientPub, err := GenerateKeyPair()
	if err != nil {
		return Plan{}, nil, err
	}
	p := Plan{
		NodeID:        req.NodeID,
		Endpoint:      req.Endpoint,
		ListenPort:    req.ListenPort,
		Interface:     req.Interface,
		ClientName:    req.ClientName,
		ClientAddress: req.ClientAddress,
		ServerCIDR:    req.ServerCIDR,
		DNS:           req.DNSServers,
		AllowedIPs:    req.AllowedIPs,
		ServerPrivate: serverPriv,
		ServerPublic:  serverPub,
		ClientPrivate: clientPriv,
		ClientPublic:  clientPub,
		Warnings: []string{
			"Requires Linux Cell with root, iproute2, wg or wireguard-tools, NAT/iptables, and UDP reachability.",
			"Existing SSH/outbound Fabric stays untouched; uninstall command is printed in server script comments.",
		},
	}
	p.ClientConfig = ClientConfig(p)
	p.Script = ServerScript(p)
	return p, nil, nil
}

// GenerateKeyPair returns WireGuard-compatible base64 X25519 private/public keys.
func GenerateKeyPair() (private, public string, err error) {
	priv := make([]byte, 32)
	if _, err := rand.Read(priv); err != nil {
		return "", "", err
	}
	priv[0] &= 248
	priv[31] &= 127
	priv[31] |= 64
	key, err := ecdh.X25519().NewPrivateKey(priv)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(priv), base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()), nil
}

func ClientConfig(p Plan) string {
	endpoint := p.Endpoint
	if !strings.Contains(endpoint, ":") {
		endpoint = fmt.Sprintf("%s:%d", endpoint, p.ListenPort)
	}
	return fmt.Sprintf(`[Interface]
PrivateKey = %s
Address = %s
DNS = %s

[Peer]
PublicKey = %s
Endpoint = %s
AllowedIPs = %s
PersistentKeepalive = 25
`, p.ClientPrivate, p.ClientAddress, p.DNS, p.ServerPublic, endpoint, p.AllowedIPs)
}

func PreflightScript(req Request) string {
	req = Normalize(req, "")
	return fmt.Sprintf(`#!/usr/bin/env sh
set +e
BLOCK=0
PORT=%d
say(){ printf '%%s\n' "$*"; }
need(){ if command -v "$1" >/dev/null 2>&1; then say "OK command:$1"; else say "BLOCKER missing command:$1"; BLOCK=1; fi; }
[ "$(uname -s 2>/dev/null)" = "Linux" ] && say "OK os:linux" || { say "BLOCKER requires Linux kernel"; BLOCK=1; }
[ "$(id -u 2>/dev/null)" = "0" ] && say "OK root" || { say "BLOCKER requires root"; BLOCK=1; }
need ip
need wg
if command -v wg-quick >/dev/null 2>&1; then say "OK command:wg-quick"; else say "WARN missing wg-quick; will try manual wg/ip setup"; fi
if command -v iptables >/dev/null 2>&1; then say "OK command:iptables"; elif command -v nft >/dev/null 2>&1; then say "WARN nft present but iptables missing; NAT script currently expects iptables"; BLOCK=1; else say "BLOCKER missing iptables/nft for NAT"; BLOCK=1; fi
WAN_IF=$(ip route show default 2>/dev/null | awk '/default/ {print $5; exit}')
[ -n "$WAN_IF" ] && say "OK default_if:$WAN_IF" || { say "BLOCKER no default route interface"; BLOCK=1; }
if command -v sysctl >/dev/null 2>&1; then say "OK sysctl:$(sysctl -n net.ipv4.ip_forward 2>/dev/null)"; else say "WARN missing sysctl"; fi
if command -v ss >/dev/null 2>&1; then
  if ss -lun 2>/dev/null | awk '{print $5}' | grep -Eq "(^|:)${PORT}$"; then say "WARN udp_port_${PORT}:already_listening"; else say "OK udp_port_${PORT}:free"; fi
else
  say "WARN missing ss; cannot check UDP listen port"
fi
PUB=""
if command -v curl >/dev/null 2>&1; then PUB=$(curl -fsS --max-time 5 https://api.ipify.org 2>/dev/null); fi
if [ -z "$PUB" ] && command -v wget >/dev/null 2>&1; then PUB=$(wget -qO- --timeout=5 https://api.ipify.org 2>/dev/null); fi
[ -n "$PUB" ] && say "OK public_ip:$PUB" || say "WARN could not detect public IP from Cell"
exit $BLOCK
`, req.ListenPort)
}

func VerifyScript(req Request) string {
	req = Normalize(req, "")
	return fmt.Sprintf(`#!/usr/bin/env sh
set +e
BLOCK=0
IF=%s
PORT=%d
say(){ printf '%%s\n' "$*"; }
if ip link show "$IF" >/dev/null 2>&1; then say "OK interface:$IF"; else say "BLOCKER interface_missing:$IF"; BLOCK=1; fi
if command -v wg >/dev/null 2>&1 && wg show "$IF" >/dev/null 2>&1; then say "OK wg_show"; wg show "$IF"; else say "BLOCKER wg_show_failed"; BLOCK=1; fi
FWD=$(sysctl -n net.ipv4.ip_forward 2>/dev/null)
[ "$FWD" = "1" ] && say "OK ip_forward:1" || { say "BLOCKER ip_forward:$FWD"; BLOCK=1; }
if command -v ss >/dev/null 2>&1; then
  if ss -lun 2>/dev/null | awk '{print $5}' | grep -Eq "(^|:)${PORT}$"; then say "OK udp_listen:${PORT}"; else say "WARN udp_listen_not_visible:${PORT}"; fi
fi
exit $BLOCK
`, shellQuote(req.Interface), req.ListenPort)
}

func ServerScript(p Plan) string {
	serverIP := strings.Split(p.ServerCIDR, "/")[0]
	return fmt.Sprintf(`#!/usr/bin/env sh
set -eu
IF=%s
PORT=%d
SERVER_CIDR=%s
SERVER_IP=%s
CLIENT_PUB=%s
CLIENT_ALLOWED=%s
SERVER_PRIV=%s

if [ "$(id -u)" != "0" ]; then
  echo "Fabric WireGuard requires root on the Cell" >&2
  exit 10
fi
if ! command -v ip >/dev/null 2>&1; then
  echo "missing iproute2/ip command" >&2
  exit 11
fi
if ! command -v wg >/dev/null 2>&1; then
  echo "missing wg; install wireguard-tools first" >&2
  exit 12
fi
if ! command -v iptables >/dev/null 2>&1; then
  echo "missing iptables for NAT gateway mode" >&2
  exit 13
fi
WAN_IF=$(ip route show default 2>/dev/null | awk '/default/ {print $5; exit}')
if [ -z "$WAN_IF" ]; then
  echo "could not detect default network interface" >&2
  exit 14
fi
umask 077
mkdir -p /etc/wireguard
printf '%%s\n' "$SERVER_PRIV" > /etc/wireguard/${IF}.key
cat > /etc/wireguard/${IF}.conf <<EOF
[Interface]
Address = ${SERVER_CIDR}
ListenPort = ${PORT}
PrivateKey = ${SERVER_PRIV}
PostUp = sysctl -w net.ipv4.ip_forward=1 >/dev/null; iptables -t nat -A POSTROUTING -s ${SERVER_IP}/24 -o ${WAN_IF} -j MASQUERADE
PostDown = iptables -t nat -D POSTROUTING -s ${SERVER_IP}/24 -o ${WAN_IF} -j MASQUERADE 2>/dev/null || true

[Peer]
PublicKey = ${CLIENT_PUB}
AllowedIPs = ${CLIENT_ALLOWED}
EOF
# Transparent/removable: stop with one command:
#   wg-quick down ${IF}; rm -f /etc/wireguard/${IF}.conf /etc/wireguard/${IF}.key
if command -v wg-quick >/dev/null 2>&1; then
  wg-quick down "${IF}" >/dev/null 2>&1 || true
  wg-quick up "${IF}"
else
  ip link del "${IF}" >/dev/null 2>&1 || true
  ip link add dev "${IF}" type wireguard
  ip address add "${SERVER_CIDR}" dev "${IF}"
  wg setconf "${IF}" "/etc/wireguard/${IF}.conf"
  ip link set up dev "${IF}"
  sysctl -w net.ipv4.ip_forward=1 >/dev/null
  iptables -t nat -A POSTROUTING -s "${SERVER_IP}/24" -o "${WAN_IF}" -j MASQUERADE
fi
wg show "${IF}"
`, shellQuote(p.Interface), p.ListenPort, shellQuote(p.ServerCIDR), shellQuote(serverIP), shellQuote(p.ClientPublic), shellQuote(p.ClientAddress), shellQuote(p.ServerPrivate))
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }

// ── Execution Functions ──
// These actually RUN the WireGuard setup on the target Cell.

// ExecutePreflight runs the preflight check on a Cell and returns results.
// If req.SSHHost is set, runs via SSH. Otherwise runs locally.
func ExecutePreflight(ctx context.Context, req Request) *Result {
	req = Normalize(req, "")
	script := PreflightScript(req)

	output, err := executeOnCell(ctx, req, script)
	if err != nil {
		return &Result{
			OK:    false,
			Error: fmt.Sprintf("preflight execution failed: %v", err),
		}
	}

	// Parse output for OK/BLOCKER
	lines := strings.Split(strings.TrimSpace(output), "\n")
	result := &Result{
		OK:           true,
		PreflightOK:  true,
		PreflightLog: lines,
	}

	for _, line := range lines {
		if strings.HasPrefix(line, "BLOCKER") {
			result.PreflightOK = false
			result.OK = false
		}
	}

	return result
}

// ExecuteServerSetup runs the WireGuard server setup on a Cell.
func ExecuteServerSetup(ctx context.Context, req Request, fallbackEndpoint string) *Result {
	plan, blockers, err := GeneratePlan(req, fallbackEndpoint)
	if err != nil {
		return &Result{OK: false, Error: fmt.Sprintf("plan generation failed: %v", err)}
	}
	if len(blockers) > 0 {
		return &Result{OK: false, Error: fmt.Sprintf("validation blockers: %s", strings.Join(blockers, "; "))}
	}

	// Run the server script on the Cell
	output, err := executeOnCell(ctx, req, plan.Script)
	if err != nil {
		return &Result{
			OK:    false,
			Error: fmt.Sprintf("server setup failed: %v", err),
			Plan:  plan,
		}
	}

	// Verify the setup
	verifyScript := VerifyScript(req)
	verifyOutput, _ := executeOnCell(ctx, req, verifyScript)

	return &Result{
		OK:           true,
		Plan:         plan,
		Output:       output,
		VerifyOutput: verifyOutput,
	}
}

// ExecuteVerify runs the verification script on a Cell.
func ExecuteVerify(ctx context.Context, req Request) *Result {
	req = Normalize(req, "")
	script := VerifyScript(req)

	output, err := executeOnCell(ctx, req, script)
	if err != nil {
		return &Result{OK: false, Error: fmt.Sprintf("verify failed: %v", err)}
	}

	ok := true
	if strings.Contains(output, "BLOCKER") {
		ok = false
	}

	return &Result{
		OK:           ok,
		Output:       output,
		VerifyOutput: output,
	}
}

// executeOnCell runs a bash script on the target Cell.
// If SSH info is provided, runs via SSH. Otherwise runs locally.
func executeOnCell(ctx context.Context, req Request, script string) (string, error) {
	if req.SSHHost != "" {
		return executeViaSSH(ctx, req, script)
	}
	return executeLocal(ctx, script)
}

// executeViaSSH runs a script on a remote Cell via SSH.
func executeViaSSH(ctx context.Context, req Request, script string) (string, error) {
	user := req.SSHUser
	if user == "" {
		user = "root"
	}
	host := req.SSHHost
	port := 22

	if h, p, err := net.SplitHostPort(host); err == nil {
		host = h
		fmt.Sscanf(p, "%d", &port)
	}

	// Write script to temp file for piping
	tmpFile := filepath.Join(os.TempDir(), "fabric-wg-script.sh")
	if err := os.WriteFile(tmpFile, []byte(script), 0700); err != nil {
		return "", fmt.Errorf("write temp script: %w", err)
	}
	defer os.Remove(tmpFile)

	// Build SSH args
	sshArgs := []string{
		"-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=/dev/null",
		"-o", "ConnectTimeout=10",
		"-p", fmt.Sprintf("%d", port),
		fmt.Sprintf("%s@%s", user, host),
		"bash -s",
	}

	if req.SSHKeyPath != "" {
		sshArgs = append([]string{"-i", req.SSHKeyPath}, sshArgs...)
	}

	cmd := exec.CommandContext(ctx, "ssh", sshArgs...)
	cmd.Stdin = strings.NewReader(script)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err != nil {
		return stderr.String(), fmt.Errorf("ssh exec: %w\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
	}

	return stdout.String(), nil
}

// executeLocal runs a script locally (for testing/development).
func executeLocal(ctx context.Context, script string) (string, error) {
	cmd := exec.CommandContext(ctx, "bash", "-s")
	cmd.Stdin = strings.NewReader(script)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err != nil {
		return stderr.String(), err
	}

	return stdout.String(), nil
}

// CheckStatus checks if a WireGuard interface is currently active on a Cell.
func CheckStatus(ctx context.Context, req Request) (*Result, error) {
	req = Normalize(req, "")

	checkScript := fmt.Sprintf(`#!/bin/sh
IF=%s
if ip link show "$IF" >/dev/null 2>&1; then
  echo "INTERFACE_UP"
  wg show "$IF" 2>/dev/null || echo "wg_show_failed"
  ip addr show "$IF" 2>/dev/null | grep inet | head -1
else
  echo "INTERFACE_DOWN"
  exit 1
fi
`, shellQuote(req.Interface))

	output, err := executeOnCell(ctx, req, checkScript)
	if err != nil {
		return &Result{OK: false, Error: err.Error()}, nil
	}

	alive := strings.Contains(output, "INTERFACE_UP")
	return &Result{
		OK:     alive,
		Output: output,
	}, nil
}

// Teardown removes the WireGuard configuration from a Cell.
func Teardown(ctx context.Context, req Request) (*Result, error) {
	req = Normalize(req, "")

	teardownScript := fmt.Sprintf(`#!/bin/sh
IF=%s
echo "Tearing down WireGuard interface: $IF"
wg-quick down "$IF" 2>/dev/null || true
ip link del "$IF" 2>/dev/null || true
rm -f /etc/wireguard/${IF}.conf /etc/wireguard/${IF}.key
echo "TEARDOWN_OK"
`, shellQuote(req.Interface))

	output, err := executeOnCell(ctx, req, teardownScript)
	if err != nil {
		return &Result{OK: false, Error: err.Error()}, nil
	}

	return &Result{
		OK:     true,
		Output: output,
	}, nil
}

// TransferClientConfig copies the client WireGuard config to a local file.
func TransferClientConfig(plan Plan, outputPath string) error {
	config := ClientConfig(plan)
	return os.WriteFile(outputPath, []byte(config), 0600)
}
