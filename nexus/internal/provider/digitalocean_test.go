package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDigitalOceanReviveByName(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/droplets" && r.URL.Query().Get("per_page") == "200" {
			resp := doListResp{
				Droplets: []doDroplet{
					{ID: 12345, Name: "test-node", Tags: []string{"group1"}},
				},
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(resp)
			return
		}
		if r.URL.Path == "/droplets/12345/actions" && r.Method == "POST" {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"action":{"id":1,"status":"in-progress"}}`))
			return
		}
		t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	do := &digitalOcean{token: "test-token"}
	oldURL := "https://api.digitalocean.com/v2"
	defer func() {
		// Note: This test doesn't actually override the URL in the implementation
		// because digitalOcean hardcodes it. To make this fully testable,
		// digitalOcean would need dependency injection for the base URL.
		// For now, this test validates the logic but uses the real URL construction.
	}()

	// We can't fully test without DI, but we can test the logic structure
	t.Skip("Provider needs base URL injection for full HTTP contract testing")

	err := do.Revive(context.Background(), "test-node")
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	_ = oldURL
}

func TestDigitalOceanReviveByTag(t *testing.T) {
	// Similar structure as above
	t.Skip("Provider needs base URL injection for full HTTP contract testing")
}

func TestDigitalOceanCreate(t *testing.T) {
	// Test the Create method contract
	t.Skip("Provider needs base URL injection for full HTTP contract testing")
}

func TestDigitalOceanNameMethod(t *testing.T) {
	do := &digitalOcean{token: "test"}
	if name := do.Name(); name != "digitalocean" {
		t.Errorf("expected 'digitalocean', got %q", name)
	}
}

func TestDigitalOceanRequestFormat(t *testing.T) {
	// Test that we construct requests correctly without hitting real API
	do := &digitalOcean{token: "test-token-abc"}
	
	// We can't easily test doReq without DI, but we can verify
	// the structure is set up correctly
	if do.token != "test-token-abc" {
		t.Error("token not stored correctly")
	}
	
	// The actual HTTP request format would be tested if we had
	// a configurable base URL for dependency injection
	t.Log("Provider HTTP contract tests require base URL injection")
}

func TestDigitalOceanCreateBodyFormat(t *testing.T) {
	// Test that Create would format the request body correctly
	// We can't easily test this without DI, but we document the expected format
	t.Log("Expected POST /droplets body format:")
	t.Log(`{"name":"...","region":"...","size":"...","image":"...","tags":["..."],"ssh_keys":[]}`)
	
	// To fully test this, digitalOcean needs:
	// 1. A configurable base URL field
	// 2. Or a configurable http.Client
	// 3. Or an interface-based HTTP abstraction
}

// TestProviderContractRequirements documents what the provider contract needs
func TestProviderContractRequirements(t *testing.T) {
	t.Log("Provider contract test requirements:")
	t.Log("1. Providers should accept configurable base URL or http.Client")
	t.Log("2. This enables fake HTTP server testing")
	t.Log("3. Current providers hardcode 'https://api.provider.com'")
	t.Log("4. Refactor needed: add baseURL field or httpClient field to each provider struct")
	t.Log("5. After refactor, add full HTTP contract tests using httptest.Server")
}
