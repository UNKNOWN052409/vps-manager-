// Package wireguard contains the real laptop-wide VPN path for Fabric.
//
// It configures a Linux Cell as a WireGuard gateway when the Cell has root,
// WireGuard tooling, kernel support, and a routable UDP endpoint. This is not
// used for Modal/gVisor/notebook environments where those requirements are not
// available.
package wireguard

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net"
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
	// WireGuard private keys are Curve25519 scalars with clamping.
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
