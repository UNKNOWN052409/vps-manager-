// Package fflag provides the feature flag engine implementation.
package fflag

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
)

// EngineImpl implements the Engine interface.
type EngineImpl struct {
	mu     sync.RWMutex
	flags  map[string]*Flag
	store  Store
	wch    chan FlagChange
}

// NewEngine creates a feature flag engine.
func NewEngine(store Store) *EngineImpl {
	return &EngineImpl{
		flags: make(map[string]*Flag),
		store: store,
		wch:   make(chan FlagChange, 32),
	}
}

// IsEnabled checks if a flag is enabled.
func (e *EngineImpl) IsEnabled(ctx context.Context, name string, attrs map[string]string) bool {
	e.mu.RLock()
	flag, ok := e.flags[name]
	e.mu.RUnlock()

	if !ok {
		return false
	}

	// Evaluate rules
	if len(flag.Rules) > 0 {
		for _, rule := range flag.Rules {
			if rule.Operator == OpAll {
				return rule.Result
			}

			attrVal, exists := attrs[rule.Attribute]
			if !exists {
				continue
			}

			if evaluateRule(attrVal, rule) {
				return rule.Result
			}
		}
	}

	return flag.Enabled
}

// GetFlag returns the flag definition.
func (e *EngineImpl) GetFlag(name string) (*Flag, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	f, ok := e.flags[name]
	if !ok {
		return nil, false
	}
	return f, true
}

// SetFlag creates or updates a flag.
func (e *EngineImpl) SetFlag(f *Flag) error {
	if f == nil || f.Name == "" {
		return fmt.Errorf("fflag: invalid flag")
	}

	f.UpdatedAt = time.Now()
	if f.CreatedAt.IsZero() {
		f.CreatedAt = time.Now()
	}

	e.mu.Lock()
	oldFlag, exists := e.flags[f.Name]
	oldValue := exists && oldFlag.Enabled
	e.flags[f.Name] = f
	e.mu.Unlock()

	// Persist
	if e.store != nil {
		_ = e.store.SetFlag(f)
	}

	// Notify change
	if exists && oldValue != f.Enabled {
		e.notify(FlagChange{
			Name:      f.Name,
			OldValue:  oldValue,
			NewValue:  f.Enabled,
			Timestamp: time.Now(),
		})
	}

	return nil
}

// DeleteFlag removes a flag.
func (e *EngineImpl) DeleteFlag(name string) error {
	e.mu.Lock()
	delete(e.flags, name)
	e.mu.Unlock()

	if e.store != nil {
		return e.store.DeleteFlag(name)
	}
	return nil
}

// ListFlags returns all registered flags.
func (e *EngineImpl) ListFlags() []*Flag {
	e.mu.RLock()
	defer e.mu.RUnlock()

	out := make([]*Flag, 0, len(e.flags))
	for _, f := range e.flags {
		out = append(out, f)
	}
	return out
}

// Watch returns a channel of flag changes.
func (e *EngineImpl) Watch(ctx context.Context) <-chan FlagChange {
	return e.wch
}

func (e *EngineImpl) notify(c FlagChange) {
	select {
	case e.wch <- c:
	default:
	}
}

func evaluateRule(attrVal string, rule Rule) bool {
	switch rule.Operator {
	case OpIn:
		for _, v := range rule.Values {
			if attrVal == v {
				return true
			}
		}
		return false
	case OpNotIn:
		for _, v := range rule.Values {
			if attrVal == v {
				return false
			}
		}
		return true
	case OpContains:
		for _, v := range rule.Values {
			if strings.Contains(attrVal, v) {
				return true
			}
		}
		return false
	case OpStartsWith:
		for _, v := range rule.Values {
			if strings.HasPrefix(attrVal, v) {
				return true
			}
		}
		return false
	case OpEndsWith:
		for _, v := range rule.Values {
			if strings.HasSuffix(attrVal, v) {
				return true
			}
		}
		return false
	case OpRegex:
		for _, v := range rule.Values {
			matched, err := regexp.MatchString(v, attrVal)
			if err == nil && matched {
				return true
			}
		}
		return false
	default:
		return false
	}
}
