// Package identity provides persistent node identity storage.
package identity

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
)

// FileStore implements Store using the local filesystem.
type FileStore struct {
	dir       string
	masterKey []byte // 32 bytes for AES-256; empty = plaintext
}

// NewFileStore creates a file-based identity store.
func NewFileStore(dir string) *FileStore {
	return newFileStoreWithKey(dir, os.Getenv("SENTRY_MASTER_KEY"))
}

func newFileStoreWithKey(dir, keyHex string) *FileStore {
	fs := &FileStore{dir: dir}
	if keyHex != "" {
		key, err := hex.DecodeString(keyHex)
		if err != nil || len(key) != 32 {
			slog.Warn("[Identity] Invalid SENTRY_MASTER_KEY, identity stored as plaintext", "error", err)
		} else {
			fs.masterKey = key
			slog.Info("[Identity] AES-256-GCM encryption enabled for identity store")
		}
	} else {
		slog.Warn("[Identity] SENTRY_MASTER_KEY not set — identity stored as plaintext on disk")
	}
	return fs
}

func (f *FileStore) encrypt(plaintext []byte) ([]byte, error) {
	if f.masterKey == nil {
		return plaintext, nil
	}
	block, err := aes.NewCipher(f.masterKey)
	if err != nil {
		return nil, fmt.Errorf("identity encrypt: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("identity encrypt gcm: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("identity encrypt nonce: %w", err)
	}
	return gcm.Seal(nonce, nonce, plaintext, nil), nil
}

func (f *FileStore) decrypt(ciphertext []byte) ([]byte, error) {
	if f.masterKey == nil {
		return ciphertext, nil
	}
	block, err := aes.NewCipher(f.masterKey)
	if err != nil {
		return nil, fmt.Errorf("identity decrypt: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("identity decrypt gcm: %w", err)
	}
	nonceSize := gcm.NonceSize()
	if len(ciphertext) < nonceSize {
		return nil, fmt.Errorf("identity decrypt: ciphertext too short")
	}
	nonce, ciphertext := ciphertext[:nonceSize], ciphertext[nonceSize:]
	return gcm.Open(nil, nonce, ciphertext, nil)
}

func (f *FileStore) ReadIdentity() (*Identity, error) {
	path := filepath.Join(f.dir, "identity.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("identity store: read: %w", err)
	}
	plaintext, err := f.decrypt(data)
	if err != nil {
		return nil, fmt.Errorf("identity store: decrypt: %w", err)
	}
	var id Identity
	if err := json.Unmarshal(plaintext, &id); err != nil {
		return nil, fmt.Errorf("identity store: parse: %w", err)
	}
	return &id, nil
}

func (f *FileStore) WriteIdentity(id *Identity) error {
	if err := os.MkdirAll(f.dir, 0700); err != nil {
		return fmt.Errorf("identity store: mkdir: %w", err)
	}
	path := filepath.Join(f.dir, "identity.json")
	data, err := json.MarshalIndent(id, "", "  ")
	if err != nil {
		return fmt.Errorf("identity store: marshal: %w", err)
	}
	encrypted, err := f.encrypt(data)
	if err != nil {
		return fmt.Errorf("identity store: encrypt: %w", err)
	}
	if err := os.WriteFile(path, encrypted, 0600); err != nil {
		return fmt.Errorf("identity store: write: %w", err)
	}
	return nil
}

func (f *FileStore) ReadKey() ([]byte, error) {
	path := filepath.Join(f.dir, "identity.key")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("identity store: read key: %w", err)
	}
	return f.decrypt(data)
}

func (f *FileStore) WriteKey(data []byte) error {
	if err := os.MkdirAll(f.dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(f.dir, "identity.key")
	encrypted, err := f.encrypt(data)
	if err != nil {
		return fmt.Errorf("identity store: encrypt key: %w", err)
	}
	return os.WriteFile(path, encrypted, 0600)
}
