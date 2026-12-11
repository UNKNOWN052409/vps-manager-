// Package evolution — production KernelEventPublisher wrapper.
//
// kernelBridge in fixtures_test.go proved the pattern works; this file
// provides the production equivalent so evolution.Engine can be wired
// into main.go with a real fabrickernel.Kernel.
package evolution

import (
	"github.com/omega-vps/nexus/internal/fabrickernel"
)

// KernelEventPublisher wraps a *fabrickernel.Kernel to implement the
// EventPublisher interface required by evolution.Engine.
//
// Every call to PublishEvent creates a fabrickernel.Event with the
// PillarEvolution pillar and delegates to the real Kernel.Publish().
type KernelEventPublisher struct {
	k *fabrickernel.Kernel
}

// NewKernelEventPublisher creates a production EventPublisher backed by a
// real *fabrickernel.Kernel. If k is nil, PublishEvent becomes a no-op
// (safe for tests that don't need event observability).
func NewKernelEventPublisher(k *fabrickernel.Kernel) *KernelEventPublisher {
	return &KernelEventPublisher{k: k}
}

// PublishEvent implements evolution.EventPublisher. It delegates to the
// real Kernel.Publish with PillarEvolution. If the internal kernel is nil
// the call is silently dropped (safe for unit tests without kernel).
func (p *KernelEventPublisher) PublishEvent(eventType, source string, data map[string]interface{}) {
	if p.k == nil {
		return
	}
	p.k.Publish(fabrickernel.Event{
		Type:   eventType,
		Source: source,
		Data:   data,
		Pillar: fabrickernel.PillarEvolution,
	})
}
