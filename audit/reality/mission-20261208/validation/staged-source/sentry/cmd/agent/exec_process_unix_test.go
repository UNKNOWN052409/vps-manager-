//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/omega-vps/protocol"
)

type execProcessTreeFixture struct {
	root   net.Conn
	child  net.Conn
	result <-chan protocol.CommandResult
}

func newExecProcessTreeFixture(t *testing.T, mode, timeout string) execProcessTreeFixture {
	t.Helper()
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	_ = listener.SetDeadline(time.Now().Add(5 * time.Second))
	ctx, cancel := context.WithCancel(context.Background())
	connections := make(map[string]net.Conn)
	joined := make(chan struct{})
	results := make(chan protocol.CommandResult, 1)
	t.Cleanup(func() {
		cancel()
		// Closing the control peers also stops surviving old-source fixtures.
		for _, conn := range connections {
			_ = conn.Close()
		}
		_ = listener.Close()
		select {
		case <-joined:
		case <-time.After(5 * time.Second):
			t.Error("exec fixture worker did not join")
		}
	})
	script := execProcessPropertyScript(t)
	e := &Executor{distro: getTestDistro(), execWhitelist: []string{script}}
	address := listener.Addr().String()
	go func() {
		defer close(joined)
		results <- e.doExecContext(ctx, map[string]string{
			"cmd": script, "timeout_ms": timeout, "exec_process_mode": mode, "exec_process_address": address,
		})
	}()
	for len(connections) < 2 {
		conn, err := listener.AcceptTCP()
		if err != nil {
			t.Fatalf("process tree did not announce readiness: %v", err)
		}
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		var hello struct {
			Role string
			PID  int
		}
		if err := json.NewDecoder(conn).Decode(&hello); err != nil {
			_ = conn.Close()
			t.Fatalf("invalid process readiness: %v", err)
		}
		if (hello.Role != "root" && hello.Role != "child") || hello.PID <= 0 || connections[hello.Role] != nil {
			_ = conn.Close()
			t.Fatalf("unexpected process readiness: %+v", hello)
		}
		connections[hello.Role] = conn
	}
	return execProcessTreeFixture{connections["root"], connections["child"], results}
}

func assertExecProcessChildTerminated(t *testing.T, conn net.Conn) {
	t.Helper()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	// An uncontained child echoes this byte; a terminated one closes its peer.
	_, writeErr := conn.Write([]byte{'p'})
	var reply [1]byte
	n, err := conn.Read(reply[:])
	if n != 0 {
		t.Fatalf("descendant is still executing after command return: reply=%q", reply[:n])
	}
	if err == nil {
		t.Fatal("descendant connection remained open without an error")
	}
	if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
		t.Fatalf("descendant termination was not observed: %v", err)
	}
	if !errors.Is(err, io.EOF) && !errors.Is(err, syscall.ECONNRESET) {
		t.Fatalf("unexpected descendant close: read=%v write=%v", err, writeErr)
	}
}

func TestExecTimeoutProcessGroupProperty(t *testing.T) {
	fixture := newExecProcessTreeFixture(t, "tree-timeout", "3000")
	select {
	case result := <-fixture.result:
		if result.Success || !strings.Contains(result.Output, context.DeadlineExceeded.Error()) {
			t.Fatalf("deadline lost its failure result: %+v", result)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("deadline did not join root execution and capture")
	}
	assertExecProcessChildTerminated(t, fixture.child)
}

func TestExecNormalChildrenTerminatedProperty(t *testing.T) {
	fixture := newExecProcessTreeFixture(t, "tree-normal", "10000")
	if _, err := fixture.root.Write([]byte{'x'}); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-fixture.result:
		if !result.Success || result.Output != "" {
			t.Fatalf("normal root exit was changed: %+v", result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("normal root did not join")
	}
	assertExecProcessChildTerminated(t, fixture.child)
}
