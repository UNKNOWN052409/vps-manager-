// Package env provides a real environment detector implementation.
package env

import (
	"os"
	"runtime"
	"strings"
	"time"
)

// DetectorImpl implements the Detector interface.
type DetectorImpl struct {
	info     *Info
	startTime time.Time
}

// NewDetector creates an environment detector.
func NewDetector() *DetectorImpl {
	d := &DetectorImpl{
		startTime: time.Now(),
	}
	d.detect()
	return d
}

// Detect analyzes the environment and returns the info.
func (d *DetectorImpl) Detect() *Info {
	return d.info
}

// Platform returns the detected platform.
func (d *DetectorImpl) Platform() Platform {
	if d.info == nil {
		return PlatformUnknown
	}
	return d.info.Platform
}

// IsContainer returns true if running in a container.
func (d *DetectorImpl) IsContainer() bool {
	return d.info != nil && d.info.IsContainer
}

// Hostname returns the system hostname.
func (d *DetectorImpl) Hostname() string {
	return d.info.Hostname
}

// Uptime returns the system uptime.
func (d *DetectorImpl) Uptime() time.Duration {
	return time.Since(d.startTime)
}

func (d *DetectorImpl) detect() {
	info := &Info{
		OS:   runtime.GOOS,
		Arch: runtime.GOARCH,
	}

	// Detect container
	if _, err := os.Stat("/.dockerenv"); err == nil {
		info.IsContainer = true
		info.Platform = PlatformContainer
	}
	if _, err := os.Stat("/run/.containerenv"); err == nil {
		info.IsContainer = true
		info.Platform = PlatformContainer
	}
	if os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
		info.IsContainer = true
		info.Platform = PlatformContainer
	}

	// Detect specific platforms via env vars
	if os.Getenv("LIGHTNING_CLOUD") != "" || os.Getenv("LIGHTNING_TOKEN") != "" {
		info.Platform = PlatformLightningAI
	}
	if os.Getenv("COLAB_GPU") != "" {
		info.Platform = PlatformColab
	}

	// Detect cloud provider via metadata
	if !info.IsContainer && info.Platform == PlatformUnknown {
		info.Platform = PlatformLinux
		info.CloudProvider = detectCloudProvider()
	}

	// Hostname
	hostname, _ := os.Hostname()
	info.Hostname = hostname

	// CPU cores
	info.CPUCores = runtime.NumCPU()

	d.info = info
}

func detectCloudProvider() string {
	// Check common cloud metadata endpoints
	if os.Getenv("DIGITALOCEAN_DROPLET_ID") != "" {
		return "digitalocean"
	}
	if os.Getenv("HCLOUD_IS_INSTANCE") != "" || os.Getenv("HCLOUD_TOKEN") != "" {
		return "hetzner"
	}
	if os.Getenv("VULTR_IP") != "" {
		return "vultr"
	}

	// Check DMI data
	data, err := os.ReadFile("/sys/devices/virtual/dmi/id/product_name")
	if err == nil {
		product := strings.TrimSpace(string(data))
		switch {
		case strings.Contains(product, "DigitalOcean"):
			return "digitalocean"
		case strings.Contains(product, "Hetzner"):
			return "hetzner"
		case strings.Contains(product, "Vultr"):
			return "vultr"
		}
	}

	// Check /etc/cloud
	if entries, err := os.ReadDir("/etc/cloud"); err == nil && len(entries) > 0 {
		return "cloud-init"
	}

	return ""
}
