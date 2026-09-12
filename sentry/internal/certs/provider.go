// Package certs provides a real TLS certificate manager.
package certs

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/omega-vps/sentry/internal/audit"
)

// ProviderImpl implements Provider with self-signed cert generation.
type ProviderImpl struct {
	mu        sync.RWMutex
	config    *Config
	serverCfg *tls.Config
	clientCfg *tls.Config
	cert      *tls.Certificate
	caPool    *x509.CertPool
	watchCh   chan struct{}
	closeCh   chan struct{}
	auditLog  audit.Logger
}

// NewProvider creates a certificate provider.
func NewProvider(cfg *Config) *ProviderImpl {
	if cfg == nil {
		cfg = DefaultConfig("/opt/omegavps/certs")
	}
	p := &ProviderImpl{
		config:  cfg,
		watchCh: make(chan struct{}, 1),
		closeCh: make(chan struct{}),
	}
	return p
}

// ServerConfig returns the TLS config for server-side connections.
// Returns nil if no certificate has been loaded — callers MUST call
// EnsureCertificate() first and handle a nil return.
func (p *ProviderImpl) ServerConfig() *tls.Config {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.serverCfg
}

// ClientConfig returns the TLS config for client-side connections.
// Returns nil if no certificate has been loaded — callers MUST call
// EnsureCertificate() first and handle a nil return.
func (p *ProviderImpl) ClientConfig() *tls.Config {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.clientCfg
}

// GetCertificate returns the current server certificate.
func (p *ProviderImpl) GetCertificate() (*tls.Certificate, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.cert == nil {
		return nil, fmt.Errorf("certs: no certificate loaded")
	}
	return p.cert, nil
}

// GetCA returns the CA certificate pool.
func (p *ProviderImpl) GetCA() *x509.CertPool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.caPool
}

// EnsureCertificate generates or loads a certificate.
func (p *ProviderImpl) EnsureCertificate() error {
	// Try loading existing cert
	if p.config.CertFile != "" && p.config.KeyFile != "" {
		cert, err := tls.LoadX509KeyPair(p.config.CertFile, p.config.KeyFile)
		if err == nil {
			p.mu.Lock()
			p.cert = &cert
			p.buildConfigs()
			p.mu.Unlock()
			p.logAudit(context.Background(), "load_certificate", p.config.CertDir+"/cert.pem", "success", nil)
			return nil
		}
	}

	// Try loading from cert dir
	certPath := filepath.Join(p.config.CertDir, "cert.pem")
	keyPath := filepath.Join(p.config.CertDir, "key.pem")

	if p.config.AutoGenerate {
		// Check if files exist
		if _, err := os.Stat(certPath); err == nil && os.Getenv("FABRIC_FORCE_REGENERATE_CERTS") != "1" {
			cert, err := tls.LoadX509KeyPair(certPath, keyPath)
			if err == nil {
				// Check expiry
				x509Cert, _ := x509.ParseCertificate(cert.Certificate[0])
				if x509Cert != nil && time.Now().Before(x509Cert.NotAfter) {
					p.mu.Lock()
					p.cert = &cert
					p.buildConfigs()
					p.mu.Unlock()
					return nil
				}
			}
		}

		// Generate self-signed cert
		return p.generateSelfSigned(certPath, keyPath)
	}

	return fmt.Errorf("certs: no certificate available and auto-generate disabled")
}

// Rotate generates a new certificate.
func (p *ProviderImpl) Rotate() error {
	certPath := filepath.Join(p.config.CertDir, "cert.pem")
	keyPath := filepath.Join(p.config.CertDir, "key.pem")

	if err := p.generateSelfSigned(certPath, keyPath); err != nil {
		p.logAudit(context.Background(), "rotate_certificate", p.config.CertDir+"/cert.pem", "failure", err)
		return err
	}

	p.logAudit(context.Background(), "rotate_certificate", p.config.CertDir+"/cert.pem", "success", nil)

	// Notify watchers
	select {
	case p.watchCh <- struct{}{}:
	default:
	}

	return nil
}

// Watch returns a channel that signals certificate changes.
func (p *ProviderImpl) Watch() <-chan struct{} {
	return p.watchCh
}

// SetAuditLogger sets the audit logger for this certificate provider.
func (p *ProviderImpl) SetAuditLogger(l audit.Logger) {
	p.auditLog = l
}

func (p *ProviderImpl) logAudit(ctx context.Context, action, resource, result string, err error, meta ...string) {
	if p.auditLog == nil {
		return
	}
	sev := audit.SeverityInfo
	if result == "failure" || err != nil {
		sev = audit.SeverityWarning
	}
	p.auditLog.Logf(ctx, audit.CategoryCertificate, sev, "", action, resource, result, err, meta...)
}

// Close shuts down the certificate manager.
func (p *ProviderImpl) Close() error {
	close(p.closeCh)
	return nil
}

func (p *ProviderImpl) generateSelfSigned(certPath, keyPath string) error {
	// Generate key pair
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return fmt.Errorf("certs: key generation: %w", err)
	}

	// Generate serial number
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return fmt.Errorf("certs: serial: %w", err)
	}

	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			Organization: []string{p.config.Organization},
			CommonName:   p.config.CommonName,
		},
		NotBefore:             now,
		NotAfter:              now.Add(p.config.CertValidity),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}

	// Add DNS names
	for _, dns := range p.config.DNSNames {
		template.DNSNames = append(template.DNSNames, dns)
	}
	template.DNSNames = append(template.DNSNames, "localhost")

	// Add IP SANs
	template.IPAddresses = []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}

	// Self-sign
	certDER, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return fmt.Errorf("certs: create cert: %w", err)
	}

	// Write cert file
	if err := os.MkdirAll(filepath.Dir(certPath), 0700); err != nil {
		return fmt.Errorf("certs: mkdir: %w", err)
	}

	certFile, err := os.OpenFile(certPath, os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return fmt.Errorf("certs: create cert file: %w", err)
	}
	defer certFile.Close()

	if err := pem.Encode(certFile, &pem.Block{Type: "CERTIFICATE", Bytes: certDER}); err != nil {
		return fmt.Errorf("certs: encode cert: %w", err)
	}

	// Write key file
	keyFile, err := os.OpenFile(keyPath, os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("certs: create key file: %w", err)
	}
	defer keyFile.Close()

	keyBytes, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return fmt.Errorf("certs: marshal key: %w", err)
	}

	if err := pem.Encode(keyFile, &pem.Block{Type: "EC PRIVATE KEY", Bytes: keyBytes}); err != nil {
		return fmt.Errorf("certs: encode key: %w", err)
	}

	// Load the new cert
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return fmt.Errorf("certs: load generated cert: %w", err)
	}

	p.mu.Lock()
	p.cert = &cert
	p.buildConfigs()
	p.mu.Unlock()

	return nil
}

func (p *ProviderImpl) buildConfigs() {
	if p.cert == nil {
		return
	}

	// Build CA pool from self-signed cert
	p.caPool = x509.NewCertPool()
	x509Cert, err := x509.ParseCertificate(p.cert.Certificate[0])
	if err == nil {
		p.caPool.AddCert(x509Cert)
	}

	// Check cert expiry
	if x509Cert != nil && time.Now().After(x509Cert.NotAfter) {
		slog.Warn("[Certs] Serving expired certificate",
			"subject", x509Cert.Subject.CommonName,
			"not_after", x509Cert.NotAfter,
		)
	}

	skip := p.config.InsecureSkipVerify

	p.serverCfg = &tls.Config{
		Certificates: []tls.Certificate{*p.cert},
		ClientAuth:   tls.VerifyClientCertIfGiven,
		ClientCAs:    p.caPool,
		MinVersion:   tls.VersionTLS12,
		InsecureSkipVerify: skip,
	}

	p.clientCfg = &tls.Config{
		RootCAs:            p.caPool,
		Certificates:       []tls.Certificate{*p.cert},
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: skip,
	}
}
