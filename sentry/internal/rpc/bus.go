// Package rpc provides a real message bus and RPC implementation.
package rpc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

// BusImpl implements MessageBus with in-process pub/sub.
type BusImpl struct {
	mu           sync.RWMutex
	subscribers  map[MessageType][]*MessageSubscription
	defaultSubs  []*MessageSubscription // for type-agnostic handlers
	receiveCh    chan *Message
	sendFn       func(ctx context.Context, msg *Message) error
	closed       bool
}

// NewBus creates a new message bus.
func NewBus() *BusImpl {
	return &BusImpl{
		subscribers: make(map[MessageType][]*MessageSubscription),
		receiveCh:   make(chan *Message, 256),
	}
}

// SetSendFunc sets the function that actually sends messages to Nexus.
func (b *BusImpl) SetSendFunc(fn func(ctx context.Context, msg *Message) error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sendFn = fn
}

// Send enqueues a message for delivery.
func (b *BusImpl) Send(ctx context.Context, msg *Message) error {
	if msg == nil {
		return fmt.Errorf("rpc: nil message")
	}
	if msg.ID == "" {
		msg.ID = "msg-" + rpcGenerateID()
	}
	if msg.Timestamp.IsZero() {
		msg.Timestamp = time.Now()
	}

	b.mu.RLock()
	sendFn := b.sendFn
	b.mu.RUnlock()

	if sendFn == nil {
		// No transport yet; buffer locally
		select {
		case b.receiveCh <- msg:
		default:
			return fmt.Errorf("rpc: send buffer full")
		}
		return nil
	}

	return sendFn(ctx, msg)
}

// SendAndWait sends a message and waits for a response.
func (b *BusImpl) SendAndWait(ctx context.Context, msg *Message, timeout time.Duration) (*Message, error) {
	if err := b.Send(ctx, msg); err != nil {
		return nil, err
	}

	// Wait for response with matching ID
	respCh := make(chan *Message, 1)
	sub := b.Subscribe(msg.Type, MessageHandlerFunc(func(ctx context.Context, m *Message) (*Message, error) {
		if m.ID == msg.ID || m.Target == msg.ID {
			select {
			case respCh <- m:
			default:
			}
		}
		return nil, nil
	}))
	defer b.Unsubscribe(sub)

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	select {
	case resp := <-respCh:
		return resp, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Receive returns a channel of inbound messages.
func (b *BusImpl) Receive() <-chan *Message {
	return b.receiveCh
}

// Subscribe registers a handler for a specific message type.
func (b *BusImpl) Subscribe(msgType MessageType, handler MessageHandler) *MessageSubscription {
	sub := &MessageSubscription{
		Type:    msgType,
		Handler: handler,
	}

	b.mu.Lock()
	if msgType == "" {
		b.defaultSubs = append(b.defaultSubs, sub)
	} else {
		b.subscribers[msgType] = append(b.subscribers[msgType], sub)
	}
	b.mu.Unlock()

	return sub
}

// Unsubscribe removes a subscription.
func (b *BusImpl) Unsubscribe(sub *MessageSubscription) {
	if sub == nil {
		return
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if sub.Type == "" {
		for i, s := range b.defaultSubs {
			if s == sub {
				b.defaultSubs = append(b.defaultSubs[:i], b.defaultSubs[i+1:]...)
				return
			}
		}
		return
	}

	subs := b.subscribers[sub.Type]
	for i, s := range subs {
		if s == sub {
			b.subscribers[sub.Type] = append(subs[:i], subs[i+1:]...)
			return
		}
	}
}

// Dispatch routes an inbound message to all matching subscribers.
func (b *BusImpl) Dispatch(ctx context.Context, msg *Message) error {
	b.mu.RLock()
	subs := b.subscribers[msg.Type]
	defSubs := b.defaultSubs
	b.mu.RUnlock()

	// Deliver to typed subscribers
	var lastErr error
	for _, sub := range subs {
		if _, err := sub.Handler.HandleMessage(ctx, msg); err != nil {
			lastErr = err
		}
	}

	// Deliver to default subscribers
	for _, sub := range defSubs {
		if _, err := sub.Handler.HandleMessage(ctx, msg); err != nil {
			lastErr = err
		}
	}

	return lastErr
}

// ReceiveMessage is called by the transport when a message arrives.
func (b *BusImpl) ReceiveMessage(ctx context.Context, data []byte) error {
	var msg Message
	if err := json.Unmarshal(data, &msg); err != nil {
		return fmt.Errorf("rpc: unmarshal: %w", err)
	}

	// Push to receive channel for consumers
	select {
	case b.receiveCh <- &msg:
	default:
	}

	// Dispatch to subscribers
	return b.Dispatch(ctx, &msg)
}

// Close shuts down the message bus.
func (b *BusImpl) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	return nil
}

// rpcGenerateID returns a cryptographically random hex string for message IDs.
func rpcGenerateID() string {
	b := make([]byte, 16)
	_, err := rand.Read(b)
	if err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
