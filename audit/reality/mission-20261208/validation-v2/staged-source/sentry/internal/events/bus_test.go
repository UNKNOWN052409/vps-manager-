package events

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewBus(t *testing.T) {
	b := NewBus(10)
	if b == nil {
		t.Fatal("NewBus returned nil")
	}
	b.Close()
}

func TestPublishSubscribe(t *testing.T) {
	b := NewBus(10)
	defer b.Close()

	var received atomic.Int32
	b.Subscribe("test.event", SubscriberFunc(func(ctx context.Context, event Event) error {
		received.Add(1)
		return nil
	}))

	b.Publish(context.Background(), "test.event", "hello")
	time.Sleep(10 * time.Millisecond)

	if got := received.Load(); got != 1 {
		t.Errorf("expected 1 event, got %d", got)
	}
}

func TestMultipleSubscribers(t *testing.T) {
	b := NewBus(10)
	defer b.Close()

	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		b.Subscribe("test.event", SubscriberFunc(func(ctx context.Context, event Event) error {
			wg.Done()
			return nil
		}))
	}

	b.Publish(context.Background(), "test.event", "data")

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for all subscribers")
	}
}

func TestWildcardSubscription(t *testing.T) {
	b := NewBus(10)
	defer b.Close()

	var mu sync.Mutex
	events := make([]Topic, 0)

	b.Subscribe("transport.*", SubscriberFunc(func(ctx context.Context, event Event) error {
		mu.Lock()
		events = append(events, event.Topic)
		mu.Unlock()
		return nil
	}))

	b.Publish(context.Background(), "transport.connected", nil)
	b.Publish(context.Background(), "transport.disconnected", nil)
	b.Publish(context.Background(), "heartbeat.sent", nil) // should not match

	time.Sleep(10 * time.Millisecond)

	mu.Lock()
	if len(events) != 2 {
		t.Errorf("expected 2 transport events, got %d: %v", len(events), events)
	}
	mu.Unlock()
}

func TestCatchAllSubscription(t *testing.T) {
	b := NewBus(10)
	defer b.Close()

	var count atomic.Int32
	b.Subscribe("*", SubscriberFunc(func(ctx context.Context, event Event) error {
		count.Add(1)
		return nil
	}))

	b.Publish(context.Background(), "any.event", nil)
	b.Publish(context.Background(), "another.event", nil)

	time.Sleep(10 * time.Millisecond)

	if got := count.Load(); got != 2 {
		t.Errorf("expected 2 events, got %d", got)
	}
}

func TestUnsubscribe(t *testing.T) {
	b := NewBus(10)
	defer b.Close()

	var count atomic.Int32
	sub := b.Subscribe("test.event", SubscriberFunc(func(ctx context.Context, event Event) error {
		count.Add(1)
		return nil
	}))

	b.Publish(context.Background(), "test.event", "first")
	time.Sleep(5 * time.Millisecond)

	sub.Unsubscribe()

	b.Publish(context.Background(), "test.event", "second")
	time.Sleep(5 * time.Millisecond)

	// Should have received only the first event
	if got := count.Load(); got != 1 {
		t.Errorf("expected 1 event after unsubscribe, got %d", got)
	}
}

func TestSlowConsumerDoesNotBlock(t *testing.T) {
	b := NewBus(1)
	defer b.Close()

	var count atomic.Int32
	b.Subscribe("test.event", SubscriberFunc(func(ctx context.Context, event Event) error {
		count.Add(1)
		time.Sleep(100 * time.Millisecond) // slow consumer
		return nil
	}))

	// Send multiple events quickly — should not block
	for i := 0; i < 10; i++ {
		b.Publish(context.Background(), "test.event", i)
	}

	time.Sleep(50 * time.Millisecond)

	// Some events should have been dropped
	// But the bus should not have panicked or blocked
	_ = count.Load()
}

func TestPublishSync(t *testing.T) {
	b := NewBus(10)
	defer b.Close()

	received := make(chan struct{}, 1)

	b.Subscribe("test.sync", SubscriberFunc(func(ctx context.Context, event Event) error {
		received <- struct{}{}
		return nil
	}))

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	if err := b.PublishSync(ctx, "test.sync", "sync-data"); err != nil {
		t.Fatalf("PublishSync failed: %v", err)
	}

	select {
	case <-received:
	case <-time.After(50 * time.Millisecond):
		t.Error("PublishSync subscriber should have received event")
	}
}

func TestTopicMatching(t *testing.T) {
	tests := []struct {
		pattern Topic
		topic   Topic
		match   bool
	}{
		{"*", "anything", true},
		{"test.event", "test.event", true},
		{"test.event", "other.event", false},
		{"transport.*", "transport.connected", true},
		{"transport.*", "transport.disconnected", true},
		{"transport.*", "heartbeat.sent", false},
		{"*.connected", "transport.connected", false}, // not supported
	}

	for _, tt := range tests {
		got := matchTopic(tt.pattern, tt.topic)
		if got != tt.match {
			t.Errorf("matchTopic(%q, %q) = %v, want %v", tt.pattern, tt.topic, got, tt.match)
		}
	}
}
