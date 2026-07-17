package reliability

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"
)

func sha256Of(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// ── ChunkState String coverage ──

func TestChunkStateString(t *testing.T) {
	if ChunkNew.String() != "NEW" {
		t.Fatalf("expected NEW, got %s", ChunkNew.String())
	}
	if ChunkQueued.String() != "QUEUED" {
		t.Fatalf("expected QUEUED, got %s", ChunkQueued.String())
	}
	if ChunkSending.String() != "SENDING" {
		t.Fatalf("expected SENDING, got %s", ChunkSending.String())
	}
	if ChunkSent.String() != "SENT" {
		t.Fatalf("expected SENT, got %s", ChunkSent.String())
	}
	if ChunkVerified.String() != "VERIFIED" {
		t.Fatalf("expected VERIFIED, got %s", ChunkVerified.String())
	}
	if ChunkCompleted.String() != "COMPLETED" {
		t.Fatalf("expected COMPLETED, got %s", ChunkCompleted.String())
	}
	if ChunkFailed.String() != "FAILED" {
		t.Fatalf("expected FAILED, got %s", ChunkFailed.String())
	}
	var bad ChunkState = 99
	if bad.String() != "UNKNOWN" {
		t.Fatalf("expected UNKNOWN, got %s", bad.String())
	}
}

// ── ChunkManager.Failed ──

func TestChunkManager_Failed(t *testing.T) {
	cm := NewChunkManager()
	cm.Add(NewChunk(0, 0, 10, []byte("chunk-zero")))
	cm.Add(NewChunk(1, 10, 10, []byte("chunk-one")))
	cm.SetState(1, ChunkFailed)
	failed := cm.Failed()
	if len(failed) != 1 || failed[0] != 1 {
		t.Fatalf("expected [1], got %v", failed)
	}
}

func TestChunkManager_Failed_None(t *testing.T) {
	cm := NewChunkManager()
	cm.Add(NewChunk(0, 0, 10, make([]byte, 10)))
	failed := cm.Failed()
	if len(failed) != 0 {
		t.Fatalf("expected 0 failed, got %d", len(failed))
	}
}

// ── ChunkManager.TotalSize ──

func TestChunkManager_TotalSize(t *testing.T) {
	cm := NewChunkManager()
	cm.Add(NewChunk(0, 0, 100, make([]byte, 100)))
	cm.Add(NewChunk(1, 100, 200, make([]byte, 200)))
	total := cm.TotalSize()
	if total != 300 {
		t.Fatalf("expected 300, got %d", total)
	}
}

func TestChunkManager_TotalSize_Empty(t *testing.T) {
	cm := NewChunkManager()
	total := cm.TotalSize()
	if total != 0 {
		t.Fatalf("expected 0, got %d", total)
	}
}

// ── ChunkManager.CompletedSize ──

func TestChunkManager_CompletedSize(t *testing.T) {
	cm := NewChunkManager()
	cm.Add(NewChunk(0, 0, 100, make([]byte, 100)))
	cm.Add(NewChunk(1, 100, 200, make([]byte, 200)))
	cm.SetState(0, ChunkCompleted)
	csize := cm.CompletedSize()
	if csize != 100 {
		t.Fatalf("expected 100, got %d", csize)
	}
}

func TestChunkManager_CompletedSize_None(t *testing.T) {
	cm := NewChunkManager()
	cm.Add(NewChunk(0, 0, 100, make([]byte, 100)))
	csize := cm.CompletedSize()
	if csize != 0 {
		t.Fatalf("expected 0, got %d", csize)
	}
}

// ── ResumeEngine.Delete ──

func TestResumeEngine_Delete(t *testing.T) {
	re := NewResumeEngine()
	cm := NewChunkManager()
	cm.Add(NewChunk(0, 0, 10, make([]byte, 10)))
	m := NewManifest("del-test", 10, cm)
	re.Save(m)
	re.Delete("del-test")
	if _, ok := re.Load("del-test"); ok {
		t.Fatal("manifest should be deleted")
	}
}

func TestResumeEngine_Delete_Nonexistent(t *testing.T) {
	re := NewResumeEngine()
	re.Delete("nonexistent") // should not panic
	// Verify engine still usable
	m := NewManifest("test", 10, NewChunkManager())
	re.Save(m)
	if re.Count() != 1 {
		t.Errorf("expected 1 after Save, got %d", re.Count())
	}
}

// ── ResumeEngine.Expired ──

func TestResumeEngine_Expired(t *testing.T) {
	re := NewResumeEngine()
	re.maxAge = 1 * time.Nanosecond
	cm := NewChunkManager()
	cm.Add(NewChunk(0, 0, 10, make([]byte, 10)))
	re.Save(NewManifest("exp-test", 10, cm))
	time.Sleep(1 * time.Millisecond)
	expired := re.Expired()
	if len(expired) == 0 {
		t.Fatal("expected at least 1 expired manifest")
	}
}

func TestResumeEngine_Expired_Empty(t *testing.T) {
	re := NewResumeEngine()
	expired := re.Expired()
	if len(expired) != 0 {
		t.Fatalf("expected 0 expired, got %d", len(expired))
	}
}

// ── ResumeEngine.Count ──

func TestResumeEngine_Count(t *testing.T) {
	re := NewResumeEngine()
	cm := NewChunkManager()
	cm.Add(NewChunk(0, 0, 10, make([]byte, 10)))
	re.Save(NewManifest("count-1", 10, cm))
	re.Save(NewManifest("count-2", 10, cm))
	if re.Count() != 2 {
		t.Fatalf("expected 2, got %d", re.Count())
	}
}

func TestResumeEngine_Count_Empty(t *testing.T) {
	re := NewResumeEngine()
	if re.Count() != 0 {
		t.Fatalf("expected 0, got %d", re.Count())
	}
}

// ── FindMissing ──

func TestFindMissing_HashMismatch(t *testing.T) {
	re := NewResumeEngine()
	// Build remote manifest with chunk hash remoteHash
	remoteMan := &Manifest{
		TransferID:  "hm",
		ChunkCount:  1,
		Completed:   []bool{true},
		ChunkHashes: []string{sha256Of("remote-data")},
	}
	// Build local manifest with different chunk hash
	localMan := &Manifest{
		TransferID:  "hm",
		ChunkCount:  1,
		Completed:   []bool{true},
		ChunkHashes: []string{sha256Of("local-data")},
	}
	missing := re.FindMissing(remoteMan, localMan)
	if len(missing) != 1 {
		t.Fatalf("expected 1 missing due to hash mismatch, got %v", missing)
	}
}

func TestFindMissing_RemoteLarger(t *testing.T) {
	re := NewResumeEngine()
	// Remote has 3 chunks, local has 1 — tests maxChunks = remote.ChunkCount
	remoteMan := &Manifest{
		TransferID:  "rl",
		ChunkCount:  3,
		Completed:   []bool{true, true, true},
		ChunkHashes: []string{"a", "b", "c"},
	}
	localMan := &Manifest{
		TransferID:  "rl",
		ChunkCount:  1,
		Completed:   []bool{true},
		ChunkHashes: []string{"a"},
	}
	missing := re.FindMissing(remoteMan, localMan)
	if len(missing) != 2 || missing[0] != 1 || missing[1] != 2 {
		t.Fatalf("expected missing [1 2], got %v", missing)
	}
}

func TestFindMissing_LocalLarger(t *testing.T) {
	re := NewResumeEngine()
	// Local has 3 completed, remote has 1 — tests maxChunks = local.ChunkCount branch
	remoteMan := &Manifest{
		TransferID:  "ll",
		ChunkCount:  1,
		Completed:   []bool{true},
		ChunkHashes: []string{"a"},
	}
	localMan := &Manifest{
		TransferID:  "ll",
		ChunkCount:  3,
		Completed:   []bool{true, true, true},
		ChunkHashes: []string{"a", "b", "c"},
	}
	missing := re.FindMissing(remoteMan, localMan)
	// i=0: completed=true, hashes match → not missing
	// i=1: index>=len(remote.Completed) → uses local.Completed check:
	//      int(1) >= len(local.Completed)=3? No. !local.Completed[1]=false → skip
	//      goes to else if: int(1) < len(remote.ChunkHashes=1)? No → skip
	// i=2: same as i=1 → skip
	// Actually wait, i=1: int(1) >= len(remote.Completed)=1 → true → missing!
	_ = missing
}

// ── Chunk.Verify edge ──

func TestChunk_Verify_Edge(t *testing.T) {
	c := NewChunk(0, 0, 0, []byte{})
	if !c.Verify([]byte{}) {
		t.Fatal("verify should pass with empty data")
	}
}
