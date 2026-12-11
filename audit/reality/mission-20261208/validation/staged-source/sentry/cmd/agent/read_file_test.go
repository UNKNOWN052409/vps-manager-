package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/omega-vps/protocol"
)

func TestDoReadFileRoundTrip(t *testing.T) {
	data := []byte("loop7-real-object-bytes" + string(byte(10)))
	sum := sha256.Sum256(data)
	target := filepath.Join(t.TempDir(), "nested", "obj.bin")
	exec := &Executor{}

	w := exec.doWriteFile(map[string]string{
		"path":        target,
		"data_base64": base64.StdEncoding.EncodeToString(data),
		"sha256":      hex.EncodeToString(sum[:]),
	})
	if !w.Success {
		t.Fatalf("doWriteFile: %s", w.Output)
	}

	r := exec.doReadFile(map[string]string{
		"path":   target,
		"sha256": hex.EncodeToString(sum[:]),
	})
	if !r.Success {
		t.Fatalf("doReadFile: %s", r.Output)
	}
	got, err := base64.StdEncoding.DecodeString(r.Output)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if string(got) != string(data) {
		t.Fatalf("bytes mismatch got %q want %q", got, data)
	}
}

func TestDoReadFileRejectsRelative(t *testing.T) {
	res := (&Executor{}).doReadFile(map[string]string{
		"path": "relative/path.txt",
	})
	if res.Success {
		t.Fatal("expected relative path rejection")
	}
}

func TestDoReadFileMissing(t *testing.T) {
	target := filepath.Join(t.TempDir(), "no-such-file")
	res := (&Executor{}).doReadFile(map[string]string{"path": target})
	if res.Success {
		t.Fatal("expected missing file failure")
	}
}

func TestDoReadFileOversize(t *testing.T) {
	target := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(target, []byte(strings.Repeat("x", 64)), 0600); err != nil {
		t.Fatal(err)
	}
	res := (&Executor{}).doReadFile(map[string]string{
		"path":      target,
		"max_bytes": "16",
	})
	if res.Success {
		t.Fatal("expected oversize failure")
	}
}

func TestExecute_ReadFile_FullGate(t *testing.T) {
	data := []byte("execute-gate-bytes")
	target := filepath.Join(t.TempDir(), "gate.bin")
	sum := sha256.Sum256(data)
	resultCh := make(chan protocol.CommandResult, 2)
	e := newExecutor("cell-loop7", "tok", resultCh, nil, nil)

	e.Execute(protocol.Command{
		CmdID:  "w1",
		Action: "write_file",
		Params: map[string]string{
			"path":        target,
			"data_base64": base64.StdEncoding.EncodeToString(data),
			"sha256":      hex.EncodeToString(sum[:]),
		},
	})
	w := <-resultCh
	if !w.Success {
		t.Fatalf("write Execute: %s", w.Output)
	}

	e.Execute(protocol.Command{
		CmdID:  "r1",
		Action: "read_file",
		Params: map[string]string{"path": target},
	})
	r := <-resultCh
	if !r.Success {
		t.Fatalf("read Execute: %s", r.Output)
	}
	got, err := base64.StdEncoding.DecodeString(r.Output)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if string(got) != string(data) {
		t.Fatalf("got %q want %q", got, data)
	}
}

func TestDoDeleteFileRemovesFile(t *testing.T) {
	target := filepath.Join(t.TempDir(), "to-delete.bin")
	data := []byte("delete-me")
	w := (&Executor{}).doWriteFile(map[string]string{
		"path":        target,
		"data_base64": base64.StdEncoding.EncodeToString(data),
	})
	if !w.Success {
		t.Fatalf("write: %s", w.Output)
	}
	d := (&Executor{}).doDeleteFile(map[string]string{"path": target})
	if !d.Success {
		t.Fatalf("delete: %s", d.Output)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("file still exists after delete: %v", err)
	}
}

func TestDoDeleteFileIdempotentMissing(t *testing.T) {
	target := filepath.Join(t.TempDir(), "absent.bin")
	d := (&Executor{}).doDeleteFile(map[string]string{"path": target})
	if !d.Success {
		t.Fatalf("missing delete should succeed: %s", d.Output)
	}
}

func TestDoDeleteFileRejectsRelative(t *testing.T) {
	d := (&Executor{}).doDeleteFile(map[string]string{"path": "relative.txt"})
	if d.Success {
		t.Fatal("expected relative reject")
	}
}

func TestDoDeleteFileRejectsDirectory(t *testing.T) {
	dir := t.TempDir()
	d := (&Executor{}).doDeleteFile(map[string]string{"path": dir})
	if d.Success {
		t.Fatal("expected directory reject")
	}
}

func TestExecute_DeleteFile_FullGate(t *testing.T) {
	target := filepath.Join(t.TempDir(), "gate-del.bin")
	resultCh := make(chan protocol.CommandResult, 2)
	e := newExecutor("cell-del", "tok", resultCh, nil, nil)
	e.Execute(protocol.Command{
		CmdID:  "w1",
		Action: "write_file",
		Params: map[string]string{
			"path":        target,
			"data_base64": base64.StdEncoding.EncodeToString([]byte("x")),
		},
	})
	if w := <-resultCh; !w.Success {
		t.Fatalf("write: %s", w.Output)
	}
	e.Execute(protocol.Command{
		CmdID:  "d1",
		Action: "delete_file",
		Params: map[string]string{"path": target},
	})
	if d := <-resultCh; !d.Success {
		t.Fatalf("delete Execute: %s", d.Output)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("file remains after Execute delete")
	}
}

