package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/omega-vps/protocol"
)

var globalEdgeCache = &edgeCacheRuntime{}

type edgeCacheRuntime struct {
	mu      sync.Mutex
	server  *http.Server
	listen  string
	cache   *edgeCacheServer
	started time.Time
}

type edgeCacheServer struct {
	coreBase       string
	token          string
	nodeID         string
	cacheDir       string
	maxCacheBytes  int64
	maxObjectBytes int64
	client         *http.Client
	metaMu         sync.Mutex
	meta           map[string]edgeResolvedDownload
}

type edgeResolvedDownload struct {
	Token   string    `json:"token"`
	Name    string    `json:"name"`
	URL     string    `json:"url"`
	Expires time.Time `json:"expires"`
}

type edgeOriginMeta struct {
	Size        int64
	ContentType string
}

func (a *agent) startEdgeCacheFromCommand(params map[string]string) protocol.CommandResult {
	port := 8088
	if raw := firstParam(params, "port", "edge_port"); raw != "" {
		p, err := strconv.Atoi(raw)
		if err != nil || p < 1 || p > 65535 {
			return protocol.CommandResult{Success: false, Output: "invalid edge port"}
		}
		port = p
	}
	listen := firstParam(params, "listen")
	if listen == "" {
		listen = fmt.Sprintf(":%d", port)
	}
	cacheDir := firstParam(params, "cache_dir")
	if cacheDir == "" {
		cacheDir = os.Getenv("FABRIC_EDGE_CACHE_DIR")
	}
	if cacheDir == "" {
		cacheDir = defaultEdgeCacheDir()
	}
	maxCacheBytes := parseBytes(firstParam(params, "max_cache_bytes"), 200*1024*1024*1024)
	maxObjectBytes := parseBytes(firstParam(params, "max_object_bytes"), 100*1024*1024*1024)
	coreBase := os.Getenv("FABRIC_CORE_HTTP")
	if coreBase == "" {
		scheme := "http"
		if a.nexusURL.Scheme == "wss" {
			scheme = "https"
		}
		coreBase = fmt.Sprintf("%s://%s:%d", scheme, a.baseHost, a.basePort)
	}
	coreBase = strings.TrimRight(coreBase, "/")

	globalEdgeCache.mu.Lock()
	defer globalEdgeCache.mu.Unlock()
	if globalEdgeCache.server != nil {
		return protocol.CommandResult{Success: true, Output: fmt.Sprintf("edge cache already running listen=%s cache_dir=%s since=%s", globalEdgeCache.listen, globalEdgeCache.cache.cacheDir, globalEdgeCache.started.Format(time.RFC3339))}
	}
	if err := os.MkdirAll(filepath.Join(cacheDir, "objects"), 0700); err != nil {
		return protocol.CommandResult{Success: false, Output: "create cache dir: " + err.Error()}
	}
	if err := os.MkdirAll(filepath.Join(cacheDir, "ranges"), 0700); err != nil {
		return protocol.CommandResult{Success: false, Output: "create range cache dir: " + err.Error()}
	}

	edge := &edgeCacheServer{
		coreBase:       coreBase,
		token:          a.token,
		nodeID:         a.id,
		cacheDir:       cacheDir,
		maxCacheBytes:  maxCacheBytes,
		maxObjectBytes: maxObjectBytes,
		client:         edgeHTTPClient(),
		meta:           make(map[string]edgeResolvedDownload),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", edge.handleHealth)
	mux.HandleFunc("/dl/", edge.handleDownload)
	srv := &http.Server{Addr: listen, Handler: edgeSecurityHeaders(mux), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return protocol.CommandResult{Success: false, Output: "listen edge cache: " + err.Error()}
	}
	globalEdgeCache.server = srv
	globalEdgeCache.listen = listen
	globalEdgeCache.cache = edge
	globalEdgeCache.started = time.Now()
	a.addServiceAdvert("fabric-edge-cache", port)
	go func() {
		slog.Info("Edge cache listening", "listen", listen, "cache_dir", cacheDir, "core", coreBase)
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("Edge cache server stopped", "error", err)
		}
	}()
	return protocol.CommandResult{Success: true, Output: fmt.Sprintf("edge cache started listen=%s cache_dir=%s core=%s max_cache_bytes=%d max_object_bytes=%d", listen, cacheDir, coreBase, maxCacheBytes, maxObjectBytes)}
}

func edgeHTTPClient() *http.Client {
	insecure := os.Getenv("SENTRY_TLS_INSECURE")
	if insecure == "" {
		insecure = os.Getenv("FABRIC_TLS_INSECURE")
	}
	return &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: insecure == "1"}}}
}

func (e *edgeCacheServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true, "node_id": e.nodeID, "cache_dir": e.cacheDir, "core": e.coreBase})
}

func (e *edgeCacheServer) handleDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/dl/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	token := parts[0]
	share, err := e.resolve(r.Context(), token)
	if err != nil {
		http.Error(w, "resolve download token: "+err.Error(), http.StatusBadGateway)
		return
	}
	originURL, err := url.Parse(share.URL)
	if err != nil || (originURL.Scheme != "http" && originURL.Scheme != "https") || originURL.Host == "" {
		http.Error(w, "invalid resolved origin", http.StatusBadGateway)
		return
	}
	if err := edgeValidateOrigin(originURL); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	meta, err := e.originMeta(r.Context(), share.URL)
	if err != nil {
		http.Error(w, "origin metadata: "+err.Error(), http.StatusBadGateway)
		return
	}
	if meta.Size > e.maxObjectBytes {
		http.Error(w, "object exceeds edge max_object_bytes", http.StatusRequestEntityTooLarge)
		return
	}
	e.setDownloadHeaders(w, share, meta)
	objectPath := e.objectPath(token)
	if st, err := os.Stat(objectPath); err == nil && st.Size() == meta.Size {
		f, err := os.Open(objectPath)
		if err != nil {
			http.Error(w, "open cached object", http.StatusInternalServerError)
			return
		}
		defer f.Close()
		http.ServeContent(w, r, share.Name, st.ModTime(), f)
		return
	}
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Length", strconv.FormatInt(meta.Size, 10))
		w.WriteHeader(http.StatusOK)
		return
	}
	if rawRange := strings.TrimSpace(r.Header.Get("Range")); rawRange != "" {
		br, err := edgeParseSingleRange(rawRange, meta.Size)
		if err != nil {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", meta.Size))
			http.Error(w, err.Error(), http.StatusRequestedRangeNotSatisfiable)
			return
		}
		e.serveRange(w, r, share, meta, br)
		return
	}
	e.streamFull(w, r, share, meta)
}

func (e *edgeCacheServer) setDownloadHeaders(w http.ResponseWriter, share edgeResolvedDownload, meta edgeOriginMeta) {
	ctype := meta.ContentType
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", share.Name))
	w.Header().Set("X-Fabric-Edge-Cache", "true")
	w.Header().Set("X-Fabric-Edge-Node", e.nodeID)
}

func (e *edgeCacheServer) serveRange(w http.ResponseWriter, r *http.Request, share edgeResolvedDownload, meta edgeOriginMeta, br edgeByteRange) {
	chunkPath := e.rangePath(share.Token, br.Start, br.End)
	if st, err := os.Stat(chunkPath); err == nil && st.Size() == br.End-br.Start+1 {
		f, err := os.Open(chunkPath)
		if err != nil {
			http.Error(w, "open cached range", http.StatusInternalServerError)
			return
		}
		defer f.Close()
		w.Header().Set("Content-Length", strconv.FormatInt(st.Size(), 10))
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", br.Start, br.End, meta.Size))
		w.Header().Set("X-Fabric-Edge-Cache-Status", "HIT")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.Copy(w, f)
		return
	}
	req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, share.URL, nil)
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", br.Start, br.End))
	resp, err := e.client.Do(req)
	if err != nil {
		http.Error(w, "origin range fetch: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusOK {
		http.Error(w, "origin range status: "+resp.Status, http.StatusBadGateway)
		return
	}
	tmp := chunkPath + ".tmp"
	_ = os.MkdirAll(filepath.Dir(chunkPath), 0700)
	file, err := os.Create(tmp)
	if err != nil {
		http.Error(w, "create range cache: "+err.Error(), http.StatusInternalServerError)
		return
	}
	defer file.Close()
	w.Header().Set("Content-Length", strconv.FormatInt(br.End-br.Start+1, 10))
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", br.Start, br.End, meta.Size))
	w.Header().Set("X-Fabric-Edge-Cache-Status", "MISS")
	w.WriteHeader(http.StatusPartialContent)
	mw := io.MultiWriter(w, file)
	written, copyErr := io.Copy(mw, resp.Body)
	if copyErr == nil && written == br.End-br.Start+1 {
		_ = file.Close()
		_ = os.Rename(tmp, chunkPath)
		go e.prune()
		return
	}
	_ = os.Remove(tmp)
}

func (e *edgeCacheServer) streamFull(w http.ResponseWriter, r *http.Request, share edgeResolvedDownload, meta edgeOriginMeta) {
	req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, share.URL, nil)
	resp, err := e.client.Do(req)
	if err != nil {
		http.Error(w, "origin fetch: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		http.Error(w, "origin status: "+resp.Status, http.StatusBadGateway)
		return
	}
	objectPath := e.objectPath(share.Token)
	tmp := objectPath + ".tmp"
	_ = os.MkdirAll(filepath.Dir(objectPath), 0700)
	file, err := os.Create(tmp)
	if err != nil {
		http.Error(w, "create object cache: "+err.Error(), http.StatusInternalServerError)
		return
	}
	defer file.Close()
	w.Header().Set("Content-Length", strconv.FormatInt(meta.Size, 10))
	w.Header().Set("X-Fabric-Edge-Cache-Status", "MISS")
	w.WriteHeader(http.StatusOK)
	written, copyErr := io.Copy(io.MultiWriter(w, file), resp.Body)
	if copyErr == nil && written == meta.Size {
		_ = file.Close()
		_ = os.Rename(tmp, objectPath)
		go e.prune()
		return
	}
	_ = os.Remove(tmp)
}

func (e *edgeCacheServer) resolve(ctx context.Context, token string) (edgeResolvedDownload, error) {
	e.metaMu.Lock()
	if share, ok := e.meta[token]; ok && time.Now().Before(share.Expires) {
		e.metaMu.Unlock()
		return share, nil
	}
	e.metaMu.Unlock()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.coreBase+"/api/download/resolve?token="+url.QueryEscape(token), nil)
	if err != nil {
		return edgeResolvedDownload{}, err
	}
	req.Header.Set("Authorization", "Bearer "+e.token)
	resp, err := e.client.Do(req)
	if err != nil {
		return edgeResolvedDownload{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return edgeResolvedDownload{}, fmt.Errorf("core returned %s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	var share edgeResolvedDownload
	if err := json.NewDecoder(resp.Body).Decode(&share); err != nil {
		return edgeResolvedDownload{}, err
	}
	if share.Token == "" || share.URL == "" || share.Name == "" || time.Now().After(share.Expires) {
		return edgeResolvedDownload{}, fmt.Errorf("invalid/expired share metadata")
	}
	e.metaMu.Lock()
	e.meta[token] = share
	e.metaMu.Unlock()
	return share, nil
}

func (e *edgeCacheServer) originMeta(ctx context.Context, origin string) (edgeOriginMeta, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodHead, origin, nil)
	resp, err := e.client.Do(req)
	if err == nil && resp != nil && resp.StatusCode < 400 && resp.ContentLength > 0 {
		defer resp.Body.Close()
		return edgeOriginMeta{Size: resp.ContentLength, ContentType: resp.Header.Get("Content-Type")}, nil
	}
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	req, _ = http.NewRequestWithContext(ctx, http.MethodGet, origin, nil)
	req.Header.Set("Range", "bytes=0-0")
	resp, err = e.client.Do(req)
	if err != nil {
		return edgeOriginMeta{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		return edgeOriginMeta{}, fmt.Errorf("origin does not support HEAD metadata or Range probe: %s", resp.Status)
	}
	cr := resp.Header.Get("Content-Range")
	slash := strings.LastIndex(cr, "/")
	if slash < 0 || slash == len(cr)-1 {
		return edgeOriginMeta{}, fmt.Errorf("invalid Content-Range %q", cr)
	}
	size, err := strconv.ParseInt(cr[slash+1:], 10, 64)
	if err != nil || size <= 0 {
		return edgeOriginMeta{}, fmt.Errorf("invalid Content-Range size")
	}
	return edgeOriginMeta{Size: size, ContentType: resp.Header.Get("Content-Type")}, nil
}

func (e *edgeCacheServer) objectPath(token string) string {
	return filepath.Join(e.cacheDir, "objects", safeHash(token)+".obj")
}

func (e *edgeCacheServer) rangePath(token string, start, end int64) string {
	return filepath.Join(e.cacheDir, "ranges", safeHash(fmt.Sprintf("%s:%d:%d", token, start, end))+".rng")
}

func (e *edgeCacheServer) prune() {
	if e.maxCacheBytes <= 0 {
		return
	}
	type item struct {
		path string
		size int64
		mod  time.Time
	}
	var items []item
	var total int64
	_ = filepath.WalkDir(e.cacheDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(p, ".tmp") {
			return nil
		}
		st, err := d.Info()
		if err != nil {
			return nil
		}
		total += st.Size()
		items = append(items, item{path: p, size: st.Size(), mod: st.ModTime()})
		return nil
	})
	if total <= e.maxCacheBytes {
		return
	}
	sort.Slice(items, func(i, j int) bool { return items[i].mod.Before(items[j].mod) })
	for _, it := range items {
		if total <= e.maxCacheBytes {
			return
		}
		if err := os.Remove(it.path); err == nil {
			total -= it.size
		}
	}
}

func edgeSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func edgeValidateOrigin(u *url.URL) error {
	if strings.EqualFold(os.Getenv("FABRIC_ALLOW_PRIVATE_DOWNLOAD_ORIGINS"), "1") {
		return nil
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("origin host required")
	}
	lower := strings.ToLower(strings.TrimSuffix(host, "."))
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") || strings.HasSuffix(lower, ".local") {
		return fmt.Errorf("private/local download origins are blocked by edge")
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		return fmt.Errorf("origin DNS lookup failed: %w", err)
	}
	for _, ip := range ips {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
			return fmt.Errorf("private/local download origin IP %s is blocked by edge", ip.String())
		}
	}
	return nil
}

type edgeByteRange struct{ Start, End int64 }

func edgeParseSingleRange(raw string, size int64) (edgeByteRange, error) {
	if size <= 0 || !strings.HasPrefix(raw, "bytes=") {
		return edgeByteRange{}, fmt.Errorf("invalid byte range")
	}
	spec := strings.TrimSpace(strings.TrimPrefix(raw, "bytes="))
	if spec == "" || strings.Contains(spec, ",") {
		return edgeByteRange{}, fmt.Errorf("only a single byte range is supported")
	}
	parts := strings.SplitN(spec, "-", 2)
	if len(parts) != 2 {
		return edgeByteRange{}, fmt.Errorf("invalid byte range")
	}
	if parts[0] == "" {
		suffix, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || suffix <= 0 {
			return edgeByteRange{}, fmt.Errorf("invalid suffix byte range")
		}
		if suffix > size {
			suffix = size
		}
		return edgeByteRange{Start: size - suffix, End: size - 1}, nil
	}
	start, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || start < 0 {
		return edgeByteRange{}, fmt.Errorf("invalid byte range start")
	}
	end := size - 1
	if parts[1] != "" {
		end, err = strconv.ParseInt(parts[1], 10, 64)
		if err != nil || end < 0 {
			return edgeByteRange{}, fmt.Errorf("invalid byte range end")
		}
	}
	if start >= size || end < start {
		return edgeByteRange{}, fmt.Errorf("byte range not satisfiable")
	}
	if end >= size {
		end = size - 1
	}
	return edgeByteRange{Start: start, End: end}, nil
}

func safeHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func defaultEdgeCacheDir() string {
	if runtimeDir := os.Getenv("XDG_CACHE_HOME"); runtimeDir != "" {
		return filepath.Join(runtimeDir, "fabric-edge-cache")
	}
	if dir, err := os.UserCacheDir(); err == nil && dir != "" {
		return filepath.Join(dir, "fabric-edge-cache")
	}
	return filepath.Join(os.TempDir(), "fabric-edge-cache")
}

func firstParam(params map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(params[k]); v != "" {
			return v
		}
	}
	return ""
}

func parseBytes(raw string, fallback int64) int64 {
	raw = strings.TrimSpace(strings.ToLower(raw))
	if raw == "" {
		return fallback
	}
	mult := int64(1)
	for _, suffix := range []struct {
		s string
		m int64
	}{{"tb", 1024 * 1024 * 1024 * 1024}, {"gb", 1024 * 1024 * 1024}, {"mb", 1024 * 1024}, {"kb", 1024}, {"b", 1}} {
		if strings.HasSuffix(raw, suffix.s) {
			mult = suffix.m
			raw = strings.TrimSpace(strings.TrimSuffix(raw, suffix.s))
			break
		}
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return fallback
	}
	if v < 0 {
		return fallback
	}
	return int64(v * float64(mult))
}
