// Package events provides the internal event bus for publish/subscribe
// communication between modules. All inter-module communication should
// go through the event bus, not direct method calls on shared structs.
//
// Architecture:
//   - Typed events (not raw interface{})
//   - Topic-based routing for future distributed routing
//   - Async delivery with optional sync barrier
//   - Wildcard subscriptions
//   - Subscriber-side buffering (slow consumers don't block producers)
package events

import (
	"context"
	"time"
)

// Topic is a string identifier for event routing.
// Convention: "<module>.<event>" e.g., "transport.connected", "command.executed"
type Topic string

// Event is the base unit of bus communication.
type Event struct {
	Topic     Topic       `json:"topic"`
	Payload   interface{} `json:"payload,omitempty"`
	Source    string      `json:"source,omitempty"`   // module name
	ID        string      `json:"id,omitempty"`       // unique event ID
	Timestamp time.Time   `json:"timestamp,omitempty"`
}

// Subscriber receives events from the bus.
type Subscriber interface {
	// HandleEvent is called for each matching event.
	// Implementations must not block — use a goroutine for slow work.
	HandleEvent(ctx context.Context, event Event) error
}

// SubscriberFunc wraps a function as a Subscriber.
type SubscriberFunc func(ctx context.Context, event Event) error

func (f SubscriberFunc) HandleEvent(ctx context.Context, event Event) error {
	return f(ctx, event)
}

// Bus is the central event bus.
type Bus interface {
	// Publish sends an event to all subscribers of the topic.
	// Non-blocking: returns immediately after enqueueing.
	Publish(ctx context.Context, topic Topic, payload interface{})

	// PublishSync sends an event and waits for all subscribers to process it.
	PublishSync(ctx context.Context, topic Topic, payload interface{}) error

	// Subscribe registers a subscriber for a specific topic.
	// Supports wildcard: "transport.*" matches all transport events.
	Subscribe(topic Topic, sub Subscriber) *Subscription

	// SubscribeFn registers a function as a subscriber.
	SubscribeFn(topic Topic, fn func(ctx context.Context, event Event) error) *Subscription

	// Unsubscribe removes a subscription.
	Unsubscribe(sub *Subscription)

	// Close shuts down the event bus.
	Close() error
}

// Common event topics used across the system.
const (
	TopicLifecycleStateChange Topic = "lifecycle.state_change"
	TopicLifecycleShutdown    Topic = "lifecycle.shutdown"

	TopicTransportConnected    Topic = "transport.connected"
	TopicTransportDisconnected Topic = "transport.disconnected"
	TopicTransportReconnecting Topic = "transport.reconnecting"

	TopicAuthAuthenticated Topic = "auth.authenticated"
	TopicAuthFailed        Topic = "auth.failed"
	TopicAuthzDecision     Topic = "authz.decision"

	TopicCommandReceived Topic = "command.received"
	TopicCommandExecuted Topic = "command.executed"
	TopicCommandFailed   Topic = "command.failed"

	TopicHeartbeatSent Topic = "heartbeat.sent"

	TopicStateEvent Topic = "state.event"

	TopicConfigReloaded Topic = "config.reloaded"

	TopicStreamOpened Topic = "stream.opened"
	TopicStreamClosed Topic = "stream.closed"
	TopicStreamError  Topic = "stream.error"

	TopicHealthCheck   Topic = "health.check"
	TopicHealthFailure Topic = "health.failure"

	TopicWatchdogAlert Topic = "watchdog.alert"
	TopicRecoveryStart Topic = "recovery.start"
	TopicRecoveryDone  Topic = "recovery.done"
)
