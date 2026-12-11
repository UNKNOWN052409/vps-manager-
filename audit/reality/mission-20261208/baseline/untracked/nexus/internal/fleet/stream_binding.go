package fleet

import (
	"encoding/base64"
	"errors"
	"time"

	"github.com/gorilla/websocket"
	"github.com/omega-vps/protocol"
)

// ErrStreamBindingRetired means a stream's original registration is no longer
// current. A stream must be reopened explicitly; it never follows a reconnect.
var ErrStreamBindingRetired = errors.New("reverse stream connection is no longer current")

// StreamBinding is an opaque, immutable reference to one registry entry.
// Its zero value rejects all operations. It deliberately exposes no socket.
type StreamBinding struct {
	registry *ConnRegistry
	entry    *ConnEntry
	nodeID   string
	conn     *websocket.Conn
}

// BindStream captures the exact registration used to open a reverse stream.
// Capturing does not send anything; SendFrame rechecks ownership after acquiring
// that entry's write lock, so replacement before open cannot retarget the stream.
func (r *ConnRegistry) BindStream(nodeID string) (*StreamBinding, error) {
	if r == nil || nodeID == "" {
		return nil, ErrNodeOffline{NodeID: nodeID}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	entry := r.byID[nodeID]
	if entry == nil || entry.Conn == nil || entry.NodeID != nodeID || r.byConn[entry.Conn] != entry {
		return nil, ErrNodeOffline{NodeID: nodeID}
	}
	return &StreamBinding{registry: r, entry: entry, nodeID: nodeID, conn: entry.Conn}, nil
}

func (b *StreamBinding) valid() bool {
	return b != nil && b.registry != nil && b.entry != nil && b.conn != nil && b.nodeID != ""
}

// currentLocked requires b.registry.mu to be held for reading or writing.
func (b *StreamBinding) currentLocked() bool {
	return b.registry.byID[b.nodeID] == b.entry && b.registry.byConn[b.conn] == b.entry &&
		b.entry.Conn == b.conn && b.entry.NodeID == b.nodeID
}

// GuardFrom atomically validates the authenticated source and current original
// registration before applying one bounded state mutation. Replacement and
// unregister cannot publish while apply runs. Callers must already own any hub
// state locks needed by apply. apply MUST NOT block, perform network I/O, acquire
// another lock, re-enter the registry, or invoke callbacks that do so. In
// particular a peer close must mutate local state, not call a sending Close.
// Lock order for reverse ingress is hub.mu -> registry.mu; registry callbacks
// must never acquire hub.mu. A nil callback is rejected without effects.
func (b *StreamBinding) GuardFrom(nodeID string, source *websocket.Conn, apply func() bool) bool {
	if !b.valid() || nodeID != b.nodeID || source == nil || source != b.conn || apply == nil {
		return false
	}
	b.registry.mu.RLock()
	defer b.registry.mu.RUnlock()
	if !b.currentLocked() {
		return false
	}
	return apply()
}

// SendFrame writes control or JSON-fallback stream frames to the captured entry.
func (b *StreamBinding) SendFrame(frame protocol.StreamFrame) error {
	if !b.valid() {
		return ErrStreamBindingRetired
	}
	env := protocol.NewEnvelope(protocol.TypeStreamFrame, frame)
	kind, data := websocket.TextMessage, protocol.MarshalEnv(env)
	if b.entry.SupportsBinary {
		kind, data = websocket.BinaryMessage, protocol.MarshalEnvBinary(env)
	}
	return b.write(kind, data, 30*time.Second)
}

// SendData preserves binary negotiation and the existing JSON fallback, but
// never resolves nodeID again to a replacement connection.
func (b *StreamBinding) SendData(streamID string, payload []byte) error {
	if !b.valid() {
		return ErrStreamBindingRetired
	}
	kind, data := websocket.BinaryMessage, protocol.MarshalStreamDataBinary(streamID, payload)
	if !b.entry.SupportsBinary {
		env := protocol.NewEnvelope(protocol.TypeStreamFrame, protocol.StreamFrame{
			StreamID: streamID, Op: "data", DataB64: base64.StdEncoding.EncodeToString(payload),
		})
		kind, data = websocket.TextMessage, protocol.MarshalEnv(env)
	}
	return b.write(kind, data, 60*time.Second)
}

func (b *StreamBinding) write(kind int, data []byte, timeout time.Duration) error {
	if !b.valid() {
		return ErrStreamBindingRetired
	}
	b.entry.mu.Lock()
	defer b.entry.mu.Unlock()
	b.registry.mu.RLock()
	current := b.currentLocked()
	b.registry.mu.RUnlock()
	if !current {
		return ErrStreamBindingRetired
	}
	// No registry or hub lock spans socket I/O. Replacement after this check may
	// close the old socket or race this write, but bytes can only reach that old
	// socket, never the replacement. This is not a remote-stop acknowledgement.
	if err := b.conn.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	return b.conn.WriteMessage(kind, data)
}
