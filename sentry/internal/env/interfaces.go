// Package env manages the environment — detecting the execution environment
// (VPS, container, bare metal, Colab, Lightning AI, etc.) and providing
// environment information to other modules.
package env

import (
	"time"
)

// Platform identifies the execution platform.
type Platform string

const (
	PlatformUnknown      Platform = "unknown"
	PlatformLinux        Platform = "linux"
	PlatformWindows      Platform = "windows"
	PlatformMacOS        Platform = "macos"
	PlatformContainer    Platform = "container"  // Docker/Podman
	PlatformLightningAI  Platform = "lightning_ai"
	PlatformColab        Platform = "colab"
	PlatformVultr        Platform = "vultr"
	PlatformDigitalOcean Platform = "digitalocean"
	PlatformHetzner      Platform = "hetzner"
	PlatformAWS          Platform = "aws"
	PlatformGCP          Platform = "gcp"
	PlatformAzure        Platform = "azure"
)

// Info describes the execution environment.
type Info struct {
	Platform   Platform `json:"platform"`
	OS         string   `json:"os"`
	Arch       string   `json:"arch"`
	Hostname   string   `json:"hostname"`
	CPUCores   int      `json:"cpu_cores"`
	RAMMB      float64  `json:"ram_mb"`
	DiskMB     uint64   `json:"disk_mb"`
	IsContainer bool   `json:"is_container"`
	IsVM        bool   `json:"is_vm"`
	CloudProvider string `json:"cloud_provider,omitempty"`
}

// Detector detects the execution environment.
type Detector interface {
	// Detect analyzes the environment and returns the info.
	Detect() *Info

	// Platform returns the detected platform.
	Platform() Platform

	// IsContainer returns true if running in a container.
	IsContainer() bool

	// Hostname returns the system hostname.
	Hostname() string

	// Uptime returns the system uptime.
	Uptime() time.Duration
}

// LifespanDetector determines the expected lifetime of this environment.
type LifespanDetector interface {
	// ExpectedLifespan returns the expected uptime (0 = infinite).
	ExpectedLifespan() time.Duration

	// PlatformHint returns a hint for the VPS/platform type.
	PlatformHint() string

	// Elapsed returns how long this instance has been running.
	Elapsed() time.Duration
}

// ProviderDetector identifies the cloud provider.
type ProviderDetector interface {
	// Provider returns the detected cloud provider.
	Provider() string

	// Region returns the detected region.
	Region() string

	// InstanceType returns the detected instance type.
	InstanceType() string
}
