package objectfabric

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"time"

	"github.com/omega-vps/protocol"
)

// CommandSender dispatches multiplexed cell commands. Implemented by *fleet.ConnRegistry.
// Defined here to avoid import cycles and keep objectfabric free of fleet types.
type CommandSender interface {
	SendCommandMultiplexed(nodeID string, cmd protocol.Command) <-chan protocol.CommandResult
}

// CellBackend stores objects on a connected Cell via write_file / read_file.
// Object keys are hashed into path-safe filenames under Root (absolute on the cell).
type CellBackend struct {
	CellID  string
	Root    string // absolute directory on the cell
	Sender  CommandSender
	Timeout time.Duration
}

// NewCellBackend builds a cell-backed StorageBackend.
func NewCellBackend(cellID, root string, sender CommandSender) *CellBackend {
	return &CellBackend{
		CellID:  cellID,
		Root:    root,
		Sender:  sender,
		Timeout: 30 * time.Second,
	}
}

func (b *CellBackend) objectPath(key string) (string, error) {
	if b == nil {
		return "", fmt.Errorf("nil CellBackend")
	}
	if b.Root == "" {
		return "", fmt.Errorf("cell object root is empty")
	}
	if key == "" {
		return "", fmt.Errorf("object key is empty")
	}
	sum := sha256.Sum256([]byte(key))
	name := hex.EncodeToString(sum[:])
	// Root is an absolute cell path; Join is for the remote FS layout (use forward-safe clean).
	return filepath.ToSlash(filepath.Join(b.Root, name)), nil
}

func (b *CellBackend) timeout() time.Duration {
	if b != nil && b.Timeout > 0 {
		return b.Timeout
	}
	return 30 * time.Second
}

func (b *CellBackend) await(cmd protocol.Command) (protocol.CommandResult, error) {
	if b == nil || b.Sender == nil {
		return protocol.CommandResult{}, fmt.Errorf("cell backend sender unavailable")
	}
	if b.CellID == "" {
		return protocol.CommandResult{}, fmt.Errorf("cell id is empty")
	}
	ch := b.Sender.SendCommandMultiplexed(b.CellID, cmd)
	select {
	case res := <-ch:
		return res, nil
	case <-time.After(b.timeout()):
		return protocol.CommandResult{}, fmt.Errorf("cell %s command timed out after %s", b.CellID, b.timeout())
	}
}

// Store writes object bytes to the cell via write_file.
func (b *CellBackend) Store(key string, data []byte) error {
	path, err := b.objectPath(key)
	if err != nil {
		return err
	}
	if len(data) > 8*1024*1024 {
		return fmt.Errorf("object exceeds 8MiB write_file limit")
	}
	sum := sha256.Sum256(data)
	cmd := protocol.Command{
		CmdID:  fmt.Sprintf("obj-put-%s-%d", b.CellID, time.Now().UnixNano()),
		Action: "write_file",
		Params: map[string]string{
			"path":        path,
			"data_base64": base64.StdEncoding.EncodeToString(data),
			"sha256":      hex.EncodeToString(sum[:]),
		},
	}
	res, err := b.await(cmd)
	if err != nil {
		return err
	}
	if !res.Success {
		return fmt.Errorf("write_file on %s: %s", b.CellID, res.Output)
	}
	return nil
}

// Load reads object bytes from the cell via read_file.
func (b *CellBackend) Load(key string) ([]byte, error) {
	path, err := b.objectPath(key)
	if err != nil {
		return nil, err
	}
	cmd := protocol.Command{
		CmdID:  fmt.Sprintf("obj-get-%s-%d", b.CellID, time.Now().UnixNano()),
		Action: "read_file",
		Params: map[string]string{
			"path": path,
		},
	}
	res, err := b.await(cmd)
	if err != nil {
		return nil, err
	}
	if !res.Success {
		return nil, fmt.Errorf("read_file on %s: %s", b.CellID, res.Output)
	}
	data, err := base64.StdEncoding.DecodeString(res.Output)
	if err != nil {
		return nil, fmt.Errorf("decode cell object: %w", err)
	}
	return data, nil
}

// Delete removes object bytes on the cell via delete_file.
func (b *CellBackend) Delete(key string) error {
	path, err := b.objectPath(key)
	if err != nil {
		return err
	}
	cmd := protocol.Command{
		CmdID:  fmt.Sprintf("obj-del-%s-%d", b.CellID, time.Now().UnixNano()),
		Action: "delete_file",
		Params: map[string]string{
			"path": path,
		},
	}
	res, err := b.await(cmd)
	if err != nil {
		return err
	}
	if !res.Success {
		return fmt.Errorf("delete_file on %s: %s", b.CellID, res.Output)
	}
	return nil
}

// Exists reports whether Load succeeds for key.
func (b *CellBackend) Exists(key string) bool {
	_, err := b.Load(key)
	return err == nil
}
