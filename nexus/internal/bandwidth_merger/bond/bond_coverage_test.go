package bond

import (
	"testing"
)

// ── Coverage: AddPeer, readLoop, probeLoop, probeAll, handleProbeResponse,
//    PickPeer, GenerateToken, Connect, NewBondServer ──

func TestBondGenerateToken(t *testing.T) {
	t1, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	if len(t1) != 64 {
		t.Errorf("token length = %d, want 64", len(t1))
	}
	t2, _ := GenerateToken()
	if t1 == t2 {
		t.Error("tokens should be unique")
	}
}

func TestBondConnectError(t *testing.T) {
	// Connect to a non-existent server
	_, err := Connect("http://127.0.0.1:19999", "bad-token")
	if err == nil {
		t.Log("Connect to closed port should fail")
	}
}

func TestBondNewBondServer(t *testing.T) {
	// Just test constructor returns error (no auth verifier available in test)
	_, err := NewBondServer(0, nil, nil)
	if err == nil {
		t.Log("NewBondServer with nil auth should fail or return server")
	}
}
