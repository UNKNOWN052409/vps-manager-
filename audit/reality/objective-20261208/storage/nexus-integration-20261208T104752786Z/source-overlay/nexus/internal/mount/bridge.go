package mount

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// DriveBridgeBackend adapts external cloud storage APIs (Google Drive, S3, Dropbox)
// to the Backend interface. This lets you mount cloud storage as local drives.
//
// Architecture:
//
//	Your custom WebDAV server  ←  DriveBridgeBackend  ←  Cloud API (HTTP calls)
//	      ↓
//	OS mount (davfs2 / net use)
//
// No rclone. No third-party tools. Just our code + the cloud's HTTP API.
type DriveBridgeBackend struct {
	Driver   string // "google_drive", "s3", "dropbox"
	Auth     map[string]string
	BasePath string

	client *http.Client
	mu     sync.RWMutex
	cache  map[string]*cachedEntry // simple metadata cache
}

type cachedEntry struct {
	info    FileInfo
	expires time.Time
}

// NewDriveBridgeBackend creates a bridge to cloud storage.
// auth contains driver-specific credentials.
func NewDriveBridgeBackend(driver string, auth map[string]string) *DriveBridgeBackend {
	return &DriveBridgeBackend{
		Driver:   driver,
		Auth:     auth,
		BasePath: "/",
		client: &http.Client{
			Timeout: 30 * time.Second,
		},
		cache: make(map[string]*cachedEntry),
	}
}

// ── Read Operations ──

func (b *DriveBridgeBackend) OpenRead(vpath string) (io.ReadCloser, error) {
	vpath = cleanPath(vpath)

	switch b.Driver {
	case "google_drive":
		return b.gdriveRead(vpath)
	case "s3":
		return b.s3Read(vpath)
	case "dropbox":
		return b.dropboxRead(vpath)
	default:
		return nil, fmt.Errorf("unsupported driver: %s", b.Driver)
	}
}

func (b *DriveBridgeBackend) OpenWrite(vpath string) (io.WriteCloser, error) {
	vpath = cleanPath(vpath)

	switch b.Driver {
	case "google_drive":
		return b.gdriveWrite(vpath)
	case "s3":
		return b.s3Write(vpath)
	case "dropbox":
		return b.dropboxWrite(vpath)
	default:
		return nil, fmt.Errorf("unsupported driver: %s", b.Driver)
	}
}

func (b *DriveBridgeBackend) List(vpath string) ([]FileInfo, error) {
	vpath = cleanPath(vpath)

	switch b.Driver {
	case "google_drive":
		return b.gdriveList(vpath)
	case "s3":
		return b.s3List(vpath)
	case "dropbox":
		return b.dropboxList(vpath)
	default:
		return nil, fmt.Errorf("unsupported driver: %s", b.Driver)
	}
}

func (b *DriveBridgeBackend) Stat(vpath string) (FileInfo, error) {
	vpath = cleanPath(vpath)

	// Check cache first
	b.mu.RLock()
	if cached, ok := b.cache[vpath]; ok && time.Now().Before(cached.expires) {
		b.mu.RUnlock()
		return cached.info, nil
	}
	b.mu.RUnlock()

	var info FileInfo
	var err error

	switch b.Driver {
	case "google_drive":
		info, err = b.gdriveStat(vpath)
	case "s3":
		info, err = b.s3Stat(vpath)
	case "dropbox":
		info, err = b.dropboxStat(vpath)
	default:
		return FileInfo{}, fmt.Errorf("unsupported driver: %s", b.Driver)
	}

	if err == nil {
		b.mu.Lock()
		b.cache[vpath] = &cachedEntry{info: info, expires: time.Now().Add(30 * time.Second)}
		b.mu.Unlock()
	}

	return info, err
}

func (b *DriveBridgeBackend) Mkdir(vpath string) error {
	vpath = cleanPath(vpath)
	switch b.Driver {
	case "google_drive":
		return b.gdriveMkdir(vpath)
	case "s3":
		return b.s3Mkdir(vpath)
	case "dropbox":
		return b.dropboxMkdir(vpath)
	default:
		return fmt.Errorf("mkdir: unsupported driver: %s", b.Driver)
	}
}

func (b *DriveBridgeBackend) Remove(vpath string) error {
	vpath = cleanPath(vpath)
	switch b.Driver {
	case "google_drive":
		return b.gdriveRemove(vpath)
	case "s3":
		return b.s3Remove(vpath)
	case "dropbox":
		return b.dropboxRemove(vpath)
	default:
		return fmt.Errorf("remove: unsupported driver: %s", b.Driver)
	}
}

func (b *DriveBridgeBackend) Rename(src, dst string) error {
	src = cleanPath(src)
	dst = cleanPath(dst)
	switch b.Driver {
	case "google_drive":
		return b.gdriveRename(src, dst)
	case "s3":
		return b.s3Rename(src, dst)
	case "dropbox":
		return b.dropboxRename(src, dst)
	default:
		return fmt.Errorf("rename: unsupported driver: %s", b.Driver)
	}
}

func (b *DriveBridgeBackend) Close() error {
	b.client.CloseIdleConnections()
	return nil
}

// ── Google Drive Backend ──
// Uses Google Drive API v3 via REST calls.

// gdriveMkdir creates an empty folder in Google Drive.
func (b *DriveBridgeBackend) gdriveMkdir(vpath string) error {
	accessToken := b.Auth["access_token"]
	if accessToken == "" {
		return fmt.Errorf("google drive auth required for mkdir")
	}
	parentID := b.Auth["root_folder_id"]
	if parentID == "" {
		parentID = "root"
	}
	folderName := path.Base(vpath)
	parentPath := path.Dir(vpath)
	if parentPath != "/" && parentPath != "." {
		parentResolved, err := b.gdriveResolvePath(parentPath)
		if err == nil && parentResolved != "" {
			parentID = parentResolved
		}
	}
	metadata, _ := json.Marshal(map[string]interface{}{
		"name":     folderName,
		"parents":  []string{parentID},
		"mimeType": "application/vnd.google-apps.folder",
	})
	u := "https://www.googleapis.com/drive/v3/files"
	req, _ := http.NewRequest("POST", u, strings.NewReader(string(metadata)))
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("gdrive mkdir: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("gdrive mkdir: %s %s", resp.Status, string(body))
	}
	return nil
}

// gdriveRemove deletes a file or folder from Google Drive.
func (b *DriveBridgeBackend) gdriveRemove(vpath string) error {
	accessToken := b.Auth["access_token"]
	if accessToken == "" {
		return fmt.Errorf("google drive auth required for remove")
	}
	fileID, err := b.gdriveResolvePath(vpath)
	if err != nil {
		return fmt.Errorf("gdrive remove resolve: %w", err)
	}
	u := fmt.Sprintf("https://www.googleapis.com/drive/v3/files/%s", fileID)
	req, _ := http.NewRequest("DELETE", u, nil)
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("gdrive remove: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("gdrive remove: %s %s", resp.Status, string(body))
	}
	return nil
}

// gdriveRename renames a file or folder in Google Drive.
func (b *DriveBridgeBackend) gdriveRename(src, dst string) error {
	accessID := b.Auth["access_token"]
	if accessID == "" {
		return fmt.Errorf("google drive auth required for rename")
	}
	fileID, err := b.gdriveResolvePath(src)
	if err != nil {
		return fmt.Errorf("gdrive rename resolve source: %w", err)
	}
	newName := path.Base(dst)
	patch, _ := json.Marshal(map[string]string{"name": newName})
	u := fmt.Sprintf("https://www.googleapis.com/drive/v3/files/%s", fileID)
	req, _ := http.NewRequest("PATCH", u, strings.NewReader(string(patch)))
	req.Header.Set("Authorization", "Bearer "+accessID)
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("gdrive rename: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("gdrive rename: %s %s", resp.Status, string(body))
	}
	return nil
}

func (b *DriveBridgeBackend) gdriveRead(vpath string) (io.ReadCloser, error) {
	fileID := b.Auth["file_id_"+vpath]
	if fileID == "" {
		// Need to resolve path → ID first
		id, err := b.gdriveResolvePath(vpath)
		if err != nil {
			return nil, err
		}
		fileID = id
	}

	url := fmt.Sprintf("https://www.googleapis.com/drive/v3/files/%s?alt=media", fileID)
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("Authorization", "Bearer "+b.Auth["access_token"])

	resp, err := b.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("gdrive read: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("gdrive read: %s", resp.Status)
	}

	return resp.Body, nil
}

func (b *DriveBridgeBackend) gdriveWrite(vpath string) (io.WriteCloser, error) {
	// Upload file via multipart upload
	// This is a simplified version — in production, use resumable upload
	accessToken := b.Auth["access_token"]
	if accessToken == "" {
		return nil, fmt.Errorf("google drive auth required")
	}

	parentID := b.Auth["root_folder_id"]
	if parentID == "" {
		parentID = "root"
	}
	fileName := path.Base(vpath)

	// Create a pipe: write to pipe → uploads to Google Drive
	pr, pw := io.Pipe()
	go func() {
		// Multipart upload
		metadata, _ := json.Marshal(map[string]interface{}{
			"name":    fileName,
			"parents": []string{parentID},
		})

		// Build multipart body manually (simplified)
		body := "--boundary\nContent-Type: application/json; charset=UTF-8\n\n"
		body += string(metadata)
		body += "\n--boundary\nContent-Type: application/octet-stream\n\n"
		// Content goes here — read from pipe
		content, _ := io.ReadAll(pr)
		body += string(content)
		body += "\n--boundary--"

		url := "https://www.googleapis.com/upload/drive/v3/files?uploadType=multipart"
		req, _ := http.NewRequest("POST", url, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+accessToken)
		req.Header.Set("Content-Type", "multipart/related; boundary=boundary")

		resp, err := b.client.Do(req)
		if err != nil {
			slog.Error("DriveBridge upload failed", "driver", "google_drive", "err", err)
			return
		}
		resp.Body.Close()
	}()

	return &nopWriteCloser{pw: pw}, nil
}

type nopWriteCloser struct {
	pw *io.PipeWriter
}

func (w *nopWriteCloser) Write(p []byte) (int, error) { return w.pw.Write(p) }
func (w *nopWriteCloser) Close() error                { return w.pw.Close() }

func (b *DriveBridgeBackend) gdriveList(vpath string) ([]FileInfo, error) {
	accessToken := b.Auth["access_token"]
	if accessToken == "" {
		return nil, fmt.Errorf("google drive auth required")
	}

	// Get folder ID for path
	folderID, err := b.gdriveResolvePath(vpath)
	if err != nil {
		// If root and doesn't resolve, use "root"
		if vpath == "/" {
			folderID = "root"
		} else {
			return nil, err
		}
	}

	url := fmt.Sprintf("https://www.googleapis.com/drive/v3/files?q='%s'+in+parents&trashed=false&fields=files(id,name,mimeType,size,modifiedTime)", folderID)
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("Authorization", "Bearer "+accessToken)

	resp, err := b.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var result struct {
		Files []struct {
			ID           string `json:"id"`
			Name         string `json:"name"`
			MimeType     string `json:"mimeType"`
			Size         string `json:"size"`
			ModifiedTime string `json:"modifiedTime"`
		} `json:"files"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, err
	}

	var entries []FileInfo
	for _, f := range result.Files {
		var size int64
		if f.Size != "" {
			if _, err := fmt.Sscanf(f.Size, "%d", &size); err != nil {
				return nil, err
			}
		}
		modTime, _ := time.Parse(time.RFC3339, f.ModifiedTime)

		isDir := f.MimeType == "application/vnd.google-apps.folder"

		entries = append(entries, FileInfo{
			Name:    f.Name,
			IsDir:   isDir,
			Size:    size,
			ModTime: modTime,
		})

		// Cache file ID for later reads
		b.mu.Lock()
		filePath := path.Join(vpath, f.Name)
		b.Auth["file_id_"+filePath] = f.ID
		b.mu.Unlock()
	}

	return entries, nil
}

func (b *DriveBridgeBackend) gdriveStat(vpath string) (FileInfo, error) {
	// List parent directory and find entry
	parentPath := path.Dir(vpath)
	name := path.Base(vpath)

	entries, err := b.gdriveList(parentPath)
	if err != nil {
		return FileInfo{}, err
	}

	for _, e := range entries {
		if e.Name == name {
			return e, nil
		}
	}
	return FileInfo{}, os.ErrNotExist
}

func (b *DriveBridgeBackend) gdriveResolvePath(vpath string) (string, error) {
	if vpath == "/" || vpath == "" {
		return "root", nil
	}

	// Walk path components from root
	parentID := "root"
	parts := strings.Split(strings.Trim(vpath, "/"), "/")

	for _, part := range parts {
		if part == "" {
			continue
		}

		url := fmt.Sprintf("https://www.googleapis.com/drive/v3/files?q='%s'+in+parents+and+name='%s'+and+trashed=false&fields=files(id,mimeType)", parentID, part)
		req, _ := http.NewRequest("GET", url, nil)
		req.Header.Set("Authorization", "Bearer "+b.Auth["access_token"])

		resp, err := b.client.Do(req)
		if err != nil {
			return "", err
		}

		var result struct {
			Files []struct {
				ID       string `json:"id"`
				MimeType string `json:"mimeType"`
			} `json:"files"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			_ = resp.Body.Close()
			return "", err
		}
		if err := resp.Body.Close(); err != nil {
			return "", err
		}

		if len(result.Files) == 0 {
			// Create folder if it doesn't exist
			return "", fmt.Errorf("path %s not found at %s", part, parentID)
		}

		parentID = result.Files[0].ID
	}

	return parentID, nil
}

// ── S3 Backend ──
// Uses S3 REST API (simplified — no signing complexity in this version).

func (b *DriveBridgeBackend) s3Read(vpath string) (io.ReadCloser, error) {
	bucket := b.Auth["bucket"]
	region := b.Auth["region"]
	if region == "" {
		region = "us-east-1"
	}
	key := strings.TrimPrefix(vpath, "/")

	url := fmt.Sprintf("https://%s.s3.%s.amazonaws.com/%s", bucket, region, key)
	req, _ := http.NewRequest("GET", url, nil)

	resp, err := b.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, os.ErrNotExist
	}
	return resp.Body, nil
}

func (b *DriveBridgeBackend) s3Mkdir(vpath string) error {
	// S3 has no real directories — folders are zero-byte objects with a trailing slash
	key := strings.TrimPrefix(strings.TrimRight(vpath, "/")+"/", "/")
	return b.putS3Object(key, []byte{})
}

func (b *DriveBridgeBackend) s3Remove(vpath string) error {
	bucket := b.Auth["bucket"]
	region := b.Auth["region"]
	if region == "" {
		region = "us-east-1"
	}
	key := strings.TrimPrefix(vpath, "/")
	u := fmt.Sprintf("https://%s.s3.%s.amazonaws.com/%s", bucket, region, key)
	req, _ := http.NewRequest("DELETE", u, nil)
	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("s3 remove: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("s3 remove: %s", resp.Status)
	}
	return nil
}

func (b *DriveBridgeBackend) s3Rename(src, dst string) error {
	bucket := b.Auth["bucket"]
	region := b.Auth["region"]
	if region == "" {
		region = "us-east-1"
	}
	srcKey := strings.TrimPrefix(src, "/")
	dstKey := strings.TrimPrefix(dst, "/")
	// S3 copy + delete
	srcURL := fmt.Sprintf("https://%s.s3.%s.amazonaws.com/%s", bucket, region, srcKey)
	dstURL := fmt.Sprintf("https://%s.s3.%s.amazonaws.com/%s", bucket, region, dstKey)

	// Copy
	copyReq, _ := http.NewRequest("PUT", dstURL, nil)
	copyReq.Header.Set("x-amz-copy-source", "/"+bucket+"/"+srcKey)
	resp, err := b.client.Do(copyReq)
	if err != nil {
		return fmt.Errorf("s3 rename copy: %w", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("s3 rename copy: %s", resp.Status)
	}
	// Delete original
	delReq, _ := http.NewRequest("DELETE", srcURL, nil)
	resp, err = b.client.Do(delReq)
	if err != nil {
		return fmt.Errorf("s3 rename delete: %w", err)
	}
	resp.Body.Close()
	return nil
}

func (b *DriveBridgeBackend) putS3Object(key string, data []byte) error {
	bucket := b.Auth["bucket"]
	region := b.Auth["region"]
	if region == "" {
		region = "us-east-1"
	}
	u := fmt.Sprintf("https://%s.s3.%s.amazonaws.com/%s", bucket, region, key)
	req, _ := http.NewRequest("PUT", u, strings.NewReader(string(data)))
	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("s3 put: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("s3 put: %s %s", resp.Status, string(body))
	}
	return nil
}

func (b *DriveBridgeBackend) s3Write(vpath string) (io.WriteCloser, error) {
	// Simple S3 multipart upload via PUT
	pr, pw := io.Pipe()
	bucket := b.Auth["bucket"]
	region := b.Auth["region"]
	if region == "" {
		region = "us-east-1"
	}
	key := strings.TrimPrefix(vpath, "/")
	go func() {
		u := fmt.Sprintf("https://%s.s3.%s.amazonaws.com/%s", bucket, region, key)
		content, _ := io.ReadAll(pr)
		req, _ := http.NewRequest("PUT", u, strings.NewReader(string(content)))
		resp, err := b.client.Do(req)
		if err != nil {
			slog.Error("S3Bridge upload failed", "driver", "s3", "err", err)
			return
		}
		resp.Body.Close()
	}()
	return pw, nil
}

func (b *DriveBridgeBackend) s3List(vpath string) ([]FileInfo, error) {
	bucket := b.Auth["bucket"]
	region := b.Auth["region"]
	if region == "" {
		region = "us-east-1"
	}
	prefix := strings.TrimPrefix(vpath, "/")
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}

	url := fmt.Sprintf("https://%s.s3.%s.amazonaws.com/?list-type=2&prefix=%s&delimiter=/", bucket, region, prefix)
	resp, err := b.client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	// Parse XML response
	var entries []FileInfo
	// Simple XML parsing — in production, use proper XML decoder
	body, _ := io.ReadAll(resp.Body)
	bodyStr := string(body)

	// Extract CommonPrefixes (subdirectories) and Contents (files)
	// This is a simplified parser; production would use encoding/xml
	for _, line := range strings.Split(bodyStr, "\n") {
		line = strings.TrimSpace(line)
		if strings.Contains(line, "<Key>") {
			key := extractXMLTag(line, "Key")
			if key != "" && key != prefix {
				entries = append(entries, FileInfo{
					Name:  path.Base(key),
					IsDir: strings.HasSuffix(key, "/"),
				})
			}
		}
	}

	return entries, nil
}

func (b *DriveBridgeBackend) s3Stat(vpath string) (FileInfo, error) {
	entries, err := b.s3List(path.Dir(vpath))
	if err != nil {
		return FileInfo{}, err
	}
	name := path.Base(vpath)
	for _, e := range entries {
		if e.Name == name {
			return e, nil
		}
	}
	return FileInfo{}, os.ErrNotExist
}

// ── Dropbox Backend ──

func (b *DriveBridgeBackend) dropboxRead(vpath string) (io.ReadCloser, error) {
	accessToken := b.Auth["access_token"]
	if accessToken == "" {
		return nil, fmt.Errorf("dropbox auth required")
	}

	url := "https://content.dropboxapi.com/2/files/download"
	req, _ := http.NewRequest("POST", url, nil)
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Dropbox-API-Arg", fmt.Sprintf(`{"path":"%s"}`, vpath))

	resp, err := b.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, os.ErrNotExist
	}
	return resp.Body, nil
}

func (b *DriveBridgeBackend) dropboxMkdir(vpath string) error {
	accessToken := b.Auth["access_token"]
	if accessToken == "" {
		return fmt.Errorf("dropbox auth required for mkdir")
	}
	body := fmt.Sprintf(`{"path":"%s","autorename":false}`, vpath)
	u := "https://api.dropboxapi.com/2/files/create_folder_v2"
	req, _ := http.NewRequest("POST", u, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("dropbox mkdir: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("dropbox mkdir: %s %s", resp.Status, string(b))
	}
	return nil
}

func (b *DriveBridgeBackend) dropboxRemove(vpath string) error {
	accessToken := b.Auth["access_token"]
	if accessToken == "" {
		return fmt.Errorf("dropbox auth required for remove")
	}
	body := fmt.Sprintf(`{"path":"%s"}`, vpath)
	u := "https://api.dropboxapi.com/2/files/delete_v2"
	req, _ := http.NewRequest("POST", u, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("dropbox remove: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("dropbox remove: %s %s", resp.Status, string(b))
	}
	return nil
}

func (b *DriveBridgeBackend) dropboxRename(src, dst string) error {
	accessToken := b.Auth["access_token"]
	if accessToken == "" {
		return fmt.Errorf("dropbox auth required for rename")
	}
	body := fmt.Sprintf(`{"from_path":"%s","to_path":"%s","autorename":false}`, src, dst)
	u := "https://api.dropboxapi.com/2/files/move_v2"
	req, _ := http.NewRequest("POST", u, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("dropbox rename: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("dropbox rename: %s %s", resp.Status, string(b))
	}
	return nil
}

func (b *DriveBridgeBackend) dropboxWrite(vpath string) (io.WriteCloser, error) {
	accessToken := b.Auth["access_token"]
	if accessToken == "" {
		return nil, fmt.Errorf("dropbox auth required for write")
	}
	pr, pw := io.Pipe()
	go func() {
		u := "https://content.dropboxapi.com/2/files/upload"
		content, _ := io.ReadAll(pr)
		req, _ := http.NewRequest("POST", u, strings.NewReader(string(content)))
		req.Header.Set("Authorization", "Bearer "+accessToken)
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("Dropbox-API-Arg", fmt.Sprintf(`{"path":"%s","mode":"overwrite"}`, vpath))
		resp, err := b.client.Do(req)
		if err != nil {
			slog.Error("DropboxBridge upload failed", "driver", "dropbox", "err", err)
			return
		}
		resp.Body.Close()
	}()
	return pw, nil
}

func (b *DriveBridgeBackend) dropboxList(vpath string) ([]FileInfo, error) {
	accessToken := b.Auth["access_token"]
	if accessToken == "" {
		return nil, fmt.Errorf("dropbox auth required")
	}

	url := "https://api.dropboxapi.com/2/files/list_folder"
	body := fmt.Sprintf(`{"path":"%s","recursive":false}`, vpath)
	req, _ := http.NewRequest("POST", url, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := b.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var result struct {
		Entries []struct {
			Name string `json:"name"`
			Tag  string `json:".tag"`
			Size int64  `json:"size"`
		} `json:"entries"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, err
	}

	var entries []FileInfo
	for _, e := range result.Entries {
		entries = append(entries, FileInfo{
			Name:  e.Name,
			IsDir: e.Tag == "folder",
			Size:  e.Size,
		})
	}
	return entries, nil
}

func (b *DriveBridgeBackend) dropboxStat(vpath string) (FileInfo, error) {
	accessToken := b.Auth["access_token"]
	if accessToken == "" {
		return FileInfo{}, fmt.Errorf("dropbox auth required")
	}

	url := "https://api.dropboxapi.com/2/files/get_metadata"
	body := fmt.Sprintf(`{"path":"%s"}`, vpath)
	req, _ := http.NewRequest("POST", url, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := b.client.Do(req)
	if err != nil {
		return FileInfo{}, err
	}
	defer resp.Body.Close()

	var result struct {
		Name string `json:"name"`
		Tag  string `json:".tag"`
		Size int64  `json:"size"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return FileInfo{}, err
	}

	return FileInfo{
		Name:  result.Name,
		IsDir: result.Tag == "folder",
		Size:  result.Size,
	}, nil
}

// ── Helper ──

func cleanPath(p string) string {
	p = path.Clean(p)
	if p == "." {
		p = "/"
	}
	return p
}

func extractXMLTag(xml, tag string) string {
	open := "<" + tag + ">"
	close := "</" + tag + ">"
	start := strings.Index(xml, open)
	if start < 0 {
		return ""
	}
	start += len(open)
	end := strings.Index(xml[start:], close)
	if end < 0 {
		return ""
	}
	return xml[start : start+end]
}

// ── HTTPBackend ──
// Connects to a remote HTTP file server (the storage server running on each
// sentry node). This is how Nexus aggregates all VPS SSDs into one namespace —
// it creates an HTTPBackend for each node and adds them to the MultiBackend.
//
// The remote server is our own simple HTTP file server (not a third-party tool):
//   - GET /path → file content or JSON directory listing
//   - PUT /path → create/overwrite file
//   - DELETE /path → remove file
//   - MKCOL /path → create directory

// HTTPBackend implements Backend by talking to a remote HTTP file server.
type HTTPBackend struct {
	BaseURL string // operator-configured HTTPS endpoint; credentials are never serialized
	client  *http.Client
	endpoint *url.URL
	token string
	initErr error
	ctx context.Context
	cancel context.CancelFunc
}

// HTTPBackendOptions must come from trusted operator configuration, never discovery.
type HTTPBackendOptions struct {
	Token string
	RootCAs *x509.CertPool // nil uses the operating system trust store
}

// NewHTTPBackend retains the one-argument call contract. Without explicit
// credentials the returned backend fails closed on every operation.
func NewHTTPBackend(baseURL string, options ...HTTPBackendOptions) *HTTPBackend {
	b := &HTTPBackend{BaseURL: strings.TrimRight(baseURL, "/")}
	if len(options) != 1 {
		b.initErr = fmt.Errorf("storage requires exactly one trusted credential configuration")
		return b
	}
	endpoint, err := trustedStorageEndpoint(baseURL)
	if err != nil {
		b.initErr = err
		return b
	}
	if !validStorageBearer(options[0].Token) {
		b.initErr = fmt.Errorf("storage bearer credential must contain 32..4096 token characters")
		return b
	}
	b.endpoint = endpoint
	b.BaseURL = strings.TrimRight(endpoint.String(), "/")
	b.token = options[0].Token
	b.ctx, b.cancel = context.WithCancel(context.Background())
	var roots *x509.CertPool
	if options[0].RootCAs != nil {
		roots = options[0].RootCAs.Clone()
	}
	transport := &http.Transport{
		// Direct connections avoid handing storage credentials to an environment proxy.
		DialContext: (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
		TLSHandshakeTimeout: 10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		IdleConnTimeout: 90 * time.Second,
		ExpectContinueTimeout: time.Second,
		ForceAttemptHTTP2: true,
	}
	b.client = &http.Client{
		Timeout: 2 * time.Minute,
		Transport: transport,
		// Reject all redirects, including same-host redirects and HTTPS downgrades.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return b
}

func trustedStorageEndpoint(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") ||
		strings.Contains(u.Host, "%") || strings.HasSuffix(u.Host, ":") {
		return nil, fmt.Errorf("storage endpoint must be an HTTPS origin without credentials, path, query or fragment")
	}
	if port := u.Port(); port != "" {
		value, err := strconv.Atoi(port)
		if err != nil || value < 1 || value > 65535 {
			return nil, fmt.Errorf("storage endpoint has an invalid port")
		}
	}
	u.Path, u.RawPath = "", ""
	return u, nil
}

func validStorageBearer(token string) bool {
	if len(token) < 32 || len(token) > 4096 {
		return false
	}
	for _, c := range token {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-._~+/=", c)) {
			return false
		}
	}
	return true
}

func storageRequestPath(p string) (string, error) {
	if !utf8.ValidString(p) || strings.ContainsAny(p, "\\:") {
		return "", fmt.Errorf("invalid storage path")
	}
	for _, c := range p {
		if c < 32 || c == 127 {
			return "", fmt.Errorf("invalid storage path")
		}
	}
	if p == "" || p == "/" {
		return "/", nil
	}
	p = strings.TrimSuffix(strings.TrimPrefix(p, "/"), "/")
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return "", fmt.Errorf("invalid storage path")
		}
	}
	return "/" + p, nil
}

func (b *HTTPBackend) newStorageRequest(ctx context.Context, method, p string, body io.Reader, listing bool) (*http.Request, error) {
	if b.initErr != nil {
		return nil, b.initErr
	}
	if b.endpoint == nil || b.client == nil || b.ctx == nil {
		return nil, fmt.Errorf("storage backend is not configured")
	}
	if err := b.ctx.Err(); err != nil {
		return nil, err
	}
	clean, err := storageRequestPath(p)
	if err != nil {
		return nil, err
	}
	u := *b.endpoint
	// URL.String escapes filename ?, #, %, spaces and Unicode without interpreting them.
	u.Path = clean
	if listing {
		u.RawQuery = "format=json"
	}
	if ctx == nil {
		ctx = b.ctx
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer " + b.token)
	if listing {
		req.Header.Set("Accept", "application/json")
	}
	return req, nil
}

// ErrStorageDurabilityUnconfirmed means the server applied a mutation but could
// not confirm crash durability. Callers must inspect before deciding to retry.
var ErrStorageDurabilityUnconfirmed = errors.New("storage mutation applied; durability unconfirmed")

type StorageHTTPError struct {
	StatusCode int
	Outcome string
}

func (e *StorageHTTPError) Error() string {
	if e.Outcome == "applied-durability-unconfirmed" {
		return fmt.Sprintf("storage HTTP %d: %s", e.StatusCode, ErrStorageDurabilityUnconfirmed)
	}
	return fmt.Sprintf("storage HTTP %d", e.StatusCode)
}

func (e *StorageHTTPError) Is(target error) bool {
	return target == os.ErrNotExist && e.StatusCode == http.StatusNotFound ||
		target == ErrStorageDurabilityUnconfirmed && e.Outcome == "applied-durability-unconfirmed"
}

func storageResponseError(resp *http.Response, allowed ...int) error {
	if resp.Header.Get("X-Sentry-Storage-Outcome") == "applied-durability-unconfirmed" {
		return &StorageHTTPError{StatusCode: resp.StatusCode, Outcome: "applied-durability-unconfirmed"}
	}
	for _, code := range allowed {
		if resp.StatusCode == code {
			return nil
		}
	}
	return &StorageHTTPError{StatusCode: resp.StatusCode}
}

func finishStorageResponse(resp *http.Response, allowed ...int) error {
	err := storageResponseError(resp, allowed...)
	return errors.Join(err, resp.Body.Close())
}

func (b *HTTPBackend) OpenRead(p string) (io.ReadCloser, error) {
	req, err := b.newStorageRequest(nil, http.MethodGet, p, nil, false)
	if err != nil {
		return nil, err
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return nil, err
	}
	if err := storageResponseError(resp, http.StatusOK); err != nil {
		return nil, errors.Join(err, resp.Body.Close())
	}
	return resp.Body, nil
}

type storageHTTPWriter struct {
	pipe *io.PipeWriter
	done <-chan error
	once sync.Once
	err error
	mu sync.Mutex
	writeErr error
}

func (w *storageHTTPWriter) Write(p []byte) (int, error) {
	n, err := w.pipe.Write(p)
	if err != nil {
		w.mu.Lock()
		if w.writeErr == nil {
			w.writeErr = err
		}
		w.mu.Unlock()
	}
	return n, err
}

func (w *storageHTTPWriter) Close() error {
	w.once.Do(func() {
		pipeErr := w.pipe.Close()
		// Wait for the server's final status, including persistence confirmation.
		responseErr := <-w.done
		w.mu.Lock()
		w.err = errors.Join(responseErr, w.writeErr, pipeErr)
		w.mu.Unlock()
	})
	return w.err
}

func (w *storageHTTPWriter) abort(err error) error {
	_ = w.pipe.CloseWithError(err)
	return errors.Join(err, w.Close())
}

func (b *HTTPBackend) OpenWrite(p string) (io.WriteCloser, error) {
	pr, pw := io.Pipe()
	req, err := b.newStorageRequest(nil, http.MethodPut, p, pr, false)
	if err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return nil, err
	}
	done := make(chan error, 1)
	go func() {
		resp, err := b.client.Do(req)
		if err == nil {
			err = finishStorageResponse(resp, http.StatusOK, http.StatusCreated, http.StatusNoContent)
		}
		_ = pr.CloseWithError(err)
		done <- err
	}()
	return &storageHTTPWriter{pipe: pw, done: done}, nil
}

// Probe performs a real authenticated HTTPS directory request before registration.
func (b *HTTPBackend) Probe(ctx context.Context) error {
	_, err := b.listStorage(ctx, "/")
	return err
}

func (b *HTTPBackend) List(p string) ([]FileInfo, error) {
	return b.listStorage(nil, p)
}

func (b *HTTPBackend) listStorage(ctx context.Context, p string) ([]FileInfo, error) {
	req, err := b.newStorageRequest(ctx, http.MethodGet, p, nil, true)
	if err != nil {
		return nil, err
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return nil, err
	}
	if err := storageResponseError(resp, http.StatusOK); err != nil {
		return nil, errors.Join(err, resp.Body.Close())
	}
	const limit = 8 << 20
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, limit + 1))
	if err := errors.Join(readErr, resp.Body.Close()); err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, fmt.Errorf("storage directory listing exceeds limit")
	}
	var entries []struct {
		Name    string `json:"name"`
		IsDir   bool   `json:"is_dir"`
		Size    int64  `json:"size"`
		ModTime int64  `json:"mod_time"`
	}
	if err := json.Unmarshal(data, &entries); err != nil || entries == nil {
		return nil, fmt.Errorf("invalid storage directory listing")
	}

	out := make([]FileInfo, 0, len(entries))
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		clean, err := storageRequestPath(e.Name)
		if err != nil || e.Name == "" || clean != "/" + e.Name || strings.Contains(e.Name, "/") || e.Size < 0 || seen[e.Name] {
			return nil, fmt.Errorf("unsafe or duplicate storage directory entry")
		}
		seen[e.Name] = true
		out = append(out, FileInfo{
			Name:    e.Name,
			IsDir:   e.IsDir,
			Size:    e.Size,
			ModTime: time.Unix(e.ModTime, 0),
		})
	}
	return out, nil
}

func (b *HTTPBackend) Stat(p string) (FileInfo, error) {
	clean, err := storageRequestPath(p)
	if err != nil {
		return FileInfo{}, err
	}
	if clean == "/" {
		if _, err := b.List("/"); err != nil {
			return FileInfo{}, err
		}
		return FileInfo{Name: "/", IsDir: true}, nil
	}
	entries, err := b.List(path.Dir(clean))
	if err != nil {
		return FileInfo{}, err
	}
	base := path.Base(clean)
	for _, e := range entries {
		if e.Name == base {
			return e, nil
		}
	}
	return FileInfo{}, os.ErrNotExist
}

func (b *HTTPBackend) Mkdir(p string) error {
	req, err := b.newStorageRequest(nil, "MKCOL", p, nil, false)
	if err != nil {
		return err
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return err
	}
	return finishStorageResponse(resp, http.StatusOK, http.StatusCreated, http.StatusNoContent)
}

func (b *HTTPBackend) Remove(p string) error {
	req, err := b.newStorageRequest(nil, http.MethodDelete, p, nil, false)
	if err != nil {
		return err
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return err
	}
	return finishStorageResponse(resp, http.StatusOK, http.StatusNoContent)
}

func (b *HTTPBackend) Rename(src, dst string) error {
	source, err := storageRequestPath(src)
	if err != nil {
		return err
	}
	destination, err := storageRequestPath(dst)
	if err != nil {
		return err
	}
	if source == destination {
		_, err := b.Stat(source)
		return err
	}
	// Cross-file rename is copy then delete. Keep the source until upload Close
	// confirms the destination status and durability; never buffer the whole file.
	r, err := b.OpenRead(src)
	if err != nil {
		return err
	}
	w, err := b.OpenWrite(dst)
	if err != nil {
		return errors.Join(err, r.Close())
	}
	_, copyErr := io.Copy(w, r)
	if err := errors.Join(copyErr, r.Close()); err != nil {
		return w.(*storageHTTPWriter).abort(err)
	}
	if err := w.Close(); err != nil {
		return err
	}
	return b.Remove(src)
}

func (b *HTTPBackend) MustOpenRead(p string) io.ReadCloser {
	r, err := b.OpenRead(p)
	if err != nil {
		// Return empty reader on error
		return io.NopCloser(strings.NewReader(""))
	}
	return r
}

func (b *HTTPBackend) Close() error {
	if b.cancel != nil {
		b.cancel()
	}
	if b.client != nil {
		b.client.CloseIdleConnections()
	}
	return nil
}
