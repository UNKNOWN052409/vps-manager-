// Package filesystem provides a real file management service.
package filesystem

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// ServiceImpl implements the Service interface with real file operations.
type ServiceImpl struct {
	rootDir  string
	maxSize  int64
}

// NewService creates a file management service.
func NewService(rootDir string) *ServiceImpl {
	return &ServiceImpl{
		rootDir: rootDir,
		maxSize: 8 * 1024 * 1024,
	}
}

// Read reads a file and returns its contents.
func (s *ServiceImpl) Read(ctx context.Context, path string, opts ReadOptions) (*File, error) {
	cleanPath, err := s.safePath(path)
	if err != nil {
		return nil, err
	}

	data, err := os.ReadFile(cleanPath)
	if err != nil {
		return nil, fmt.Errorf("filesystem: read: %w", err)
	}

	// Apply offset and limit
	if opts.Offset > 0 {
		if opts.Offset >= int64(len(data)) {
			data = nil
		} else {
			data = data[opts.Offset:]
		}
	}
	if opts.Limit > 0 && int64(len(data)) > opts.Limit {
		data = data[:opts.Limit]
	}

	if opts.MaxBytes > 0 && int64(len(data)) > opts.MaxBytes {
		return nil, fmt.Errorf("filesystem: file exceeds max_bytes %d", opts.MaxBytes)
	}
	if int64(len(data)) > s.maxSize {
		return nil, fmt.Errorf("filesystem: file too large: %d bytes (max %d)", len(data), s.maxSize)
	}

	if opts.SHA256 != "" {
		sum := sha256.Sum256(data)
		got := hex.EncodeToString(sum[:])
		if got != opts.SHA256 {
			return nil, fmt.Errorf("filesystem: sha256 mismatch: got %s want %s", got, opts.SHA256)
		}
	}

	info, _ := os.Stat(cleanPath)
	fi := FileInfo{}
	if info != nil {
		fi = fileInfoFromStat(info)
	}

	return &File{
		Data: data,
		Info: fi,
	}, nil
}

// Write writes data to a file.
func (s *ServiceImpl) Write(ctx context.Context, path string, data []byte, opts WriteOptions) (*WriteResult, error) {
	cleanPath, err := s.safePath(path)
	if err != nil {
		return nil, err
	}

	if int64(len(data)) > s.maxSize {
		return nil, fmt.Errorf("filesystem: data too large: %d bytes (max %d)", len(data), s.maxSize)
	}

	mode := os.FileMode(0644)
	if opts.Mode != 0 {
		mode = opts.Mode
	}

	if opts.Mkdir {
		if err := os.MkdirAll(filepath.Dir(cleanPath), 0755); err != nil {
			return nil, fmt.Errorf("filesystem: mkdir: %w", err)
		}
	}

	if opts.Atomic {
		tmpPath := fmt.Sprintf("%s.tmp.%d", cleanPath, os.Getpid())
		if err := os.WriteFile(tmpPath, data, mode); err != nil {
			return nil, fmt.Errorf("filesystem: write temp: %w", err)
		}
		if err := os.Rename(tmpPath, cleanPath); err != nil {
			os.Remove(tmpPath)
			return nil, fmt.Errorf("filesystem: rename: %w", err)
		}
	} else {
		if err := os.WriteFile(cleanPath, data, mode); err != nil {
			return nil, fmt.Errorf("filesystem: write: %w", err)
		}
	}

	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])

	return &WriteResult{
		Path:         cleanPath,
		BytesWritten: int64(len(data)),
		SHA256:       sha,
	}, nil
}

// WriteStream writes data from a reader to a file.
func (s *ServiceImpl) WriteStream(ctx context.Context, path string, reader io.Reader, opts WriteOptions) (*WriteResult, error) {
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("filesystem: read stream: %w", err)
	}
	return s.Write(ctx, path, data, opts)
}

// Delete removes a file.
func (s *ServiceImpl) Delete(ctx context.Context, path string) error {
	cleanPath, err := s.safePath(path)
	if err != nil {
		return err
	}

	info, err := os.Stat(cleanPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("filesystem: stat: %w", err)
	}

	if info.IsDir() {
		return fmt.Errorf("filesystem: %q is a directory, use RemoveAll for directories", path)
	}

	return os.Remove(cleanPath)
}

// Mkdir creates a directory.
func (s *ServiceImpl) Mkdir(ctx context.Context, path string, opts MkdirOptions) error {
	cleanPath, err := s.safePath(path)
	if err != nil {
		return err
	}

	mode := os.FileMode(0755)
	if opts.Mode != 0 {
		mode = opts.Mode
	}

	if opts.All {
		if err := os.MkdirAll(cleanPath, mode); err != nil {
			return fmt.Errorf("filesystem: mkdir all: %w", err)
		}
	} else {
		if err := os.Mkdir(cleanPath, mode); err != nil {
			return fmt.Errorf("filesystem: mkdir: %w", err)
		}
	}

	return nil
}

// Stat returns file metadata.
func (s *ServiceImpl) Stat(ctx context.Context, path string) (*FileInfo, error) {
	cleanPath, err := s.safePath(path)
	if err != nil {
		return nil, err
	}

	info, err := os.Stat(cleanPath)
	if err != nil {
		return nil, fmt.Errorf("filesystem: stat: %w", err)
	}

	fi := fileInfoFromStat(info)
	return &fi, nil
}

// List returns directory contents.
func (s *ServiceImpl) List(ctx context.Context, dir string) ([]FileInfo, error) {
	cleanPath, err := s.safePath(dir)
	if err != nil {
		return nil, err
	}

	entries, err := os.ReadDir(cleanPath)
	if err != nil {
		return nil, fmt.Errorf("filesystem: list: %w", err)
	}

	var files []FileInfo
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}
		files = append(files, fileInfoFromStat(info))
	}

	return files, nil
}

// Exists checks if a path exists.
func (s *ServiceImpl) Exists(ctx context.Context, path string) (bool, error) {
	cleanPath, err := s.safePath(path)
	if err != nil {
		return false, err
	}
	_, err = os.Stat(cleanPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (s *ServiceImpl) safePath(path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("filesystem: empty path")
	}
	if strings.Contains(path, "\x00") {
		return "", fmt.Errorf("filesystem: path contains NUL byte")
	}

	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		return "", fmt.Errorf("filesystem: path must be absolute")
	}

	if s.rootDir != "" {
		absRoot, _ := filepath.Abs(s.rootDir)
		absPath, _ := filepath.Abs(clean)
		if !strings.HasPrefix(absPath, absRoot) {
			return "", fmt.Errorf("filesystem: path escapes sandbox")
		}
	}

	return clean, nil
}

func fileInfoFromStat(info os.FileInfo) FileInfo {
	return FileInfo{
		Name:    info.Name(),
		Size:    info.Size(),
		IsDir:   info.IsDir(),
		Mode:    info.Mode(),
		ModTime: info.ModTime(),
	}
}

// TurboFetch downloads a range from a URL (convenience, not part of Service interface).
func TurboFetch(ctx context.Context, targetURL string, start, end int64) ([]byte, error) {
	if end-start+1 > 64*1024*1024 {
		return nil, fmt.Errorf("filesystem: turbo range too large; max 64MiB")
	}

	u, err := url.Parse(targetURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("filesystem: url must be http or https")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, fmt.Errorf("filesystem: turbo request: %w", err)
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("filesystem: turbo: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusPartialContent {
		return nil, fmt.Errorf("filesystem: turbo: origin returned %s", resp.Status)
	}

	limit := end - start + 1
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("filesystem: turbo read: %w", err)
	}

	if int64(len(data)) != limit {
		return nil, fmt.Errorf("filesystem: turbo: size mismatch: got %d want %d", len(data), limit)
	}

	return data, nil
}
