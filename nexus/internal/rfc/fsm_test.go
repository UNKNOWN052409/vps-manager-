package rfc

import (
	"strings"
	"sync"
	"testing"
)

// ── State String ──

func TestStateString(t *testing.T) {
	tests := []struct {
		s    State
		want string
	}{
		{StateClosed, "closed"},
		{StateListening, "listening"},
		{StateConnecting, "connecting"},
		{StateConnected, "connected"},
		{StateDraining, "draining"},
		{State(255), "state(255)"},
	}
	for _, tc := range tests {
		got := tc.s.String()
		if got != tc.want {
			t.Errorf("State(%d).String() = %q, want %q", tc.s, got, tc.want)
		}
	}
}

// ── Event String ──

func TestEventString(t *testing.T) {
	tests := []struct {
		e    Event
		want string
	}{
		{EventConnect, "connect"},
		{EventAccept, "accept"},
		{EventDisconnect, "disconnect"},
		{EventTimeout, "timeout"},
		{EventError, "error"},
		{EventFrameRecv, "frame_recv"},
		{EventDrain, "drain"},
		{EventReset, "reset"},
		{Event(255), "event(255)"},
	}
	for _, tc := range tests {
		got := tc.e.String()
		if got != tc.want {
			t.Errorf("Event(%d).String() = %q, want %q", tc.e, got, tc.want)
		}
	}
}

// ── Lifecycle ──

func TestStateMachineLifecycle(t *testing.T) {
	sm := NewStateMachine("test-lifecycle")

	// Start closed
	if sm.State() != StateClosed {
		t.Errorf("initial state = %s, want closed", sm.State())
	}
	if sm.IsTerminal() != true {
		t.Error("initial state should be terminal")
	}
	if sm.IsConnected() != false {
		t.Error("initial state should not be connected")
	}

	// Connect
	if err := sm.Connect(); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if sm.State() != StateConnecting {
		t.Errorf("after Connect state = %s, want connecting", sm.State())
	}
	if sm.IsTerminal() {
		t.Error("connecting should not be terminal")
	}

	// Accept
	if err := sm.Accept(); err != nil {
		t.Fatalf("Accept: %v", err)
	}
	if sm.State() != StateConnected {
		t.Errorf("after Accept state = %s, want connected", sm.State())
	}
	if !sm.IsConnected() {
		t.Error("connected should report IsConnected")
	}

	// Frame received — should stay connected
	if err := sm.FrameReceived(); err != nil {
		t.Fatalf("FrameReceived: %v", err)
	}
	if sm.State() != StateConnected {
		t.Errorf("after FrameRecv state = %s, want connected", sm.State())
	}

	// Drain
	if err := sm.DrainStarts(); err != nil {
		t.Fatalf("DrainStarts: %v", err)
	}
	if sm.State() != StateDraining {
		t.Errorf("after Drain state = %s, want draining", sm.State())
	}
	if !sm.IsConnected() {
		t.Error("draining should report IsConnected")
	}

	// Frame received while draining
	if err := sm.FrameReceived(); err != nil {
		t.Fatalf("FrameReceived while draining: %v", err)
	}
	if sm.State() != StateDraining {
		t.Errorf("should stay draining after FrameRecv, got %s", sm.State())
	}

	// Disconnect from draining
	if err := sm.Disconnect(); err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
	if sm.State() != StateClosed {
		t.Errorf("after Disconnect state = %s, want closed", sm.State())
	}
	if !sm.IsTerminal() {
		t.Error("closed should be terminal")
	}
}

// ── Invalid Transitions ──

func TestInvalidTransitions(t *testing.T) {
	sm := NewStateMachine("test-invalid")

	// Can't accept from closed
	if err := sm.Accept(); err == nil {
		t.Error("expected error for Accept from Closed")
	}

	// Can't disconnect from closed
	if err := sm.Disconnect(); err == nil {
		t.Error("expected error for Disconnect from Closed")
	}

	// Can't timeout from closed
	if err := sm.Timeout(); err == nil {
		t.Error("expected error for Timeout from Closed")
	}

	// Can't framerecv from closed
	if err := sm.FrameReceived(); err == nil {
		t.Error("expected error for FrameRecv from Closed")
	}

	// Can't drain from closed
	if err := sm.DrainStarts(); err == nil {
		t.Error("expected error for Drain from Closed")
	}

	// Can't error-event from closed
	if err := sm.ErrorEvent(); err == nil {
		t.Error("expected error for ErrorEvent from Closed")
	}

	// Reset from closed should work (self-loop)
	if err := sm.Reset(); err != nil {
		t.Fatalf("Reset from closed: %v", err)
	}
	if sm.State() != StateClosed {
		t.Errorf("Reset self-loop should keep closed, got %s", sm.State())
	}
}

// ── InState ──

func TestInState(t *testing.T) {
	sm := NewStateMachine("test-instate")
	if !sm.InState(StateClosed) {
		t.Error("should be in Closed")
	}
	_ = sm.Connect()
	if !sm.InState(StateConnecting) {
		t.Error("should be in Connecting")
	}
	_ = sm.Accept()
	if !sm.InState(StateConnected) {
		t.Error("should be in Connected")
	}
}

// ── CanTransition ──

func TestCanTransition(t *testing.T) {
	sm := NewStateMachine("test-can")
	if !sm.CanTransition(EventConnect) {
		t.Error("Closed should allow Connect")
	}
	if sm.CanTransition(EventDrain) {
		t.Error("Closed should not allow Drain")
	}
	_ = sm.Connect()
	if !sm.CanTransition(EventAccept) {
		t.Error("Connecting should allow Accept")
	}
	if sm.CanTransition(EventConnect) {
		t.Error("Connecting should not allow second Connect")
	}
}

// ── AllowedEvents ──

func TestAllowedEvents(t *testing.T) {
	sm := NewStateMachine("test-allowed")
	events := sm.AllowedEvents()
	// From closed: Connect, Reset
	if len(events) != 2 {
		t.Errorf("Closed AllowedEvents count = %d, want 2", len(events))
	}
	hasConnect := false
	hasReset := false
	for _, e := range events {
		if e == EventConnect {
			hasConnect = true
		}
		if e == EventReset {
			hasReset = true
		}
	}
	if !hasConnect || !hasReset {
		t.Errorf("Closed AllowedEvents missing Connect or Reset: %v", events)
	}

	// Connected state
	_ = sm.Connect()
	_ = sm.Accept()
	events = sm.AllowedEvents()
	// From Connected: Disconnect, Error, Drain, FrameRecv, Timeout, Reset
	minExpected := 6
	if len(events) < minExpected {
		t.Errorf("Connected AllowedEvents count = %d, want at least %d", len(events), minExpected)
	}
}

// ── OnTransition Action ──

func TestOnTransition(t *testing.T) {
	sm := NewStateMachine("test-action")
	var (
		fromSeen State
		toSeen   State
		evtSeen  Event
		callCnt  int
	)
	sm.OnTransition(StateClosed, EventConnect, func(from, to State, event Event) {
		fromSeen = from
		toSeen = to
		evtSeen = event
		callCnt++
	})
	_ = sm.Connect()
	if callCnt != 1 {
		t.Fatalf("action called %d times, want 1", callCnt)
	}
	if fromSeen != StateClosed {
		t.Errorf("from = %s, want closed", fromSeen)
	}
	if toSeen != StateConnecting {
		t.Errorf("to = %s, want connecting", toSeen)
	}
	if evtSeen != EventConnect {
		t.Errorf("event = %s, want connect", evtSeen)
	}
}

// ── SetListener Global ──

func TestSetListener(t *testing.T) {
	sm := NewStateMachine("test-listener")
	var transitions []string
	sm.SetListener(func(from, to State, event Event) {
		transitions = append(transitions, from.String()+"->"+to.String())
	})
	_ = sm.Connect()
	_ = sm.Accept()
	if len(transitions) != 2 {
		t.Fatalf("expected 2 transitions, got %d: %v", len(transitions), transitions)
	}
	if transitions[0] != "closed->connecting" {
		t.Errorf("transition 0 = %q, want closed->connecting", transitions[0])
	}
	if transitions[1] != "connecting->connected" {
		t.Errorf("transition 1 = %q, want connecting->connected", transitions[1])
	}
}

// ── SetLogFn ──

func TestSetLogFn(t *testing.T) {
	sm := NewStateMachine("test-log")
	var lastLog string
	sm.SetLogFn(func(format string, args ...interface{}) {
		lastLog = format
	})
	_ = sm.Connect()
	if lastLog == "" {
		t.Error("expected log output after Connect")
	}
}

// ── String Output ──

func TestStateMachineString(t *testing.T) {
	sm := NewStateMachine("test-str")
	s := sm.String()
	if !strings.Contains(s, "test-str") || !strings.Contains(s, "closed") {
		t.Errorf("String() = %q, want 'test-str' and 'closed'", s)
	}
	_ = sm.Connect()
	s = sm.String()
	if !strings.Contains(s, "connecting") {
		t.Errorf("after Connect String() = %q, want 'connecting'", s)
	}
}

// ── TransitionRules / ValidateTransitionMap / AllStates / AllEvents / TransitionCount ──

func TestTransitionMeta(t *testing.T) {
	rules := TransitionRules()
	if len(rules) == 0 {
		t.Fatal("TransitionRules() returned empty")
	}

	if err := ValidateTransitionMap(); err != nil {
		t.Fatalf("ValidateTransitionMap: %v", err)
	}

	states := AllStates()
	if len(states) != 5 {
		t.Errorf("AllStates count = %d, want 5", len(states))
	}

	events := AllEvents()
	if len(events) != 8 {
		t.Errorf("AllEvents count = %d, want 8", len(events))
	}

	count := TransitionCount()
	if count != len(rules) {
		t.Errorf("TransitionCount = %d, want %d", count, len(rules))
	}
}

// ── All Valid Paths From Transition Table ──

func TestAllTransitionRules(t *testing.T) {
	tests := []struct {
		from  State
		event Event
		to    State
	}{
		{StateClosed, EventConnect, StateConnecting},
		{StateClosed, EventReset, StateClosed},

		{StateListening, EventAccept, StateConnected},
		{StateListening, EventDisconnect, StateClosed},
		{StateListening, EventTimeout, StateClosed},
		{StateListening, EventReset, StateClosed},

		{StateConnecting, EventAccept, StateConnected},
		{StateConnecting, EventDisconnect, StateClosed},
		{StateConnecting, EventTimeout, StateClosed},
		{StateConnecting, EventError, StateClosed},
		{StateConnecting, EventReset, StateClosed},

		{StateConnected, EventDisconnect, StateClosed},
		{StateConnected, EventError, StateClosed},
		{StateConnected, EventDrain, StateDraining},
		{StateConnected, EventFrameRecv, StateConnected},
		{StateConnected, EventTimeout, StateClosed},
		{StateConnected, EventReset, StateClosed},

		{StateDraining, EventDisconnect, StateClosed},
		{StateDraining, EventTimeout, StateClosed},
		{StateDraining, EventFrameRecv, StateDraining},
		{StateDraining, EventDrain, StateDraining},
		{StateDraining, EventReset, StateClosed},
	}

	for _, tc := range tests {
		sm := NewStateMachine("test-rule")
		// Navigate to starting state via valid path
		switch tc.from {
		case StateClosed:
			// already closed
		case StateListening:
			// can't easily get to Listening from NewStateMachine without exposing,
			// but we can directly set state via reflection or we trust the transition map
			continue // skip — Listening is entry-only via a Listener accept
		case StateConnecting:
			_ = sm.Connect()
		case StateConnected:
			_ = sm.Connect()
			_ = sm.Accept()
		case StateDraining:
			_ = sm.Connect()
			_ = sm.Accept()
			_ = sm.DrainStarts()
		}

		// Skip state that requires external entry
		if tc.from == StateListening {
			continue
		}

		err := sm.SendEvent(tc.event)
		if err != nil {
			t.Errorf("transition %s --[%s]--> %s failed: %v", tc.from, tc.event, tc.to, err)
		} else if sm.State() != tc.to {
			t.Errorf("transition %s --[%s]--> resulted in %s, want %s", tc.from, tc.event, sm.State(), tc.to)
		}
	}
}

// ── Thread Safety ──

func TestStateMachineConcurrent(t *testing.T) {
	sm := NewStateMachine("test-concurrent")
	var wg sync.WaitGroup
	// Fire events from many goroutines concurrently
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Only valid events from current state; errors are expected
			_ = sm.SendEvent(EventConnect)
			_ = sm.SendEvent(EventAccept)
			_ = sm.SendEvent(EventDisconnect)
			_ = sm.SendEvent(EventReset)
			_ = sm.FrameReceived()
			_ = sm.Timeout()
			_ = sm.DrainStarts()
			_ = sm.ErrorEvent()
		}()
	}
	wg.Wait()
	// Must not panic. Final state must be one of the valid states.
	state := sm.State()
	if state != StateClosed && state != StateConnecting && state != StateConnected &&
		state != StateDraining {
		t.Errorf("unexpected final state: %s", state)
	}
}

func TestStateMachineConcurrentReads(t *testing.T) {
	sm := NewStateMachine("test-concurrent-read")
	_ = sm.Connect()
	_ = sm.Accept()
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = sm.State()
			_ = sm.InState(StateConnected)
			_ = sm.IsConnected()
			_ = sm.IsTerminal()
			_ = sm.CanTransition(EventDrain)
			_ = sm.AllowedEvents()
			_ = sm.String()
		}()
	}
	wg.Wait()
}

// ── Convenience Method Errors ──

func TestConvenienceMethodsOnInvalidState(t *testing.T) {
	sm := NewStateMachine("test-conv-err")
	// Disconnect from Closed is invalid
	if err := sm.Disconnect(); err == nil {
		t.Error("Disconnect from Closed should error")
	}
	if err := sm.Timeout(); err == nil {
		t.Error("Timeout from Closed should error")
	}
	if err := sm.ErrorEvent(); err == nil {
		t.Error("ErrorEvent from Closed should error")
	}
	if err := sm.DrainStarts(); err == nil {
		t.Error("DrainStarts from Closed should error")
	}
	if err := sm.FrameReceived(); err == nil {
		t.Error("FrameReceived from Closed should error")
	}
	if err := sm.Accept(); err == nil {
		t.Error("Accept from Closed should error")
	}
}

// ── Multiple Actions Per Transition ──

func TestMultipleActions(t *testing.T) {
	sm := NewStateMachine("test-multi-action")
	var calls []string
	sm.OnTransition(StateClosed, EventConnect, func(_, _ State, _ Event) {
		calls = append(calls, "first")
	})
	sm.OnTransition(StateClosed, EventConnect, func(_, _ State, _ Event) {
		calls = append(calls, "second")
	})
	_ = sm.Connect()
	if len(calls) != 2 {
		t.Fatalf("expected 2 action calls, got %d: %v", len(calls), calls)
	}
	if calls[0] != "first" || calls[1] != "second" {
		t.Errorf("action order: %v, want [first second]", calls)
	}
}

// ── Listener vs Action Ordering ──

func TestListenerFiresAfterActions(t *testing.T) {
	sm := NewStateMachine("test-order")
	var order []string
	sm.OnTransition(StateClosed, EventConnect, func(_, _ State, _ Event) {
		order = append(order, "action")
	})
	sm.SetListener(func(_, _ State, _ Event) {
		order = append(order, "listener")
	})
	_ = sm.Connect()
	if len(order) != 2 {
		t.Fatalf("expected 2 calls, got %d: %v", len(order), order)
	}
	if order[0] != "action" || order[1] != "listener" {
		t.Errorf("order = %v, want [action listener]", order)
	}
}

// ── Error Message Format ──

func TestInvalidTransitionErrorMessage(t *testing.T) {
	sm := NewStateMachine("test-err-msg")
	err := sm.Accept()
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "invalid transition") {
		t.Errorf("error message = %q, want 'invalid transition'", msg)
	}
}
