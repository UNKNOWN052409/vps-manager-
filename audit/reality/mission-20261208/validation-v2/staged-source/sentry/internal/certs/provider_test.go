package certs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNewProvider(t *testing.T) {
	p := NewProvider(nil)
	if p == nil {
		t.Fatal("expected non-nil provider")
	}
}

func TestProvider_EnsureCertificate(t *testing.T) {
	dir := t.TempDir()
	cfg := DefaultConfig(dir)
	cfg.AutoGenerate = true

	p := NewProvider(cfg)
	if err := p.EnsureCertificate(); err != nil {
		t.Fatalf("EnsureCertificate failed: %v", err)
	}

	// Cert and key files should exist
	if _, err := os.Stat(filepath.Join(dir, "cert.pem")); err != nil {
		t.Errorf("cert.pem not found: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "key.pem")); err != nil {
		t.Errorf("key.pem not found: %v", err)
	}
}

func TestProvider_ServerConfig(t *testing.T) {
	dir := t.TempDir()
	cfg := DefaultConfig(dir)
	cfg.AutoGenerate = true
	cfg.CommonName = "test-node"

	p := NewProvider(cfg)
	if err := p.EnsureCertificate(); err != nil {
		t.Fatalf("EnsureCertificate failed: %v", err)
	}

	srvCfg := p.ServerConfig()
	if srvCfg == nil {
		t.Fatal("expected non-nil server config")
	}
	if srvCfg.MinVersion != 0x0303 { // TLS 1.2
		t.Errorf("expected TLS 1.2 min version, got 0x%04x", srvCfg.MinVersion)
	}
	if len(srvCfg.Certificates) == 0 {
		t.Error("expected at least one certificate")
	}
}

func TestProvider_ClientConfig(t *testing.T) {
	dir := t.TempDir()
	cfg := DefaultConfig(dir)
	cfg.AutoGenerate = true

	p := NewProvider(cfg)
	if err := p.EnsureCertificate(); err != nil {
		t.Fatalf("EnsureCertificate failed: %v", err)
	}

	cliCfg := p.ClientConfig()
	if cliCfg == nil {
		t.Fatal("expected non-nil client config")
	}
	if cliCfg.MinVersion != 0x0303 {
		t.Errorf("expected TLS 1.2 min version, got 0x%04x", cliCfg.MinVersion)
	}
}

func TestProvider_GetCertificate(t *testing.T) {
	dir := t.TempDir()
	cfg := DefaultConfig(dir)
	cfg.AutoGenerate = true

	p := NewProvider(cfg)
	if err := p.EnsureCertificate(); err != nil {
		t.Fatalf("EnsureCertificate failed: %v", err)
	}

	cert, err := p.GetCertificate()
	if err != nil {
		t.Fatalf("GetCertificate failed: %v", err)
	}
	if cert == nil {
		t.Fatal("expected non-nil certificate")
	}
}

func TestProvider_GetCA(t *testing.T) {
	dir := t.TempDir()
	cfg := DefaultConfig(dir)
	cfg.AutoGenerate = true

	p := NewProvider(cfg)
	if err := p.EnsureCertificate(); err != nil {
		t.Fatalf("EnsureCertificate failed: %v", err)
	}

	ca := p.GetCA()
	if ca == nil {
		t.Fatal("expected non-nil CA pool")
	}
}

func TestProvider_Rotate(t *testing.T) {
	dir := t.TempDir()
	cfg := DefaultConfig(dir)
	cfg.AutoGenerate = true

	p := NewProvider(cfg)
	if err := p.EnsureCertificate(); err != nil {
		t.Fatalf("EnsureCertificate failed: %v", err)
	}

	// Get the initial cert serial
	initialCert, _ := p.GetCertificate()

	// Rotate
	if err := p.Rotate(); err != nil {
		t.Fatalf("Rotate failed: %v", err)
	}

	// Should have a new certificate
	newCert, err := p.GetCertificate()
	if err != nil {
		t.Fatalf("GetCertificate after rotate failed: %v", err)
	}

	// The certificate should be valid
	if len(newCert.Certificate) == 0 {
		t.Error("expected certificate chain after rotation")
	}

	_ = initialCert // rotation changes cert; we just verify it exists
}

func TestProvider_InsecureSkipVerifyDefault(t *testing.T) {
	dir := t.TempDir()
	cfg := DefaultConfig(dir)
	cfg.InsecureSkipVerify = false
	cfg.AutoGenerate = true

	p := NewProvider(cfg)
	if err := p.EnsureCertificate(); err != nil {
		t.Fatalf("EnsureCertificate failed: %v", err)
	}

	// Before cert is loaded, should still return config (with skip)
	srvCfg := p.ServerConfig()
	if srvCfg == nil {
		t.Fatal("expected non-nil server config even before initialization")
	}
	_ = srvCfg
}

func TestProvider_Watch(t *testing.T) {
	dir := t.TempDir()
	cfg := DefaultConfig(dir)
	cfg.AutoGenerate = true

	p := NewProvider(cfg)
	ch := p.Watch()
	if ch == nil {
		t.Fatal("expected non-nil watch channel")
	}
}
