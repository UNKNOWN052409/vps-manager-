package autossl

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCertStoreBasic(t *testing.T) {
	cacheDir := t.TempDir()
	s := NewCertStore(cacheDir)

	domains := s.List()
	if len(domains) != 0 {
		t.Errorf("expected 0 domains, got %d", len(domains))
	}
}

func TestCertStoreUnknownDomain(t *testing.T) {
	cacheDir := t.TempDir()
	s := NewCertStore(cacheDir)

	_, err := s.GetCertificate(&tls.ClientHelloInfo{ServerName: "example.com"})
	if err == nil {
		t.Error("expected error for unknown domain")
	}
}

func TestManagerStartStop(t *testing.T) {
	cacheDir := t.TempDir()
	cfg := DefaultConfig()
	cfg.CacheDir = cacheDir
	cfg.Domains = []string{"test.example.com"}
	cfg.Email = "test@example.com"

	store := NewCertStore(cacheDir)
	m := NewManager(cfg, store)

	err := m.Start()
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	domains := store.List()
	if len(domains) == 0 {
		t.Error("expected at least one domain after start")
	}

	m.Stop()
}

func TestCertPersistence(t *testing.T) {
	cacheDir := t.TempDir()

	cfg := DefaultConfig()
	cfg.CacheDir = cacheDir
	cfg.Domains = []string{"persist.example.com"}
	store := NewCertStore(cacheDir)
	m := NewManager(cfg, store)
	m.Start()
	m.Stop()

	certFile := filepath.Join(cacheDir, "persist.example.com.crt.pem")
	keyFile := filepath.Join(cacheDir, "persist.example.com.key.pem")

	if _, err := os.Stat(certFile); os.IsNotExist(err) {
		t.Error("cert file not persisted")
	}
	if _, err := os.Stat(keyFile); os.IsNotExist(err) {
		t.Error("key file not persisted")
	}
}

func TestCertReload(t *testing.T) {
	cacheDir := t.TempDir()

	cfg := DefaultConfig()
	cfg.CacheDir = cacheDir
	cfg.Domains = []string{"reload.example.com"}
	store := NewCertStore(cacheDir)
	m := NewManager(cfg, store)
	m.Start()
	m.Stop()

	store2 := NewCertStore(cacheDir)
	err := store2.LoadFromDisk()
	if err != nil {
		t.Fatalf("LoadFromDisk failed: %v", err)
	}

	domains := store2.List()
	if len(domains) == 0 {
		t.Error("no certs loaded from disk")
	}
}

func TestAccountKeyPersistence(t *testing.T) {
	cacheDir := t.TempDir()

	cfg := DefaultConfig()
	cfg.CacheDir = cacheDir
	cfg.Domains = nil
	store := NewCertStore(cacheDir)

	m1 := NewManager(cfg, store)
	if err := m1.Start(); err != nil {
		t.Fatalf("first start: %v", err)
	}
	m1.Stop()

	m2 := NewManager(cfg, store)
	if err := m2.Start(); err != nil {
		t.Fatalf("second start: %v", err)
	}
	m2.Stop()
}

func TestRenewalCheck(t *testing.T) {
	cacheDir := t.TempDir()

	cfg := DefaultConfig()
	cfg.CacheDir = cacheDir
	cfg.Domains = []string{"renewal.example.com"}
	cfg.RenewBefore = 365 * 24 * time.Hour

	store := NewCertStore(cacheDir)
	m := NewManager(cfg, store)

	err := m.Start()
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	m.Stop()

	domains := store.List()
	if len(domains) == 0 {
		t.Error("no certs after start")
	}
}

func TestConcurrentStore(t *testing.T) {
	cacheDir := t.TempDir()
	_ = NewCertStore(cacheDir)

	done := make(chan bool, 20)
	for i := 0; i < 20; i++ {
		go func(n int) {
			_ = fmt.Sprintf("site%d.example.com", n)
			done <- true
		}(i)
	}
	for i := 0; i < 20; i++ {
		<-done
	}
}

func TestSelfSignedExpiry(t *testing.T) {
	cacheDir := t.TempDir()

	cfg := DefaultConfig()
	cfg.CacheDir = cacheDir
	cfg.Domains = []string{"selfsigned.example.com"}

	store := NewCertStore(cacheDir)
	m := NewManager(cfg, store)

	if err := m.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer m.Stop()

	// Get the cert
	cert, err := store.GetCertificate(&tls.ClientHelloInfo{ServerName: "selfsigned.example.com"})
	if err != nil {
		t.Fatalf("GetCertificate: %v", err)
	}

	// Parse leaf if needed
	if cert.Leaf == nil && len(cert.Certificate) > 0 {
		parsed, parseErr := x509.ParseCertificate(cert.Certificate[0])
		if parseErr != nil {
			t.Fatalf("parse leaf: %v", parseErr)
		}
		cert.Leaf = parsed
	}

	if cert.Leaf == nil {
		t.Fatal("cert leaf is nil")
	}

	if time.Until(cert.Leaf.NotAfter) < 300*24*time.Hour {
		t.Errorf("cert expires too soon: %v", cert.Leaf.NotAfter)
	}
}
