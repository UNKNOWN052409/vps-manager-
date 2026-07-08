package mount

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

// FileServer is a custom HTTP/WebDAV server that serves any Backend.
// Every OS can mount this natively (Linux: davfs2, Windows: net use, macOS: Finder).
// No rclone, no FUSE libraries, no third-party tools.
type FileServer struct {
	Backend   Backend
	Port      int
	AuthToken string // optional bearer token for auth

	server   *http.Server
	listener net.Listener
}

// NewFileServer creates a file server on an available port.
// Pass port=0 to auto-assign.
// The backend is automatically wrapped in a CachedBackend to reduce
// redundant Stat/List calls during directory browsing — ls -la on 200 files
// goes from 201 backend calls to 1 list + cached stats.
func NewFileServer(backend Backend, port int, authToken string) *FileServer {
	// Wrap in cache layer — eliminates redundant backend calls for repeated
	// directory listings and file stats within the cache TTL window.
	cached := NewCachedBackend(backend)
	return &FileServer{
		Backend:   cached,
		Port:      port,
		AuthToken: authToken,
	}
}

// Start begins listening. Returns the actual port if port=0 was passed.
func (fs *FileServer) Start() (int, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", fs.Port))
	if err != nil {
		return 0, fmt.Errorf("mount listen: %w", err)
	}
	fs.listener = ln
	actualPort := ln.Addr().(*net.TCPAddr).Port

	mux := http.NewServeMux()
	mux.HandleFunc("/", fs.handleRequest)

	fs.server = &http.Server{
		Handler: mux,
		// Timeouts to prevent leaky connections
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 0, // streaming uploads
		IdleTimeout:  120 * time.Second,
	}

	go func() {
		if err := fs.server.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("[Mount] FileServer serve error: %v", err)
		}
	}()
	log.Printf("[Mount] FileServer started on port %d (backend=%T)", actualPort, fs.Backend)
	return actualPort, nil
}

// Stop shuts down the server gracefully.
// Active requests are given up to 30s to complete before forceful close.
func (fs *FileServer) Stop() {
	if fs.server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := fs.server.Shutdown(ctx); err != nil {
			log.Printf("[Mount] FileServer shutdown error: %v", err)
		}
	}
}

// URL returns the base URL for this server.
// Uses the listener's actual bound address.
func (fs *FileServer) URL() string {
	if fs.listener == nil {
		return ""
	}
	addr := fs.listener.Addr().(*net.TCPAddr)
	host := addr.IP.String()
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "localhost"
	}
	return fmt.Sprintf("http://%s:%d", host, addr.Port)
}

// ── Request Router ──

func (fs *FileServer) handleRequest(w http.ResponseWriter, r *http.Request) {
	// Auth check
	if fs.AuthToken != "" {
		auth := r.Header.Get("Authorization")
		expected := "Bearer " + fs.AuthToken
		if auth != expected {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	}

	// Normalize path
	p := r.URL.Path
	if p == "" {
		p = "/"
	}

	switch r.Method {
	case http.MethodGet:
		fs.handleGet(w, r, p)
	case http.MethodHead:
		fs.handleHead(w, r, p)
	case http.MethodPut:
		fs.handlePut(w, r, p)
	case http.MethodDelete:
		fs.handleDelete(w, r, p)
	case "MKCOL":
		fs.handleMkcol(w, r, p)
	case "MOVE":
		fs.handleMove(w, r, p)
	case "COPY":
		fs.handleCopy(w, r, p)
	case "PROPFIND":
		fs.handlePropfind(w, r, p)
	case "OPTIONS":
		w.Header().Set("DAV", "1, 2")
		w.Header().Set("Allow", "GET, HEAD, PUT, DELETE, MKCOL, MOVE, COPY, PROPFIND, OPTIONS")
		w.WriteHeader(http.StatusOK)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// ── Handlers ──

func (fs *FileServer) handleGet(w http.ResponseWriter, r *http.Request, p string) {
	// If path is a directory, list it
	info, err := fs.Backend.Stat(p)
	if err != nil {
		if os.IsNotExist(err) {
			http.Error(w, "not found", http.StatusNotFound)
		} else {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}

	if info.IsDir {
		accept := r.Header.Get("Accept")
		if strings.Contains(accept, "json") || r.URL.Query().Get("format") == "json" {
			fs.listDirJSON(w, r, p)
		} else {
			fs.listDirHTML(w, r, p)
		}
		return
	}

	// Serve file
	reader, err := fs.Backend.OpenRead(p)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	defer reader.Close()

	w.Header().Set("Content-Type", detectContentType(p))
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size, 10))
	w.Header().Set("Last-Modified", info.ModTime.UTC().Format(http.TimeFormat))
	w.WriteHeader(http.StatusOK)
	io.Copy(w, reader)
}

func (fs *FileServer) handleHead(w http.ResponseWriter, r *http.Request, p string) {
	info, err := fs.Backend.Stat(p)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", detectContentType(p))
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size, 10))
	w.Header().Set("Last-Modified", info.ModTime.UTC().Format(http.TimeFormat))
	w.WriteHeader(http.StatusOK)
}

func (fs *FileServer) handlePut(w http.ResponseWriter, r *http.Request, p string) {
	writer, err := fs.Backend.OpenWrite(p)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer writer.Close()

	written, err := io.Copy(writer, r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Length", strconv.FormatInt(written, 10))
	w.WriteHeader(http.StatusCreated)
}

func (fs *FileServer) handleDelete(w http.ResponseWriter, r *http.Request, p string) {
	err := fs.Backend.Remove(p)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (fs *FileServer) handleMkcol(w http.ResponseWriter, r *http.Request, p string) {
	err := fs.Backend.Mkdir(p)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusCreated)
}

func (fs *FileServer) handleMove(w http.ResponseWriter, r *http.Request, p string) {
	dest := r.Header.Get("Destination")
	if dest == "" {
		http.Error(w, "Destination header required", http.StatusBadRequest)
		return
	}
	// Extract path from destination URL
	destPath := extractPath(dest)
	if destPath == "" {
		http.Error(w, "invalid destination", http.StatusBadRequest)
		return
	}

	err := fs.Backend.Rename(p, destPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (fs *FileServer) handleCopy(w http.ResponseWriter, r *http.Request, p string) {
	dest := r.Header.Get("Destination")
	if dest == "" {
		http.Error(w, "Destination header required", http.StatusBadRequest)
		return
	}
	destPath := extractPath(dest)
	if destPath == "" {
		http.Error(w, "invalid destination", http.StatusBadRequest)
		return
	}

	// Read source
	reader, err := fs.Backend.OpenRead(p)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	defer reader.Close()

	// Write destination
	writer, err := fs.Backend.OpenWrite(destPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer writer.Close()

	io.Copy(writer, reader)
	w.WriteHeader(http.StatusNoContent)
}

func (fs *FileServer) handlePropfind(w http.ResponseWriter, r *http.Request, p string) {
	// Depth header tells us how deep to go
	depth := r.Header.Get("Depth")
	if depth == "" {
		depth = "1" // default: one level
	}
	depth = strings.TrimSpace(depth)

	// Collect all paths to return
	var paths []string
	paths = append(paths, p)

	if depth == "1" || depth == "infinity" {
		err := fs.walkDir(p, &paths)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}

	// Build multistatus XML response
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("DAV", "1, 2")
	w.WriteHeader(http.StatusMultiStatus)
	w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><D:multistatus xmlns:D="DAV:">`))

	for _, itemPath := range paths {
		info, err := fs.Backend.Stat(itemPath)
		if err != nil {
			continue
		}

		displayPath := itemPath
		if displayPath == "" {
			displayPath = "/"
		}

		// Escape XML special chars in path
		escaped := strings.ReplaceAll(displayPath, "&", "&amp;")
		escaped = strings.ReplaceAll(escaped, "<", "&lt;")
		escaped = strings.ReplaceAll(escaped, ">", "&gt;")

		contentType := "text/plain"
		if info.IsDir {
			contentType = "httpd/unix-directory"
		}

		fmt.Fprintf(w,
			`<D:response><D:href>%s</D:href><D:propstat><D:prop>`+
				`<D:displayname>%s</D:displayname>`+
				`<D:getcontenttype>%s</D:getcontenttype>`+
				`<D:getcontentlength>%d</D:getcontentlength>`+
				`<D:getlastmodified>%s</D:getlastmodified>`+
				`<D:resourcetype>%s</D:resourcetype>`+
				`</D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>`,
			escaped, info.Name, contentType, info.Size,
			info.ModTime.UTC().Format(http.TimeFormat),
			webdavResType(info.IsDir),
		)
	}

	w.Write([]byte(`</D:multistatus>`))
}

// walkDir collects all paths recursively.
func (fs *FileServer) walkDir(p string, paths *[]string) error {
	info, err := fs.Backend.Stat(p)
	if err != nil {
		return err
	}
	if !info.IsDir {
		return nil
	}

	entries, err := fs.Backend.List(p)
	if err != nil {
		return err
	}

	for _, e := range entries {
		childPath := path.Join(p, e.Name)
		*paths = append(*paths, childPath)
		if e.IsDir {
			if err := fs.walkDir(childPath, paths); err != nil {
				return err
			}
		}
	}
	return nil
}

// ── Directory Listing ──

func (fs *FileServer) listDirJSON(w http.ResponseWriter, r *http.Request, p string) {
	entries, err := fs.Backend.List(p)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(entries)
}

func (fs *FileServer) listDirHTML(w http.ResponseWriter, r *http.Request, p string) {
	entries, err := fs.Backend.List(p)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	write := func(s string) bool {
		if _, err := io.WriteString(w, s); err != nil {
			log.Printf("[Mount] directory listing write error: %v", err)
			return false
		}
		return true
	}
	if !write(`<!DOCTYPE html><html><head><meta charset="utf-8"><title>Index of `) {
		return
	}
	if !write(p) {
		return
	}
	if !write(`</title>
<style>body{font-family:system-ui;max-width:800px;margin:2em auto;padding:0 1em}
table{width:100%}th{text-align:left}td{padding:4px 8px}
tr:nth-child(even){background:#f5f5f5}a{color:#0066cc;text-decoration:none}
.dir{font-weight:bold}.size{text-align:right;color:#666}
.time{color:#666;font-size:0.9em}
</style></head><body><h1>Index of `) {
		return
	}
	if !write(p) {
		return
	}
	if !write(`</h1><table>
<tr><th>Name</th><th>Size</th><th>Modified</th></tr>`) {
		return
	}

	// Parent directory link
	if p != "/" {
		parent := path.Dir(strings.TrimRight(p, "/"))
		if parent == "." {
			parent = "/"
		}
		if _, err := fmt.Fprintf(w, `<tr><td class="dir"><a href="%s">📁 ..</a></td><td></td><td></td></tr>`, parent); err != nil {
			log.Printf("[Mount] directory listing parent write error: %v", err)
			return
		}
	}

	for _, e := range entries {
		name := e.Name
		href := path.Join(p, name)
		if e.IsDir {
			name = "📁 " + name
		}
		if _, err := fmt.Fprintf(w, `<tr><td><a href="%s">%s</a></td><td class="size">%s</td><td class="time">%s</td></tr>`,
			href, name, formatSize(e.Size), e.ModTime.Format("2006-01-02 15:04")); err != nil {
			log.Printf("[Mount] directory listing row write error: %v", err)
			return
		}
	}

	if !write(`</table></body></html>`) {
		return
	}
}

// ── Helpers ──

func webdavResType(isDir bool) string {
	if isDir {
		return "<D:collection/>"
	}
	return ""
}

func extractPath(dest string) string {
	// Destination can be a full URL (http://host:port/path) or just /path
	if strings.HasPrefix(dest, "http://") || strings.HasPrefix(dest, "https://") {
		// Extract path from URL
		parts := strings.SplitN(dest, "/", 4)
		if len(parts) >= 4 {
			return "/" + parts[3]
		}
		return "/"
	}
	return dest
}

func detectContentType(name string) string {
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".html", ".htm":
		return "text/html"
	case ".css":
		return "text/css"
	case ".js":
		return "application/javascript"
	case ".json":
		return "application/json"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".svg":
		return "image/svg+xml"
	case ".pdf":
		return "application/pdf"
	case ".zip":
		return "application/zip"
	case ".tar":
		return "application/x-tar"
	case ".gz":
		return "application/gzip"
	case ".mp4":
		return "video/mp4"
	case ".mp3":
		return "audio/mpeg"
	case ".txt", ".md":
		return "text/plain"
	case ".yaml", ".yml":
		return "text/yaml"
	case ".sh", ".bash":
		return "text/x-shellscript"
	case ".py":
		return "text/x-python"
	case ".go":
		return "text/x-go"
	case ".bin":
		return "application/octet-stream"
	default:
		return "application/octet-stream"
	}
}

func formatSize(size int64) string {
	const unit = 1024
	if size < unit {
		return fmt.Sprintf("%d B", size)
	}
	div, exp := int64(unit), 0
	for n := size / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(size)/float64(div), "KMGTPE"[exp])
}
