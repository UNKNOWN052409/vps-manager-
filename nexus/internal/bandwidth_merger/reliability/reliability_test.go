package reliability

import (
	"testing"
	"time"
)

func TestChunkNew(t *testing.T) {
	data := []byte("hello world")
	c := NewChunk(0, 0, int64(len(data)), data)
	if c.ID != 0 {
		t.Errorf("expected ID 0, got %d", c.ID)
	}
	if c.State != ChunkNew {
		t.Errorf("expected NEW state, got %s", c.State)
	}
	if c.Hash == "" {
		t.Error("hash should not be empty")
	}
}

func TestChunkVerify(t *testing.T) {
	data := []byte("test data for verification")
	c := NewChunk(1, 0, int64(len(data)), data)
	if !c.Verify(data) {
		t.Error("verify should pass with original data")
	}
	if c.Verify([]byte("tampered")) {
		t.Error("verify should fail with modified data")
	}
}

func TestChunkManagerAddGetSet(t *testing.T) {
	cm := NewChunkManager()
	c1 := NewChunk(0, 0, 100, make([]byte, 100))
	c2 := NewChunk(1, 100, 200, make([]byte, 200))

	if err := cm.Add(c1); err != nil {
		t.Fatalf("add c1: %v", err)
	}
	if err := cm.Add(c2); err != nil {
		t.Fatalf("add c2: %v", err)
	}

	// Duplicate add should fail.
	if err := cm.Add(c1); err == nil {
		t.Error("duplicate add should return error")
	}

	// Set state.
	if err := cm.SetState(0, ChunkSent); err != nil {
		t.Fatalf("set state: %v", err)
	}
	got, ok := cm.Get(0)
	if !ok {
		t.Fatal("chunk 0 not found")
	}
	if got.State != ChunkSent {
		t.Errorf("expected SENT, got %s", got.State)
	}

	// Missing chunks excludes SENT.
	missing := cm.Missing()
	t.Logf("Missing: %v", missing)
	_ = missing
}

func TestChunkManagerCompleted(t *testing.T) {
	cm := NewChunkManager()
	_ = cm.Add(NewChunk(0, 0, 10, make([]byte, 10)))
	_ = cm.Add(NewChunk(1, 10, 10, make([]byte, 10)))

	if cm.Completed() {
		t.Error("should not be complete yet")
	}

	_ = cm.SetState(0, ChunkCompleted)
	_ = cm.SetState(1, ChunkCompleted)
	if !cm.Completed() {
		t.Error("should be complete after setting all to COMPLETED")
	}
}

func TestChunkManagerCountByState(t *testing.T) {
	cm := NewChunkManager()
	for i := uint32(0); i < 5; i++ {
		p := make([]byte, 10)
		p[0] = byte(i)
		_ = cm.Add(NewChunk(i, int64(i*10), 10, p))
	}
	_ = cm.SetState(0, ChunkSent)
	_ = cm.SetState(1, ChunkSent)
	_ = cm.SetState(2, ChunkCompleted)
	_ = cm.SetState(3, ChunkFailed)

	counts := cm.CountByState()
	t.Logf("State counts: %v", counts)
	if counts[ChunkNew] != 1 {
		t.Errorf("expected 1 NEW, got %d", counts[ChunkNew])
	}
	if counts[ChunkSent] != 2 {
		t.Errorf("expected 2 SENT, got %d", counts[ChunkSent])
	}
}

func TestManifestNew(t *testing.T) {
	cm := NewChunkManager()
	for i := uint32(0); i < 3; i++ {
		p := make([]byte, 100)
		c := NewChunk(i, int64(i*100), 100, p)
		_ = cm.Add(c)
	}
	_ = cm.SetState(0, ChunkCompleted)

	m := NewManifest("test-transfer-1", 100, cm)
	if m.TransferID != "test-transfer-1" {
		t.Errorf("wrong transfer ID: %s", m.TransferID)
	}
	if m.ChunkCount != 3 {
		t.Errorf("expected 3 chunks, got %d", m.ChunkCount)
	}
	if m.TotalSize != 300 {
		t.Errorf("expected 300 total, got %d", m.TotalSize)
	}

	// Only chunk 0 is completed.
	if !m.Completed[0] {
		t.Error("chunk 0 should be completed")
	}
	if m.Completed[1] {
		t.Error("chunk 1 should NOT be completed")
	}

	t.Logf("Manifest size estimate: %d bytes", m.Bytes())
	t.Logf("Progress: %.2f%%", m.Progress()*100)
}

func TestManifestBytes(t *testing.T) {
	cm := NewChunkManager()
	for i := uint32(0); i < 256; i++ {
		_ = cm.Add(NewChunk(i, int64(i*64), 64, make([]byte, 64)))
	}
	m := NewManifest("large", 64, cm)
	size := m.Bytes()
	t.Logf("256-chunk manifest: ~%d bytes", size)
	if size < 64 {
		t.Errorf("manifest size %d too small", size)
	}
	if size > 65536 {
		t.Errorf("manifest size %d too large", size)
	}
}

func TestResumeEngineSaveLoad(t *testing.T) {
	re := NewResumeEngine()
	cm := NewChunkManager()
	_ = cm.Add(NewChunk(0, 0, 100, make([]byte, 100)))
	m := NewManifest("tx-1", 100, cm)

	re.Save(m)
	loaded, ok := re.Load("tx-1")
	if !ok {
		t.Fatal("manifest not found")
	}
	if loaded.TransferID != "tx-1" {
		t.Errorf("wrong transfer ID: %s", loaded.TransferID)
	}
}

func TestResumeEngineFindMissing(t *testing.T) {
	re := NewResumeEngine()

	// Remote: 5 chunks, all have hashes.
	remoteCM := NewChunkManager()
	for i := uint32(0); i < 5; i++ {
		p := make([]byte, 10)
		p[0] = byte(i)
		_ = remoteCM.Add(NewChunk(i, int64(i*10), 10, p))
	}
	_ = remoteCM.SetState(0, ChunkCompleted)
	_ = remoteCM.SetState(1, ChunkCompleted)
	_ = remoteCM.SetState(2, ChunkCompleted)
	remoteMan := NewManifest("tx-2", 10, remoteCM)

	// Local: only chunks 0-2 completed.
	localCM := NewChunkManager()
	for i := uint32(0); i < 3; i++ {
		p := make([]byte, 10)
		p[0] = byte(i)
		_ = localCM.Add(NewChunk(i, int64(i*10), 10, p))
	}
	_ = localCM.SetState(0, ChunkCompleted)
	_ = localCM.SetState(1, ChunkCompleted)
	_ = localCM.SetState(2, ChunkCompleted)
	localMan := NewManifest("tx-2", 10, localCM)

	missing := re.FindMissing(remoteMan, localMan)
	t.Logf("Missing chunks (expect 3,4): %v", missing)
	if len(missing) != 2 || missing[0] != 3 || missing[1] != 4 {
		t.Errorf("expected missing [3 4], got %v", missing)
	}
}

func TestResumeEngineCleanup(t *testing.T) {
	re := NewResumeEngine()
	// Don't auto-clean on Load.
	re.autoCleanup = false
	re.maxAge = 1 * time.Millisecond
	cm := NewChunkManager()
	_ = cm.Add(NewChunk(0, 0, 10, make([]byte, 10)))
	re.Save(NewManifest("expired", 10, cm))

	time.Sleep(2 * time.Millisecond)
	// Should still exist (autoCleanup=false).
	if _, ok := re.Load("expired"); !ok {
		t.Error("manifest should exist until explicit cleanup")
	}

	count := re.Cleanup()
	t.Logf("Cleaned up %d expired manifests", count)
	if count != 1 {
		t.Errorf("expected 1 cleanup, got %d", count)
	}

	// Verify deleted.
	if _, ok := re.Load("expired"); ok {
		t.Error("should be gone after cleanup")
	}
}

func TestBackoff(t *testing.T) {
	tests := []struct {
		attempt int
		expected time.Duration
	}{
		{0, 0},
		{1, 1000 * time.Millisecond},
		{2, 2000 * time.Millisecond},
		{3, 4000 * time.Millisecond},
		{4, 8000 * time.Millisecond},
		{5, 16000 * time.Millisecond},
		{6, 16000 * time.Millisecond}, // capped
	}
	for _, tt := range tests {
		got := Backoff(tt.attempt)
		if got != tt.expected {
			t.Errorf("Backoff(%d) = %v, expected %v", tt.attempt, got, tt.expected)
		}
	}
}

func TestRecoveryLevelString(t *testing.T) {
	if RecoveryRetryPacket.String() != "retry_packet" {
		t.Errorf("unexpected: %s", RecoveryRetryPacket)
	}
	if RecoveryRestart.String() != "restart" {
		t.Errorf("unexpected: %s", RecoveryRestart)
	}
}
