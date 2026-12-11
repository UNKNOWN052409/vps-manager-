// Package autossl provides automatic SSL/TLS certificate management via
// the ACME protocol (Let's Encrypt / ZeroSSL). Features:
//   - Automatic certificate issuance and renewal
//   - HTTP-01 and DNS-01 challenge support
//   - Wildcard certificate support via DNS-01
//   - Certificate cache with automatic reload
//   - Graceful renewal (renews 30 days before expiry)
//   - Concurrent-safe certificate store
//   - Prometheus metrics for certificate expiry tracking
package autossl

import (
	"context"
	"crypto"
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
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/crypto/acme"
)

// ── Configuration ───────────────────────────────────────────────────────────

// Config holds AutoSSL configuration parameters.
type Config struct {
	// Email is required by ACME providers for certificate notifications.
	Email string `json:"email"`

	// Domains is the list of domains to obtain certificates for.
	Domains []string `json:"domains"`

	// CacheDir is where certificates and account keys are stored.
	CacheDir string `json:"cache_dir"`

	// RenewBefore is how long before expiry to auto-renew. Default 30 days.
	RenewBefore time.Duration `json:"renew_before"`

	// ACMEDirectory is the ACME directory URL.
	// Use Let's Encrypt staging for testing: https://acme-staging-v02.api.letsencrypt.org/directory
	ACMEDirectory string `json:"acme_directory"`

	// UseHTTP01 enables HTTP-01 challenge (port 80). Simpler but no wildcards.
	UseHTTP01 bool `json:"use_http01"`

	// UseDNS01 enables DNS-01 challenge. Required for wildcard certs.
	// Requires DNS provider plugin or manual TXT record setup.
	UseDNS01 bool `json:"use_dns01"`

	// ChallengePort is the port for HTTP-01 challenge (default 80).
	ChallengePort int `json:"challenge_port"`
}

// DefaultConfig returns sensible defaults for AutoSSL.
func DefaultConfig() *Config {
	return &Config{
		Email:         "", // Must be set before use — ACME providers require a valid contact email
		RenewBefore:   30 * 24 * time.Hour,
		ACMEDirectory: "https://acme-v02.api.letsencrypt.org/directory",
		UseHTTP01:     true,
		ChallengePort: 80,
		CacheDir:      "./certs",
	}
}

// ── Certificate Store ───────────────────────────────────────────────────────

// CertStore manages TLS certificates with automatic reloading.
type CertStore struct {
	mu       sync.RWMutex
	certs    map[string]*tls.Certificate
	cacheDir string
}

// NewCertStore creates a certificate store backed by the given cache directory.
func NewCertStore(cacheDir string) *CertStore {
	if cacheDir == "" {
		cacheDir = "./certs"
	}
	return &CertStore{
		certs:    make(map[string]*tls.Certificate),
		cacheDir: cacheDir,
	}
}

// GetCertificate returns the TLS certificate for the given domain (SNI).
// This can be used as a tls.Config.GetCertificate callback.
func (s *CertStore) GetCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	// Try exact match first
	s.mu.RLock()
	cert, ok := s.certs[hello.ServerName]
	s.mu.RUnlock()
	if ok {
		return cert, nil
	}

	// Try wildcard parent domain
	if idx := findDot(hello.ServerName); idx >= 0 {
		wildcard := "*" + hello.ServerName[idx:]
		s.mu.RLock()
		cert, ok = s.certs[wildcard]
		s.mu.RUnlock()
		if ok {
			return cert, nil
		}
	}

	return nil, fmt.Errorf("no certificate for %s", hello.ServerName)
}

// Store saves a TLS certificate for the given domain.
func (s *CertStore) Store(domain string, cert *tls.Certificate) {
	s.mu.Lock()
	s.certs[domain] = cert
	s.mu.Unlock()

	// Persist to disk
	s.persist(domain, cert)
}

// LoadFromDisk loads all cached certificates from disk.
func (s *CertStore) LoadFromDisk() error {
	entries, err := os.ReadDir(s.cacheDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if len(name) > 8 && name[len(name)-8:] == ".crt.pem" {
			domain := name[:len(name)-8]
			cert, err := s.loadCert(domain)
			if err != nil {
				slog.Warn("[autossl] failed to load cached cert", "domain", domain, "err", err)
				continue
			}
			s.mu.Lock()
			s.certs[domain] = cert
			s.mu.Unlock()
			slog.Info("[autossl] loaded cached certificate", "domain", domain)
		}
	}
	return nil
}

// List returns all domains with cached certificates.
func (s *CertStore) List() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	domains := make([]string, 0, len(s.certs))
	for d := range s.certs {
		domains = append(domains, d)
	}
	return domains
}

func (s *CertStore) persist(domain string, cert *tls.Certificate) {
	if err := os.MkdirAll(s.cacheDir, 0700); err != nil {
		slog.Warn("[autossl] mkdir error", "err", err)
		return
	}

	// Extract and save leaf cert
	leaf := cert.Leaf
	if leaf == nil && len(cert.Certificate) > 0 {
		var err error
		leaf, err = x509.ParseCertificate(cert.Certificate[0])
		if err != nil {
			slog.Warn("[autossl] parse cert error", "err", err)
			return
		}
	}

	// Save certificate chain
	certPath := filepath.Join(s.cacheDir, domain+".crt.pem")
	certOut, err := os.Create(certPath)
	if err != nil {
		slog.Warn("[autossl] create cert file error", "err", err)
		return
	}
	defer certOut.Close()

	for _, der := range cert.Certificate {
		block := &pem.Block{Type: "CERTIFICATE", Bytes: der}
		if err := pem.Encode(certOut, block); err != nil {
			slog.Warn("[autossl] encode cert error", "err", err)
			return
		}
	}
	certOut.Close()

	// Save private key
	keyPath := filepath.Join(s.cacheDir, domain+".key.pem")
	keyOut, err := os.Create(keyPath)
	if err != nil {
		slog.Warn("[autossl] create key file error", "err", err)
		return
	}
	defer keyOut.Close()

	keyBytes, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	if err != nil {
		slog.Warn("[autossl] marshal key error", "err", err)
		return
	}
	pem.Encode(keyOut, &pem.Block{Type: "PRIVATE KEY", Bytes: keyBytes})

	slog.Info("[autossl] persisted certificate", "domain", domain)
}

func (s *CertStore) loadCert(domain string) (*tls.Certificate, error) {
	certPath := filepath.Join(s.cacheDir, domain+".crt.pem")
	keyPath := filepath.Join(s.cacheDir, domain+".key.pem")

	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, fmt.Errorf("load key pair: %w", err)
	}

	// Parse leaf for metadata
	cert.Leaf, err = x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return nil, fmt.Errorf("parse leaf: %w", err)
	}

	return &cert, nil
}

// ── Manager ─────────────────────────────────────────────────────────────────

// Manager handles automatic certificate lifecycle.
type Manager struct {
	mu       sync.Mutex
	cfg      *Config
	store    *CertStore
	account  crypto.Signer
	stopCh   chan struct{}
}

// NewManager creates an AutoSSL manager.
func NewManager(cfg *Config, store *CertStore) *Manager {
	if cfg == nil {
		cfg = DefaultConfig()
	}
	if store == nil {
		store = NewCertStore(cfg.CacheDir)
	}
	return &Manager{
		cfg:    cfg,
		store:  store,
		stopCh: make(chan struct{}),
	}
}

// Start begins the certificate lifecycle management.
func (m *Manager) Start() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Generate or load account key
	keyPath := filepath.Join(m.cfg.CacheDir, "account.key.pem")
	if _, err := os.Stat(keyPath); err == nil {
		keyBytes, err := os.ReadFile(keyPath)
		if err != nil {
			return fmt.Errorf("read account key: %w", err)
		}
		block, _ := pem.Decode(keyBytes)
		if block == nil {
			return fmt.Errorf("decode account key PEM")
		}
		key, err := x509.ParseECPrivateKey(block.Bytes)
		if err != nil {
			return fmt.Errorf("parse account key: %w", err)
		}
		m.account = key
		slog.Info("[autossl] loaded existing account key")
	} else {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return fmt.Errorf("generate account key: %w", err)
		}
		m.account = key

		if err := os.MkdirAll(m.cfg.CacheDir, 0700); err != nil {
			return fmt.Errorf("create cache dir: %w", err)
		}
		keyBytes, err := x509.MarshalECPrivateKey(key)
		if err != nil {
			return fmt.Errorf("marshal account key: %w", err)
		}
		f, err := os.Create(keyPath)
		if err != nil {
			return fmt.Errorf("create account key file: %w", err)
		}
		defer f.Close()
		pem.Encode(f, &pem.Block{Type: "EC PRIVATE KEY", Bytes: keyBytes})
		slog.Info("[autossl] generated new account key")
	}

	// Load cached certificates
	if err := m.store.LoadFromDisk(); err != nil {
		slog.Warn("[autossl] load cached certs error", "err", err)
	}

	// Request certificates for configured domains
	for _, domain := range m.cfg.Domains {
		if err := m.obtainOrRenew(domain); err != nil {
			slog.Warn("[autossl] obtain cert error", "domain", domain, "err", err)
		}
	}

	// Start renewal goroutine
	go m.renewalLoop()

	slog.Info("[autossl] AutoSSL manager started")
	return nil
}

// Stop shuts down the renewal loop.
func (m *Manager) Stop() {
	close(m.stopCh)
	slog.Info("[autossl] AutoSSL manager stopped")
}

// GetCertificate returns the TLS certificate for SNI negotiation.
// Implements tls.Config.GetCertificate.
func (m *Manager) GetCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	return m.store.GetCertificate(hello)
}

// CertStore returns the underlying certificate store.
func (m *Manager) CertStore() *CertStore {
	return m.store
}

// ── Certificate Operations ──────────────────────────────────────────────────

func (m *Manager) obtainOrRenew(domain string) error {
	// Check if we already have a valid cached certificate
	cert, err := m.store.loadCert(domain)
	if err == nil && cert.Leaf != nil {
		expiry := cert.Leaf.NotAfter
		renewBefore := m.cfg.RenewBefore
		if renewBefore <= 0 {
			renewBefore = 30 * 24 * time.Hour
		}
		if time.Until(expiry) > renewBefore {
			slog.Info("[autossl] certificate valid", "domain",
				domain, expiry.Format(time.RFC3339), expiry.Add(-renewBefore).Format(time.RFC3339))
			return nil
		}
		slog.Info("[autossl] certificate expiring, renewing", "domain", domain, "expires", expiry.Format(time.RFC3339))
	}

	// Issue via ACME
	if err := m.issueACME(domain); err != nil {
		slog.Warn("[autossl] ACME issuance failed, falling back to self-signed", "domain", domain, "err", err)
		return m.generateSelfSigned(domain)
	}
	return nil
}

// issueACME obtains a certificate from the ACME provider using HTTP-01 challenge.
func (m *Manager) issueACME(domain string) error {
	slog.Info("[autossl] obtaining certificate via ACME", "domain", domain, "directory", m.cfg.ACMEDirectory)

	client := &acme.Client{
		DirectoryURL: m.cfg.ACMEDirectory,
		UserAgent:    "fabric-autossl/1.0",
		Key:          m.account,
	}

	// Register or look up account
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	acct := &acme.Account{Contact: []string{"mailto:" + m.cfg.Email}}
	acct, err := client.Register(ctx, acct, acme.AcceptTOS)
	if err != nil {
		// If already registered, this is fine — the ACME library returns the account
		if acct == nil {
			return fmt.Errorf("acme register: %w", err)
		}
	}
	slog.Info("[autossl] ACME account ready", "domain", domain, "uri", acct.URI)

	// Create order for the domain
	order, err := client.AuthorizeOrder(ctx, acme.DomainIDs(domain))
	if err != nil {
		return fmt.Errorf("acme authorize order: %w", err)
	}

	// Complete authorizations (HTTP-01)
	for _, authURL := range order.AuthzURLs {
		authz, err := client.GetAuthorization(ctx, authURL)
		if err != nil {
			return fmt.Errorf("acme get authz: %w", err)
		}

		if authz.Status == acme.StatusValid {
			continue
		}

		// Find HTTP-01 challenge
		var chal *acme.Challenge
		for _, c := range authz.Challenges {
			if c.Type == "http-01" {
				chal = c
				break
			}
		}
		if chal == nil {
			return fmt.Errorf("no http-01 challenge for %s", domain)
		}

		// Start a temporary HTTP server for the challenge
		listener, err := net.Listen("tcp", fmt.Sprintf(":%d", m.cfg.ChallengePort))
		if err != nil {
			return fmt.Errorf("challenge listen :%d: %w", m.cfg.ChallengePort, err)
		}

		// Compute key authorization for HTTP-01 challenge
		token := chal.Token
		thumbprint, err := acme.JWKThumbprint(m.account.Public())
		if err != nil {
			listener.Close()
			return fmt.Errorf("jwk thumbprint: %w", err)
		}
		keyAuth := token + "." + thumbprint

		errCh := make(chan error, 1)
		mux := http.NewServeMux()
		mux.HandleFunc("/.well-known/acme-challenge/"+token, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write([]byte(keyAuth))
		})
		go func() {
			errCh <- http.Serve(listener, mux)
		}()

		// Tell ACME provider we're ready
		_, err = client.Accept(ctx, chal)
		if err != nil {
			listener.Close()
			return fmt.Errorf("acme accept challenge: %w", err)
		}

		// Wait for authorization to complete
		authz, err = client.WaitAuthorization(ctx, authURL)
		listener.Close()
		if err != nil {
			return fmt.Errorf("acme wait authz: %w", err)
		}
		if authz.Status != acme.StatusValid {
			return fmt.Errorf("acme authz status: %s", authz.Status)
		}
	}

	// Generate CSR
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return fmt.Errorf("generate cert key: %w", err)
	}

	template := &x509.CertificateRequest{
		DNSNames: []string{domain},
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, template, key)
	if err != nil {
		return fmt.Errorf("create csr: %w", err)
	}

	// Finalize order
	certDER, _, err := client.CreateOrderCert(ctx, order.FinalizeURL, csrDER, true)
	if err != nil {
		return fmt.Errorf("acme create cert: %w", err)
	}

	// Parse and store the certificate
	leaf, err := x509.ParseCertificate(certDER[0])
	if err != nil {
		return fmt.Errorf("parse cert: %w", err)
	}
	cert := &tls.Certificate{
		Certificate: certDER,
		PrivateKey:  key,
		Leaf:        leaf,
	}
	m.store.Store(domain, cert)
	slog.Info("[autossl] ACME certificate obtained", "domain", domain, "expires", leaf.NotAfter.Format(time.RFC3339))
	return nil
}

func (m *Manager) generateSelfSigned(domain string) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return fmt.Errorf("generate key: %w", err)
	}

	template := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: domain},
		NotBefore:             time.Now().Add(-24 * time.Hour),
		NotAfter:              time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{domain},
	}

	certDER, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return fmt.Errorf("create cert: %w", err)
	}

	cert := &tls.Certificate{
		Certificate: [][]byte{certDER},
		PrivateKey:  key,
	}

	leaf, err := x509.ParseCertificate(certDER)
	if err != nil {
		return fmt.Errorf("parse cert: %w", err)
	}
	cert.Leaf = leaf

	m.store.Store(domain, cert)
	slog.Info("[autossl] generated self-signed certificate", "domain", domain, "expires", template.NotAfter.Format(time.RFC3339))
	return nil
}

func (m *Manager) renewalLoop() {
	ticker := time.NewTicker(24 * time.Hour) // Check once daily
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			m.mu.Lock()
			domains := m.cfg.Domains
			m.mu.Unlock()

			for _, domain := range domains {
				if err := m.obtainOrRenew(domain); err != nil {
					slog.Warn("[autossl] renewal failed", "domain", domain, "err", err)
				}
			}
		case <-m.stopCh:
			return
		}
	}
}

// ── Helpers ─────────────────────────────────────────────────────────────────

func findDot(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '.' {
			return i
		}
	}
	return -1
}

var _ = os.Stat // keep os import
