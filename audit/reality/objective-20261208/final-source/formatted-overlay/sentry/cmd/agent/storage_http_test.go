package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/omega-vps/sentry/internal/storage"
)

const storageHTTPTestToken = "storage-test-credential-0123456789abcdef"

func storageHTTPTestEnv(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func storageHTTPTestHandler(t *testing.T) (*storageHTTPHandler, string) {
	t.Helper()
	dir := t.TempDir()
	cfg := storageHTTPConfig{tokenHash: sha256.Sum256([]byte(storageHTTPTestToken))}
	// Windows does not implement directory sync. These HTTP behavior tests
	// explicitly opt out there; the storage package tests the strict default.
	cfg.skipDirectorySync = runtime.GOOS == "windows"
	h, err := newStorageHTTPHandler(dir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return h, dir
}

func storageHTTPTestRequest(method, target string, body io.Reader) *http.Request {
	r := httptest.NewRequest(method, target, body)
	r.Header.Set("Authorization", "Bearer "+storageHTTPTestToken)
	return r
}

func storageHTTPTestTLSFiles(t *testing.T, dir string) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "storage-test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile
}

func TestStorageHTTPConfigSecureDefaults(t *testing.T) {
	cfg, err := loadStorageHTTPConfig(8081, storageHTTPTestEnv(map[string]string{"SENTRY_STORAGE_TOKEN": storageHTTPTestToken}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.address != "127.0.0.1:8081" || !cfg.loopback || cfg.advertise || cfg.skipDirectorySync || cfg.tlsConfig != nil {
		t.Fatalf("unsafe defaults: address=%q loopback=%v advertise=%v skip-sync=%v TLS=%v", cfg.address, cfg.loopback, cfg.advertise, cfg.skipDirectorySync, cfg.tlsConfig != nil)
	}
}

func TestStorageHTTPConfigRejectsUnsafeSettings(t *testing.T) {
	for name, extra := range map[string]map[string]string{
		"missing-credential":                        {"SENTRY_STORAGE_TOKEN": ""},
		"short-credential":                          {"SENTRY_STORAGE_TOKEN": "short"},
		"connection-credential-is-not-storage-auth": {"SENTRY_STORAGE_TOKEN": "", "NEXUS_AUTH_TOKEN": storageHTTPTestToken},
		"credential-whitespace":                     {"SENTRY_STORAGE_TOKEN": storageHTTPTestToken + "\n"},
		"credential-invalid-character":              {"SENTRY_STORAGE_TOKEN": storageHTTPTestToken + ":"},
		"wildcard-cleartext":                        {"SENTRY_STORAGE_BIND": "0.0.0.0"},
		"ipv6-wildcard-cleartext":                   {"SENTRY_STORAGE_BIND": "::"},
		"remote-cleartext":                          {"SENTRY_STORAGE_BIND": "192.0.2.10"},
		"hostname":                                  {"SENTRY_STORAGE_BIND": "storage.example"},
		"partial-tls":                               {"SENTRY_STORAGE_TLS_CERT": "missing.pem"},
		"unloadable-tls":                            {"SENTRY_STORAGE_TLS_CERT": "missing.pem", "SENTRY_STORAGE_TLS_KEY": "missing.key"},
		"loopback-advertisement":                    {"SENTRY_STORAGE_ADVERTISE": "true"},
		"invalid-advertisement-flag":                {"SENTRY_STORAGE_ADVERTISE": "yes"},
		"invalid-durability-flag":                   {"SENTRY_STORAGE_UNSAFE_SKIP_DIRECTORY_SYNC": "yes"},
	} {
		t.Run(name, func(t *testing.T) {
			values := map[string]string{"SENTRY_STORAGE_TOKEN": storageHTTPTestToken}
			for k, v := range extra {
				values[k] = v
			}
			if _, err := loadStorageHTTPConfig(8081, storageHTTPTestEnv(values)); err == nil {
				t.Fatal("unsafe configuration accepted")
			}
		})
	}
	for _, port := range []int{0, -1, 65536} {
		if _, err := loadStorageHTTPConfig(port, storageHTTPTestEnv(map[string]string{"SENTRY_STORAGE_TOKEN": storageHTTPTestToken})); err == nil {
			t.Fatalf("invalid port accepted: %d", port)
		}
	}
}

func TestStorageHTTPConfigExplicitTLS(t *testing.T) {
	cert, key := storageHTTPTestTLSFiles(t, t.TempDir())
	for _, prefix := range []string{"SENTRY_STORAGE_TLS_", "SENTRY_TLS_"} {
		t.Run(prefix, func(t *testing.T) {
			cfg, err := loadStorageHTTPConfig(8081, storageHTTPTestEnv(map[string]string{
				"SENTRY_STORAGE_TOKEN": storageHTTPTestToken, "SENTRY_STORAGE_BIND": "0.0.0.0",
				prefix + "CERT": cert, prefix + "KEY": key,
			}))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.tlsConfig == nil || cfg.tlsConfig.MinVersion < tls.VersionTLS12 || cfg.loopback || cfg.advertise {
				t.Fatal("remote TLS configuration was downgraded or advertised by default")
			}
		})
	}
}

func TestStorageHTTPRequiresBearerForEveryMethod(t *testing.T) {
	h, dir := storageHTTPTestHandler(t)
	file := filepath.Join(dir, "object")
	if err := os.WriteFile(file, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"GET", "HEAD", "PUT", "MKCOL", "DELETE", "OPTIONS", "PROPFIND"} {
		for _, auth := range []string{"", "Bearer wrong", "Basic " + storageHTTPTestToken, "Bearer " + storageHTTPTestToken + " "} {
			r := httptest.NewRequest(method, "/object", strings.NewReader("bad"))
			r.Header.Set("Authorization", auth)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") == "" {
				t.Fatalf("%s without a valid bearer: %d", method, w.Code)
			}
		}
	}
	r := storageHTTPTestRequest("GET", "/object", nil)
	r.Header.Add("Authorization", "Bearer "+storageHTTPTestToken)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("duplicate Authorization headers accepted: %d", w.Code)
	}
	data, err := os.ReadFile(file)
	if err != nil || string(data) != "original" {
		t.Fatalf("unauthorized request changed data: %q, %v", data, err)
	}
}

func TestStorageHTTPRejectsUnsafePaths(t *testing.T) {
	h, _ := storageHTTPTestHandler(t)
	for _, target := range []string{
		"/../outside", "/a/../../outside", "/a/./object", "//outside", "/a//b", "/a\\..\\outside",
		"/C:/outside", "/object:stream", "/.storage38-temp", "/a/.STORAGE38-temp", "/mesh-key.pem",
		"/MESH-CERT.PEM", "/mesh-key.pem.", "/bad\x00name", "/bad\x7fname", "/\xff",
	} {
		for _, method := range []string{"GET", "HEAD", "PUT", "MKCOL", "DELETE"} {
			r := storageHTTPTestRequest(method, "/", strings.NewReader("bad"))
			r.URL.Path = target
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != http.StatusForbidden {
				t.Fatalf("%s %q accepted: %d", method, target, w.Code)
			}
		}
	}
	for _, target := range []string{"/%2e%2e/outside", "/a%2f..%2foutside", "/a%5c..%5coutside"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, storageHTTPTestRequest("GET", target, nil))
		if w.Code != http.StatusForbidden {
			t.Fatalf("escaped unsafe path accepted: %s -> %d", target, w.Code)
		}
	}
	for _, method := range []string{"PUT", "MKCOL", "DELETE"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, storageHTTPTestRequest(method, "/", nil))
		if w.Code != http.StatusForbidden {
			t.Fatalf("root mutation accepted: %s -> %d", method, w.Code)
		}
	}
}

func TestStorageHTTPRejectsSymlinkEscapes(t *testing.T) {
	h, dir := storageHTTPTestHandler(t)
	outside := t.TempDir()
	file := filepath.Join(outside, "object")
	if err := os.WriteFile(file, []byte("outside-secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "escape")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(file, filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"/escape/object", "/alias"} {
		for _, method := range []string{"GET", "HEAD", "PUT", "MKCOL", "DELETE"} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, storageHTTPTestRequest(method, target, strings.NewReader("attacker")))
			if w.Code >= 200 && w.Code < 400 {
				t.Fatalf("symlink escape accepted: %s %s -> %d", method, target, w.Code)
			}
			if strings.Contains(w.Body.String(), "outside-secret") || strings.Contains(w.Body.String(), outside) {
				t.Fatal("response leaked outside data or filesystem paths")
			}
		}
	}
	data, err := os.ReadFile(file)
	if err != nil || string(data) != "outside-secret" {
		t.Fatalf("outside file changed: %q, %v", data, err)
	}
}

type storageHTTPReadFunc func([]byte) (int, error)

func (f storageHTTPReadFunc) Read(p []byte) (int, error) { return f(p) }

func TestStorageHTTPPutFailurePreservesObjects(t *testing.T) {
	for _, existing := range []bool{false, true} {
		for _, failure := range []string{"copy-error", "short-body", "canceled-during-read"} {
			t.Run(fmt.Sprintf("existing=%v/%s", existing, failure), func(t *testing.T) {
				h, dir := storageHTTPTestHandler(t)
				file := filepath.Join(dir, "object")
				if existing {
					if err := os.WriteFile(file, []byte("original"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				var body io.Reader
				length := int64(-1)
				switch failure {
				case "copy-error":
					body = storageHTTPReadFunc(func(p []byte) (int, error) { return copy(p, "partial"), errors.New("source interrupted") })
				case "short-body":
					body, length = strings.NewReader("partial"), 100
				case "canceled-during-read":
					body = storageHTTPReadFunc(func(p []byte) (int, error) { cancel(); return copy(p, "partial"), nil })
				}
				r := storageHTTPTestRequest("PUT", "/object", body).WithContext(ctx)
				r.ContentLength = length
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code < 400 {
					t.Fatalf("failed upload reported success: %d", w.Code)
				}
				data, err := os.ReadFile(file)
				if existing && (err != nil || string(data) != "original") {
					t.Fatalf("failed upload replaced original: %q, %v", data, err)
				}
				if !existing && !os.IsNotExist(err) {
					t.Fatalf("failed upload published a new object: %q, %v", data, err)
				}
				entries, err := os.ReadDir(dir)
				if err != nil {
					t.Fatal(err)
				}
				for _, entry := range entries {
					if strings.HasPrefix(entry.Name(), ".storage38-") {
						t.Fatal("failed upload left staging data")
					}
				}
			})
		}
	}
}

func TestStorageHTTPPutPublishesOnlyAfterCompleteUpload(t *testing.T) {
	h, dir := storageHTTPTestHandler(t)
	file := filepath.Join(dir, "object")
	if err := os.WriteFile(file, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	read := false
	body := storageHTTPReadFunc(func(p []byte) (int, error) {
		data, err := os.ReadFile(file)
		if err != nil || string(data) != "original" {
			t.Fatalf("object changed before upload completion: %q, %v", data, err)
		}
		if read {
			return 0, io.EOF
		}
		read = true
		return copy(p, "replacement"), nil
	})
	r := storageHTTPTestRequest("PUT", "/object", body)
	r.ContentLength = -1
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	data, err := os.ReadFile(file)
	if w.Code != http.StatusCreated || err != nil || string(data) != "replacement" {
		t.Fatalf("completed upload: status=%d data=%q err=%v", w.Code, data, err)
	}
}

type storageHTTPFailingPut struct{ storageHTTPBackend }

func (b storageHTTPFailingPut) PutStream(ctx context.Context, key string, r io.Reader) error {
	if err := b.storageHTTPBackend.PutStream(ctx, key, r); err != nil {
		return err
	}
	return fmt.Errorf("published: %w", storage.ErrDurability)
}

func TestStorageHTTPDurabilityFailureIsNotCreated(t *testing.T) {
	h, dir := storageHTTPTestHandler(t)
	h.backend = storageHTTPFailingPut{h.backend}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, storageHTTPTestRequest("PUT", "/object", strings.NewReader("visible")))
	if w.Code != http.StatusInternalServerError || w.Header().Get("X-Sentry-Storage-Outcome") != "applied-durability-unconfirmed" {
		t.Fatalf("unconfirmed publication misreported: %d %s", w.Code, w.Body)
	}
	data, err := os.ReadFile(filepath.Join(dir, "object"))
	if err != nil || string(data) != "visible" || !strings.Contains(w.Body.String(), "inspect state before retrying") {
		t.Fatalf("publication semantics lost: %q %v %s", data, err, w.Body)
	}
}

func TestStorageHTTPGetHeadRangeAndListing(t *testing.T) {
	h, dir := storageHTTPTestHandler(t)
	if err := os.WriteFile(filepath.Join(dir, "file name"), []byte("abcdef"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"GET", "HEAD"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, storageHTTPTestRequest(method, "/file%20name", nil))
		if w.Code != 200 || w.Header().Get("Content-Length") != "6" || (method == "HEAD" && w.Body.Len() != 0) || (method == "GET" && w.Body.String() != "abcdef") {
			t.Fatalf("file %s: status=%d headers=%v body=%q", method, w.Code, w.Header(), w.Body.String())
		}
	}
	r := storageHTTPTestRequest("GET", "/file%20name", nil)
	r.Header.Set("Range", "bytes=1-3")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusPartialContent || w.Body.String() != "bcd" {
		t.Fatalf("range read: %d %q", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, storageHTTPTestRequest("GET", "/?format=json", nil))
	var listing []struct {
		Name    string `json:"name"`
		Size    int64  `json:"size"`
		ModTime int64  `json:"mod_time"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listing); w.Code != http.StatusOK || err != nil || len(listing) != 1 || listing[0].Name != "file name" || listing[0].Size != 6 || listing[0].ModTime == 0 {
		t.Fatalf("Nexus listing compatibility: %s, %v", w.Body, err)
	}
}

func TestStorageHTTPDirectoryMutations(t *testing.T) {
	h, dir := storageHTTPTestHandler(t)
	for _, operation := range []struct {
		method, target, body string
		status               int
	}{
		{"MKCOL", "/parent/child", "", http.StatusCreated},
		{"PUT", "/parent/child/object", "complete", http.StatusCreated},
		{"DELETE", "/parent", "", http.StatusNoContent},
		{"DELETE", "/parent", "", http.StatusNotFound},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, storageHTTPTestRequest(operation.method, operation.target, strings.NewReader(operation.body)))
		if w.Code != operation.status {
			t.Fatalf("%s %s: status=%d body=%s", operation.method, operation.target, w.Code, w.Body)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "parent")); !os.IsNotExist(err) {
		t.Fatalf("recursive deletion did not remove the tree: %v", err)
	}
}

type storageHTTPCancelingList struct {
	storageHTTPBackend
	cancel context.CancelFunc
}

func (b storageHTTPCancelingList) List(ctx context.Context, key string) ([]storage.ObjectInfo, error) {
	objects, err := b.storageHTTPBackend.List(ctx, key)
	b.cancel()
	return objects, err
}

func TestStorageHTTPDirectoryCancellationIsNotPartialSuccess(t *testing.T) {
	h, dir := storageHTTPTestHandler(t)
	if err := os.WriteFile(filepath.Join(dir, "object"), []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.backend = storageHTTPCancelingList{h.backend, cancel}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, storageHTTPTestRequest("GET", "/", nil).WithContext(ctx))
	if w.Code != http.StatusRequestTimeout {
		t.Fatalf("canceled directory read reported a partial success: %d %s", w.Code, w.Body)
	}
}

func TestStorageHTTPHidesTLSMaterialAndAliases(t *testing.T) {
	h, dir := storageHTTPTestHandler(t)
	key := filepath.Join(dir, "mesh-key.pem")
	if err := os.WriteFile(key, []byte("private-key-data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(key, filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"/mesh-key.pem", "/alias"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, storageHTTPTestRequest("GET", target, nil))
		if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "private-key-data") {
			t.Fatalf("TLS key exposed through %s: %d %s", target, w.Code, w.Body)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, storageHTTPTestRequest("GET", "/", nil))
	if w.Code != 200 || w.Body.String() != "[]" {
		t.Fatalf("TLS material exposed in listing: %d %s", w.Code, w.Body)
	}
}

func TestStorageHTTPRejectsTLSMaterialInExport(t *testing.T) {
	dir := t.TempDir()
	cert, key := storageHTTPTestTLSFiles(t, dir)
	cfg := storageHTTPConfig{certFile: cert, keyFile: key, tokenHash: sha256.Sum256([]byte(storageHTTPTestToken))}
	if _, err := newStorageHTTPHandler(dir, cfg); err == nil {
		t.Fatal("TLS private key inside export accepted")
	}
}

func TestStorageHTTPAdvertisementRequiresRemoteTLSOptIn(t *testing.T) {
	cfg, err := loadStorageHTTPConfig(8081, storageHTTPTestEnv(map[string]string{"SENTRY_STORAGE_TOKEN": storageHTTPTestToken}))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := storageHTTPMount("node", cfg); ok {
		t.Fatal("default loopback listener advertised")
	}
	cert, key := storageHTTPTestTLSFiles(t, t.TempDir())
	values := map[string]string{"SENTRY_STORAGE_TOKEN": storageHTTPTestToken, "SENTRY_STORAGE_BIND": "0.0.0.0", "SENTRY_STORAGE_TLS_CERT": cert, "SENTRY_STORAGE_TLS_KEY": key}
	cfg, err = loadStorageHTTPConfig(8081, storageHTTPTestEnv(values))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := storageHTTPMount("node", cfg); ok {
		t.Fatal("remote listener advertised without opt-in")
	}
	values["SENTRY_STORAGE_ADVERTISE"] = "true"
	cfg, err = loadStorageHTTPConfig(8081, storageHTTPTestEnv(values))
	if err != nil {
		t.Fatal(err)
	}
	mount, ok := storageHTTPMount("node", cfg)
	if !ok || mount.Options["auth"] != "bearer" || mount.Options["tls"] != "true" || mount.Options["port"] != "8081" {
		t.Fatalf("configured mount not advertised: %v", mount)
	}
	data, err := json.Marshal(mount)
	if err != nil || strings.Contains(string(data), storageHTTPTestToken) || strings.Contains(string(data), key) || mount.Options["dir"] != "" {
		t.Fatalf("advertisement leaked configuration: %s %v", data, err)
	}
}

func TestStorageHTTPHandlerUnavailableBeforeListener(t *testing.T) {
	a := &agent{storageDir: t.TempDir()}
	w := httptest.NewRecorder()
	a.handleStorageRequest(w, storageHTTPTestRequest("PUT", "/object", strings.NewReader("bad")))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("handler served without a validated listener: %d", w.Code)
	}
	if _, err := os.Stat(filepath.Join(a.storageDir, "object")); !os.IsNotExist(err) {
		t.Fatalf("uninitialized handler touched storage: %v", err)
	}
}

func TestStorageHTTPServerFailsClosedBeforeBind(t *testing.T) {
	for name, values := range map[string]map[string]string{
		"missing-token":      {"SENTRY_STORAGE_TOKEN": ""},
		"remote-without-TLS": {"SENTRY_STORAGE_BIND": "0.0.0.0"},
		"bad-configured-TLS": {"SENTRY_STORAGE_TLS_CERT": "missing.pem", "SENTRY_STORAGE_TLS_KEY": "missing.key"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, option := range []string{"SENTRY_DISABLE_STORAGE", "SENTRY_STORAGE_BIND", "SENTRY_STORAGE_ADVERTISE", "SENTRY_STORAGE_UNSAFE_SKIP_DIRECTORY_SYNC", "SENTRY_STORAGE_TLS_CERT", "SENTRY_STORAGE_TLS_KEY", "SENTRY_TLS_CERT", "SENTRY_TLS_KEY"} {
				t.Setenv(option, "")
			}
			t.Setenv("SENTRY_STORAGE_TOKEN", storageHTTPTestToken)
			for option, value := range values {
				t.Setenv(option, value)
			}
			a := &agent{storagePort: 8081, storageDir: filepath.Join(t.TempDir(), "uncreated")}
			a.startStorageServer()
			if _, ready := storageHTTPListeners.Load(a); ready {
				t.Fatal("invalid configuration registered a listener")
			}
			if _, err := os.Stat(a.storageDir); !os.IsNotExist(err) {
				t.Fatalf("invalid configuration initialized the backend: %v", err)
			}
		})
	}
}
