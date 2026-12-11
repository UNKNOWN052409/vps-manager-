package objectfabric

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/omega-vps/protocol"
)

// diskCommandSender is a protocol-shaped CommandSender that applies write_file/read_file
// against a real local filesystem. It is NOT the full sentry binary and NOT
// CommandResultFromValidation theater — Store/Load exercise real disk bytes.
type diskCommandSender struct {
	mu sync.Mutex
}

func (s *diskCommandSender) SendCommandMultiplexed(nodeID string, cmd protocol.Command) <-chan protocol.CommandResult {
	ch := make(chan protocol.CommandResult, 1)
	go func() {
		ch <- s.handle(cmd)
	}()
	return ch
}

func (s *diskCommandSender) handle(cmd protocol.Command) protocol.CommandResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch cmd.Action {
	case "write_file":
		return s.writeFile(cmd)
	case "read_file":
		return s.readFile(cmd)
	case "delete_file":
		return s.deleteFile(cmd)
	default:
		return protocol.CommandResult{CmdID: cmd.CmdID, Success: false, Output: "unsupported action: " + cmd.Action}
	}
}

func (s *diskCommandSender) writeFile(cmd protocol.Command) protocol.CommandResult {
	path := cmd.Params["path"]
	encoded := cmd.Params["data_base64"]
	wantSHA := strings.ToLower(strings.TrimSpace(cmd.Params["sha256"]))
	if path == "" {
		return protocol.CommandResult{CmdID: cmd.CmdID, Success: false, Output: "missing path"}
	}
	if encoded == "" {
		return protocol.CommandResult{CmdID: cmd.CmdID, Success: false, Output: "missing data_base64"}
	}
	if strings.Contains(path, string(rune(0))) {
		return protocol.CommandResult{CmdID: cmd.CmdID, Success: false, Output: "path contains NUL"}
	}
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		return protocol.CommandResult{CmdID: cmd.CmdID, Success: false, Output: "path must be absolute"}
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return protocol.CommandResult{CmdID: cmd.CmdID, Success: false, Output: "base64 decode: " + err.Error()}
	}
	if len(data) > 8*1024*1024 {
		return protocol.CommandResult{CmdID: cmd.CmdID, Success: false, Output: "write_file payload exceeds 8MiB"}
	}
	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])
	if wantSHA != "" && got != wantSHA {
		return protocol.CommandResult{CmdID: cmd.CmdID, Success: false, Output: fmt.Sprintf("sha256 mismatch: got %s want %s", got, wantSHA)}
	}
	if err := os.MkdirAll(filepath.Dir(clean), 0755); err != nil {
		return protocol.CommandResult{CmdID: cmd.CmdID, Success: false, Output: "mkdir: " + err.Error()}
	}
	tmp := fmt.Sprintf("%s.tmp.%d", clean, os.Getpid())
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return protocol.CommandResult{CmdID: cmd.CmdID, Success: false, Output: "write temp: " + err.Error()}
	}
	if err := os.Rename(tmp, clean); err != nil {
		os.Remove(tmp)
		return protocol.CommandResult{CmdID: cmd.CmdID, Success: false, Output: "rename: " + err.Error()}
	}
	return protocol.CommandResult{CmdID: cmd.CmdID, Success: true, Output: fmt.Sprintf("wrote %d bytes", len(data))}
}

func (s *diskCommandSender) readFile(cmd protocol.Command) protocol.CommandResult {
	path := cmd.Params["path"]
	if path == "" {
		return protocol.CommandResult{CmdID: cmd.CmdID, Success: false, Output: "missing path"}
	}
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		return protocol.CommandResult{CmdID: cmd.CmdID, Success: false, Output: "path must be absolute"}
	}
	data, err := os.ReadFile(clean)
	if err != nil {
		return protocol.CommandResult{CmdID: cmd.CmdID, Success: false, Output: "read: " + err.Error()}
	}
	if len(data) > 8*1024*1024 {
		return protocol.CommandResult{CmdID: cmd.CmdID, Success: false, Output: "read_file payload exceeds 8MiB"}
	}
	return protocol.CommandResult{CmdID: cmd.CmdID, Success: true, Output: base64.StdEncoding.EncodeToString(data)}
}

func (s *diskCommandSender) deleteFile(cmd protocol.Command) protocol.CommandResult {
	path := cmd.Params["path"]
	if path == "" {
		return protocol.CommandResult{CmdID: cmd.CmdID, Success: false, Output: "missing path"}
	}
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		return protocol.CommandResult{CmdID: cmd.CmdID, Success: false, Output: "path must be absolute"}
	}
	info, err := os.Stat(clean)
	if err != nil {
		if os.IsNotExist(err) {
			return protocol.CommandResult{CmdID: cmd.CmdID, Success: true, Output: "already absent"}
		}
		return protocol.CommandResult{CmdID: cmd.CmdID, Success: false, Output: "stat: " + err.Error()}
	}
	if info.IsDir() {
		return protocol.CommandResult{CmdID: cmd.CmdID, Success: false, Output: "path is a directory"}
	}
	if err := os.Remove(clean); err != nil {
		return protocol.CommandResult{CmdID: cmd.CmdID, Success: false, Output: "remove: " + err.Error()}
	}
	return protocol.CommandResult{CmdID: cmd.CmdID, Success: true, Output: "deleted"}
}

func TestCellBackend_StoreLoad_RealDisk(t *testing.T) {
	root := t.TempDir()
	sender := &diskCommandSender{}
	b := NewCellBackend("cell-a", root, sender)
	b.Timeout = 5 * time.Second

	payload := []byte("fabric-loop7-cell-backend-bytes")
	if err := b.Store("dataset/v1", payload); err != nil {
		t.Fatalf("Store: %v", err)
	}
	// Confirm file exists on real disk under hashed name.
	sum := sha256.Sum256([]byte("dataset/v1"))
	path := filepath.Join(root, hex.EncodeToString(sum[:]))
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("os.ReadFile cell object: %v", err)
	}
	if string(raw) != string(payload) {
		t.Fatalf("disk bytes mismatch")
	}

	got, err := b.Load("dataset/v1")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if string(got) != string(payload) {
		t.Fatalf("Load mismatch got %q", got)
	}
}

func TestFabric_PutGet_CellAfterMemoryRemoved(t *testing.T) {
	root := t.TempDir()
	sender := &diskCommandSender{}
	cell := NewCellBackend("cell-b", root, sender)

	f := NewFabric()
	f.RegisterBackend("cell:cell-b", cell)

	payload := []byte("multi-backend-object-v1")
	obj, err := f.Put("model-weights", payload, 2, nil)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if obj.Replicas < 1 {
		t.Fatalf("Replicas=%d", obj.Replicas)
	}
	foundCell := false
	for _, loc := range obj.Locations {
		if loc == "cell:cell-b" {
			foundCell = true
		}
	}
	if !foundCell {
		t.Fatalf("Locations=%v missing cell backend", obj.Locations)
	}

	// Force cell Load path: drop in-process memory backend.
	f.UnregisterBackend("memory")
	got, meta, err := f.Get("model-weights")
	if err != nil {
		t.Fatalf("Get after memory removal: %v", err)
	}
	if string(got) != string(payload) {
		t.Fatalf("Get bytes mismatch")
	}
	sum := sha256.Sum256(payload)
	want := hex.EncodeToString(sum[:])
	if meta.ContentHash != want {
		t.Fatalf("ContentHash=%s want %s", meta.ContentHash, want)
	}
}

func TestFabric_Put_FailsWhenAllBackendsFail(t *testing.T) {
	f := NewFabric()
	// Replace memory with a backend that always fails.
	f.UnregisterBackend("memory")
	f.RegisterBackend("broken", failBackend{})
	_, err := f.Put("k", []byte("x"), 1, nil)
	if err == nil {
		t.Fatal("expected Put failure when all stores fail")
	}
}

type failBackend struct{}

func (failBackend) Store(string, []byte) error { return fmt.Errorf("disk full") }
func (failBackend) Load(string) ([]byte, error) { return nil, fmt.Errorf("missing") }
func (failBackend) Delete(string) error         { return fmt.Errorf("no") }
func (failBackend) Exists(string) bool          { return false }

func TestCellBackend_Delete_RealDisk(t *testing.T) {
	root := t.TempDir()
	b := NewCellBackend("cell-del", root, &diskCommandSender{})
	payload := []byte("to-be-deleted")
	if err := b.Store("obj-del", payload); err != nil {
		t.Fatalf("Store: %v", err)
	}
	if !b.Exists("obj-del") {
		t.Fatal("expected exists after store")
	}
	if err := b.Delete("obj-del"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if b.Exists("obj-del") {
		t.Fatal("expected missing after delete")
	}
	// Idempotent second delete
	if err := b.Delete("obj-del"); err != nil {
		t.Fatalf("second Delete: %v", err)
	}
}

func TestFabric_Delete_RemovesMetaAndCell(t *testing.T) {
	root := t.TempDir()
	cell := NewCellBackend("cell-d", root, &diskCommandSender{})
	f := NewFabric()
	f.RegisterBackend("cell:cell-d", cell)
	if _, err := f.Put("k-del", []byte("payload"), 2, nil); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := f.Delete("k-del"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, _, err := f.Get("k-del"); err == nil {
		t.Fatal("Get should fail after Delete")
	}
}
