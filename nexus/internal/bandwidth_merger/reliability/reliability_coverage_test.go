package reliability

import (
	"testing"
	"time"
)

// ── Coverage gap: Failed(), TotalSize(), CompletedSize(), Delete(), Expired() ──

func TestChunkManagerFailed(t *testing.T) {
	cm := NewChunkManager()
	_ = cm.Add(NewChunk(0, 0, 100, make([]byte, 100)))
	_ = cm.Add(NewChunk(1, 0, 200, make([]byte, 200)))
	_ = cm.SetState(1, ChunkFailed)

	failed := cm.Failed()
	if len(failed) != 1 || failed[0] != 1 {
		t.Errorf("Failed() = %v, want [1]", failed)
	}
}

func TestChunkManagerTotalSize(t *testing.T) {
	cm := NewChunkManager()
	_ = cm.Add(NewChunk(0, 0, 100, make([]byte, 100)))
	_ = cm.Add(NewChunk(1, 100, 200, make([]byte, 200)))
	_ = cm.Add(NewChunk(2, 300, 300, make([]byte, 300)))

	total := cm.TotalSize()
	if total != 600 {
		t.Errorf("TotalSize() = %d, want 600", total)
	}

	// Empty case
	empty := NewChunkManager()
	if empty.TotalSize() != 0 {
		t.Errorf("empty TotalSize() = %d, want 0", empty.TotalSize())
	}
}

func TestChunkManagerCompletedSize(t *testing.T) {
	cm := NewChunkManager()
	_ = cm.Add(NewChunk(0, 0, 100, make([]byte, 100)))
	_ = cm.Add(NewChunk(1, 100, 200, make([]byte, 200)))
	_ = cm.Add(NewChunk(2, 300, 300, make([]byte, 300)))
	_ = cm.SetState(0, ChunkCompleted)
	_ = cm.SetState(1, ChunkCompleted)

	completed := cm.CompletedSize()
	if completed != 300 {
		t.Errorf("CompletedSize() = %d, want 300", completed)
	}

	// Empty case
	empty := NewChunkManager()
	if empty.CompletedSize() != 0 {
		t.Errorf("empty CompletedSize() = %d, want 0", empty.CompletedSize())
	}
}

func TestResumeEngineDelete(t *testing.T) {
	re := NewResumeEngine()
	cm := NewChunkManager()
	_ = cm.Add(NewChunk(0, 0, 100, make([]byte, 100)))
	m := NewManifest("tx-del", 100, cm)
	re.Save(m)

	// Confirm exists
	if _, ok := re.Load("tx-del"); !ok {
		t.Fatal("manifest should exist after Save")
	}

	re.Delete("tx-del")

	// Confirm gone
	if _, ok := re.Load("tx-del"); ok {
		t.Error("manifest should be gone after Delete")
	}
}

func TestResumeEngineExpired(t *testing.T) {
	re := NewResumeEngine()
	re.autoCleanup = false // manual control
	re.maxAge = 1 * time.Millisecond

	cm := NewChunkManager()
	_ = cm.Add(NewChunk(0, 0, 10, make([]byte, 10)))
	re.Save(NewManifest("exp-1", 10, cm))
	time.Sleep(2 * time.Millisecond)
	re.Save(NewManifest("exp-2", 10, cm)) // not expired

	expired := re.Expired()
	t.Logf("Expired after sleep: %v", expired)
	if len(expired) != 1 {
		t.Errorf("expected 1 expired, got %d: %v", len(expired), expired)
	}
}

func TestResumeEngineExpiredEmpty(t *testing.T) {
	re := NewResumeEngine()
	expired := re.Expired()
	if len(expired) != 0 {
		t.Errorf("expected 0 expired on empty engine, got %d", len(expired))
	}
}

func TestResumeEngineLoadExpired(t *testing.T) {
	re := NewResumeEngine()
	re.maxAge = 1 * time.Millisecond
	re.autoCleanup = true

	cm := NewChunkManager()
	_ = cm.Add(NewChunk(0, 0, 10, make([]byte, 10)))
	re.Save(NewManifest("exp-load", 10, cm))

	time.Sleep(2 * time.Millisecond)

	// Load with autoCleanup should expire it away
	if _, ok := re.Load("exp-load"); ok {
		t.Error("Load should return false for expired manifest with autoCleanup")
	}
}

// ── Coverage gap: ChunkState.String() missing branches ──

func TestChunkStateStringAllBranches(t *testing.T) {
	tests := []struct {
		s    ChunkState
		want string
	}{
		{ChunkNew, "NEW"},
		{ChunkQueued, "QUEUED"},
		{ChunkSending, "SENDING"},
		{ChunkSent, "SENT"},
		{ChunkVerified, "VERIFIED"},
		{ChunkCompleted, "COMPLETED"},
		{ChunkFailed, "FAILED"},
		{ChunkState(99), "UNKNOWN"},
	}
	for _, tc := range tests {
		got := tc.s.String()
		if got != tc.want {
			t.Errorf("ChunkState(%d).String() = %q, want %q", tc.s, got, tc.want)
		}
	}
}

// ── Coverage gap: RecoveryLevel.String() missing branches ──

func TestRecoveryLevelStringAllBranches(t *testing.T) {
	tests := []struct {
		r    RecoveryLevel
		want string
	}{
		{RecoveryRetryPacket, "retry_packet"},
		{RecoveryRetryChunk, "retry_chunk"},
		{RecoveryReconnect, "reconnect"},
		{RecoveryResume, "resume"},
		{RecoveryRestart, "restart"},
		{RecoveryLevel(99), "unknown"},
	}
	for _, tc := range tests {
		got := tc.r.String()
		if got != tc.want {
			t.Errorf("RecoveryLevel(%d).String() = %q, want %q", tc.r, got, tc.want)
		}
	}
}

// ── Coverage gap: Manifest.Progress() edge cases ──

func TestManifestProgressEdgeCases(t *testing.T) {
	// Empty manifest
	m := &Manifest{ChunkCount: 0}
	if p := m.Progress(); p != 0 {
		t.Errorf("empty manifest Progress() = %f, want 0", p)
	}

	// Full progress
	m2 := &Manifest{ChunkCount: 3, Completed: []bool{true, true, true}}
	if p := m2.Progress(); p != 1.0 {
		t.Errorf("full manifest Progress() = %f, want 1.0", p)
	}

	// Partial progress
	m3 := &Manifest{ChunkCount: 4, Completed: []bool{true, false, false, true}}
	if p := m3.Progress(); p != 0.5 {
		t.Errorf("half manifest Progress() = %f, want 0.5", p)
	}
}

// ── Coverage gap: FindMissing hash mismatch ──

func TestResumeEngineFindMissingHashMismatch(t *testing.T) {
	re := NewResumeEngine()

	// Remote: chunk 0 with hash A
	remoteCM := NewChunkManager()
	dataA := []byte("original data")
	c0 := NewChunk(0, 0, int64(len(dataA)), dataA)
	_ = remoteCM.Add(c0)
	_ = remoteCM.SetState(0, ChunkCompleted)
	remoteMan := NewManifest("tx-hash", int64(len(dataA)), remoteCM)

	// Local: chunk 0 with hash B (different data)
	localCM := NewChunkManager()
	dataB := []byte("tampered data")
	c0local := NewChunk(0, 0, int64(len(dataB)), dataB)
	_ = localCM.Add(c0local)
	_ = localCM.SetState(0, ChunkCompleted)
	localMan := NewManifest("tx-hash", int64(len(dataB)), localCM)

	missing := re.FindMissing(remoteMan, localMan)
	t.Logf("Missing with hash mismatch: %v", missing)
	if len(missing) != 1 || missing[0] != 0 {
		t.Errorf("expected missing [0] due to hash mismatch, got %v", missing)
	}
}

// ── Coverage gap: SetState on nonexistent chunk ──

func TestChunkManagerSetStateNonexistent(t *testing.T) {
	cm := NewChunkManager()
	err := cm.SetState(999, ChunkCompleted)
	if err == nil {
		t.Error("expected error for nonexistent chunk")
	}
}

// ── Coverage gap: Manifest.Bytes() with various sizes ──

func TestManifestBytesEmpty(t *testing.T) {
	m := &Manifest{TransferID: "empty"}
	size := m.Bytes()
	if size <= 0 {
		t.Errorf("empty manifest Bytes() = %d, want > 0", size)
	}
}

func TestChunkGetNonexistent(t *testing.T) {
	cm := NewChunkManager()
	_, ok := cm.Get(42)
	if ok {
		t.Error("Get should return false for nonexistent chunk")
	}
}

func TestResumeEngineCount(t *testing.T) {
	re := NewResumeEngine()
	if re.Count() != 0 {
		t.Errorf("initial Count = %d, want 0", re.Count())
	}

	cm := NewChunkManager()
	_ = cm.Add(NewChunk(0, 0, 10, make([]byte, 10)))
	re.Save(NewManifest("c1", 10, cm))
	re.Save(NewManifest("c2", 10, cm))

	if re.Count() != 2 {
		t.Errorf("Count after 2 saves = %d, want 2", re.Count())
	}
}

func TestNewChunkZeroData(t *testing.T) {
	c := NewChunk(0, 0, 0, nil)
	if c.Hash == "" {
		t.Error("hash should not be empty even with nil data")
	}
}
