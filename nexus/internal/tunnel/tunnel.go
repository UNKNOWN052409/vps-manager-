// Package tunnel exposes the Nexus publicly via Cloudflare Tunnel, ngrok, Serveo,
// Nginx reverse proxy, or Tailscale.
// URLs are permanent when configured with a reserved domain.
package tunnel

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Type of tunnel provider.
type Type int

const (
	TunnelNone Type = iota
	TunnelCloudflare
	TunnelNgrok
	TunnelServeo
	TunnelNginx
	TunnelTailscale
)

func (t Type) String() string {
	switch t {
	case TunnelCloudflare:
		return "cloudflare"
	case TunnelNgrok:
		return "ngrok"
	case TunnelServeo:
		return "serveo"
	case TunnelNginx:
		return "nginx"
	case TunnelTailscale:
		return "tailscale"
	default:
		return "none"
	}
}

// Tunnel manages a public tunnel to the Nexus.
type Tunnel struct {
	typ       Type
	localPort int
	domain    string
	token     string
	publicURL string
	cmd       *exec.Cmd
	mu        sync.RWMutex
	cancel    context.CancelFunc
}

// New creates a tunnel but does not start it.
func New(typ Type, localPort int, domain, token string) *Tunnel {
	return &Tunnel{
		typ:       typ,
		localPort: localPort,
		domain:    domain,
		token:     token,
	}
}

// Start launches the tunnel. Blocks until it's ready or ctx is cancelled.
func (t *Tunnel) Start(ctx context.Context) error {
	ctx, t.cancel = context.WithCancel(ctx)
	switch t.typ {
	case TunnelCloudflare:
		return t.startCloudflare(ctx)
	case TunnelNgrok:
		return t.startNgrok(ctx)
	case TunnelServeo:
		return t.startServeo(ctx)
	case TunnelNginx:
		return t.startNginx(ctx)
	case TunnelTailscale:
		return t.startTailscale(ctx)
	default:
		return fmt.Errorf("no tunnel configured")
	}
}

// Stop terminates the tunnel process.
func (t *Tunnel) Stop() {
	if t.cancel != nil {
		t.cancel()
	}
	if t.cmd != nil && t.cmd.Process != nil {
		t.cmd.Process.Kill()
	}
}

// PublicURL returns the tunnel's public address (set once ready).
func (t *Tunnel) PublicURL() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.publicURL
}

// WaitForURL blocks until the tunnel URL is available or ctx is done.
func (t *Tunnel) WaitForURL(ctx context.Context, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if url := t.PublicURL(); url != "" {
			return url, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return "", fmt.Errorf("tunnel URL not ready within %v", timeout)
}

// ── Cloudflare Tunnel ──

func (t *Tunnel) startCloudflare(ctx context.Context) error {
	args := []string{"tunnel", "--url", fmt.Sprintf("http://localhost:%d", t.localPort)}
	if t.domain != "" {
		args = append(args, "--hostname", t.domain)
		log.Printf("[Tunnel] Cloudflare → %s (permanent)", t.domain)
	}

	cmd := exec.CommandContext(ctx, "cloudflared", args...)
	t.cmd = cmd

	// SECURITY: Use TUNNEL_TOKEN env var instead of --token CLI arg to prevent
	// the token from being visible in `ps aux`. Inherit parent env plus token.
	if t.token != "" {
		cmd.Env = append(os.Environ(), "TUNNEL_TOKEN="+t.token)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("cloudflared pipe: %w", err)
	}
	cmd.Stderr = cmd.Stdout

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("cloudflared start: %w", err)
	}

	go t.readStdout(stdout, parseCloudflareLine)
	return nil
}

func parseCloudflareLine(line string) string {
	if strings.Contains(line, "https://") && strings.Contains(line, ".trycloudflare.com") {
		for _, word := range strings.Fields(line) {
			if strings.HasPrefix(word, "https://") {
				return strings.TrimRight(word, ".,;:!")
			}
		}
	}
	return ""
}

// ── Ngrok Tunnel ──

func (t *Tunnel) startNgrok(ctx context.Context) error {
	args := []string{"http", fmt.Sprintf("%d", t.localPort), "--log=stdout"}
	if t.domain != "" {
		args = append(args, "--domain", t.domain)
		log.Printf("[Tunnel] ngrok → %s (permanent)", t.domain)
	}

	cmd := exec.CommandContext(ctx, "ngrok", args...)
	t.cmd = cmd

	// SECURITY: Use NGROK_AUTHTOKEN env var instead of --authtoken CLI arg to prevent
	// the token from being visible in `ps aux`. Inherit parent env plus token.
	if t.token != "" {
		cmd.Env = append(os.Environ(), "NGROK_AUTHTOKEN="+t.token)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("ngrok pipe: %w", err)
	}
	cmd.Stderr = cmd.Stdout

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("ngrok start: %w", err)
	}

	go t.readStdout(stdout, parseNgrokLine)
	return nil
}

func parseNgrokLine(line string) string {
	if strings.Contains(line, "url=") {
		parts := strings.Split(line, "url=")
		if len(parts) > 1 {
			return strings.TrimSpace(parts[1])
		}
	}
	return ""
}

// ── Serveo Tunnel ──

func (t *Tunnel) startServeo(ctx context.Context) error {
	args := []string{
		"-o", "StrictHostKeyChecking=no",
		"-o", "ServerAliveInterval=60",
		"-o", "ServerAliveCountMax=3",
		"-R", fmt.Sprintf("80:localhost:%d", t.localPort),
		"serveo.net",
	}
	if t.domain != "" {
		// Custom subdomain requested
		// serveo: ssh -R <subdomain>:80:localhost:PORT serveo.net
		args[5] = fmt.Sprintf("%s:80:localhost:%d", t.domain, t.localPort)
		log.Printf("[Tunnel] Serveo → https://%s (custom subdomain)", t.domain)
	} else {
		log.Printf("[Tunnel] Serveo → random subdomain (use -R <name>:80:... to fix)")
	}

	cmd := exec.CommandContext(ctx, "ssh", args...)
	t.cmd = cmd

	// Capture stderr (serveo prints URL to stderr)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("serveo stderr pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("serveo stdout pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("serveo start: %w", err)
	}

	// Serveo prints the URL to stderr
	go t.readStdout(stderr, parseServeoLine)
	go t.readStdout(stdout, parseServeoLine)
	return nil
}

func parseServeoLine(line string) string {
	// Serveo outputs: "Forwarding HTTP traffic from https://xxxx.serveo.net"
	// or: "Forwarding HTTP traffic from https://subdomain.serveo.net"
	if strings.Contains(line, "Forwarding HTTP traffic from https://") {
		for _, word := range strings.Fields(line) {
			if strings.HasPrefix(word, "https://") && strings.Contains(word, "serveo.net") {
				return strings.TrimRight(word, ".,;:!")
			}
		}
	}
	return ""
}

// ── Nginx Reverse Proxy Tunnel ──

func (t *Tunnel) startNginx(ctx context.Context) error {
	if t.domain == "" {
		return fmt.Errorf("nginx tunnel requires TUNNEL_DOMAIN (server_name)")
	}

	// Generate nginx site config
	siteConfig := fmt.Sprintf(`server {
    listen 80;
    listen [::]:80;
    server_name %s;

    location / {
        proxy_pass http://127.0.0.1:%d;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_read_timeout 86400s;
        proxy_send_timeout 86400s;
    }

    # WebSocket support for VNC and other WS endpoints
    location /ws {
        proxy_pass http://127.0.0.1:%d;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_read_timeout 86400s;
    }
}
`, t.domain, t.localPort, t.localPort)

	// Determine config path
	sitesDir := "/etc/nginx/sites-available"
	enabledDir := "/etc/nginx/sites-enabled"
	configName := fmt.Sprintf("nexus-%s", t.domain)

	// Allow override via env
	if d := os.Getenv("NGINX_SITES_DIR"); d != "" {
		sitesDir = d
		enabledDir = d // if custom dir, assume we write directly
	}
	if d := os.Getenv("NGINX_ENABLED_DIR"); d != "" {
		enabledDir = d
	}

	configPath := filepath.Join(sitesDir, configName)
	enabledPath := filepath.Join(enabledDir, configName)

	// Write config
	if err := os.MkdirAll(sitesDir, 0755); err != nil {
		return fmt.Errorf("nginx mkdir sites-available: %w", err)
	}
	if err := os.WriteFile(configPath, []byte(siteConfig), 0644); err != nil {
		return fmt.Errorf("nginx write config: %w", err)
	}
	log.Printf("[Tunnel] Nginx config written: %s", configPath)

	// Create symlink if sites-enabled is different
	if enabledDir != sitesDir {
		os.MkdirAll(enabledDir, 0755)
		_ = os.Remove(enabledPath) // remove old symlink
		if err := os.Symlink(configPath, enabledPath); err != nil {
			// If symlink fails (e.g. Windows), try copy
			if err2 := os.WriteFile(enabledPath, []byte(siteConfig), 0644); err2 != nil {
				return fmt.Errorf("nginx enable config: %w (symlink: %v)", err2, err)
			}
		}
	}

	// Test nginx config
	if err := exec.CommandContext(ctx, "nginx", "-t").Run(); err != nil {
		return fmt.Errorf("nginx config test failed: %w", err)
	}
	log.Printf("[Tunnel] Nginx config test passed")

	// Reload nginx
	if err := exec.CommandContext(ctx, "nginx", "-s", "reload").Run(); err != nil {
		// Try systemctl as fallback
		if err2 := exec.CommandContext(ctx, "systemctl", "reload", "nginx").Run(); err2 != nil {
			return fmt.Errorf("nginx reload failed (tried -s reload and systemctl): %w / %v", err, err2)
		}
	}

	publicURL := fmt.Sprintf("https://%s", t.domain)
	t.mu.Lock()
	t.publicURL = publicURL
	t.mu.Unlock()
	log.Printf("[Tunnel] Nginx → %s", publicURL)

	// Wait for context cancellation then clean up
	<-ctx.Done()
	log.Printf("[Tunnel] Nginx tunnel stopped — config left at %s for manual cleanup", configPath)
	return nil
}

// ── Tailscale Tunnel ──

func (t *Tunnel) startTailscale(ctx context.Context) error {
	// Determine which tailscale command to use.
	// If TUNNEL_DOMAIN is set and tailscale funnel is available, use funnel
	// for public internet access. Otherwise, use tailscale serve for tailnet-only.
	useFunnel := os.Getenv("TAILSCALE_FUNNEL") == "true" || t.domain != ""
	args := []string{"serve"}
	if useFunnel {
		args = append(args, "--bg", "--https=443", fmt.Sprintf("localhost:%d", t.localPort))
		log.Printf("[Tunnel] Tailscale funnel → https://<tailnet-host> (public internet)")
	} else {
		args = append(args, "--bg", "--https=443", fmt.Sprintf("localhost:%d", t.localPort))
		log.Printf("[Tunnel] Tailscale serve → https://<tailnet-host> (tailnet only)")
	}

	cmd := exec.CommandContext(ctx, "tailscale", args...)
	t.cmd = cmd

	// Capture stdout for URL parsing
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("tailscale stdout pipe: %w", err)
	}
	cmd.Stderr = cmd.Stdout

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("tailscale start: %w", err)
	}

	// Read stdout line by line to extract the serve URL
	scanner := bufio.NewScanner(stdout)
	go func() {
		for scanner.Scan() {
			line := scanner.Text()
			log.Printf("[%s] %s", t.typ, line)
			if url := parseTailscaleLine(line); url != "" {
				t.mu.Lock()
				t.publicURL = url
				t.mu.Unlock()
				log.Printf("[Tunnel] Tailscale Public URL: %s", url)
			}
		}
	}()

	return nil
}

func parseTailscaleLine(line string) string {
	// Tailscale output: "https://<machine-name>.<tailnet>.ts.net"
	// or after running: tailscale serve status
	if strings.HasPrefix(line, "https://") && strings.Contains(line, ".ts.net") {
		return strings.TrimSpace(line)
	}
	// "Available within your tailnet" message may precede URL
	if strings.Contains(line, ".ts.net") {
		for _, word := range strings.Fields(line) {
			if strings.HasPrefix(word, "https://") && strings.Contains(word, ".ts.net") {
				return strings.TrimRight(word, ".,;:!")
			}
		}
	}
	return ""
}

// ── Shared Output Reader ──

func (t *Tunnel) readStdout(reader io.ReadCloser, parser func(string) string) {
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		line := scanner.Text()
		log.Printf("[%s] %s", t.typ, line)
		if url := parser(line); url != "" {
			t.mu.Lock()
			t.publicURL = url
			t.mu.Unlock()
			log.Printf("[Tunnel] Public URL: %s", url)
		}
	}
}

// ── Status ──

// Status returns the current tunnel type, public URL, and whether it's running.
func (t *Tunnel) Status() map[string]interface{} {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return map[string]interface{}{
		"type":       t.typ.String(),
		"public_url": t.publicURL,
		"domain":     t.domain,
		"running":    t.cmd != nil && t.cmd.Process != nil,
	}
}

// Type returns the tunnel provider type.
func (t *Tunnel) Type() Type {
	return t.typ
}

// ── Health Check ──

// CheckURL verifies the tunnel is reachable via its health endpoint.
func CheckURL(url string, timeout time.Duration) bool {
	client := &http.Client{Timeout: timeout}
	resp, err := client.Get(url + "/health")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == 200
}
