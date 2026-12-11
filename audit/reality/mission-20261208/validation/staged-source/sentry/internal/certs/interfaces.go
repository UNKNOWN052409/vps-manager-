// Package certs manages TLS certificates — generation, loading, rotation,
// and verification. Supports self-signed certs (dev), user-provided certs,
// and future ACME/Let's Encrypt auto-provisioning.
package certs

import (
	"crypto/tls"
	"crypto/x509"
	"time"
)

// Provider manages TLS certificates.
type Provider interface {
	// ServerConfig returns the TLS config for server-side connections.
	ServerConfig() *tls.Config

	// ClientConfig returns the TLS config for client-side connections.
	ClientConfig() *tls.Config

	// GetCertificate returns the current server certificate.
	GetCertificate() (*tls.Certificate, error)

	// GetCA returns the CA certificate pool.
	GetCA() *x509.CertPool

	// EnsureCertificate generates or loads a certificate.
	EnsureCertificate() error

	// Rotate generates a new certificate.
	Rotate() error

	// Watch returns a channel that signals certificate changes.
	Watch() <-chan struct{}

	// Close shuts down the certificate manager.
	Close() error
}

// Config for certificate management.
type Config struct {
	// CertFile is the path to the TLS certificate file.
	CertFile string

	// KeyFile is the path to the TLS private key file.
	KeyFile string

	// CertDir is the directory for auto-generated certs.
	CertDir string

	// Organization is the org name for self-signed certs.
	Organization string

	// CommonName is the CN for self-signed certs.
	CommonName string

	// DNSNames are SANs for self-signed certs.
	DNSNames []string

	// InsecureSkipVerify disables cert verification (dev only).
	InsecureSkipVerify bool

	// AutoGenerate creates a self-signed cert if none exists.
	AutoGenerate bool

	// CertValidity is the duration for self-signed certs.
	CertValidity time.Duration

	// RenewBefore is how long before expiry to auto-renew.
	RenewBefore time.Duration
}

// DefaultConfig returns a sensible cert config.
func DefaultConfig(certDir string) *Config {
	hostname := "mesh-node"
	return &Config{
		CertDir:         certDir,
		Organization:    "Fabric Runtime",
		CommonName:      hostname,
		DNSNames:        []string{hostname, "localhost"},
		AutoGenerate:    true,
		CertValidity:    365 * 24 * time.Hour,
		RenewBefore:     30 * 24 * time.Hour,
		InsecureSkipVerify: false,
	}
}
