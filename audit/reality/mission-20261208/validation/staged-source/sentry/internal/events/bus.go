// Package events provides the internal event bus for publish/subscribe
// communication between modules.
package events

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// BusImpl implements the Bus interface with channel-based delivery.
type BusImpl struct {
	mu          sync.RWMutex
	subs        map[Topic][]*Subscription
	counter     atomic.Int64
	closed      atomic.Bool
	bufferSize  int
	wg          sync.WaitGroup
}

// NewBus creates a new event bus.
func NewBus(bufferSize int) *BusImpl {
	if bufferSize <= 0 {
		bufferSize = 64
	}
	return &BusImpl{
		subs:       make(map[Topic][]*Subscription),
		bufferSize: bufferSize,
	}
}

// Publish sends an event to all subscribers of the topic.
func (b *BusImpl) Publish(ctx context.Context, topic Topic, payload interface{}) {
	evt := Event{
		Topic:     topic,
		Payload:   payload,
		ID:        fmt.Sprintf("evt-%d", b.counter.Add(1)),
		Timestamp: time.Now(),
	}

	b.mu.RLock()
	// Find direct matches
	subs := b.matchSubscriptions(topic)
	b.mu.RUnlock()

	for _, sub := range subs {
		select {
		case sub.ch <- evt:
		default:
			// Drop event for slow consumer
		}
	}
}

// PublishSync sends an event and waits for all subscribers to process it.
func (b *BusImpl) PublishSync(ctx context.Context, topic Topic, payload interface{}) error {
	evt := Event{
		Topic:     topic,
		Payload:   payload,
		ID:        fmt.Sprintf("evt-%d", b.counter.Add(1)),
		Timestamp: time.Now(),
	}

	b.mu.RLock()
	subs := b.matchSubscriptions(topic)
	b.mu.RUnlock()

	for _, sub := range subs {
		select {
		case sub.ch <- evt:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// Subscribe registers a subscriber for a topic.
func (b *BusImpl) Subscribe(topic Topic, sub Subscriber) *Subscription {
	ch := make(chan Event, b.bufferSize)
	s := &Subscription{
		ID:    fmt.Sprintf("sub-%d", b.counter.Add(1)),
		Topic: topic,
		ch:    ch,
	}

	b.mu.Lock()
	b.subs[topic] = append(b.subs[topic], s)
	b.mu.Unlock()

	// Start goroutine to deliver events to subscriber
	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("[Events] Panic in subscriber goroutine", "panic", r)
			}
		}()
		for evt := range ch {
			if err := sub.HandleEvent(context.Background(), evt); err != nil {
				// Log and continue
			}
		}
	}()

	s.Unsubscribe = func() {
		b.Unsubscribe(s)
	}

	return s
}

// SubscribeFn registers a function as a subscriber.
func (b *BusImpl) SubscribeFn(topic Topic, fn func(ctx context.Context, event Event) error) *Subscription {
	return b.Subscribe(topic, SubscriberFunc(fn))
}

// Unsubscribe removes a subscription.
func (b *BusImpl) Unsubscribe(sub *Subscription) {
	if sub == nil {
		return
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	subs := b.subs[sub.Topic]
	for i, s := range subs {
		if s.ID == sub.ID {
			b.subs[sub.Topic] = append(subs[:i], subs[i+1:]...)
			close(s.ch)
			return
		}
	}
}

// Close shuts down the event bus.
func (b *BusImpl) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.closed.Store(true)
	for _, subs := range b.subs {
		for _, s := range subs {
			select {
			case <-s.ch:
			default:
				close(s.ch)
			}
		}
	}
	return nil
}

// matchSubscriptions finds all subscriptions that match the topic.
// Supports wildcard: "transport.*" matches all transport events.
func (b *BusImpl) matchSubscriptions(topic Topic) []*subscriptionWithChan {
	var result []*subscriptionWithChan

	for pattern, subs := range b.subs {
		if matchTopic(pattern, topic) {
			for _, s := range subs {
				result = append(result, &subscriptionWithChan{
					Subscription: s,
					ch:           s.ch,
				})
			}
		}
	}

	return result
}

// subscriptionWithChan pairs a subscription with its event channel.
type subscriptionWithChan struct {
	*Subscription
	ch chan Event
}

// Subscription includes an internal event channel.
type Subscription struct {
	ID          string
	Topic       Topic
	ch          chan Event
	Unsubscribe func()
}

// matchTopic checks if a pattern matches a topic.
// Pattern "transport.*" matches "transport.connected".
// Pattern "*" matches all topics.
func matchTopic(pattern, topic Topic) bool {
	if pattern == "*" {
		return true
	}
	if pattern == topic {
		return true
	}
	// Wildcard segment: "transport.*" matches "transport.connected"
	pStr := string(pattern)
	tStr := string(topic)
	if strings.HasSuffix(pStr, ".*") {
		prefix := strings.TrimSuffix(pStr, ".*")
		return strings.HasPrefix(tStr, prefix+".")
	}
	return false
}
