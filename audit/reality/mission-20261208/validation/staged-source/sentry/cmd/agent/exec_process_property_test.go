package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// This opt-in fixture is also a normal passing test in the parent process.
func TestExecProcessPropertyHelper(t *testing.T) {
	mode := os.Getenv("PARAM_EXEC_PROCESS_MODE")
	switch mode {
	case "output":
		n, err := strconv.Atoi(os.Getenv("PARAM_EXEC_PROCESS_BYTES"))
		if err != nil || n < 0 {
			os.Exit(2)
		}
		chunk, err := strconv.Atoi(os.Getenv("PARAM_EXEC_PROCESS_CHUNK"))
		if err != nil || chunk <= 0 {
			os.Exit(2)
		}
		block := bytes.Repeat([]byte{'x'}, chunk)
		for turn := 0; n > 0; turn++ {
			part := min(n, len(block))
			var output io.Writer = os.Stdout
			if turn%2 != 0 {
				output = os.Stderr
			}
			if written, err := output.Write(block[:part]); err != nil || written != part {
				os.Exit(2)
			}
			n -= part
		}
		code, err := strconv.Atoi(os.Getenv("PARAM_EXEC_PROCESS_EXIT"))
		if err != nil {
			os.Exit(2)
		}
		os.Exit(code)
	case "tree-timeout", "tree-normal":
		if mode == "tree-timeout" {
			signal.Ignore(syscall.SIGTERM)
		}
		binary, err := os.Executable()
		if err != nil {
			os.Exit(2)
		}
		child := exec.Command(binary, "-test.run=^TestExecProcessPropertyHelper$")
		child.Env = append(os.Environ(), "PARAM_EXEC_PROCESS_MODE=tree-child")
		if mode == "tree-timeout" {
			// Exercise a descendant holding both capture pipes after root cancellation.
			child.Stdout, child.Stderr = os.Stdout, os.Stderr
		}
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		_ = child.Process.Release()
		conn := execProcessHelperConnect("root")
		var command [1]byte
		_, _ = io.ReadFull(conn, command[:])
		_ = conn.Close()
		os.Exit(0)
	case "tree-child":
		// A surviving child must withstand TERM so the escalation is observable.
		signal.Ignore(syscall.SIGTERM)
		conn := execProcessHelperConnect("child")
		var command [1]byte
		for {
			if _, err := io.ReadFull(conn, command[:]); err != nil {
				break
			}
			if _, err := conn.Write(command[:]); err != nil {
				break
			}
		}
		_ = conn.Close()
		os.Exit(0)
	}
}

func execProcessHelperConnect(role string) net.Conn {
	conn, err := net.DialTimeout("tcp", os.Getenv("PARAM_EXEC_PROCESS_ADDRESS"), 5*time.Second)
	if err != nil {
		os.Exit(2)
	}
	// Even a failed old-source replay must not leave fixture processes forever.
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	if err := json.NewEncoder(conn).Encode(struct {
		Role string
		PID  int
	}{role, os.Getpid()}); err != nil {
		_ = conn.Close()
		os.Exit(2)
	}
	return conn
}

func execProcessPropertyScript(t *testing.T) string {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return "\"\"" + binary + "\" -test.run=^TestExecProcessPropertyHelper$\""
	}
	return "exec '" + strings.ReplaceAll(binary, "'", "'\"'\"'") + "' -test.run='^TestExecProcessPropertyHelper$'"
}

// These literal bounds let the public regression replay against the old doExecContext.
func TestExecLargeOutputBoundedProperty(t *testing.T) {
	const limit = 1 << 20
	const marker = "\n[output truncated after 1048576 bytes]\n"
	script := execProcessPropertyScript(t)
	e := &Executor{distro: getTestDistro(), execWhitelist: []string{script}}
	for _, tc := range []struct{ bytes, chunk, exit int }{
		{limit, 4093, 0},
		{3*limit + 19, 65539, 0},
		{limit + 1, 8191, 7},
	} {
		t.Run(fmt.Sprintf("bytes_%d_chunk_%d_exit_%d", tc.bytes, tc.chunk, tc.exit), func(t *testing.T) {
			result := e.doExecContext(context.Background(), map[string]string{
				"cmd": script, "timeout_ms": "10000", "exec_process_mode": "output",
				"exec_process_bytes": strconv.Itoa(tc.bytes), "exec_process_chunk": strconv.Itoa(tc.chunk),
				"exec_process_exit": strconv.Itoa(tc.exit),
			})
			if result.Success != (tc.exit == 0) {
				t.Fatalf("capture changed exit truth: success=%v, exit=%d, output suffix=%q", result.Success, tc.exit, result.Output[max(0, len(result.Output)-128):])
			}
			prefix := strings.Repeat("x", min(tc.bytes, limit))
			if !strings.HasPrefix(result.Output, prefix) {
				t.Fatal("combined output prefix was lost or changed")
			}
			want := prefix
			if tc.bytes > limit {
				want += marker
			}
			if tc.exit == 0 {
				if result.Output != want {
					t.Fatalf("bounded output length=%d, want=%d", len(result.Output), len(want))
				}
			} else {
				if !strings.HasPrefix(result.Output, want+": ") || !strings.Contains(result.Output[len(want):], "exit status 7") || len(result.Output) > len(want)+128 {
					t.Fatalf("nonzero exit lost bounded capture or exit error: length=%d suffix=%q", len(result.Output), result.Output[max(0, len(result.Output)-128):])
				}
			}
		})
	}
}
