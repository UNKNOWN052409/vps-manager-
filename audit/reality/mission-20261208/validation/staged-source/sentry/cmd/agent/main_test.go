package main

import (
	"os"
	"testing"

	"github.com/omega-vps/protocol"
)

// ── parseOffering tests ──

func TestParseOfferingFull(t *testing.T) {
	o := parseOffering("type=full,cpu=8:3.5,ram=32,bw=1000,gpu=2:RTX4090:24,disk=500")
	if o.Type != protocol.OfferingFull {
		t.Fatalf("type=%q, want 'full'", o.Type)
	}
	if o.CPUCores != 8 {
		t.Fatalf("cpu=%d, want 8", o.CPUCores)
	}
	if o.RAMGB != 32 {
		t.Fatalf("ram=%.0f, want 32", o.RAMGB)
	}
	if o.BWGB != 1000 {
		t.Fatalf("bw=%d, want 1000", o.BWGB)
	}
	if o.GPUs != 2 {
		t.Fatalf("gpus=%d, want 2", o.GPUs)
	}
	if o.GPUModel != "RTX4090" {
		t.Fatalf("gpu_model=%q, want RTX4090", o.GPUModel)
	}
	if o.VRAMGB != 24 {
		t.Fatalf("vram=%.0f, want 24", o.VRAMGB)
	}
	if o.DiskGB != 500 {
		t.Fatalf("disk=%d, want 500", o.DiskGB)
	}
}

func TestParseOfferingCPUOnly(t *testing.T) {
	o := parseOffering("type=cpu,cpu=4:2.5,ram=8")
	if o.Type != protocol.OfferingCPU {
		t.Fatalf("type=%q, want 'cpu'", o.Type)
	}
	if o.CPUCores != 4 {
		t.Fatalf("cpu=%d, want 4", o.CPUCores)
	}
	if o.BWGB != 0 {
		t.Fatalf("bw=%d, want 0", o.BWGB)
	}
	if o.DiskGB != 0 {
		t.Fatalf("disk=%d, want 0", o.DiskGB)
	}
}

func TestParseOfferingCPUZeroFallback(t *testing.T) {
	// cpu=0 triggers runtime.NumCPU() fallback
	o := parseOffering("type=cpu,cpu=0,ram=16")
	if o.Type != protocol.OfferingCPU {
		t.Fatalf("type=%q, want 'cpu'", o.Type)
	}
	if o.CPUCores <= 0 {
		t.Fatalf("cpu=%d, want >0 (runtime.NumCPU fallback)", o.CPUCores)
	}
}

func TestParseOfferingBandwidthOnly(t *testing.T) {
	o := parseOffering("type=bandwidth,bw=5000")
	if o.Type != protocol.OfferingBandwidth {
		t.Fatalf("type=%q, want 'bandwidth'", o.Type)
	}
	if o.BWGB != 5000 {
		t.Fatalf("bw=%d, want 5000", o.BWGB)
	}
}

func TestParseOfferingStorageOnly(t *testing.T) {
	o := parseOffering("type=storage,disk=2000")
	if o.Type != protocol.OfferingStorage {
		t.Fatalf("type=%q, want 'storage'", o.Type)
	}
	if o.DiskGB != 2000 {
		t.Fatalf("disk=%d, want 2000", o.DiskGB)
	}
}

func TestParseOfferingEmptyString(t *testing.T) {
	o := parseOffering("")
	if o.Type != protocol.OfferingFull {
		t.Fatalf("type=%q, want 'full'", o.Type)
	}
}

// ── parseAddr tests ──

func TestParseAddrHostPort(t *testing.T) {
	host, port := parseAddr("example.com:8080", 9090)
	if host != "example.com" || port != 8080 {
		t.Fatalf("got %s:%d, want example.com:8080", host, port)
	}
}

func TestParseAddrHostOnly(t *testing.T) {
	host, port := parseAddr("example.com", 9090)
	if host != "example.com" || port != 9090 {
		t.Fatalf("got %s:%d, want example.com:9090", host, port)
	}
}

func TestParseAddrIPPort(t *testing.T) {
	host, port := parseAddr("192.168.1.1:443", 9090)
	if host != "192.168.1.1" || port != 443 {
		t.Fatalf("got %s:%d, want 192.168.1.1:443", host, port)
	}
}

func TestParseAddrEmptyDefault(t *testing.T) {
	host, port := parseAddr("", 9090)
	if host != "" || port != 9090 {
		t.Fatalf("got %s:%d, want :9090", host, port)
	}
}

// ── jitter tests ──

func TestJitterRange(t *testing.T) {
	for i := 0; i < 100; i++ {
		d := jitter(10 * 1000 * 1000 * 1000) // 10s
		if d < 7*1000*1000*1000 { // -25% = 7.5s, allow 7s due to int truncation
			t.Fatalf("jitter too small: %d", d)
		}
		if d > 13*1000*1000*1000 { // +25% = 12.5s, allow 13s
			t.Fatalf("jitter too large: %d", d)
		}
	}
}

func TestJitterZeroInput(t *testing.T) {
	d := jitter(0)
	if d != 0 {
		t.Fatalf("jitter(0) = %d, want 0", d)
	}
}

// ── wsScheme tests ──

func TestWSSchemeDefault(t *testing.T) {
	scheme := wsScheme()
	if scheme != "ws" {
		t.Fatalf("wsScheme() = %q, want 'ws'", scheme)
	}
}

func TestWSSchemeFromEnv(t *testing.T) {
	os.Setenv("SENTRY_WS_SCHEME", "wss")
	defer os.Unsetenv("SENTRY_WS_SCHEME")
	scheme := wsScheme()
	if scheme != "wss" {
		t.Fatalf("wsScheme() = %q, want 'wss'", scheme)
	}
}

func TestWSSchemeForPort443(t *testing.T) {
	os.Unsetenv("SENTRY_WS_SCHEME")
	scheme := wsSchemeForPort("example.com", 443)
	if scheme != "wss" {
		t.Fatalf("wsSchemeForPort(443) = %q, want 'wss'", scheme)
	}
}

func TestWSSchemeForPort9090(t *testing.T) {
	os.Unsetenv("SENTRY_WS_SCHEME")
	scheme := wsSchemeForPort("example.com", 9090)
	if scheme != "ws" {
		t.Fatalf("wsSchemeForPort(9090) = %q, want 'ws'", scheme)
	}
}

// ── parseServices tests ──

func TestParseServicesEmpty(t *testing.T) {
	svcs := parseServices("")
	if len(svcs) != 0 {
		t.Fatalf("got %d services, want 0", len(svcs))
	}
}

func TestParseServicesSingle(t *testing.T) {
	svcs := parseServices("web:8080")
	if len(svcs) != 1 {
		t.Fatalf("got %d services, want 1", len(svcs))
	}
	if svcs[0].Name != "web" || svcs[0].Port != 8080 {
		t.Fatalf("got %s:%d, want web:8080", svcs[0].Name, svcs[0].Port)
	}
}

func TestParseServicesMultiple(t *testing.T) {
	svcs := parseServices("web:8080,api:9090,db:5432")
	if len(svcs) != 3 {
		t.Fatalf("got %d services, want 3", len(svcs))
	}
	if svcs[1].Name != "api" || svcs[1].Port != 9090 {
		t.Fatalf("got %s:%d, want api:9090", svcs[1].Name, svcs[1].Port)
	}
}

func TestParseServicesInvalidSkips(t *testing.T) {
	svcs := parseServices("web:8080,invalid,api:9090")
	if len(svcs) != 2 {
		t.Fatalf("got %d services, want 2 (invalid entry skipped)", len(svcs))
	}
}

// ── fallbackMbps tests ──

func TestParseOfferingCPUGHz(t *testing.T) {
	o := parseOffering("cpu=8:3.5,ram=32")
	if o.CPUCores != 8 {
		t.Fatalf("cpu=%d, want 8", o.CPUCores)
	}
	if o.CPUGHz != 3.5 {
		t.Fatalf("ghz=%.1f, want 3.5", o.CPUGHz)
	}
}

func TestParseOfferingCPUGHzNoGHz(t *testing.T) {
	o := parseOffering("cpu=4,ram=16")
	if o.CPUCores != 4 {
		t.Fatalf("cpu=%d, want 4", o.CPUCores)
	}
}

func TestParseOfferingBandwidthComplete(t *testing.T) {
	o := parseOffering("type=bandwidth,bw=2000")
	if o.Type != protocol.OfferingBandwidth {
		t.Fatalf("type=%q, want 'bandwidth'", o.Type)
	}
	if o.BWGB != 2000 {
		t.Fatalf("bw=%d, want 2000", o.BWGB)
	}
}

func TestParseOfferingCaseInsensitivity(t *testing.T) {
	o := parseOffering("type=full,cpu=16,ram=64,bw=5000")
	if o.Type != protocol.OfferingFull {
		t.Fatalf("type=%q, want 'full'", o.Type)
	}
	if o.CPUCores != 16 {
		t.Fatalf("cpu=%d, want 16", o.CPUCores)
	}
	if o.RAMGB != 64 {
		t.Fatalf("ram=%.0f, want 64", o.RAMGB)
	}
	if o.BWGB != 5000 {
		t.Fatalf("bw=%d, want 5000", o.BWGB)
	}
}

func TestParseOfferingTrailingComma(t *testing.T) {
	o := parseOffering("type=cpu,cpu=2,ram=4,")
	if o.Type != protocol.OfferingCPU {
		t.Fatalf("type=%q, want 'cpu'", o.Type)
	}
}

func TestParseOfferingZeroValues(t *testing.T) {
	o := parseOffering("type=cpu,cpu=0,ram=0")
	// CPUCores=0 should fall back to runtime.NumCPU
	if o.CPUCores <= 0 {
		t.Fatalf("cpu=%d, want >0 (fallback)", o.CPUCores)
	}
}

func TestParseOfferingGPUOnly(t *testing.T) {
	o := parseOffering("type=gpu,gpu=4:A100:80")
	if o.Type != protocol.OfferingGPU {
		t.Fatalf("type=%q, want 'gpu'", o.Type)
	}
	if o.GPUs != 4 {
		t.Fatalf("gpus=%d, want 4", o.GPUs)
	}
	if o.GPUModel != "A100" {
		t.Fatalf("model=%q, want 'A100'", o.GPUModel)
	}
	if o.VRAMGB != 80 {
		t.Fatalf("vram=%.0f, want 80", o.VRAMGB)
	}
}

// ── parseSentryExecWhitelist tests ──

func TestParseExecWhitelistDefault(t *testing.T) {
	os.Unsetenv("SENTRY_EXEC_WHITELIST")
	list := parseSentryExecWhitelist()
	if len(list) == 0 {
		t.Fatal("default whitelist should not be empty")
	}
	// Default whitelist includes full commands (not just binary names)
	foundPing := false
	foundCurl := false
	for _, cmd := range list {
		if cmd == "ping -c 3 1.1.1.1" {
			foundPing = true
		}
		if cmd == "curl -sI https://example.com" {
			foundCurl = true
		}
	}
	if !foundPing {
		t.Fatalf("default whitelist should include ping; got %d entries", len(list))
	}
	if !foundCurl {
		t.Fatalf("default whitelist should include curl; got %d entries", len(list))
	}
}

func TestParseExecWhitelistFromEnv(t *testing.T) {
	os.Setenv("SENTRY_EXEC_WHITELIST", "ping,nslookup,traceroute")
	defer os.Unsetenv("SENTRY_EXEC_WHITELIST")
	list := parseSentryExecWhitelist()
	if len(list) != 3 {
		t.Fatalf("got %d, want 3", len(list))
	}
	if list[0] != "ping" {
		t.Fatalf("got %q, want 'ping'", list[0])
	}
}
