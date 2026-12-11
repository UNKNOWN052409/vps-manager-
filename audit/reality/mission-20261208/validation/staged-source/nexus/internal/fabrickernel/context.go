package fabrickernel

import (
	"sort"
	"sync"
	"time"
)

// ExecutionContext is shared state for one intent/workload flowing through Fabric engines.
type ExecutionContext struct {
	ID          string                 `json:"id"`
	Intent      string                 `json:"intent"`
	WorkloadID  string                 `json:"workload_id,omitempty"`
	Owner       string                 `json:"owner,omitempty"`
	Priority    int                    `json:"priority"`
	Constraints map[string]interface{} `json:"constraints,omitempty"`
	Annotations map[string]interface{} `json:"annotations,omitempty"`
	CreatedAt   time.Time              `json:"created_at"`
	UpdatedAt   time.Time              `json:"updated_at"`
}

// ContextStore is the Kernel's bounded in-memory shared context registry.
type ContextStore struct {
	mu       sync.RWMutex
	items    map[string]ExecutionContext
	order    []string
	maxItems int
}

// NewContextStore creates a bounded context store.
func NewContextStore(maxItems int) *ContextStore {
	if maxItems <= 0 {
		maxItems = 1024
	}
	return &ContextStore{items: make(map[string]ExecutionContext), order: make([]string, 0, maxItems), maxItems: maxItems}
}

// Put creates or replaces an execution context.
func (s *ContextStore) Put(ctx ExecutionContext) ExecutionContext {
	now := time.Now()
	if ctx.ID == "" {
		ctx.ID = "kc-" + now.Format("20060102150405.000000000")
	}
	if ctx.CreatedAt.IsZero() {
		ctx.CreatedAt = now
	}
	ctx.UpdatedAt = now
	if ctx.Constraints == nil {
		ctx.Constraints = map[string]interface{}{}
	}
	if ctx.Annotations == nil {
		ctx.Annotations = map[string]interface{}{}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.items[ctx.ID]; !exists {
		s.order = append(s.order, ctx.ID)
	}
	s.items[ctx.ID] = ctx
	s.pruneLocked()
	return ctx
}

// Annotate merges annotations into an existing context.
func (s *ContextStore) Annotate(id string, annotations map[string]interface{}) (ExecutionContext, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, ok := s.items[id]
	if !ok {
		return ExecutionContext{}, false
	}
	if ctx.Annotations == nil {
		ctx.Annotations = map[string]interface{}{}
	}
	for k, v := range annotations {
		ctx.Annotations[k] = v
	}
	ctx.UpdatedAt = time.Now()
	s.items[id] = ctx
	return ctx, true
}

// Get returns one execution context.
func (s *ContextStore) Get(id string) (ExecutionContext, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ctx, ok := s.items[id]
	return ctx, ok
}

// List returns contexts newest first.
func (s *ContextStore) List(limit int) []ExecutionContext {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]ExecutionContext, 0, len(s.items))
	for _, ctx := range s.items {
		out = append(out, ctx)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// Count returns the number of stored contexts.
func (s *ContextStore) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.items)
}

func (s *ContextStore) pruneLocked() {
	for len(s.order) > s.maxItems {
		oldest := s.order[0]
		s.order = s.order[1:]
		delete(s.items, oldest)
	}
}
