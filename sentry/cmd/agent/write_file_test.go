package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestDoWriteFileWritesBytesAndVerifiesHash(t *testing.T) {
	data := []byte("real staged bytes\n")
	sum := sha256.Sum256(data)
	target := filepath.Join(t.TempDir(), "nested", "payload.txt")

	res := (&Executor{}).doWriteFile(map[string]string{
		"path":        target,
		"data_base64": base64.StdEncoding.EncodeToString(data),
		"sha256":      hex.EncodeToString(sum[:]),
		"mode":        "0600",
	})
	if !res.Success {
		t.Fatalf("doWriteFile failed: %s", res.Output)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read target: %v", err)
	}
	if string(got) != string(data) {
		t.Fatalf("target bytes mismatch: got %q want %q", got, data)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat target: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestDoWriteFileChunkAssemblesAndVerifiesHash(t *testing.T) {
	data := []byte("chunk-one/chunk-two/chunk-three")
	sum := sha256.Sum256(data)
	target := filepath.Join(t.TempDir(), "nested", "chunked.bin")
	exec := &Executor{}
	chunks := [][]byte{[]byte("chunk-one/"), []byte("chunk-two/"), []byte("chunk-three")}
	for i, chunk := range chunks {
		res := exec.doWriteFileChunk(map[string]string{
			"path":        target,
			"transfer_id": "transfer-1",
			"index":       strconv.Itoa(i),
			"total":       strconv.Itoa(len(chunks)),
			"data_base64": base64.StdEncoding.EncodeToString(chunk),
			"sha256":      hex.EncodeToString(sum[:]),
			"mode":        "0600",
		})
		if !res.Success {
			t.Fatalf("chunk %d failed: %s", i, res.Output)
		}
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read assembled target: %v", err)
	}
	if string(got) != string(data) {
		t.Fatalf("assembled bytes mismatch: got %q want %q", got, data)
	}
}

func TestDoMkdirCreatesAbsoluteDirectory(t *testing.T) {
	target := filepath.Join(t.TempDir(), "a", "b")
	res := (&Executor{}).doMkdir(map[string]string{"path": target, "mode": "0750"})
	if !res.Success {
		t.Fatalf("doMkdir failed: %s", res.Output)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat target: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("target is not a directory")
	}
}

func TestDoWriteFileRejectsHashMismatch(t *testing.T) {
	data := []byte("tampered")
	target := filepath.Join(t.TempDir(), "payload.txt")
	res := (&Executor{}).doWriteFile(map[string]string{
		"path":        target,
		"data_base64": base64.StdEncoding.EncodeToString(data),
		"sha256":      strings.Repeat("0", 64),
	})
	if res.Success {
		t.Fatalf("expected hash mismatch failure")
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("target should not exist after hash mismatch, stat err=%v", err)
	}
}
