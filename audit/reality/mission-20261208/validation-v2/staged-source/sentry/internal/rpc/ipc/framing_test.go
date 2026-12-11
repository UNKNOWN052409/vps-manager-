package ipc

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/omega-vps/sentry/internal/rpc"
)

// TestIPC_FramedRoundTrip drives a real unix-socket client/server through
// the length-prefixed framing: a message larger than one read buffer and
// several messages sent back-to-back (coalesced on the wire) must all be
// delivered intact — the old single-Read protocol corrupted both cases.
func TestIPC_FramedRoundTrip(t *testing.T) {
	sockPath := filepath.Join(t.TempDir(), "test.sock")

	ipc := NewIPC()
	l, err := ipc.Listen(context.Background(), sockPath)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer l.Close()

	// Server: echo every received message back.
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		conn, err := l.Accept(context.Background())
		if err != nil {
			return
		}
		for {
			msg, err := conn.Receive(context.Background())
			if err != nil {
				return
			}
			_ = conn.Send(context.Background(), msg)
		}
	}()

	conn, err := ipc.Connect(context.Background(), sockPath)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer conn.Close()

	// Give the accept goroutine a moment.
	time.Sleep(100 * time.Millisecond)

	big := make([]byte, 0, 200_000)
	for len(big) < 200_000 {
		big = append(big, fmt.Sprintf("%06d", len(big))...)
		big = big[:min(len(big), 200_000)]
	}
	large := &rpc.Message{Type: "large", Payload: big}
	small := &rpc.Message{Type: "small", Payload: []byte(`{"ok":true}`)}

	// Send large + small back-to-back with no drain in between — they will
	// coalesce into one TCP write burst.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = conn.Send(context.Background(), large)
		_ = conn.Send(context.Background(), small)
	}()
	wg.Wait()

	got := make(map[string]int)
	deadline := time.After(5 * time.Second)
	for len(got) < 2 {
		select {
		case <-deadline:
			t.Fatalf("round-trip incomplete: got %v", got)
		case msg := <-echoCh(conn):
			switch msg.Type {
			case "large":
				if string(msg.Payload) != string(big) {
					t.Fatalf("large payload corrupted: got %d bytes, want %d", len(msg.Payload), len(big))
				}
				got["large"]++
			case "small":
				got["small"]++
			}
		}
	}
	_ = serverDone
}

// echoCh adapts the blocking Receive into a channel for select use.
func echoCh(conn interface {
	Receive(ctx context.Context) (*rpc.Message, error)
}) <-chan *rpc.Message {
	ch := make(chan *rpc.Message, 1)
	go func() {
		msg, err := conn.Receive(context.Background())
		if err != nil {
			return
		}
		ch <- msg
	}()
	return ch
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
