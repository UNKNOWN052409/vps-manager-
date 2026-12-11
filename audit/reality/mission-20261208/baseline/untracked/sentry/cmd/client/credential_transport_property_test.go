package main

import (
	"context"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Exercise the actual CLI handshake for generated credentials and existing query state.
func TestLegacyClientCredentialTransportProperties(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "legacy-client")
	buildCtx, buildCancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer buildCancel()
	build := exec.CommandContext(buildCtx, "go", "build", "-trimpath", "-buildvcs=false", "-o", binary, ".")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build actual client: %v: %s", err, output)
	}
	rng := rand.New(rand.NewSource(20261208))
	alphabet := "abcXYZ0123456789.-_~+/="
	for caseID := 0; caseID < 24; caseID++ {
		credential := make([]byte, 1+rng.Intn(64))
		for i := range credential {
			credential[i] = alphabet[rng.Intn(len(alphabet))]
		}
		token := string(credential)
		t.Run(fmt.Sprintf("case-%02d", caseID), func(t *testing.T) {
			type observed struct {
				authorization string
				query         url.Values
			}
			received := make(chan observed, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				select {
				case received <- observed{r.Header.Get("Authorization"), r.URL.Query()}:
				default:
				}
				http.Error(w, "handshake observed", http.StatusUnauthorized)
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			serverURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws?token=from-url&keep=retained"
			command := exec.CommandContext(ctx, binary, "-server", serverURL, "-token", token, "-id", "property-client")
			command.Stdout, command.Stderr = io.Discard, io.Discard
			if err := command.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				cancel()
				_ = command.Wait()
			}()
			select {
			case got := <-received:
				if got.authorization != "Bearer "+token {
					t.Error("credential was not carried in the authorization header")
				}
				if _, present := got.query["token"]; present {
					t.Error("credential query parameter reached the peer")
				}
				if got.query.Get("keep") != "retained" || got.query.Get("client_id") != "property-client" || got.query.Get("client_type") == "" {
					t.Error("noncredential query state was not preserved")
				}
			case <-ctx.Done():
				t.Fatal("actual client produced no handshake before deadline")
			}
		})
	}
}
