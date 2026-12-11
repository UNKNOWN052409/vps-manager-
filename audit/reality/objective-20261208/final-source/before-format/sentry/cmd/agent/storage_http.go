package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
	"github.com/omega-vps/sentry/internal/storage"
)

// Storage credentials are deliberately separate from NEXUS_AUTH_TOKEN. No
// bearer credential is sent in advertisements, URLs, error messages or logs.
// Remote service requires an explicit certificate pair, never the legacy
// ensureTLSConfig fallback, whose private key lives inside the export tree.
type storageHTTPConfig struct {
	address            string
	port               int
	loopback           bool
	advertise          bool
	tokenHash          [sha256.Size]byte
	tlsConfig          *tls.Config
	certFile           string
	keyFile            string
	skipDirectorySync  bool
}

func loadStorageHTTPConfig(port int, getenv func(string) string) (storageHTTPConfig, error) {
	var cfg storageHTTPConfig
	if port < 1 || port > 65535 {
		return cfg, errors.New("storage port must be between 1 and 65535")
	}
	token := getenv("SENTRY_STORAGE_TOKEN")
	if len(token) < 32 || len(token) > 4096 || strings.ContainsAny(token, " \t\r\n") {
		return cfg, errors.New("SENTRY_STORAGE_TOKEN must contain 32 to 4096 bearer-token characters")
	}
	for _, c := range token {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || strings.ContainsRune("-._~+/=", c)) {
			return cfg, errors.New("SENTRY_STORAGE_TOKEN contains an invalid bearer-token character")
		}
	}
	cfg.tokenHash = sha256.Sum256([]byte(token))
	bind := getenv("SENTRY_STORAGE_BIND")
	if bind == "" || bind == "localhost" {
		bind = "127.0.0.1"
	}
	ip, err := netip.ParseAddr(bind)
	if err != nil || ip.Zone() != "" {
		return cfg, errors.New("SENTRY_STORAGE_BIND must be a literal IP address or localhost")
	}
	cfg.port = port
	cfg.loopback = ip.Unmap().IsLoopback()
	cfg.address = net.JoinHostPort(ip.String(), strconv.Itoa(port))
	for _, option := range []struct {
		name string
		dest *bool
	}{
		{"SENTRY_STORAGE_ADVERTISE", &cfg.advertise},
		{"SENTRY_STORAGE_UNSAFE_SKIP_DIRECTORY_SYNC", &cfg.skipDirectorySync},
	} {
		value := getenv(option.name)
		if value != "" && value != "true" && value != "false" {
			return cfg, fmt.Errorf("%s must be true or false", option.name)
		}
		*option.dest = value == "true"
	}
	cfg.certFile, cfg.keyFile = getenv("SENTRY_STORAGE_TLS_CERT"), getenv("SENTRY_STORAGE_TLS_KEY")
	if cfg.certFile == "" && cfg.keyFile == "" {
		cfg.certFile, cfg.keyFile = getenv("SENTRY_TLS_CERT"), getenv("SENTRY_TLS_KEY")
	}
	if (cfg.certFile == "") != (cfg.keyFile == "") {
		return cfg, errors.New("storage TLS requires both certificate and private key files")
	}
	if cfg.certFile != "" {
		cert, err := tls.LoadX509KeyPair(cfg.certFile, cfg.keyFile)
		if err != nil {
			return cfg, errors.New("cannot load configured storage TLS certificate and key")
		}
		cfg.tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}
	}
	if !cfg.loopback && cfg.tlsConfig == nil {
		return cfg, errors.New("remote storage binds require explicitly configured TLS certificate and key")
	}
	if cfg.advertise && (cfg.loopback || cfg.tlsConfig == nil) {
		return cfg, errors.New("storage advertisement requires a remote bind and configured TLS")
	}
	return cfg, nil
}

type storageHTTPBackend interface {
	Stat(context.Context, string) (os.FileInfo, error)
	OpenReadFile(context.Context, string) (*os.File, error)
	List(context.Context, string) ([]storage.ObjectInfo, error)
	PutStream(context.Context, string, io.Reader) error
	MakeDirectory(context.Context, string) error
	RemoveTree(context.Context, string) error
}

type storageHTTPHandler struct {
	backend        storageHTTPBackend
	tokenHash      [sha256.Size]byte
	protectedPaths []string
}

func newStorageHTTPHandler(dir string, cfg storageHTTPConfig) (*storageHTTPHandler, error) {
	// Explicit TLS material belongs outside the exported tree. Check resolved
	// paths too, so a configured symlink cannot quietly export a private key.
	root, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	for _, name := range []string{cfg.certFile, cfg.keyFile} {
		if name == "" {
			continue
		}
		resolved, err := filepath.EvalSymlinks(name)
		if err != nil {
			return nil, errors.New("cannot resolve configured storage TLS material")
		}
		resolved, err = filepath.Abs(resolved)
		if err != nil {
			return nil, err
		}
		if rel, err := filepath.Rel(root, resolved); err == nil && filepath.IsLocal(rel) {
			return nil, errors.New("configured storage TLS material must be outside the exported directory")
		}
	}
	b := storage.NewLocalBackendWithOptions(dir, storage.LocalBackendOptions{UnsafeSkipDirectorySync: cfg.skipDirectorySync})
	if err := b.MakeDirectory(context.Background(), "."); err != nil {
		return nil, err
	}
	return &storageHTTPHandler{
		backend: b, tokenHash: cfg.tokenHash,
		protectedPaths: []string{filepath.Join(dir, "mesh-key.pem"), filepath.Join(dir, "mesh-cert.pem"), cfg.certFile, cfg.keyFile},
	}, nil
}

func storageHTTPKey(urlPath string) (string, error) {
	if !strings.HasPrefix(urlPath, "/") || strings.ContainsAny(urlPath, "\\:") {
		return "", fs.ErrPermission
	}
	key := strings.TrimSuffix(strings.TrimPrefix(urlPath, "/"), "/")
	if key == "" && urlPath == "/" {
		return ".", nil
	}
	if !fs.ValidPath(key) {
		return "", fs.ErrPermission
	}
	for _, c := range key {
		if c < 32 || c == 127 {
			return "", fs.ErrPermission
		}
	}
	for _, part := range strings.Split(key, "/") {
		lower := strings.ToLower(part)
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || strings.HasPrefix(lower, ".storage38-") || lower == "mesh-key.pem" || lower == "mesh-cert.pem" {
			return "", fs.ErrPermission
		}
	}
	return key, nil
}

func (h *storageHTTPHandler) protected(info os.FileInfo) bool {
	for _, name := range h.protectedPaths {
		if name == "" {
			continue
		}
		if secret, err := os.Stat(name); err == nil && os.SameFile(info, secret) {
			return true
		}
	}
	return false
}

func (h *storageHTTPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	values := r.Header.Values("Authorization")
	var supplied string
	if len(values) == 1 {
		scheme, value, found := strings.Cut(values[0], " ")
		if found && strings.EqualFold(scheme, "Bearer") && !strings.ContainsAny(value, " \t\r\n") {
			supplied = value
		}
	}
	digest := sha256.Sum256([]byte(supplied))
	if supplied == "" || subtle.ConstantTimeCompare(digest[:], h.tokenHash[:]) != 1 {
		w.Header().Set("WWW-Authenticate", `Bearer realm="sentry-storage"`)
		http.Error(w, "storage authentication required", http.StatusUnauthorized)
		return
	}
	key, err := storageHTTPKey(r.URL.Path)
	if err != nil {
		storageHTTPError(w, err)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && key == "." {
		storageHTTPError(w, fs.ErrPermission)
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		h.read(w, r, key)
	case http.MethodPut:
		reader := &storageHTTPRequestReader{reader: r.Body, remaining: r.ContentLength}
		if err := h.backend.PutStream(r.Context(), key, reader); err != nil {
			storageHTTPError(w, err)
			return
		}
		w.WriteHeader(http.StatusCreated)
	case "MKCOL":
		if err := h.backend.MakeDirectory(r.Context(), key); err != nil {
			storageHTTPError(w, err)
			return
		}
		w.WriteHeader(http.StatusCreated)
	case http.MethodDelete:
		if err := h.backend.RemoveTree(r.Context(), key); err != nil {
			storageHTTPError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Allow", "GET, HEAD, PUT, MKCOL, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *storageHTTPHandler) read(w http.ResponseWriter, r *http.Request, key string) {
	info, err := h.backend.Stat(r.Context(), key)
	if err != nil {
		storageHTTPError(w, err)
		return
	}
	if h.protected(info) {
		storageHTTPError(w, fs.ErrPermission)
		return
	}
	if info.IsDir() {
		objects, err := h.backend.List(r.Context(), key)
		if err != nil {
			storageHTTPError(w, err)
			return
		}
		type entry struct {
			Name    string `json:"name"`
			IsDir   bool   `json:"is_dir"`
			Size    int64  `json:"size"`
			ModTime int64  `json:"mod_time"`
		}
		result := make([]entry, 0, len(objects))
		for _, object := range objects {
			objectKey := filepath.ToSlash(object.Key)
			if _, err := storageHTTPKey("/" + objectKey); err != nil {
				continue
			}
			info, err := h.backend.Stat(r.Context(), objectKey)
			if err != nil || h.protected(info) {
				continue
			}
			result = append(result, entry{Name: path.Base(objectKey), IsDir: info.IsDir(), Size: info.Size(), ModTime: info.ModTime().Unix()})
		}
		if err := r.Context().Err(); err != nil {
			storageHTTPError(w, err)
			return
		}
		data, err := json.Marshal(result)
		if err != nil {
			storageHTTPError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		if r.Method != http.MethodHead {
			if _, err := w.Write(data); err != nil {
				slog.Warn("[Storage] Directory response failed", "err", err)
			}
		}
		return
	}
	f, err := h.backend.OpenReadFile(r.Context(), key)
	if err != nil {
		storageHTTPError(w, err)
		return
	}
	defer f.Close()
	// Use metadata of the actual opened file, including after a rename race.
	info, err = f.Stat()
	if err != nil {
		storageHTTPError(w, err)
		return
	}
	if h.protected(info) {
		storageHTTPError(w, fs.ErrPermission)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, path.Base(key), info.ModTime(), f)
}

var errStorageHTTPRequestRead = errors.New("storage: request body could not be read completely")

type storageHTTPRequestReader struct {
	reader    io.Reader
	remaining int64 // -1 means chunked/unknown length
}

func (r *storageHTTPRequestReader) Read(p []byte) (int, error) {
	if r.remaining == 0 {
		return 0, io.EOF
	}
	if r.reader == nil {
		return 0, errStorageHTTPRequestRead
	}
	if r.remaining > 0 && int64(len(p)) > r.remaining {
		p = p[:r.remaining]
	}
	n, err := r.reader.Read(p)
	if r.remaining > 0 {
		r.remaining -= int64(n)
		if err == io.EOF && r.remaining > 0 {
			err = io.ErrUnexpectedEOF
		}
	}
	if err != nil && err != io.EOF {
		err = fmt.Errorf("%w: %w", errStorageHTTPRequestRead, err)
	}
	return n, err
}

func storageHTTPError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, storage.ErrDurability):
		w.Header().Set("X-Sentry-Storage-Outcome", "applied-durability-unconfirmed")
		http.Error(w, "storage mutation applied; durability unconfirmed; inspect state before retrying", http.StatusInternalServerError)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		http.Error(w, "storage request canceled", http.StatusRequestTimeout)
	case errors.Is(err, errStorageHTTPRequestRead):
		http.Error(w, "incomplete storage upload", http.StatusBadRequest)
	case errors.Is(err, fs.ErrNotExist):
		http.Error(w, "not found", http.StatusNotFound)
	case errors.Is(err, fs.ErrPermission):
		http.Error(w, "forbidden", http.StatusForbidden)
	case errors.Is(err, fs.ErrInvalid), errors.Is(err, fs.ErrExist):
		http.Error(w, "storage path conflict", http.StatusConflict)
	default:
		// Includes os.Root escape errors. Never expose local filesystem paths.
		http.Error(w, "storage operation failed", http.StatusInternalServerError)
	}
}

type storageHTTPRuntime struct {
	config  storageHTTPConfig
	handler *storageHTTPHandler
}

// These are listener lifetimes, not agent configuration. Registry entries are
// installed only after a successful bind and removed when Serve exits.
var storageHTTPListeners sync.Map // *agent -> *storageHTTPRuntime

func (a *agent) storageHTTPResponse(w http.ResponseWriter, r *http.Request) {
	if value, ok := storageHTTPListeners.Load(a); ok {
		value.(*storageHTTPRuntime).handler.ServeHTTP(w, r)
		return
	}
	http.Error(w, "storage is unavailable", http.StatusServiceUnavailable)
}

func (a *agent) serveStorageHTTP() {
	if os.Getenv("SENTRY_DISABLE_STORAGE") == "true" {
		return
	}
	cfg, err := loadStorageHTTPConfig(a.storagePort, os.Getenv)
	if err != nil {
		slog.Warn("[Storage] Listener disabled", "err", err)
		return
	}
	handler, err := newStorageHTTPHandler(a.storageDir, cfg)
	if err != nil {
		slog.Warn("[Storage] Listener disabled: backend initialization failed", "err", err)
		return
	}
	listener, err := net.Listen("tcp", cfg.address)
	if err != nil {
		slog.Warn("[Storage] Listener disabled: bind failed", "addr", cfg.address, "err", err)
		return
	}
	defer listener.Close()
	state := &storageHTTPRuntime{config: cfg, handler: handler}
	if _, loaded := storageHTTPListeners.LoadOrStore(a, state); loaded {
		return
	}
	defer storageHTTPListeners.CompareAndDelete(a, state)
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	server := &http.Server{
		Addr: cfg.address, Handler: http.HandlerFunc(a.handleStorageRequest),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 2 * time.Minute,
		WriteTimeout: 2 * time.Minute, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	if cfg.tlsConfig != nil {
		listener = tls.NewListener(listener, cfg.tlsConfig)
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			server.Close()
		case <-done:
		}
	}()
	if cfg.skipDirectorySync {
		slog.Warn("[Storage] Directory durability explicitly disabled by SENTRY_STORAGE_UNSAFE_SKIP_DIRECTORY_SYNC=true")
	}
	slog.Info("[Storage] Authenticated listener started", "addr", cfg.address, "tls", cfg.tlsConfig != nil, "advertise", cfg.advertise)
	a.advertiseStorage()
	if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Warn("[Storage] Listener stopped", "err", err)
	}
}

func storageHTTPMount(nodeID string, cfg storageHTTPConfig) (protocol.StorageMount, bool) {
	if !cfg.advertise || cfg.loopback || cfg.tlsConfig == nil {
		return protocol.StorageMount{}, false
	}
	return protocol.StorageMount{
		ID: fmt.Sprintf("node-%s", nodeID), Driver: protocol.StorageWebDAV, MountPoint: "/mesh",
		Options: map[string]string{"port": strconv.Itoa(cfg.port), "tls": "true", "auth": "bearer"},
	}, true
}

func (a *agent) advertiseStorageHTTP() {
	value, ready := storageHTTPListeners.Load(a)
	if !ready {
		return
	}
	mount, enabled := storageHTTPMount(a.id, value.(*storageHTTPRuntime).config)
	if !enabled {
		return
	}
	a.connMu.RLock()
	conn := a.conn
	a.connMu.RUnlock()
	if conn == nil {
		return
	}
	if err := a.writeWS(conn, websocket.TextMessage, protocol.MarshalEnv(protocol.NewEnvelope(protocol.TypeStorageMount, mount)), 3*time.Second); err != nil {
		slog.Warn("[Storage] Advertise failed", "err", err)
	}
}
