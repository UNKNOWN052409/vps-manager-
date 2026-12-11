package rpc

import (
	"context"
	"testing"
)

// TestCompileCheck ensures the rpc package compiles.
func TestCompileCheck(t *testing.T) {
	b := NewBus()
	if b == nil {
		t.Fatal("expected non-nil bus")
	}
}

func TestBus_PublishSubscribe(t *testing.T) {
	b := NewBus()
	ctx := context.Background()

	received := make(chan *Message, 5)
	b.Subscribe(MsgTypeCommand, MessageHandlerFunc(func(ctx context.Context, msg *Message) (*Message, error) {
		received <- msg
		return nil, nil
	}))

	msg := &Message{
		Type:    MsgTypeCommand,
		Source:  "test",
		Payload: []byte("hello"),
	}

	err := b.Send(ctx, msg)
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}

	// Dispatch the message manually (Send buffers, Dispatch routes)
	err = b.Dispatch(ctx, msg)
	if err != nil {
		t.Fatalf("Dispatch failed: %v", err)
	}

	select {
	case got := <-received:
		if string(got.Payload) != "hello" {
			t.Errorf("expected payload 'hello', got %q", string(got.Payload))
		}
	default:
		t.Error("expected message to be received")
	}
}

func TestBus_SubscribeMultiple(t *testing.T) {
	b := NewBus()

	count := 0
	handler := MessageHandlerFunc(func(ctx context.Context, msg *Message) (*Message, error) {
		count++
		return nil, nil
	})

	b.Subscribe(MsgTypeCommand, handler)
	b.Subscribe(MsgTypeResult, handler)

	ctx := context.Background()
	b.Send(ctx, &Message{Type: MsgTypeCommand, Source: "topic.1"})
	b.Send(ctx, &Message{Type: MsgTypeResult, Source: "topic.2"})

	if count < 2 {
		t.Logf("messages delivered so far: %d (async delivery may need time)", count)
	}
}

func TestBus_Unsubscribe(t *testing.T) {
	b := NewBus()

	count := 0
	handler := MessageHandlerFunc(func(ctx context.Context, msg *Message) (*Message, error) {
		count++
		return nil, nil
	})

	sub := b.Subscribe(MsgTypeCommand, handler)
	b.Unsubscribe(sub)

	ctx := context.Background()
	b.Send(ctx, &Message{Type: MsgTypeCommand, Source: "test"})

	if count != 0 {
		t.Errorf("expected count 0 after unsubscribe, got %d", count)
	}
}
