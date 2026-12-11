// Package connmgr provides the Connection Manager for Fabric Runtime.
// Tracks all active connections (WebSocket, IPC, data channels),
// monitors their health, and provides reconnection coordination.
package connmgr

import (
	"fmt"
	"sync"
	"time"
)

// Type describes the connection type.
type Type string

const (
	TypeWebSocket  Type = "websocket"
	TypeIPC        Type = "ipc"
	TypeDataChan   Type = "data_channel"
	TypeTerminal   Type = "terminal"
	TypeREST       Type = "rest"
)

// State describes connection state.
type State int

const (
	StateInit       State = iota
	StateConnecting
	StateConnected
	StateDisconnected
	StateReconnecting
	StateClosed
)

func (s State) String() string {
	switch s {
	case StateInit:
		return "init"
	case StateConnecting:
		return "connecting"
	case StateConnected:
		return "connected"
	case StateDisconnected:
		return "disconnected"
	case StateReconnecting:
		return "reconnecting"
	case StateClosed:
		return "closed"
	default:
		return "unknown"
	}
}

// ConnInfo holds metadata about a connection.
type ConnInfo struct {
	ID        string
	Type      Type
	State     State
	RemoteAddr string
	LocalAddr  string
	CreatedAt time.Time
	LastSeen  time.Time
	BytesSent uint64
	BytesRecv uint64
	Error     string
}

// Connection is a managed connection.
type Connection interface {
	// ID returns the connection identifier.
	ID() string

	// Type returns the connection type.
	Type() Type

	// State returns the current state.
	State() State

	// Close terminates the connection.
	Close() error

	// Info returns connection metadata.
	Info() ConnInfo
}

// Event describes a connection event.
type Event struct {
	ConnID    string
	Type      Type
	OldState  State
	NewState  State
	Timestamp time.Time
	Error     string
}

// Manager tracks and manages all connections.
type Manager struct {
	mu       sync.RWMutex
	conns    map[string]Connection
	events   []Event
	listeners []func(Event)
}

// NewManager creates a connection manager.
func NewManager() *Manager {
	return &Manager{
		conns:  make(map[string]Connection),
		events: make([]Event, 0, 100),
	}
}

// Add registers a connection.
func (m *Manager) Add(conn Connection) error {
	if conn == nil || conn.ID() == "" {
		return fmt.Errorf("connmgr: invalid connection")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.conns[conn.ID()] = conn
	m.emitLocked(Event{
		ConnID:   conn.ID(),
		Type:     conn.Type(),
		OldState: StateInit,
		NewState: StateConnected,
		Timestamp: time.Now(),
	})

	return nil
}

// Remove unregisters a connection.
func (m *Manager) Remove(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	conn, ok := m.conns[id]
	if !ok {
		return fmt.Errorf("connmgr: %q not found", id)
	}

	delete(m.conns, id)

	m.emitLocked(Event{
		ConnID:    id,
		Type:      conn.Type(),
		OldState:  StateConnected,
		NewState:  StateClosed,
		Timestamp: time.Now(),
	})

	return nil
}

// Get returns a connection by ID.
func (m *Manager) Get(id string) (Connection, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	conn, ok := m.conns[id]
	return conn, ok
}

// List returns all connections matching the type filter.
func (m *Manager) List(connType Type) []Connection {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var out []Connection
	for _, conn := range m.conns {
		if connType == "" || conn.Type() == connType {
			out = append(out, conn)
		}
	}
	return out
}

// Count returns the number of connections.
func (m *Manager) Count() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.conns)
}

// OnEvent registers a callback for connection events.
func (m *Manager) OnEvent(fn func(Event)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listeners = append(m.listeners, fn)
}

// Health returns the health status of all connections.
func (m *Manager) Health() map[string]string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	result := make(map[string]string)
	for id, conn := range m.conns {
		status := "connected"
		if conn.State() != StateConnected {
			status = conn.State().String()
		}
		result[string(conn.Type())+":"+id] = status
	}
	return result
}

func (m *Manager) emitLocked(e Event) {
	m.events = append(m.events, e)
	if len(m.events) > 1000 {
		m.events = m.events[len(m.events)-1000:]
	}

	for _, fn := range m.listeners {
		fn(e)
	}
}
