// Package reliability implements the Reliability Engine (Roadmap Part 8).
//
// Architecture:
//
//	File → Chunk Manager → Manifest Manager → Resume Engine → Transport
//	          │                  │                  │
//	          ↓                  ↓                  ↓
//	    Chunk States       Transfer ID          Save/Load
//	    Offset/Length      Chunk Map            Find Missing
//	    Hash/Verify        Version              Resume
//
// Design rules:
//   - Never restart if resume is possible.
//   - Every chunk must be individually verifiable.
//   - Manifest must remain tiny.
//   - Restart is always the last option.
package reliability

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"sync"
	"time"
)

// ── Chunk States ──
// Per roadmap §5: NEW → QUEUED → SENDING → SENT → VERIFIED → COMPLETED or FAILED.

type ChunkState int

const (
	ChunkNew       ChunkState = 0
	ChunkQueued    ChunkState = 1
	ChunkSending   ChunkState = 2
	ChunkSent      ChunkState = 3
	ChunkVerified  ChunkState = 4
	ChunkCompleted ChunkState = 5
	ChunkFailed    ChunkState = 6
)

func (s ChunkState) String() string {
	switch s {
	case ChunkNew:
		return "NEW"
	case ChunkQueued:
		return "QUEUED"
	case ChunkSending:
		return "SENDING"
	case ChunkSent:
		return "SENT"
	case ChunkVerified:
		return "VERIFIED"
	case ChunkCompleted:
		return "COMPLETED"
	case ChunkFailed:
		return "FAILED"
	default:
		return "UNKNOWN"
	}
}

// ── Chunk ──
// Per roadmap §4: Each chunk has ID, offset, length, hash, flags, state.

// Chunk represents one independently-verifiable piece of a transfer.
type Chunk struct {
	ID       uint32     `json:"id"`
	Offset   int64      `json:"offset"`
	Length   int64      `json:"length"`
	Hash     string     `json:"hash"`    // SHA-256 hex
	State    ChunkState `json:"state"`
	Retries  int        `json:"retries"`
	SentAt   time.Time  `json:"sent_at,omitempty"`
	Verified bool       `json:"verified"`
}

// NewChunk creates a chunk with auto-computed hash from data.
func NewChunk(id uint32, offset, length int64, data []byte) *Chunk {
	hash := sha256Hex(data)
	return &Chunk{
		ID:     id,
		Offset: offset,
		Length: length,
		Hash:   hash,
		State:  ChunkNew,
	}
}

// Verify checks data integrity against stored hash.
func (c *Chunk) Verify(data []byte) bool {
	return c.Hash == sha256Hex(data)
}

// ── Chunk Manager ──
// Per roadmap §4: Manages independent chunks for partial recovery.

// ChunkManager tracks all chunks for a single transfer.
type ChunkManager struct {
	mu     sync.Mutex
	chunks map[uint32]*Chunk
	order  []uint32 // insertion order for deterministic iteration
}

// NewChunkManager creates an empty chunk manager.
func NewChunkManager() *ChunkManager {
	return &ChunkManager{
		chunks: make(map[uint32]*Chunk),
	}
}

// Add registers a new chunk. Returns error if ID already exists.
func (cm *ChunkManager) Add(chunk *Chunk) error {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	if _, exists := cm.chunks[chunk.ID]; exists {
		return fmt.Errorf("chunk %d already exists", chunk.ID)
	}
	cm.chunks[chunk.ID] = chunk
	cm.order = append(cm.order, chunk.ID)
	return nil
}

// Get returns a chunk by ID.
func (cm *ChunkManager) Get(id uint32) (*Chunk, bool) {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	c, ok := cm.chunks[id]
	return c, ok
}

// SetState transitions a chunk to a new state.
func (cm *ChunkManager) SetState(id uint32, state ChunkState) error {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	c, ok := cm.chunks[id]
	if !ok {
		return fmt.Errorf("chunk %d not found", id)
	}
	c.State = state
	if state == ChunkSent {
		c.SentAt = time.Now()
	}
	return nil
}

// CountByState returns how many chunks are in each state.
func (cm *ChunkManager) CountByState() map[ChunkState]int {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	counts := make(map[ChunkState]int)
	for _, c := range cm.chunks {
		counts[c.State]++
	}
	return counts
}

// Completed returns true if all chunks are COMPLETED.
func (cm *ChunkManager) Completed() bool {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	for _, c := range cm.chunks {
		if c.State != ChunkCompleted {
			return false
		}
	}
	return len(cm.chunks) > 0
}

// Missing returns chunk IDs that are not yet COMPLETED or VERIFIED.
func (cm *ChunkManager) Missing() []uint32 {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	var missing []uint32
	for _, c := range cm.chunks {
		if c.State < ChunkVerified {
			missing = append(missing, c.ID)
		}
	}
	sort.Slice(missing, func(i, j int) bool { return missing[i] < missing[j] })
	return missing
}

// Failed returns chunk IDs that are FAILED.
func (cm *ChunkManager) Failed() []uint32 {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	var failed []uint32
	for _, c := range cm.chunks {
		if c.State == ChunkFailed {
			failed = append(failed, c.ID)
		}
	}
	sort.Slice(failed, func(i, j int) bool { return failed[i] < failed[j] })
	return failed
}

// TotalSize returns the sum of all chunk lengths.
func (cm *ChunkManager) TotalSize() int64 {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	var total int64
	for _, c := range cm.chunks {
		total += c.Length
	}
	return total
}

// CompletedSize returns the sum of lengths for completed chunks.
func (cm *ChunkManager) CompletedSize() int64 {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	var total int64
	for _, c := range cm.chunks {
		if c.State >= ChunkCompleted {
			total += c.Length
		}
	}
	return total
}

// ── Manifest ──
// Per roadmap §6: Stores transfer ID, total size, chunk count, chunk hashes,
// completed bitmap, version. Tiny compared to payload.

// Manifest is a compact representation of transfer state for resume.
type Manifest struct {
	TransferID  string `json:"transfer_id"`
	TotalSize   int64  `json:"total_size"`
	ChunkCount  uint32 `json:"chunk_count"`
	ChunkSize   int64  `json:"chunk_size"`
	Version     int    `json:"version"`
	Completed   []bool `json:"completed"`   // bitmap: true = chunk verified+completed
	ChunkHashes []string `json:"chunk_hashes"` // one hash per chunk
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// NewManifest creates a manifest from a chunk manager snapshot.
func NewManifest(transferID string, chunkSize int64, cm *ChunkManager) *Manifest {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	now := time.Now()
	m := &Manifest{
		TransferID:  transferID,
		TotalSize:   0,
		ChunkCount:  uint32(len(cm.order)),
		ChunkSize:   chunkSize,
		Version:     1,
		Completed:   make([]bool, len(cm.order)),
		ChunkHashes: make([]string, len(cm.order)),
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	for i, id := range cm.order {
		c := cm.chunks[id]
		m.TotalSize += c.Length
		m.Completed[i] = c.State >= ChunkCompleted
		m.ChunkHashes[i] = c.Hash
	}

	return m
}

// Bytes returns a compact estimate of the serialized manifest size in bytes.
// Per roadmap §6: Manifest must remain tiny.
func (m *Manifest) Bytes() int {
	// Rough estimate: 32B UUID + 8B size + 4B count + 8B chunkSize +
	// 4B version + timestamps + bitmap + hashes
	base := 128 + len(m.TransferID)
	bitmapBytes := (len(m.Completed) + 7) / 8
	hashBytes := len(m.ChunkHashes) * 64 // hex SHA-256
	return base + bitmapBytes + hashBytes
}

// Progress returns completed/total as a fraction 0–1.
func (m *Manifest) Progress() float64 {
	if m.ChunkCount == 0 {
		return 0
	}
	done := 0
	for _, c := range m.Completed {
		if c {
			done++
		}
	}
	return float64(done) / float64(m.ChunkCount)
}

// ── Resume Engine ──
// Per roadmap §7: Transfer interrupted → reconnect → exchange manifest →
// find missing chunks → resume. Never restart completed chunks.

// ResumeEngine manages save/load of manifest and computes resume delta.
type ResumeEngine struct {
	mu          sync.Mutex
	manifests   map[string]*Manifest // transferID → manifest
	maxAge      time.Duration
	autoCleanup bool
}

// NewResumeEngine creates a resume engine with default cleanup (24h expiry).
func NewResumeEngine() *ResumeEngine {
	return &ResumeEngine{
		manifests:   make(map[string]*Manifest),
		maxAge:      24 * time.Hour,
		autoCleanup: true,
	}
}

// Save stores a manifest for future resume.
func (re *ResumeEngine) Save(m *Manifest) {
	re.mu.Lock()
	defer re.mu.Unlock()
	m.UpdatedAt = time.Now()
	re.manifests[m.TransferID] = m
}

// Load retrieves a saved manifest.
func (re *ResumeEngine) Load(transferID string) (*Manifest, bool) {
	re.mu.Lock()
	defer re.mu.Unlock()
	m, ok := re.manifests[transferID]
	if !ok {
		return nil, false
	}
	// Check expiry.
	if re.autoCleanup && time.Since(m.UpdatedAt) > re.maxAge {
		delete(re.manifests, transferID)
		return nil, false
	}
	return m, true
}

// Delete removes a manifest (called after completed transfer).
func (re *ResumeEngine) Delete(transferID string) {
	re.mu.Lock()
	defer re.mu.Unlock()
	delete(re.manifests, transferID)
}

// FindMissing compares two manifests and returns chunk IDs to retransmit.
// Per roadmap §7: Resume finds missing chunks only.
// Per roadmap §25: Duplicate protection — never write same chunk twice.
func (re *ResumeEngine) FindMissing(remote, local *Manifest) []uint32 {
	// Take the union: any chunk not completed in local or hash mismatch is missing.
	maxChunks := remote.ChunkCount
	if local.ChunkCount > maxChunks {
		maxChunks = local.ChunkCount
	}

	var missing []uint32
	for i := uint32(0); i < maxChunks; i++ {
		if int(i) >= len(local.Completed) || !local.Completed[i] {
			missing = append(missing, i)
		} else if int(i) < len(remote.ChunkHashes) && int(i) < len(local.ChunkHashes) &&
			remote.ChunkHashes[i] != local.ChunkHashes[i] {
			// Hash mismatch → retransmit (corruption detection, §19).
			missing = append(missing, i)
		}
	}
	return missing
}

// Expired returns transfer IDs whose manifests are older than maxAge.
func (re *ResumeEngine) Expired() []string {
	re.mu.Lock()
	defer re.mu.Unlock()
	var expired []string
	for id, m := range re.manifests {
		if time.Since(m.UpdatedAt) > re.maxAge {
			expired = append(expired, id)
		}
	}
	return expired
}

// Cleanup removes expired manifests per roadmap §8 (automatic cleanup).
func (re *ResumeEngine) Cleanup() int {
	re.mu.Lock()
	defer re.mu.Unlock()
	count := 0
	for id, m := range re.manifests {
		if time.Since(m.UpdatedAt) > re.maxAge {
			delete(re.manifests, id)
			count++
		}
	}
	return count
}

// Count returns the number of stored manifests.
func (re *ResumeEngine) Count() int {
	re.mu.Lock()
	defer re.mu.Unlock()
	return len(re.manifests)
}

// ── Recovery Levels ──
// Per roadmap §11: Level 1=Retry Packet, 2=Retry Chunk, 3=Reconnect,
// 4=Resume Transfer, 5=Restart.

type RecoveryLevel int

const (
	RecoveryRetryPacket  RecoveryLevel = 1
	RecoveryRetryChunk   RecoveryLevel = 2
	RecoveryReconnect    RecoveryLevel = 3
	RecoveryResume       RecoveryLevel = 4
	RecoveryRestart      RecoveryLevel = 5
)

func (r RecoveryLevel) String() string {
	switch r {
	case RecoveryRetryPacket:
		return "retry_packet"
	case RecoveryRetryChunk:
		return "retry_chunk"
	case RecoveryReconnect:
		return "reconnect"
	case RecoveryResume:
		return "resume"
	case RecoveryRestart:
		return "restart"
	default:
		return "unknown"
	}
}

// ── Exponential Backoff ──
// Per roadmap §13: 1s → 2s → 4s → 8s → 16s

// Backoff computes exponential backoff delay in milliseconds.
func Backoff(attempt int) time.Duration {
	if attempt <= 0 {
		return 0
	}
	if attempt > 5 {
		attempt = 5 // cap at 16s
	}
	ms := int64(1 << uint(attempt-1)) * 1000
	return time.Duration(ms) * time.Millisecond
}

// ── Helpers ──

func sha256Hex(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}
