// Package ipc provides the IPC framework for Fabric Runtime.
// Supports Unix domain sockets for local inter-process communication
// between the agent, plugins, and local management tools.
package ipc

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/omega-vps/sentry/internal/rpc"
)

// ipcConnection implements rpc.IPCConn over a net.Conn.
type ipcConnection struct {
	conn    net.Conn
	writeMu sync.Mutex // serializes framed writes on this connection
	sendCh  chan *rpc.Message
	recvCh  chan *rpc.Message
	done    chan struct{}
	wg      sync.WaitGroup
}

// newIPCConnection creates a new IPC connection.
func newIPCConnection(conn net.Conn) *ipcConnection {
	return &ipcConnection{
		conn:   conn,
		sendCh: make(chan *rpc.Message, 64),
		recvCh: make(chan *rpc.Message, 64),
		done:   make(chan struct{}),
	}
}

// Send enqueues a message for delivery.
func (c *ipcConnection) Send(ctx context.Context, msg *rpc.Message) error {
	select {
	case c.sendCh <- msg:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	default:
		return fmt.Errorf("ipc: send buffer full")
	}
}

// Receive blocks until a message arrives or context is cancelled.
func (c *ipcConnection) Receive(ctx context.Context) (*rpc.Message, error) {
	select {
	case msg := <-c.recvCh:
		return msg, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Close shuts down the connection.
func (c *ipcConnection) Close() error {
	close(c.done)
	return c.conn.Close()
}

// RemoteAddr returns the remote address.
func (c *ipcConnection) RemoteAddr() string {
	return c.conn.RemoteAddr().String()
}

// IPCImpl implements rpc.IPC using Unix domain sockets.
type IPCImpl struct {
	mu      sync.RWMutex
	conns   map[string]*ipcConnection
	started bool
}

// NewIPC creates a new IPC instance.
func NewIPC() *IPCImpl {
	return &IPCImpl{
		conns: make(map[string]*ipcConnection),
	}
}

// Connect dials a Unix socket at the given path.
func (ipc *IPCImpl) Connect(ctx context.Context, address string) (rpc.IPCConn, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", address)
	if err != nil {
		return nil, fmt.Errorf("ipc: connect: %w", err)
	}

	c := newIPCConnection(conn)

	ipc.mu.Lock()
	ipc.conns[conn.RemoteAddr().String()] = c
	ipc.mu.Unlock()

	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("[IPC] Panic in sendLoop", "panic", r)
			}
		}()
		c.sendLoop()
	}()
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("[IPC] Panic in readLoop", "panic", r)
			}
		}()
		c.readLoop()
	}()

	return c, nil
}

// Listen starts accepting connections from local peers.
func (ipc *IPCImpl) Listen(ctx context.Context, address string) (rpc.IPCListener, error) {
	listener, err := net.Listen("unix", address)
	if err != nil {
		return nil, fmt.Errorf("ipc: listen: %w", err)
	}

	l := &ipcListener{
		listener: listener,
		conns:    make(map[string]*ipcConnection),
	}

	return l, nil
}

// ipcListener implements rpc.IPCListener.
type ipcListener struct {
	listener net.Listener
	mu       sync.Mutex
	conns    map[string]*ipcConnection
}

// Accept waits for a new IPC connection.
func (l *ipcListener) Accept(ctx context.Context) (rpc.IPCConn, error) {
	conn, err := l.listener.Accept()
	if err != nil {
		return nil, fmt.Errorf("ipc: accept: %w", err)
	}

	c := newIPCConnection(conn)

	l.mu.Lock()
	l.conns[conn.RemoteAddr().String()] = c
	l.mu.Unlock()

	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("[IPC] Panic in sendLoop", "panic", r)
			}
		}()
		c.sendLoop()
	}()
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("[IPC] Panic in readLoop", "panic", r)
			}
		}()
		c.readLoop()
	}()

	return c, nil
}

// Close stops the listener.
func (l *ipcListener) Close() error {
	return l.listener.Close()
}

// maxFrameSize caps a single IPC message (4-byte length prefix payload).
// Anything larger is treated as a protocol violation — it protects the
// reader from a corrupt or hostile length field exhausting memory.
const maxFrameSize = 1 << 20 // 1 MiB

func (c *ipcConnection) sendLoop() {
	for {
		select {
		case msg := <-c.sendCh:
			data, err := json.Marshal(msg)
			if err != nil {
				slog.Error("[IPC] marshal failed", "error", err)
				continue
			}
			if len(data) > maxFrameSize {
				slog.Error("[IPC] message exceeds frame cap", "bytes", len(data))
				continue
			}
			// 4-byte big-endian length prefix + JSON payload.
			frame := make([]byte, 4+len(data))
			binary.BigEndian.PutUint32(frame[:4], uint32(len(data)))
			copy(frame[4:], data)

			c.writeMu.Lock()
			c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			_, err = c.conn.Write(frame)
			c.writeMu.Unlock()
			if err != nil {
				return
			}
		case <-c.done:
			return
		}
	}
}

func (c *ipcConnection) readLoop() {
	// Length-prefixed framing reader: buffered so partial frames and
	// coalesced frames (several messages arriving in one TCP segment) are
	// both handled correctly.
	reader := bufio.NewReaderSize(c.conn, 4096)
	for {
		select {
		case <-c.done:
			return
		default:
		}

		c.conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		lenBuf := make([]byte, 4)
		if _, err := io.ReadFull(reader, lenBuf); err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue // idle keepalive timeout; framing stays intact
			}
			return
		}
		frameLen := binary.BigEndian.Uint32(lenBuf)
		if frameLen == 0 || frameLen > maxFrameSize {
			slog.Error("[IPC] invalid frame length, closing connection", "frame_len", frameLen)
			return
		}

		payload := make([]byte, frameLen)
		if _, err := io.ReadFull(reader, payload); err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				// Deadline hit mid-frame: framing is desynced — close.
				slog.Error("[IPC] read deadline mid-frame, closing connection")
			}
			return
		}

		msg := &rpc.Message{}
		if err := json.Unmarshal(payload, msg); err != nil {
			// A single corrupt frame is dropped; the next length prefix
			// still aligns.
			slog.Error("[IPC] bad frame payload", "error", err)
			continue
		}

		select {
		case c.recvCh <- msg:
		default:
			// drop if full
		}
	}
}
