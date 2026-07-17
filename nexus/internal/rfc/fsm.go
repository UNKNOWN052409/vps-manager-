// Package rfc defines the connection state machine for the Fabric RFC Wire Spec.
//
// # State Machine
//
// States:
//
//	Closed      = 0  Initial / terminal state
//	Listening   = 1  Server is listening for new connections
//	Connecting  = 2  Client initiated connection, awaiting AuthOK
//	Connected   = 3  Auth completed, normal bidirectional communication
//	Draining    = 4  Graceful shutdown in progress, no new streams
//
// Events:
//
//	Connect     = 0  Client requests connection (sends Auth)
//	Accept      = 1  Server accepts connection (sends AuthOK)
//	Disconnect  = 2  Either side disconnects
//	Timeout     = 3  Keepalive / activity timeout
//	Error       = 4  Protocol or transport error
//	FrameRecv   = 5  Any valid frame received
//	Drain       = 6  Initiate graceful drain
//	Reset       = 7  Forceful reset / close
//
// Transition Table:
//
//	Current State    Event          Target State   Action
//	Closed           Connect        Connecting     Start connect timer, send Auth frame
//	Closed           Listen         Listening      Start listener
//	Listening        Accept         Connected      Send AuthOK, start keepalive
//	Listening        Disconnect     Closed         Cleanup
//	Listening        Timeout        Closed         Cleanup
//	Connecting       Accept         Connected      Cancel connect timer, start keepalive
//	Connecting       Disconnect     Closed         Cleanup
//	Connecting       Timeout        Closed         Notify caller of timeout
//	Connecting       Error          Closed         Notify caller of error
//	Connected        Disconnect     Closed         Cleanup, notify
//	Connected        Error          Closed         Cleanup, notify
//	Connected        Drain          Draining       Send Drain frame, start drain timer
//	Connected        FrameRecv      Connected      Reset keepalive timer
//	Connected        Timeout        Closed         Cleanup, notify stale
//	Draining         Disconnect     Closed         Cleanup
//	Draining         Timeout        Closed         Force close
//	Draining         FrameRecv      Draining       Still draining
//	Draining         Drain          Draining       Already draining (no-op)
//	Any              Reset          Closed         Force cleanup
package rfc

import (
	"fmt"
	"log/slog"
	"sync"
)

// ── State ──

// State represents the connection state.
type State uint8

const (
	StateClosed     State = 0
	StateListening  State = 1
	StateConnecting State = 2
	StateConnected  State = 3
	StateDraining   State = 4
)

// String returns the state name.
func (s State) String() string {
	switch s {
	case StateClosed:
		return "closed"
	case StateListening:
		return "listening"
	case StateConnecting:
		return "connecting"
	case StateConnected:
		return "connected"
	case StateDraining:
		return "draining"
	default:
		return fmt.Sprintf("state(%d)", uint8(s))
	}
}

// ── Event ──

// Event represents a state machine event.
type Event uint8

const (
	EventConnect    Event = 0
	EventAccept     Event = 1
	EventDisconnect Event = 2
	EventTimeout    Event = 3
	EventError      Event = 4
	EventFrameRecv  Event = 5
	EventDrain      Event = 6
	EventReset      Event = 7
)

// String returns the event name.
func (e Event) String() string {
	switch e {
	case EventConnect:
		return "connect"
	case EventAccept:
		return "accept"
	case EventDisconnect:
		return "disconnect"
	case EventTimeout:
		return "timeout"
	case EventError:
		return "error"
	case EventFrameRecv:
		return "frame_recv"
	case EventDrain:
		return "drain"
	case EventReset:
		return "reset"
	default:
		return fmt.Sprintf("event(%d)", uint8(e))
	}
}

// ── Transition ──

// TransitionAction is an optional callback executed during a state transition.
type TransitionAction func(from State, to State, event Event)

// TransitionRule defines a single state machine transition.
type TransitionRule struct {
	From  State
	Event Event
	To    State
}

// ── Transition Table ──

// transitionTable is the canonical state machine transition table.
var transitionTable = []TransitionRule{
	{From: StateClosed, Event: EventConnect, To: StateConnecting},
	{From: StateClosed, Event: EventReset, To: StateClosed}, // explicit no-op

	{From: StateListening, Event: EventAccept, To: StateConnected},
	{From: StateListening, Event: EventDisconnect, To: StateClosed},
	{From: StateListening, Event: EventTimeout, To: StateClosed},
	{From: StateListening, Event: EventReset, To: StateClosed},

	{From: StateConnecting, Event: EventAccept, To: StateConnected},
	{From: StateConnecting, Event: EventDisconnect, To: StateClosed},
	{From: StateConnecting, Event: EventTimeout, To: StateClosed},
	{From: StateConnecting, Event: EventError, To: StateClosed},
	{From: StateConnecting, Event: EventReset, To: StateClosed},

	{From: StateConnected, Event: EventDisconnect, To: StateClosed},
	{From: StateConnected, Event: EventError, To: StateClosed},
	{From: StateConnected, Event: EventDrain, To: StateDraining},
	{From: StateConnected, Event: EventFrameRecv, To: StateConnected},
	{From: StateConnected, Event: EventTimeout, To: StateClosed},
	{From: StateConnected, Event: EventReset, To: StateClosed},

	{From: StateDraining, Event: EventDisconnect, To: StateClosed},
	{From: StateDraining, Event: EventTimeout, To: StateClosed},
	{From: StateDraining, Event: EventFrameRecv, To: StateDraining},
	{From: StateDraining, Event: EventDrain, To: StateDraining},
	{From: StateDraining, Event: EventReset, To: StateClosed},
}

// buildTransitionMap builds a fast lookup map from the transition table.
func buildTransitionMap() map[[2]uint8]State {
	m := make(map[[2]uint8]State, len(transitionTable))
	for _, tr := range transitionTable {
		key := [2]uint8{uint8(tr.From), uint8(tr.Event)}
		m[key] = tr.To
	}
	return m
}

// ── State Machine ──

// StateMachine is a thread-safe connection state machine.
type StateMachine struct {
	mu       sync.RWMutex
	id       string // connection ID for logging
	state    State
	actions  map[[2]uint8][]TransitionAction
	logFn    func(format string, args ...interface{})
	listener func(State, State, Event) // global transition listener

	// transitions holds the current transition map (updated on init).
	transitions map[[2]uint8]State
}

// NewStateMachine creates a new state machine in the Closed state.
func NewStateMachine(id string) *StateMachine {
	return &StateMachine{
		id:          id,
		state:       StateClosed,
		actions:     make(map[[2]uint8][]TransitionAction),
		transitions: buildTransitionMap(),
	}
}

// State returns the current state (thread-safe).
func (sm *StateMachine) State() State {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return sm.state
}

// InState returns true if the machine is currently in the given state.
func (sm *StateMachine) InState(s State) bool {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return sm.state == s
}

// IsConnected returns true if in Connected or Draining state.
func (sm *StateMachine) IsConnected() bool {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return sm.state == StateConnected || sm.state == StateDraining
}

// IsTerminal returns true if the machine is in a terminal state (Closed).
func (sm *StateMachine) IsTerminal() bool {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return sm.state == StateClosed
}

// SendEvent delivers an event to the state machine.
// Returns nil if the transition is valid, or an error describing why it was rejected.
func (sm *StateMachine) SendEvent(event Event) error {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	key := [2]uint8{uint8(sm.state), uint8(event)}
	next, ok := sm.transitions[key]
	if !ok {
		// Check if it's a self-loop on Closed via Reset
		if sm.state == StateClosed && event == EventReset {
			return nil
		}
		return fmt.Errorf("rfc: invalid transition %s -> %s (from state %s)", sm.state, event, sm.state)
	}

	from := sm.state
	sm.state = next

	// Log the transition
	sm.logf("FSM[%s] %s --[%s]--> %s", sm.id, from, event, next)

	// Execute any registered actions for this transition
	actionKey := [2]uint8{uint8(from), uint8(event)}
	if actions, ok := sm.actions[actionKey]; ok {
		for _, action := range actions {
			action(from, next, event)
		}
	}

	// Notify global listener
	if sm.listener != nil {
		sm.listener(from, next, event)
	}

	return nil
}

// OnTransition registers an action for a specific transition.
func (sm *StateMachine) OnTransition(from State, event Event, action TransitionAction) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	key := [2]uint8{uint8(from), uint8(event)}
	sm.actions[key] = append(sm.actions[key], action)
}

// SetListener sets a global listener that fires on every transition.
func (sm *StateMachine) SetListener(fn func(State, State, Event)) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	sm.listener = fn
}

// SetLogFn sets a custom log function. Defaults to log.Printf.
func (sm *StateMachine) SetLogFn(fn func(format string, args ...interface{})) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	sm.logFn = fn
}

func (sm *StateMachine) logf(format string, args ...interface{}) {
	if sm.logFn != nil {
		sm.logFn(format, args...)
	} else {
		slog.Info(fmt.Sprintf(format, args...))
	}
}

// ── Valid Transition Query ──

// CanTransition reports whether the given event is valid from the current state.
func (sm *StateMachine) CanTransition(event Event) bool {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	key := [2]uint8{uint8(sm.state), uint8(event)}
	_, ok := sm.transitions[key]
	return ok
}

// AllowedEvents returns all events that are valid from the current state.
func (sm *StateMachine) AllowedEvents() []Event {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	var out []Event
	for _, tr := range transitionTable {
		if tr.From == sm.state {
			out = append(out, tr.Event)
		}
	}
	// Deduplicate
	seen := make(map[Event]bool)
	dedup := out[:0]
	for _, e := range out {
		if !seen[e] {
			seen[e] = true
			dedup = append(dedup, e)
		}
	}
	return dedup
}

// ── Convenience Helpers ──

// Connect sends a Connect event from the current state.
// Returns error if the current state doesn't allow Connect.
func (sm *StateMachine) Connect() error {
	return sm.SendEvent(EventConnect)
}

// Accept sends an Accept event from the current state.
func (sm *StateMachine) Accept() error {
	return sm.SendEvent(EventAccept)
}

// Disconnect sends a Disconnect event.
func (sm *StateMachine) Disconnect() error {
	return sm.SendEvent(EventDisconnect)
}

// Timeout sends a Timeout event.
func (sm *StateMachine) Timeout() error {
	return sm.SendEvent(EventTimeout)
}

// ErrorEvent sends an Error event.
func (sm *StateMachine) ErrorEvent() error {
	return sm.SendEvent(EventError)
}

// FrameReceived sends a FrameRecv event.
func (sm *StateMachine) FrameReceived() error {
	return sm.SendEvent(EventFrameRecv)
}

// DrainStarts sends a Drain event.
func (sm *StateMachine) DrainStarts() error {
	return sm.SendEvent(EventDrain)
}

// Reset sends a Reset event (forceful close).
func (sm *StateMachine) Reset() error {
	return sm.SendEvent(EventReset)
}

// String returns a summary of the state machine.
func (sm *StateMachine) String() string {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return fmt.Sprintf("FSM[%s] state=%s", sm.id, sm.state)
}

// ── Transition Table Listing ──

// TransitionRules returns a copy of the transition rules table.
func TransitionRules() []TransitionRule {
	rules := make([]TransitionRule, len(transitionTable))
	copy(rules, transitionTable)
	return rules
}

// ValidateTransitionMap checks that all transitions in the table are deterministic
// and that no From+Event pair appears more than once.
func ValidateTransitionMap() error {
	seen := make(map[[2]uint8]bool)
	for _, tr := range transitionTable {
		key := [2]uint8{uint8(tr.From), uint8(tr.Event)}
		if seen[key] {
			return fmt.Errorf("rfc: duplicate transition %s --[%s]--> %s", tr.From, tr.Event, tr.To)
		}
		seen[key] = true
	}
	return nil
}

// AllStates returns all defined states.
func AllStates() []State {
	return []State{StateClosed, StateListening, StateConnecting, StateConnected, StateDraining}
}

// AllEvents returns all defined events.
func AllEvents() []Event {
	return []Event{EventConnect, EventAccept, EventDisconnect, EventTimeout, EventError, EventFrameRecv, EventDrain, EventReset}
}

// TransitionCount returns the number of rules in the transition table.
func TransitionCount() int {
	return len(transitionTable)
}
