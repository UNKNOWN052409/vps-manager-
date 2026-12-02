package reliability

import (
	"testing"
)

// ── Additional coverage: Failed edge cases, FindMissing edge cases ──

func TestChunkManagerFailedEmpty(t *testing.T) {
	cm := NewChunkManager()
	failed := cm.Failed()
	if len(failed) != 0 {
		t.Errorf("empty Failed() = %v, want []", failed)
	}
}

func TestChunkManagerFailedMultiple(t *testing.T) {
	cm := NewChunkManager()
	_ = cm.Add(NewChunk(0, 0, 10, make([]byte, 10)))
	_ = cm.Add(NewChunk(1, 10, 20, make([]byte, 20)))
	_ = cm.Add(NewChunk(2, 30, 30, make([]byte, 30)))
	_ = cm.SetState(0, ChunkFailed)
	_ = cm.SetState(2, ChunkFailed)

	failed := cm.Failed()
	if len(failed) != 2 {
		t.Errorf("Failed() with 2 failed = %v, want [0,2]", failed)
	}
}

func TestFindMissingAllMatching(t *testing.T) {
	re := NewResumeEngine()
	data := []byte("same data")
	cm := NewChunkManager()
	_ = cm.Add(NewChunk(0, 0, int64(len(data)), data))
	_ = cm.SetState(0, ChunkCompleted)

	man := NewManifest("tx-all-match", int64(len(data)), cm)
	missing := re.FindMissing(man, man)
	if len(missing) != 0 {
		t.Errorf("FindMissing identical = %v, want []", missing)
	}
}

func TestFindMissingLocalEmpty(t *testing.T) {
	re := NewResumeEngine()
	remoteCM := NewChunkManager()
	_ = remoteCM.Add(NewChunk(0, 0, 100, make([]byte, 100)))
	_ = remoteCM.SetState(0, ChunkCompleted)
	remoteMan := NewManifest("tx-local-empty", 100, remoteCM)

	localCM := NewChunkManager()
	localMan := NewManifest("tx-local-empty", 0, localCM)

	missing := re.FindMissing(remoteMan, localMan)
	t.Logf("FindMissing local empty: %v", missing)
	if len(missing) != 1 || missing[0] != 0 {
		t.Errorf("expected missing [0], got %v", missing)
	}
}

func TestFindMissingDifferentTransfers(t *testing.T) {
	re := NewResumeEngine()
	remoteCM := NewChunkManager()
	_ = remoteCM.Add(NewChunk(0, 0, 10, make([]byte, 10)))
	remoteMan := NewManifest("tx-a", 10, remoteCM)

	localCM := NewChunkManager()
	_ = localCM.Add(NewChunk(0, 0, 10, make([]byte, 10)))
	localMan := NewManifest("tx-b", 10, localCM)

	missing := re.FindMissing(remoteMan, localMan)
	t.Logf("FindMissing different transfer IDs: %v", missing)
	_ = missing // should not panic
}
