package tunnel

import (
	"testing"
)

func TestNewTunnel(t *testing.T) {
	tun := New(TunnelCloudflare, 443, "example.com", "token")
	if tun == nil {
		t.Fatal("expected non-nil")
	}
	if tun.Type() != TunnelCloudflare {
		t.Errorf("Type = %v", tun.Type())
	}
}

func TestTypeNames(t *testing.T) {
	if TunnelNone != 0 {
		t.Errorf("TunnelNone = %d", TunnelNone)
	}
	if TunnelCloudflare != 1 {
		t.Errorf("TunnelCloudflare = %d", TunnelCloudflare)
	}
}
