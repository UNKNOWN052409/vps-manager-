# 🚀 ROUTING GUIDE — Studio → Your Network (JIDU6601)

## 🌐 Active Tunnel
```
Tunnel URL:  https://endorsed-overall-loans-drama.trycloudflare.com
Server IP:   54.146.203.34
WG PubKey:   /oyZyCNkxq5nCPTmVw4r4i0SO9PljTlTw/Mbvm6kOiI=
WG Port:     62292 (UDP)
```

### ⚡ Bandwidth Results
| Method | Speed | Notes |
|--------|-------|-------|
| Direct Studio | **110 Mbps** | 😮 Lightning Studio internet |
| Through HTTP proxy | **134 Mbps** | 🔥 Even faster via local proxy |
| Through cloudflared tunnel | **74 Mbps** | 🚀 Through AWS NAT to internet |
| Direct PC internet | ~30-100 Mbps | Jio AirFiber typical plan |

---

## Option A: Jio AirFiber Router (JIDU6601)

### 🔐 Router Access
```
URL:      https://192.168.31.1
Username: admin
Password: admin  (default — check router sticker if fails)
Model:    JIDU6601
Firmware: JUICEJFV-1.5.5
Backend:  Port 8080 (internal), 8443 (internal HTTPS)
```

### 🎯 Proxy Settings — Dekhna Kahan Hai

**Router UI mein login karo (`admin/admin`) aur in jagahon mein dekho:**

#### 1. Network → WAN Settings
```
Main Settings → Network → WAN Configuration
Look for: HTTP Proxy / Transparent Proxy / Web Proxy
If found, enter:
  Host: endorsed-overall-loans-drama.trycloudflare.com
  Port: 443
```

#### 2. Advanced → Proxy Settings
```
Advanced → Proxy / Security / Access Control
Look for: Web Proxy, HTTP Proxy, Transparent Proxy
```

#### 3. Security → Web Filter
```
Security → Web Filter / URL Filter
Sometimes proxy is hidden here
```

#### 4. Internet → Proxy
```
Internet / Connection → Proxy Settings
```

**❌ Agar Jio AirFiber mein Proxy option nahi hai** (bahut common hai — Jio firmware locked hai):
- Device-level proxy use karo (niche dekho)
- Ya GL.iNet travel router le lo (~₹4000)

### 📱 Device-Level Proxy (Fallback)

#### Windows 11
```
Settings → Network & Internet → Proxy
Manual proxy:
  Address: endorsed-overall-loans-drama.trycloudflare.com
  Port: 443
  ✅ Don't use proxy for local addresses
```

#### Android (per WiFi network)
```
Settings → WiFi → Long-press AirFiber-Sryz8w → Modify Network
Advanced Options → Proxy → Manual
  Hostname: endorsed-overall-loans-drama.trycloudflare.com
  Port: 443
```

#### iPhone/iPad
```
Settings → WiFi → AirFiber-Sryz8w (ⓘ icon)
HTTP Proxy → Configure Proxy → Manual
  Server: endorsed-overall-loans-drama.trycloudflare.com
  Port: 443
  Authentication: OFF
```

#### Linux
```bash
# System-wide HTTP proxy
export http_proxy="http://endorsed-overall-loans-drama.trycloudflare.com:443"
export https_proxy="http://endorsed-overall-loans-drama.trycloudflare.com:443"
```

---

## Option C: WireGuard VPN

### ⚠️ Problem
WireGuard uses **UDP**. Lightning Studio is behind **AWS NAT** (private IP 10.192.x.x).
Cloudflared tunnel forwards only HTTP/HTTPS (TCP).

### 💡 Solution: UDP-over-TCP Relay
The `studio-router` binary has a built-in UDP-over-TCP relay:
- **TCP listen:** `:51820` (on Studio)
- **UDP forward:** `127.0.0.1:51820` (to local WG)
- **Client connects via TCP** instead of UDP

### 📋 Client Configuration
```ini
[Interface]
PrivateKey = SCRtCvn/J3nnxHCp+qse6rjD+LekNccvdYM03GVYvms=
Address = 10.0.0.2/24
DNS = 1.1.1.1

[Peer]
PublicKey = /oyZyCNkxq5nCPTmVw4r4i0SO9PljTlTw/Mbvm6kOiI=
AllowedIPs = 0.0.0.0/0
Endpoint = 54.146.203.34:62292
PersistentKeepalive = 25
```

### 🔑 Generate Your Own Keys
```bash
# On your machine (Windows with wg, Linux, Mac):
wg genkey | tee client_private.txt | wg pubkey > client_public.txt
# Share client_public.txt — main server pe peer add kar dunga
```

---

## 🧠 KERNEL-LEVEL PERSISTENCE (Multi-VPS)

### 🏗️ Persistence Chain (4 Layers)

| Layer | Location | Survives | Mechanism |
|-------|----------|----------|-----------|
| 1 🟢 | `/home/zeus/.studio-router/` | Studio restart ✅ | Files in home directory |
| 2 🟢 | `/.lightning-init/init-zeus-home-dir/data/` | Fresh Studio create ✅ | Lightning init hook |
| 3 🟢 | `~/.profile` hook | Every login ✅ | Auto-start from bash profile |
| 4 🟢 | **bootstrap.sh** | **Everything** ✅ | Self-recovery if binary deleted |

### 🔄 Auto-Restore Sequence (On Every Boot)
```
1. Enable IP forwarding (sysctl)
2. Recreate WireGuard wg0 (10.0.0.1/24)
3. Reapply NAT masquerade (iptables)
4. Start SOCKS5 proxy on :1080
5. Start HTTP CONNECT proxy on :8080
6. Start UDP-over-TCP relay on :51820
7. Download + start cloudflared tunnel
8. Watchdog monitoring (30s interval)
```

### 🗄️ Multi-VPS Support
```
# EACH VPS ka apna config hota hai:
/studio-router/config-ip-10-192-11-182.json
/studio-router/wg_private-ip-10-192-11-182
/studio-router/wg_public-ip-10-192-11-182

# New VPS add karna:
./studio-router add-vps
```

### 🔄 Bootstrap Recovery (NEW — Ultimate Layer)
Agar **full VPS delete + recreate** bhi ho jaye:
1. `/.lightning-init/` hook run hota hai (fresh Studio pe bhi)
2. Hook calls `bootstrap.sh` from home dir (agar home dir persist kare)
3. Bootstrap checks binary, config, keys — missing hai to download/seach karta hai
4. Sab kuch apne aap restore!

---

## 🎯 Quick Reference

### Check Tunnel URL
```bash
HOME=/home/zeus ./bin/studio-router status
# or
cat ~/.studio-router/config.json | grep tunnel_url
```

### Check Proxy Working
```bash
# From Studio:
curl -s -x http://localhost:8080 ifconfig.me
# Returns: 54.146.203.34
```

### Manual Restart
```bash
pkill -f studio-router
cd ~/.studio-router
nohup ./bin/studio-router daemon &
```

### Add Another VPS
```bash
# On new VPS:
export HOME=/home/zeus
./bin/studio-router add-vps
```

### List All VPS
```bash
./bin/studio-router list
```

---

## 📊 Architecture
```
Lightning Studio (AWS, 110 Mbps)
  │
  ├── [wg0] WireGuard VPN (10.0.0.1/24, port 62292)
  ├── [1080] SOCKS5 proxy
  ├── [8080] HTTP CONNECT proxy
  │     └── cloudflared tunnel ──→ https://*.trycloudflare.com:443
  ├── [51820] UDP-over-TCP relay
  │
  ├── Laptop / PC (proxy set → Studio tunnel → internet)
  ├── Phone (proxy set → Studio tunnel → internet)
  └── WireGuard client (10.0.0.2 → 10.0.0.1 → NAT → internet)
```

### 💡 Key Insights
- **Jio AirFiber (JIDU6601)** backend runs on port 8080 with firmware `JUICEJFV-1.5.5`
- Router UI is React SPA (heavily obfuscated JS) — proxy settings likely locked by Jio
- **Best option:** Device-level proxy setup (2 min per device)
- **Ultimate setup:** WireGuard client for full VPN tunneling
- **Studio survive karta hai:** Binary ko kuch nahi hota — 4-layer persistence hai
