package mount

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const storageTestBearer = "storage-test-credential-0123456789abcdef0123456789abcdef"

func storageTestBackend(t *testing.T, handler http.HandlerFunc) (*HTTPBackend, *httptest.Server) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	backend := NewHTTPBackend(server.URL, HTTPBackendOptions{Token: storageTestBearer, RootCAs: roots})
	t.Cleanup(func() { _ = backend.Close() })
	return backend, server
}

func TestStorageHTTPBackendRequiresTrustedHTTPSCredentials(t *testing.T) {
	var contacted atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contacted.Add(1)
		_, _ = io.WriteString(w, "must not be reached")
	}))
	defer server.Close()
	for _, backend := range []*HTTPBackend{
		NewHTTPBackend(server.URL, HTTPBackendOptions{Token: storageTestBearer}),
		NewHTTPBackend("https://example.invalid"),
		NewHTTPBackend("https://example.invalid", HTTPBackendOptions{Token: "short"}),
		NewHTTPBackend("https://user:secret@example.invalid", HTTPBackendOptions{Token: storageTestBearer}),
		NewHTTPBackend("https://example.invalid/path", HTTPBackendOptions{Token: storageTestBearer}),
		NewHTTPBackend("https://example.invalid?query=1", HTTPBackendOptions{Token: storageTestBearer}),
		NewHTTPBackend("https://example.invalid:0", HTTPBackendOptions{Token: storageTestBearer}),
		NewHTTPBackend("https://example.invalid:", HTTPBackendOptions{Token: storageTestBearer}),
	} {
		if reader, err := backend.OpenRead("/"); err == nil {
			_ = reader.Close()
			t.Fatal("unconfigured or insecure backend accepted")
		}
		_ = backend.Close()
	}
	if contacted.Load() != 0 {
		t.Fatal("invalid configuration made a network request")
	}
}

func TestStorageHTTPBackendVerifiesCertificateAndHostname(t *testing.T) {
	backend, server := storageTestBackend(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+storageTestBearer {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, "[]")
	})
	if err := backend.Probe(context.Background()); err != nil {
		t.Fatalf("explicit trusted certificate rejected: %v", err)
	}
	untrusted := NewHTTPBackend(server.URL, HTTPBackendOptions{Token: storageTestBearer, RootCAs: x509.NewCertPool()})
	defer untrusted.Close()
	if err := untrusted.Probe(context.Background()); err == nil {
		t.Fatal("untrusted certificate accepted")
	}
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	wrongName := NewHTTPBackend("https://wrong-storage-name.invalid", HTTPBackendOptions{Token: storageTestBearer, RootCAs: roots})
	defer wrongName.Close()
	wrongName.client.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	if err := wrongName.Probe(context.Background()); err == nil {
		t.Fatal("certificate hostname mismatch accepted")
	}
}

func TestStorageHTTPBackendBearerAndEscapedPathsForEveryOperation(t *testing.T) {
	const filename = "/dir/a ?#% snow☃.txt"
	var mu sync.Mutex
	counts := make(map[string]int)
	backend, _ := storageTestBackend(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+storageTestBearer || len(r.Header.Values("Authorization")) != 1 {
			t.Error("request omitted the configured bearer credential")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mu.Lock()
		counts[r.Method]++
		mu.Unlock()
		if r.Method == http.MethodGet && r.URL.Query().Get("format") == "json" {
			if r.URL.Path != "/dir" && r.URL.Path != "/" {
				t.Errorf("unexpected listing path %q", r.URL.Path)
			}
			_, _ = io.WriteString(w, `[{"name":"file","is_dir":false,"size":7,"mod_time":1700000000}]`)
			return
		}
		if r.URL.Path != filename || r.URL.RawQuery != "" || r.URL.Fragment != "" {
			t.Errorf("filename was interpreted as URL syntax: %q query=%q", r.URL.Path, r.URL.RawQuery)
		}
		switch r.Method {
		case http.MethodGet:
			_, _ = io.WriteString(w, "payload")
		case http.MethodPut:
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != "payload" {
				t.Errorf("upload body=%q error=%v", body, err)
			}
			w.WriteHeader(http.StatusCreated)
		case "MKCOL":
			w.WriteHeader(http.StatusCreated)
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "method", http.StatusMethodNotAllowed)
		}
	})
	reader, err := backend.OpenRead(filename)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(reader)
	if closeErr := reader.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil || string(data) != "payload" {
		t.Fatalf("read=%q err=%v", data, err)
	}
	writer, err := backend.OpenWrite(filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(writer, "payload"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.List("/dir/"); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.Stat("/dir/file"); err != nil {
		t.Fatal(err)
	}
	if err := backend.Probe(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := backend.Mkdir(filename); err != nil {
		t.Fatal(err)
	}
	if err := backend.Remove(filename); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, method := range []string{http.MethodGet, http.MethodPut, "MKCOL", http.MethodDelete} {
		if counts[method] == 0 {
			t.Errorf("operation %s did not reach server", method)
		}
	}
}

func TestStorageHTTPBackendRejectsUnsafePathsBeforeRequest(t *testing.T) {
	var requests atomic.Int32
	backend, _ := storageTestBackend(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	})
	for _, p := range []string{"/../secret", "a/../../secret", "/a//b", "//host/file", "/a/./b", "/a\\b", "/a:b", "/a\nb", "/trailing.", "/trailing ", "/bad\xff"} {
		if r, err := backend.OpenRead(p); err == nil {
			_ = r.Close()
			t.Errorf("read accepted %q", p)
		}
		if w, err := backend.OpenWrite(p); err == nil {
			_ = w.Close()
			t.Errorf("write accepted %q", p)
		}
		if _, err := backend.List(p); err == nil {
			t.Errorf("list accepted %q", p)
		}
		if err := backend.Mkdir(p); err == nil {
			t.Errorf("mkdir accepted %q", p)
		}
		if err := backend.Remove(p); err == nil {
			t.Errorf("remove accepted %q", p)
		}
	}
	if requests.Load() != 0 {
		t.Fatal("unsafe path reached network")
	}
}

func TestStorageHTTPBackendCloseWaitsForUploadResponse(t *testing.T) {
	bodyRead := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	backend, _ := storageTestBackend(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(bodyRead)
		<-release
		w.WriteHeader(http.StatusCreated)
	})
	t.Cleanup(unblock)
	writer, err := backend.OpenWrite("/file")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(writer, "payload"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- writer.Close() }()
	select {
	case <-bodyRead:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not receive complete body")
	}
	select {
	case err := <-done:
		t.Fatalf("Close returned before server confirmation: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	unblock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not finish")
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("repeated Close: %v", err)
	}
}

func TestStorageHTTPBackendMutationStatusesAndDurability(t *testing.T) {
	for _, tc := range []struct {
		name      string
		code      int
		outcome   string
		wantError bool
		uncertain bool
	}{
		{"created", 201, "", false, false},
		{"unauthorized", 401, "", true, false},
		{"forbidden", 403, "", true, false},
		{"missing", 404, "", true, false},
		{"conflict", 409, "", true, false},
		{"server_failure", 500, "", true, false},
		{"asynchronous_not_confirmed", 202, "", true, false},
		{"durability_failure", 500, "applied-durability-unconfirmed", true, true},
		{"durability_even_with_201", 201, "applied-durability-unconfirmed", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend, _ := storageTestBackend(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.Header().Set("X-Sentry-Storage-Outcome", tc.outcome)
				w.WriteHeader(tc.code)
			})
			writer, err := backend.OpenWrite("/file")
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.WriteString(writer, "payload")
			err = writer.Close()
			if (err != nil) != tc.wantError {
				t.Fatalf("Close err=%v wantError=%v", err, tc.wantError)
			}
			if errors.Is(err, ErrStorageDurabilityUnconfirmed) != tc.uncertain {
				t.Fatalf("durability outcome lost: %v", err)
			}
			if tc.code == 404 && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("404 mapping lost: %v", err)
			}
			if repeated := writer.Close(); (repeated == nil) != (err == nil) || repeated != err {
				t.Fatal("Close result changed")
			}
			mkdirErr := backend.Mkdir("/dir")
			if (mkdirErr != nil) != tc.wantError {
				t.Fatalf("MKCOL err=%v", mkdirErr)
			}
			removeErr := backend.Remove("/file")
			// DELETE accepts 200/204 only, never an unexpected 201 or asynchronous 202.
			if removeErr == nil {
				t.Fatalf("DELETE accepted unexpected status %d", tc.code)
			}
		})
	}
}

func TestStorageHTTPBackendRejectsRedirectsWithoutLeakingBearer(t *testing.T) {
	var destinationRequests atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		destinationRequests.Add(1)
		_, _ = io.WriteString(w, "[]")
	}))
	defer destination.Close()
	for _, target := range []string{destination.URL + "/stolen", "https://different-storage.invalid/stolen"} {
		backend, _ := storageTestBackend(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Location", target)
			w.WriteHeader(http.StatusTemporaryRedirect)
		})
		if r, err := backend.OpenRead("/file"); err == nil {
			_ = r.Close()
			t.Fatal("redirect accepted for read")
		}
		if _, err := backend.List("/"); err == nil {
			t.Fatal("redirect accepted for list")
		}
		if err := backend.Mkdir("/dir"); err == nil {
			t.Fatal("redirect accepted for mkdir")
		}
		if err := backend.Remove("/file"); err == nil {
			t.Fatal("redirect accepted for remove")
		}
		writer, err := backend.OpenWrite("/file")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(writer, "secret payload")
		if err := writer.Close(); err == nil {
			t.Fatal("redirect accepted for write")
		}
	}
	if destinationRequests.Load() != 0 {
		t.Fatal("redirect forwarded a storage request")
	}
}

func TestStorageHTTPBackendRejectsFailedOrUnsafeListings(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		body string
	}{
		{"unauthorized_with_valid_json", 401, "[]"},
		{"missing_with_valid_json", 404, "[]"},
		{"malformed", 200, "not JSON"},
		{"null", 200, "null"},
		{"trailing_json", 200, "[] []"},
		{"parent_entry", 200, `[{"name":"../escape"}]`},
		{"absolute_entry", 200, `[{"name":"/escape"}]`},
		{"duplicate_entry", 200, `[{"name":"file"},{"name":"file"}]`},
		{"negative_size", 200, `[{"name":"file","size":-1}]`},
		{"oversized", 200, strings.Repeat(" ", (8<<20)+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			backend, _ := storageTestBackend(t, func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				w.WriteHeader(tc.code)
				_, _ = io.WriteString(w, tc.body)
			})
			if _, err := backend.List("/"); err == nil {
				t.Fatal("unsafe/failed listing accepted")
			}
			if requests.Load() != 1 {
				t.Fatal("failed listing retried or used an unauthenticated fallback")
			}
		})
	}
}

func TestStorageHTTPBackendRenamePreservesSourceUntilConfirmed(t *testing.T) {
	for _, tc := range []struct {
		name    string
		code    int
		outcome string
		success bool
	}{
		{"confirmed", 201, "", true},
		{"rejected", 403, "", false},
		{"failed", 500, "", false},
		{"asynchronous", 202, "", false},
		{"acknowledgement_lost", 0, "", false},
		{"uncertain", 500, "applied-durability-unconfirmed", false},
		{"uncertain_success_status", 201, "applied-durability-unconfirmed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var deleted atomic.Int32
			var copied atomic.Bool
			backend, _ := storageTestBackend(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/source":
					_, _ = io.WriteString(w, "original payload")
				case r.Method == http.MethodPut && r.URL.Path == "/destination":
					data, err := io.ReadAll(r.Body)
					copied.Store(err == nil && string(data) == "original payload")
					if tc.code == 0 {
						// The destination may have been persisted, but its acknowledgement
						// never reaches Nexus. The original must remain available.
						conn, _, err := w.(http.Hijacker).Hijack()
						if err != nil {
							t.Error(err)
							return
						}
						_ = conn.Close()
						return
					}
					w.Header().Set("X-Sentry-Storage-Outcome", tc.outcome)
					w.WriteHeader(tc.code)
				case r.Method == http.MethodDelete && r.URL.Path == "/source":
					deleted.Add(1)
					w.WriteHeader(http.StatusNoContent)
				default:
					http.Error(w, "unexpected", http.StatusBadRequest)
				}
			})
			err := backend.Rename("/source", "/destination")
			if (err == nil) != tc.success {
				t.Fatalf("Rename err=%v success=%v", err, tc.success)
			}
			if !copied.Load() {
				t.Fatal("source payload was not completely copied")
			}
			if (deleted.Load() == 1) != tc.success {
				t.Fatalf("source delete count=%d", deleted.Load())
			}
			if tc.outcome != "" && !errors.Is(err, ErrStorageDurabilityUnconfirmed) {
				t.Fatalf("uncertainty lost: %v", err)
			}
		})
	}
}

func TestStorageHTTPBackendRenameReadFailurePreservesSource(t *testing.T) {
	var deleted atomic.Int32
	backend, _ := storageTestBackend(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("Content-Length", "100")
			_, _ = io.WriteString(w, "short")
		case http.MethodPut:
			_, err := io.Copy(io.Discard, r.Body)
			if err == nil {
				t.Error("aborted source copy was sent as a complete upload")
			}
			w.WriteHeader(http.StatusBadRequest)
		case http.MethodDelete:
			deleted.Add(1)
			w.WriteHeader(http.StatusNoContent)
		}
	})
	if err := backend.Rename("/source", "/destination"); err == nil {
		t.Fatal("truncated source accepted")
	}
	if deleted.Load() != 0 {
		t.Fatal("source removed after failed read")
	}
}

func TestStorageHTTPBackendCloseCancelsActiveRequests(t *testing.T) {
	started := make(chan struct{})
	backend, _ := storageTestBackend(t, func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	})
	done := make(chan error, 1)
	go func() {
		reader, err := backend.OpenRead("/file")
		if reader != nil {
			_ = reader.Close()
		}
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("request did not start")
	}
	_ = backend.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("canceled request succeeded")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not cancel request")
	}
}
