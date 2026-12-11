// Package rpc provides the message bus, RPC layer, and IPC framework.
// All communication between the agent and Nexus goes through this layer.
// Internal module-to-module RPC also uses this for future distributed routing.
package rpc

import (
	"context"
	"time"
)

// MessageType categorizes RPC messages.
type MessageType string

const (
	MsgTypeCommand    MessageType = "command"
	MsgTypeResult     MessageType = "result"
	MsgTypeHeartbeat  MessageType = "heartbeat"
	MsgTypeShutdown   MessageType = "shutdown"
	MsgTypeStateEvent MessageType = "state_event"
	MsgTypeStreamFrame MessageType = "stream_frame"
	MsgTypeStreamData  MessageType = "stream_data"
	MsgTypeDataChannel MessageType = "data_channel"
	MsgTypeLifespan   MessageType = "lifespan"
	MsgTypeStorageMount MessageType = "storage_mount"
	MsgTypePing       MessageType = "ping"
	MsgTypePong       MessageType = "pong"
)

// Message is a generic RPC message.
type Message struct {
	Type      MessageType `json:"type"`
	ID        string      `json:"id"`
	Payload   []byte      `json:"payload,omitempty"`
	Timestamp time.Time   `json:"timestamp,omitempty"`
	Source    string      `json:"source,omitempty"` // node ID
	Target    string      `json:"target,omitempty"` // node ID (empty = broadcast)

	// Routing hints for future distributed routing.
	TTL      int    `json:"ttl,omitempty"`
	Priority int    `json:"priority,omitempty"`
}

// MessageBus handles sending and receiving messages to/from Nexus.
// It abstracts the transport layer (WebSocket today, QUIC/tomorrow).
type MessageBus interface {
	// Send enqueues a message for delivery.
	Send(ctx context.Context, msg *Message) error

	// SendAndWait sends a message and waits for a response.
	SendAndWait(ctx context.Context, msg *Message, timeout time.Duration) (*Message, error)

	// Receive returns a channel of inbound messages.
	Receive() <-chan *Message

	// Subscribe registers a handler for a specific message type.
	Subscribe(msgType MessageType, handler MessageHandler) *MessageSubscription

	// Unsubscribe removes a subscription.
	Unsubscribe(sub *MessageSubscription)

	// Close shuts down the message bus.
	Close() error
}

// MessageHandler processes an inbound message.
type MessageHandler interface {
	HandleMessage(ctx context.Context, msg *Message) (*Message, error)
}

// MessageHandlerFunc wraps a function as a MessageHandler.
type MessageHandlerFunc func(ctx context.Context, msg *Message) (*Message, error)

func (f MessageHandlerFunc) HandleMessage(ctx context.Context, msg *Message) (*Message, error) {
	return f(ctx, msg)
}

// MessageSubscription tracks a registered handler.
type MessageSubscription struct {
	Type    MessageType
	Handler MessageHandler
}

// IPC provides inter-process communication primitives.
// This is the foundation for the plugin system and future multi-process architecture.
type IPC interface {
	// Dial opens a connection to a local peer (another process/plugin).
	Dial(ctx context.Context, address string) (IPCConn, error)

	// Listen starts accepting connections from local peers.
	Listen(ctx context.Context, address string) (IPCListener, error)
}

// IPCConn is a bidirectional connection to a local peer.
type IPCConn interface {
	// Send writes a message to the peer.
	Send(ctx context.Context, msg *Message) error

	// Receive reads a message from the peer.
	Receive(ctx context.Context) (*Message, error)

	// Close closes the connection.
	Close() error
}

// IPCListener accepts incoming IPC connections.
type IPCListener interface {
	// Accept waits for and returns the next connection.
	Accept(ctx context.Context) (IPCConn, error)

	// Close stops listening.
	Close() error
}

// Stream represents a bidirectional byte stream (for terminal, file transfer, etc.).
type Stream struct {
	ID      string
	Address string // target address
	Network string // "tcp", "unix", etc.

	Send chan<- []byte
	Recv <-chan []byte
	Done <-chan struct{}
	Err  error
}

// StreamManager handles stream lifecycle.
type StreamManager interface {
	// Open creates a new stream to the given address.
	Open(ctx context.Context, id, network, address string) (*Stream, error)

	// Close terminates a stream.
	Close(id string) error

	// SendData sends raw bytes on a stream.
	SendData(id string, data []byte) error

	// ReceiveData returns a channel for stream data.
	ReceiveData(id string) <-chan []byte
}
