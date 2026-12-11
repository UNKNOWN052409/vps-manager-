// Package identity provides persistent node identity with key pair generation.
package identity

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	cryptorand "crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"math/big"
	"sync"
	"time"
)

// ManagerImpl implements the Manager interface.
type ManagerImpl struct {
	mu       sync.RWMutex
	identity *Identity
	privKey  crypto.PrivateKey
	store    Store
}

// NewManager creates an identity manager with the provided store.
func NewManager(store Store) *ManagerImpl {
	return &ManagerImpl{store: store}
}

// Identity returns the current identity.
func (m *ManagerImpl) Identity() *Identity {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.identity
}

// NodeID returns the node ID.
func (m *ManagerImpl) NodeID() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.identity == nil {
		return ""
	}
	return m.identity.NodeID
}

// Generate creates a new identity.
func (m *ManagerImpl) Generate() (*Identity, error) {
	// Generate ECDSA key pair
	key, err := ecdsa.GenerateKey(elliptic.P256(), cryptorand.Reader)
	if err != nil {
		return nil, fmt.Errorf("identity: key generation: %w", err)
	}

	// Generate unique ID
	var nodeID string
	idBytes := make([]byte, 16)
	if _, err := cryptorand.Read(idBytes); err == nil {
		nodeID = "node-" + hex.EncodeToString(idBytes)
	} else {
		nodeID = fmt.Sprintf("node-%x", time.Now().UnixNano())
	}

	identity := &Identity{
		NodeID:    nodeID,
		PublicKey: &key.PublicKey,
		CreatedAt: time.Now(),
		Labels:    make(map[string]string),
	}

	m.mu.Lock()
	m.identity = identity
	m.privKey = key
	m.mu.Unlock()

	// Persist
	if m.store != nil {
		_ = m.store.WriteIdentity(identity)
		keyBytes, _ := x509.MarshalECPrivateKey(key)
		if keyBytes != nil {
			_ = m.store.WriteKey(keyBytes)
		}
	}

	return identity, nil
}

// Load reads the persisted identity.
func (m *ManagerImpl) Load() (*Identity, error) {
	if m.store == nil {
		return nil, fmt.Errorf("identity: no store configured")
	}

	id, err := m.store.ReadIdentity()
	if err != nil {
		return nil, err
	}

	keyBytes, err := m.store.ReadKey()
	if err != nil {
		return nil, fmt.Errorf("identity: stored identity but no key: %w", err)
	}

	key, err := x509.ParseECPrivateKey(keyBytes)
	if err != nil {
		return nil, fmt.Errorf("identity: key parse: %w", err)
	}

	m.mu.Lock()
	m.identity = id
	m.privKey = key
	m.mu.Unlock()

	return id, nil
}

// Save persists the identity to storage.
func (m *ManagerImpl) Save(id *Identity) error {
	m.mu.Lock()
	m.identity = id
	m.mu.Unlock()

	if m.store != nil {
		return m.store.WriteIdentity(id)
	}
	return nil
}

// Sign signs data with the node's private key.
func (m *ManagerImpl) Sign(data []byte) ([]byte, error) {
	m.mu.RLock()
	key, ok := m.privKey.(*ecdsa.PrivateKey)
	m.mu.RUnlock()

	if !ok || key == nil {
		return nil, fmt.Errorf("identity: no private key")
	}

	// Hash the data (SHA-256)
	hash := crypto.SHA256.New()
	hash.Write(data)
	hashed := hash.Sum(nil)

	r, s, err := ecdsa.Sign(cryptorand.Reader, key, hashed)
	if err != nil {
		return nil, fmt.Errorf("identity: sign: %w", err)
	}

	// Encode signature (R||S format, 64 bytes)
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])

	return sig, nil
}

// Verify verifies a signature against the node's public key.
func (m *ManagerImpl) Verify(data, sig []byte) bool {
	m.mu.RLock()
	identity := m.identity
	m.mu.RUnlock()

	if identity == nil || identity.PublicKey == nil {
		return false
	}

	pubKey, ok := identity.PublicKey.(*ecdsa.PublicKey)
	if !ok {
		return false
	}

	hash := crypto.SHA256.New()
	hash.Write(data)
	hashed := hash.Sum(nil)

	if len(sig) != 64 {
		return false
	}

	r := new(big.Int).SetBytes(sig[:32])
	s := new(big.Int).SetBytes(sig[32:])

	return ecdsa.Verify(pubKey, hashed, r, s)
}

// Rotate generates a new key pair.
func (m *ManagerImpl) Rotate() error {
	_, err := m.Generate()
	return err
}
